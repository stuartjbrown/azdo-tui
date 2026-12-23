package ui

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// hangBackend blocks the calls of one kind until their context is cancelled, while hang is set.
type hangBackend struct {
	*fakeBackend
	kind    string
	hang    atomic.Bool
	started chan struct{}
}

func (h *hangBackend) block(kind string, ctx context.Context) error {
	if kind != h.kind || !h.hang.Load() {
		return nil
	}
	select {
	case h.started <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return ctx.Err()
}

func (h *hangBackend) CurrentUser(ctx context.Context) (string, error) {
	if err := h.block("user", ctx); err != nil {
		return "", err
	}
	return h.fakeBackend.CurrentUser(ctx)
}

func (h *hangBackend) List(ctx context.Context, upn string, q ado.ListQuery) (ado.Page, error) {
	kind := "list"
	if q.Skip > 0 {
		kind = "page"
	}
	if err := h.block(kind, ctx); err != nil {
		return ado.Page{}, err
	}
	return h.fakeBackend.List(ctx, upn, q)
}

func (h *hangBackend) Pipelines(ctx context.Context, hint string) ([]ado.Pipeline, error) {
	if err := h.block("pipelines", ctx); err != nil {
		return nil, err
	}
	return h.fakeBackend.Pipelines(ctx, hint)
}

func (h *hangBackend) Runs(ctx context.Context, p ado.Pipeline, before time.Time) (ado.RunPage, error) {
	if err := h.block("runs", ctx); err != nil {
		return ado.RunPage{}, err
	}
	return h.fakeBackend.Runs(ctx, p, before)
}

func (h *hangBackend) Build(ctx context.Context, pr ado.PR, id int) (ado.Build, error) {
	if err := h.block("build", ctx); err != nil {
		return ado.Build{}, err
	}
	return h.fakeBackend.Build(ctx, pr, id)
}

func (h *hangBackend) BuildLog(ctx context.Context, pr ado.PR, id, logID int) (string, error) {
	if err := h.block("log", ctx); err != nil {
		return "", err
	}
	return h.fakeBackend.BuildLog(ctx, pr, id, logID)
}

// assertReloadCancelsThePreviousLoad starts a load that hangs, then starts the next one: the first must be
// cancelled (its backend call returns) and must produce no message, so no error is shown for it.
func assertReloadCancelsThePreviousLoad(t *testing.T, h *hangBackend, start func() tea.Cmd) {
	t.Helper()
	h.hang.Store(true)
	first := start()
	got := make(chan tea.Msg, 1)
	go func() { got <- first() }()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the first load never reached the backend")
	}
	h.hang.Store(false)
	second := start() // cancels the first
	select {
	case msg := <-got:
		if msg != nil {
			t.Fatalf("a cancelled load must not report anything, got %#v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first load was not cancelled")
	}
	if msg := second(); msg == nil {
		t.Fatal("the newer load must still deliver its answer")
	}
}

func hung(kind string, b *fakeBackend) *hangBackend {
	return &hangBackend{fakeBackend: b, kind: kind, started: make(chan struct{}, 8)}
}

func TestReloadingCancelsThePreviousPRListLoad(t *testing.T) {
	for _, kind := range []string{"list", "user"} {
		h := hung(kind, newBackend())
		m := loaded(t, h.fakeBackend, nil)
		m.cfg.Backend = h
		if kind == "user" {
			m.upn = "" // the user is looked up first
		}
		assertReloadCancelsThePreviousLoad(t, h, m.loadList)
	}
}

func TestReloadingCancelsThePreviousPipelinesLoad(t *testing.T) {
	h := hung("pipelines", pipelineBackend())
	m := onPipelines(t, h.fakeBackend)
	m.cfg.Backend = h
	assertReloadCancelsThePreviousLoad(t, h, m.loadPipelines)
}

func TestReloadingCancelsThePreviousRunsLoad(t *testing.T) {
	h := hung("runs", pipelineBackend())
	m := onPipelines(t, h.fakeBackend)
	press(m, "down", "enter")
	m.cfg.Backend = h
	assertReloadCancelsThePreviousLoad(t, h, func() tea.Cmd { return m.loadRuns(true) })
}

func TestReloadingCancelsThePreviousBuildAndLogLoads(t *testing.T) {
	h := hung("build", newBackend())
	m := toBuild(t, h.fakeBackend)
	m.cfg.Backend = h
	assertReloadCancelsThePreviousLoad(t, h, m.loadBuild)

	h = hung("log", newBackend())
	m = toBuild(t, h.fakeBackend)
	press(m, "enter") // a step with a log
	m.cfg.Backend = h
	assertReloadCancelsThePreviousLoad(t, h, m.fetchLog)
}

func (h *hangBackend) Reviewers(ctx context.Context, pr ado.PR) ([]ado.Reviewer, error) {
	if err := h.block("reviewers", ctx); err != nil {
		return nil, err
	}
	return h.fakeBackend.Reviewers(ctx, pr)
}

func (h *hangBackend) RunForm(ctx context.Context, p ado.Pipeline, branch string, params map[string]string) (ado.RunForm, error) {
	if err := h.block("form", ctx); err != nil {
		return ado.RunForm{}, err
	}
	return h.fakeBackend.RunForm(ctx, p, branch, params)
}

func (h *hangBackend) Branches(ctx context.Context, project, repo string) ([]string, error) {
	if err := h.block("branches", ctx); err != nil {
		return nil, err
	}
	return h.fakeBackend.Branches(ctx, project, repo)
}

func (h *hangBackend) Details(ctx context.Context, pr ado.PR) ado.Details {
	h.block("details", ctx)
	return h.fakeBackend.Details(ctx, pr)
}

// assertCancelledBy starts a load that hangs, runs the exit (a reload, leaving a screen, quitting) and checks that the
// load's backend call is cancelled and that it reports nothing.
func assertCancelledBy(t *testing.T, h *hangBackend, start func() tea.Cmd, exit func()) {
	t.Helper()
	h.hang.Store(true)
	defer h.hang.Store(false)
	cmd := start()
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case <-h.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the load never reached the backend")
	}
	exit()
	select {
	case msg := <-got:
		if msg != nil {
			t.Fatalf("a cancelled load must not report anything, got %#v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the load was not cancelled")
	}
}

func TestReloadingAListCancelsItsNextPageRequest(t *testing.T) {
	for name, exit := range map[string]func(m *Model){
		"invalidate": func(m *Model) { m.invalidate(tabMine) },
		"reset":      func(m *Model) { m.resetTab(tabMine, ado.Page{}) },
	} {
		h := hung("page", newBackend())
		m := loaded(t, h.fakeBackend, nil)
		m.cfg.Backend = h
		m.pages[tabMine] = pager{loaded: true, more: true, skip: 100}
		assertCancelledBy(t, h, func() tea.Cmd { return m.loadPage(tabMine) }, func() { exit(m) })
		if name == "invalidate" && m.pages[tabMine].busy {
			t.Fatal("an invalidated tab is not busy")
		}
	}
}

func TestLeavingTheReviewersScreenCancelsItsLoads(t *testing.T) {
	h := hung("reviewers", reviewerBackend())
	m := onReviewers(t, h.fakeBackend)
	m.cfg.Backend = h
	pr := m.prs[tabMine][0]
	assertCancelledBy(t, h, func() tea.Cmd { return m.loadReviewers(pr) }, func() { press(m, "esc") })
}

func TestLeavingTheRunFormCancelsPreviewAndBranches(t *testing.T) {
	for _, kind := range []string{"form", "branches"} {
		h := hung(kind, formBackend())
		m := onForm(t, h.fakeBackend)
		m.cfg.Backend = h
		start := m.fetchForm
		if kind == "branches" {
			form := *m.rf.form
			start = func() tea.Cmd {
				m.rf.form = nil // the answer below is the first one: it starts the branch load
				return m.onForm(formMsg{seq: m.rf.seq, pipeID: m.rf.pipe.ID, form: form})
			}
		}
		assertCancelledBy(t, h, start, func() { press(m, "esc") })
	}
}

func TestChangingAParameterCancelsTheRunningPreview(t *testing.T) {
	h := hung("form", formBackend())
	m := onForm(t, h.fakeBackend)
	m.cfg.Backend = h
	toRow(m, rowSkip)
	assertCancelledBy(t, h, m.fetchForm, func() { m.Update(keyMsg(" ")) })
}

func TestLeavingRunsBuildAndLogScreensCancelTheirLoads(t *testing.T) {
	h := hung("runs", pipelineBackend())
	m := onPipelines(t, h.fakeBackend)
	press(m, "down", "enter")
	m.cfg.Backend = h
	assertCancelledBy(t, h, func() tea.Cmd { return m.loadRuns(true) }, func() { press(m, "esc") })

	h = hung("build", newBackend())
	m = toBuild(t, h.fakeBackend)
	m.cfg.Backend = h
	assertCancelledBy(t, h, m.loadBuild, func() { press(m, "esc") })

	h = hung("log", newBackend())
	m = toBuild(t, h.fakeBackend)
	press(m, "enter")
	m.cfg.Backend = h
	assertCancelledBy(t, h, m.fetchLog, func() { press(m, "esc") })
}

func TestDetailsGiveUpWaitingForASlotWhenCancelled(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	for i := 0; i < cap(m.sem); i++ {
		m.sem <- struct{}{} // every slot is taken
	}
	delete(m.detailsBusy, 1)
	calls := b.detailCount()
	cmd := m.loadDetails(b.mine[0])
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	time.Sleep(50 * time.Millisecond)
	m.stopReads()
	select {
	case msg := <-got:
		if msg != nil || b.detailCount() != calls {
			t.Fatalf("it must give up without fetching: %#v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting for a slot")
	}
}

func TestQuittingCancelsReads(t *testing.T) {
	h := hung("runs", pipelineBackend())
	m := onPipelines(t, h.fakeBackend)
	press(m, "down", "enter")
	m.cfg.Backend = h
	assertCancelledBy(t, h, func() tea.Cmd { return m.loadRuns(true) }, func() {
		if cmd := m.quit(); cmd == nil {
			t.Fatal("quit must return a command")
		}
	})
}

// writeBackend blocks CompletePR until released and records whether its context was cancelled meanwhile.
type writeBackend struct {
	*fakeBackend
	release   chan struct{}
	started   chan struct{}
	cancelled atomic.Bool
}

func (w *writeBackend) CompletePR(ctx context.Context, pr ado.PR, o ado.CompleteOptions) (string, error) {
	w.started <- struct{}{}
	<-w.release
	w.cancelled.Store(ctx.Err() != nil)
	return "completed", nil
}

func startWrite(t *testing.T) (*Model, *writeBackend, chan tea.Msg) {
	t.Helper()
	w := &writeBackend{fakeBackend: newBackend(), release: make(chan struct{}), started: make(chan struct{}, 1)}
	m := toDetail(t, w.fakeBackend, 0)
	m.cfg.Backend = w
	press(m, "m")
	_, cmd := m.Update(keyMsg("y"))
	got := make(chan tea.Msg, 1)
	go func() { got <- cmd() }()
	select {
	case <-w.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the write never started")
	}
	return m, w, got
}

func TestWritesAreNotCancelledByReloadsLeavingScreensOrReads(t *testing.T) {
	m, w, got := startWrite(t)
	m.stopReads()
	m.cancel("list", "pipelines", "runs", "reviewers")
	press(m, "esc")
	close(w.release)
	if msg := <-got; msg == nil {
		t.Fatal("the write reports its result")
	}
	if w.cancelled.Load() {
		t.Fatal("a write must never be cancelled")
	}
}

func TestQuitWaitsForARunningWriteAndSecondQuitDoesNot(t *testing.T) {
	m, w, got := startWrite(t)
	cmd := m.quit()
	if m.working == "" || !strings.Contains(m.View(), "finishing the running change") {
		t.Fatal("the footer says why quitting takes a moment")
	}
	done := make(chan tea.Msg, 1)
	go func() { done <- cmd() }()
	select {
	case <-done:
		t.Fatal("quit must wait for the write")
	case <-time.After(100 * time.Millisecond):
	}
	if _, isQuit := m.quit()().(tea.QuitMsg); !isQuit {
		t.Fatal("quitting again quits at once")
	}
	close(w.release)
	<-got
	if _, ok := (<-done).(writesDoneMsg); !ok {
		t.Fatal("quit continues once the write is finished")
	}
	if _, c := m.Update(writesDoneMsg{}); c == nil {
		t.Fatal("the program ends")
	} else if _, isQuit := c().(tea.QuitMsg); !isQuit {
		t.Fatal("not a quit")
	}
	if m.writes.Load() != 0 {
		t.Fatal("no write left")
	}
}

func TestQuitGivesUpWaitingAfterTheLimit(t *testing.T) {
	old := quitWait
	quitWait = 50 * time.Millisecond
	defer func() { quitWait = old }()
	m, w, got := startWrite(t)
	if _, ok := m.quit()().(writesDoneMsg); !ok {
		t.Fatal("after the limit quit goes on")
	}
	close(w.release)
	<-got
}

func TestQuitWithoutWritesQuitsAtOnce(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	if _, ok := m.quit()().(tea.QuitMsg); !ok {
		t.Fatal("nothing to wait for")
	}
}

func (f *fakeBackend) detailCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.detailsBy)
}

func TestAPageOfAnOlderGenerationIsStillIgnored(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	before := len(m.prs[tabMine])
	gen := m.pages[tabMine].gen
	m.Update(pageMsg{tab: tabMine, gen: gen - 1, skip: 100, page: ado.Page{PRs: []ado.PR{{ID: 999}}}})
	if len(m.prs[tabMine]) != before {
		t.Fatal("a page of an old list must not be added")
	}
}
