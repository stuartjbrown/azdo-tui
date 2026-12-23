package ui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
	"github.com/stuartjbrown/azdo-tui/internal/agent"
)

func init() { // typing pauses are only there for humans
	previewDelay, searchDelay = time.Millisecond, time.Millisecond
}

var testNow = time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)

type fakeBackend struct {
	mu        sync.Mutex
	upnErr    error
	mine, rev []ado.PR
	done      []ado.PR // completed PRs
	doneErr   error

	reviewerCalls []string // "add:<ref>:<required>" / "remove:<ref>"
	reviewerErr   error
	reloadErr     error
	reviewersOf   map[int][]ado.Reviewer // what Reviewers returns, per PR
	people        []ado.Person
	peopleErr     error
	searches      []string

	pipes       []ado.Pipeline
	pipesErr    error
	pipeHints   []string // project hints Pipelines was called with
	runsOf      map[int][]ado.Run
	runsErr     error
	runsSize    int // page size of the fake (default 3)
	runBefore   []time.Time
	formFn      func(branch string, params map[string]string) (ado.RunForm, error)
	formCalls   []string
	branchNames []string
	branchErr   error
	queued      []string
	queueErr    error
	queuedRun   ado.Run
	listCalls   []ado.ListQuery
	mineErr     error
	revErr      error
	details     map[int]ado.Details
	failed      map[int]*ado.FailedBuild
	logErr      error
	detailsBy   []int

	failedCalls []int

	builds      map[int]ado.Build
	buildErr    error
	buildLogs   map[int]string
	buildLogErr error
	completeErr error
	draftErr    error
	autoErr     error
	autoSet     []autoCall
	drafted     []bool
	abandonErr  error
	abandoned   []int
	completed   []ado.CompleteOptions
	requeueErr  error
	requeued    []string
}

func (f *fakeBackend) CurrentUser(context.Context) (string, error) { return "me@x.de", f.upnErr }
func (f *fakeBackend) List(_ context.Context, _ string, q ado.ListQuery) (ado.Page, error) {
	f.mu.Lock()
	f.listCalls = append(f.listCalls, q)
	f.mu.Unlock()
	all, err := f.mine, f.mineErr
	switch {
	case q.Status == "completed":
		all, err = f.done, f.doneErr
	case q.Role == ado.RoleReviewer:
		all, err = f.rev, f.revErr
	}
	if err != nil {
		return ado.Page{}, err
	}
	rows := all[min(q.Skip, len(all)):]
	rows = rows[:min(q.Top, len(rows))]
	return ado.Page{PRs: rows, Raw: len(rows), More: q.Top > 0 && len(rows) == q.Top}, nil
}

// listCallsFor returns the queries made for a status (and, for active PRs, a role).
func (f *fakeBackend) listCallsFor(status, role string) []ado.ListQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ado.ListQuery
	for _, q := range f.listCalls {
		if q.Status == status && (role == "" || q.Role == role) {
			out = append(out, q)
		}
	}
	return out
}
func (f *fakeBackend) Details(_ context.Context, pr ado.PR) ado.Details {
	f.mu.Lock()
	f.detailsBy = append(f.detailsBy, pr.ID)
	f.mu.Unlock()
	return f.details[pr.ID]
}
func (f *fakeBackend) FailedBuild(_ context.Context, _ ado.PR, id int) (*ado.FailedBuild, error) {
	f.mu.Lock()
	f.failedCalls = append(f.failedCalls, id)
	f.mu.Unlock()
	return f.failed[id], f.logErr
}
func (f *fakeBackend) logFetches() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.failedCalls...)
}
func (f *fakeBackend) Build(_ context.Context, _ ado.PR, id int) (ado.Build, error) {
	return f.builds[id], f.buildErr
}
func (f *fakeBackend) BuildLog(_ context.Context, _ ado.PR, _, logID int) (string, error) {
	return f.buildLogs[logID], f.buildLogErr
}
func (f *fakeBackend) CompletePR(_ context.Context, _ ado.PR, o ado.CompleteOptions) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.completed = append(f.completed, o)
	return "completed", f.completeErr
}
func (f *fakeBackend) SetDraft(_ context.Context, pr ado.PR, draft bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.drafted = append(f.drafted, draft)
	if f.draftErr == nil { // the server now reports the new state on reload
		for i := range f.mine {
			if f.mine[i].ID == pr.ID {
				f.mine[i].IsDraft = draft
			}
		}
	}
	return f.draftErr
}

// autoCall is one SetAutoComplete call.
type autoCall struct {
	id   int
	on   bool
	opts ado.CompleteOptions
}

func (f *fakeBackend) SetAutoComplete(_ context.Context, pr ado.PR, on bool, o ado.CompleteOptions) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.autoSet = append(f.autoSet, autoCall{pr.ID, on, o})
	if f.autoErr != nil {
		return f.autoErr
	}
	for i := range f.mine { // the server now reports the new state on reload
		if f.mine[i].ID == pr.ID {
			f.mine[i].AutoCompleteSetBy = nil
			if on {
				f.mine[i].AutoCompleteSetBy = &ado.Identity{DisplayName: "Auto Setter"}
			}
		}
	}
	return nil
}
func (f *fakeBackend) AbandonPR(_ context.Context, pr ado.PR) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.abandoned = append(f.abandoned, pr.ID)
	if f.abandonErr == nil { // the server no longer lists it as active
		kept := f.mine[:0:0]
		for _, p := range f.mine {
			if p.ID != pr.ID {
				kept = append(kept, p)
			}
		}
		f.mine = kept
	}
	return f.abandonErr
}
func (f *fakeBackend) Requeue(_ context.Context, _ ado.PR, eval string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.requeued = append(f.requeued, eval)
	return f.requeueErr
}
func (f *fakeBackend) loaded() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]int(nil), f.detailsBy...)
}

type fakeLauncher struct {
	script string
	err    error
	calls  int
}

func (l *fakeLauncher) Launch(_ context.Context, _ ado.PR, _ ado.Details, w, h int) (*agent.Session, string, error) {
	l.calls++
	if l.err != nil {
		return nil, "", l.err
	}
	s, err := agent.Start(".", w, h, "/bin/sh", "-c", l.script)
	return s, "/work/tree", err
}

func pr(id int, title, repo string, created time.Time) ado.PR {
	p := ado.PR{ID: id, Title: title, CreationDate: created, Status: "active", MergeStatus: "succeeded",
		SourceRef: "refs/heads/feat/x", TargetRef: "refs/heads/master",
		CreatedBy:  ado.Identity{DisplayName: "Stu", UniqueName: "me@x.de"},
		Repository: ado.Repository{ID: "r", Name: repo, WebURL: "https://dev.azure.com/o/Demo/_git/" + repo}}
	return p
}

func newBackend() *fakeBackend {
	failing := []ado.Policy{{Name: "Build", Status: "rejected", BuildID: 7, IsBlocking: true, EvaluationID: "ev7"}}
	a := pr(1, "first change", "alpha", testNow.Add(-30*time.Minute))
	a.Description = "Fixes the energy query.\nSecond line."
	a.Reviewers = []ado.Reviewer{{Identity: ado.Identity{DisplayName: "Rev"}, Vote: ado.VoteApproved, IsRequired: true}, {Vote: ado.VoteNone}}
	b := pr(2, "second change", "beta", testNow.Add(-5*time.Hour))
	b.IsDraft = true
	c := pr(3, "third", "gamma", testNow.Add(-72*time.Hour))
	c.MergeStatus = "conflicts"
	r := pr(9, "review me", "delta", testNow.Add(-2*time.Hour))
	r.CreatedBy = ado.Identity{DisplayName: "Other", UniqueName: "o@x.de"}
	return &fakeBackend{
		mine: []ado.PR{a, b, c}, rev: []ado.PR{r},
		details: map[int]ado.Details{
			1: {Policies: failing, Threads: []ado.Thread{{ID: 1, Status: "active", FilePath: "/a.cs", Line: 3,
				Comments: []ado.Comment{{Author: "Rev", Content: "please fix", Published: testNow}}}}},
			2: {Policies: []ado.Policy{{Name: "Build", Status: "approved"}}},
			3: {Policies: []ado.Policy{{Name: "Build", Status: "running", BuildID: 8, EvaluationID: "ev8"}}, Threads: []ado.Thread{{ID: 2, Status: "fixed", Comments: []ado.Comment{{Author: "R", Content: "ok"}}}}},
			9: {Err: errors.New("details failed")},
		},
		failed: map[int]*ado.FailedBuild{7: {BuildID: 7, Steps: []ado.FailedStep{{Name: "Compile", LogTail: "error CS1002"}}}},
		builds: map[int]ado.Build{7: sampleBuild()},
		buildLogs: map[int]string{
			3: "2026-12-18T12:08:21.6489906Z ##[section]Starting: Compile\n2026-12-18T12:08:22.0000000Z plain line\n##[error]CS1002 ; expected\n##[warning]careful\n##[group]grp\n\tindented\r",
			1: "job log",
		},
	}
}

func newModel(t *testing.T, b *fakeBackend, l Launcher) *Model {
	t.Helper()
	m := New(Config{Backend: b, Launcher: l, Now: func() time.Time { return testNow }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	return m
}

// run executes cmd, feeds the resulting messages back into the model and
// repeats for follow-up commands. Commands that do not produce a message
// quickly (waiting on an agent) and spinner ticks are dropped.
func run(m *Model, cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for rounds := 0; len(queue) > 0 && rounds < 200; rounds++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		msgCh := make(chan tea.Msg, 1)
		go func() { msgCh <- c() }()
		var msg tea.Msg
		select {
		case msg = <-msgCh:
		case <-time.After(150 * time.Millisecond):
			continue
		}
		switch v := msg.(type) {
		case tea.BatchMsg:
			queue = append(queue, v...)
		case spinner.TickMsg:
		default:
			_, next := m.Update(msg)
			queue = append(queue, next)
		}
	}
}

func press(m *Model, keys ...string) tea.Cmd {
	var last tea.Cmd
	for _, k := range keys {
		_, last = m.Update(keyMsg(k))
		run(m, last)
	}
	return last
}

func keyMsg(s string) tea.KeyMsg {
	switch s {
	case "enter":
		return tea.KeyMsg{Type: tea.KeyEnter}
	case "esc":
		return tea.KeyMsg{Type: tea.KeyEsc}
	case "tab":
		return tea.KeyMsg{Type: tea.KeyTab}
	case "shift+tab":
		return tea.KeyMsg{Type: tea.KeyShiftTab}
	case "up":
		return tea.KeyMsg{Type: tea.KeyUp}
	case "down":
		return tea.KeyMsg{Type: tea.KeyDown}
	case "pgup":
		return tea.KeyMsg{Type: tea.KeyPgUp}
	case "pgdown":
		return tea.KeyMsg{Type: tea.KeyPgDown}
	case "home":
		return tea.KeyMsg{Type: tea.KeyHome}
	case "end":
		return tea.KeyMsg{Type: tea.KeyEnd}
	case "ctrl+c":
		return tea.KeyMsg{Type: tea.KeyCtrlC}
	case "ctrl+]":
		return tea.KeyMsg{Type: tea.KeyCtrlCloseBracket}
	case "backspace":
		return tea.KeyMsg{Type: tea.KeyBackspace}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func loaded(t *testing.T, b *fakeBackend, l Launcher) *Model {
	t.Helper()
	m := newModel(t, b, l)
	run(m, m.Init())
	return m
}

func TestListShowsPRsWithStatuses(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	v := m.View()
	for _, want := range []string{
		"Mine (3)", "Reviewing (1)", "me@x.de",
		"#1", "first change", "alpha", "✔1 ○1", "✖ fail", "1/1", "30m",
		"#2", "DRAFT", "✔ pass",
		"#3", "● run ⚠", "0/1", "3d",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("list missing %q\n%s", want, v)
		}
	}
	if strings.Contains(v, "review me") {
		t.Error("reviewing PR must not be on the Mine tab")
	}
	if got := len(strings.Split(v, "\n")); got > 30 {
		t.Errorf("view has %d lines, terminal has 30", got)
	}
	if loadedIDs := newBackend().loaded(); len(loadedIDs) != 0 {
		t.Fatal("fresh backend should be unused")
	}
}

func loadedIDsContain(b *fakeBackend, id int) bool {
	for _, got := range b.loaded() {
		if got == id {
			return true
		}
	}
	return false
}

func TestReviewingTabHasNoChecksAndLoadsNoDetails(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "tab")
	v := plain(m)
	if !strings.Contains(v, "review me") {
		t.Fatalf("reviewing tab:\n%s", v)
	}
	if strings.Contains(v, "Checks") || strings.Contains(v, "Comments") {
		t.Fatalf("only Mine shows check and comment columns:\n%s", v)
	}
	if loadedIDsContain(b, 9) {
		t.Fatal("reviewing PR details must not load in the background")
	}
	press(m, "tab") // Completed has no columns either
	if v := plain(m); strings.Contains(v, "Checks") || strings.Contains(v, "Comments") {
		t.Fatalf("completed tab:\n%s", v)
	}
	press(m, "tab")
	if v := plain(m); !strings.Contains(v, "Checks") || !strings.Contains(v, "Comments") {
		t.Fatalf("mine tab:\n%s", v)
	}
}

func TestOpeningAReviewingPRLoadsItsDetails(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "tab")
	run(m, m.openDetail())
	if !loadedIDsContain(b, 9) {
		t.Fatal("details for #9 should load when it is opened")
	}
	before := len(b.loaded())
	run(m, m.reload()) // a refresh while the PR is open refetches it
	if len(b.loaded()) <= before || !loadedIDsContain(b, 9) {
		t.Fatal("the open PR's details are refreshed")
	}
}

func TestActionsOnAnUnloadedPRStartLoadingItsDetails(t *testing.T) {
	b := newBackend()
	l := &fakeLauncher{script: "sleep 1"}
	m := loaded(t, b, l)
	press(m, "tab")
	cmd := m.startAgent()
	if cmd == nil || !m.detailsBusy[9] || !strings.Contains(m.notice, "still loading") {
		t.Fatal("claude on an unloaded PR starts the details load")
	}
	if m.startAgent() != nil {
		t.Fatal("a load already running is not started twice")
	}
	m = loaded(t, newBackend(), l)
	press(m, "tab")
	if cmd := m.askRequeue(); cmd == nil || !strings.Contains(m.notice, "still loading") {
		t.Fatal("requeue on an unloaded PR starts the details load")
	}
}

func TestCursorMovementAndScrolling(t *testing.T) {
	b := newBackend()
	for i := 0; i < 40; i++ {
		b.mine = append(b.mine, pr(100+i, "bulk", "r", testNow.Add(-time.Duration(i)*time.Minute)))
	}
	m := loaded(t, b, nil)
	press(m, "down", "j", "j")
	if m.cursor[0] != 3 {
		t.Fatalf("cursor = %d", m.cursor[0])
	}
	press(m, "up", "k")
	if m.cursor[0] != 1 {
		t.Fatalf("cursor = %d", m.cursor[0])
	}
	press(m, "pgdown", "pgdown")
	m.View()
	if m.offset[0] == 0 {
		t.Fatal("list should have scrolled")
	}
	press(m, "end")
	m.View()
	if m.cursor[0] != 42 || !strings.Contains(m.View(), "#139") {
		t.Fatalf("end: cursor=%d", m.cursor[0])
	}
	press(m, "pgup", "home")
	m.View()
	if m.cursor[0] != 0 || m.offset[0] != 0 {
		t.Fatalf("home: cursor=%d offset=%d", m.cursor[0], m.offset[0])
	}
	press(m, "up") // clamps at the top
	m.View()
	if m.cursor[0] != 0 {
		t.Fatal("cursor went above the first row")
	}
}

func TestFilter(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	press(m, "/", "s", "e", "c", "o")
	if !m.filtering || !strings.Contains(m.View(), "/ seco") {
		t.Fatalf("filter prompt missing:\n%s", m.View())
	}
	press(m, "enter")
	v := m.View()
	if m.filtering || !strings.Contains(v, "second change") || strings.Contains(v, "first change") || !strings.Contains(v, "filter: seco") {
		t.Fatalf("filtered list wrong:\n%s", v)
	}
	press(m, "esc")
	if m.filter.Value() != "" || !strings.Contains(m.View(), "first change") {
		t.Fatal("esc should clear the filter")
	}
	press(m, "/", "z", "z", "z")
	if !strings.Contains(m.View(), "no pull requests match") {
		t.Fatal("empty filter result message missing")
	}
	press(m, "esc")
	if m.filtering || m.filter.Value() != "" {
		t.Fatal("esc while typing should cancel the filter")
	}
}

func TestEmptyAndErrorStates(t *testing.T) {
	empty := loaded(t, &fakeBackend{}, nil)
	if !strings.Contains(empty.View(), "no open pull requests") {
		t.Fatalf("empty state:\n%s", empty.View())
	}
	for name, b := range map[string]*fakeBackend{
		"user":      {upnErr: errors.New("not logged in\nsecond line")},
		"mine":      {mineErr: errors.New("mine broke")},
		"reviewing": {revErr: errors.New("rev broke")},
	} {
		m := loaded(t, b, nil)
		v := m.View()
		if !strings.Contains(v, "error:") || strings.Contains(v, "second line") {
			t.Errorf("%s: want one-line error, got\n%s", name, v)
		}
	}
	m := newModel(t, &fakeBackend{}, nil)
	m.loading = true
	if !strings.Contains(m.View(), "loading pull requests") {
		t.Fatal("loading message missing")
	}
	press(m, "enter", "c", "o") // nothing selected: all no-ops
	if m.screen != screenList {
		t.Fatal("enter with no PR must not open detail")
	}
}

func TestDetailScreen(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "enter")
	if m.screen != screenDetail {
		t.Fatal("enter should open detail")
	}
	v := m.View()
	for _, want := range []string{
		"first change", "alpha", "feat/x → master", "Fixes the energy query.", "Reviewers", "✔ approved", "★ Rev", "★ required reviewer", "○ no vote",
		"Checks", "failed", "(blocking)", "build 7",
		`Build 7 failed in step "Compile"`, "error CS1002",
		"Comments (1 active of 1)", "/a.cs:3", "please fix",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("detail missing %q\n%s", want, v)
		}
	}
	press(m, "G")
	press(m, "g")
	press(m, "down", "pgdown")
	press(m, "end", "home")
	press(m, "esc")
	if m.screen != screenList {
		t.Fatal("esc should go back")
	}
	press(m, "enter", "q")
	if m.screen != screenList {
		t.Fatal("q should go back from detail")
	}
	press(m, "enter", "backspace")
	if m.screen != screenList {
		t.Fatal("backspace should go back")
	}
}

func TestDetailVariants(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	// Draft with no description/comments, passing checks, no failing build logs.
	press(m, "down", "enter")
	v := m.View()
	for _, want := range []string{"draft", "(none)", "none"} {
		if !strings.Contains(v, want) {
			t.Errorf("draft detail missing %q\n%s", want, v)
		}
	}
	press(m, "esc", "down", "enter") // conflicts + running + resolved thread without a file
	v = m.View()
	if !strings.Contains(v, "[fixed]") || !strings.Contains(v, "general") {
		t.Fatalf("thread rendering:\n%s", v)
	}
	// Details still loading and details with an error.
	m.details = map[int]ado.Details{}
	m.refreshDetailContent()
	if !strings.Contains(m.View(), "loading…") {
		t.Fatal("loading placeholder missing")
	}
	m.details[3] = ado.Details{Err: errors.New("partial failure")}
	m.refreshDetailContent()
	if !strings.Contains(m.View(), "Could not load all details: partial failure") {
		t.Fatalf("error banner missing:\n%s", m.View())
	}
	// A PR that disappeared after refresh.
	m.prs = [numTabs][]ado.PR{}
	m.refreshDetailContent()
	if !strings.Contains(m.View(), "no longer active") {
		t.Fatal("vanished PR message missing")
	}
	press(m, "r", "c", "o") // all no-ops for a missing PR
}

func TestDetailThreadStatusAndWhere(t *testing.T) {
	if threadStatus(ado.Thread{}) != "unknown" || threadStatus(ado.Thread{Status: "closed"}) != "closed" {
		t.Fatal("threadStatus")
	}
	if threadWhere(ado.Thread{FilePath: "/f"}) != "/f" || threadWhere(ado.Thread{}) != "general" {
		t.Fatal("threadWhere")
	}
	if policyStyle(ado.Policy{Status: "notApplicable"}).Value() != styleDim.Value() {
		t.Fatal("policyStyle default")
	}
}

func TestDetailReloadRefetches(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "enter")
	before := len(b.loaded())
	press(m, "r")
	if len(b.loaded()) != before+1 {
		t.Fatalf("details fetched %d times, want %d", len(b.loaded()), before+1)
	}
}

func TestDetailLogsLoadOnceAfterDetailsArrive(t *testing.T) {
	b := newBackend()
	m := newModel(t, b, nil)
	_, cmd := m.Update(listMsg{upn: "me@x.de", mine: ado.Page{PRs: b.mine, Raw: len(b.mine)}})
	// Open the detail before details have arrived: logs load once they do.
	press(m, "enter")
	run(m, cmd)
	if len(m.logs[1]) != 1 {
		t.Fatalf("logs = %+v", m.logs[1])
	}
	if !strings.Contains(m.View(), "error CS1002") {
		t.Fatal("log tail should be shown")
	}
}

func TestOpenBrowser(t *testing.T) {
	var got string
	cfg := Config{Backend: newBackend(), Now: func() time.Time { return testNow }}
	cfg.Opener = func(u string) error { got = u; return nil }
	m := New(cfg)
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	run(m, m.Init())
	press(m, "o")
	if got != "https://dev.azure.com/o/Demo/_git/alpha/pullrequest/1" {
		t.Fatalf("url = %q", got)
	}
	got = ""
	press(m, "enter", "o")
	if got == "" {
		t.Fatal("o should also work on the detail screen")
	}
	m.cfg.Opener = func(string) error { return errors.New("no browser") }
	press(m, "o")
	if !strings.Contains(m.notice, "no browser") {
		t.Fatalf("notice = %q", m.notice)
	}
	m.cfg.Opener = nil
	if cmd := m.openBrowser(); cmd != nil {
		t.Fatal("no opener configured: nothing to do")
	}
}

func TestQuit(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	if cmd := press(m, "q"); cmd == nil || cmd() != tea.Quit() {
		t.Fatal("q should quit when no agent runs")
	}
	m = loaded(t, newBackend(), nil)
	if cmd := press(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c should quit")
	}
	press(m, "enter")
	if cmd := press(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c should quit from detail")
	}
}

func TestRefreshAndHelp(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "r")
	if m.loading {
		t.Fatal("refresh should have finished")
	}
	if n := len(b.loaded()); n != 6 {
		t.Fatalf("manual refresh must refetch details (stale): %d", n)
	}
	press(m, "?")
	if !strings.Contains(m.View(), "resolve with claude") {
		t.Fatal("expanded help missing")
	}
	press(m, "?")
	if strings.Contains(m.View(), "resolve with claude") {
		t.Fatal("help should toggle off")
	}

	timed := New(Config{Backend: b, Refresh: time.Minute, Now: func() time.Time { return testNow }})
	if timed.scheduleRefresh() == nil {
		t.Fatal("refresh timer expected")
	}
	fast := New(Config{Backend: b, Refresh: time.Millisecond})
	if _, ok := fast.scheduleRefresh()().(refreshMsg); !ok {
		t.Fatal("timer should deliver refreshMsg")
	}
	if cmd := New(Config{Backend: b}).scheduleRefresh(); cmd != nil {
		t.Fatal("no timer when Refresh is 0")
	}
	_, cmd := timed.Update(refreshMsg{})
	if cmd == nil || !timed.loading {
		t.Fatal("refreshMsg should reload and reschedule")
	}
	// Details older than the refresh interval are stale.
	timed.detailsAt[1] = testNow.Add(-2 * time.Minute)
	timed.detailsAt[2] = testNow
	timed.prs[0] = b.mine[:2]
	if timed.ensureDetails(timed.prs[0]) == nil {
		t.Fatal("stale details should reload")
	}
}

func TestWindowResizeAndSpinner(t *testing.T) {
	l := &fakeLauncher{script: "sleep 30"}
	m := loaded(t, newBackend(), l)
	press(m, "c")
	m.Update(tea.WindowSizeMsg{Width: 90, Height: 20})
	if w, h := m.agentSize(); w != 90 || h != 18 {
		t.Fatalf("agent size %dx%d", w, h)
	}
	_, cmd := m.Update(m.spin.Tick())
	if cmd == nil {
		t.Fatal("spinner should keep ticking")
	}
	m.quit()
}

func TestLoadingIndicators(t *testing.T) {
	m := newModel(t, newBackend(), nil)
	m.loading = true
	if !strings.Contains(m.View(), "loading") {
		t.Fatal("loading indicator missing")
	}
	m.loading = false
	m.detailsBusy[2] = false // a finished load does not count
	if strings.Contains(strings.Split(m.View(), "\n")[0], "loading") {
		t.Fatal("nothing is loading")
	}
	m.detailsBusy[1] = true
	if !strings.Contains(m.View(), "loading") {
		t.Fatal("details progress missing")
	}
}

func TestSmallHelpers(t *testing.T) {
	if fit("abc", 0) != "" || fit("abcdef", 4) != "abc…" || fit("ab", 4) != "ab  " {
		t.Fatal("fit")
	}
	if age(testNow, testNow.Add(time.Minute)) != "0m" {
		t.Fatal("age clamps negative durations")
	}
	for v, want := range map[int]string{10: "approved", 5: "suggestions", -10: "rejected", -5: "waiting", 0: "no vote"} {
		if text, _ := voteText(v); !strings.Contains(text, want) {
			t.Errorf("voteText(%d) = %q", v, text)
		}
	}
	if oneLine("\n\n", 10) != "" || oneLine("  a\nb", 10) != "a" {
		t.Fatal("oneLine")
	}
	if clampHeight("a\nb\nc", 2) != "a\nb" || clampHeight("a", 2) != "a" {
		t.Fatal("clampHeight")
	}
	if c := reviewCell(ado.PR{Reviewers: []ado.Reviewer{{Vote: -5}}}); c.text != "!1" {
		t.Fatalf("waiting cell %q", c.text)
	}
	if c := reviewCell(ado.PR{Reviewers: []ado.Reviewer{{Vote: -10}}}); c.text != "✖1" {
		t.Fatalf("rejected cell %q", c.text)
	}
	if c := commentCell(ado.Details{Err: errors.New("x")}, true); c.text != "…" {
		t.Fatal("comment cell with error")
	}
	if c := checkCell(ado.PR{}, ado.Details{}, false); c.text != "…" {
		t.Fatalf("not loaded: %q", c.text)
	}
	if c := checkCell(ado.PR{}, ado.Details{}, true); c.text != "–" {
		t.Fatalf("no policies: %q", c.text)
	}
}

func TestDuplicateLoadsAreSuppressed(t *testing.T) {
	b := newBackend()
	m := newModel(t, b, nil)
	p := b.mine[0]
	if m.loadDetails(p) == nil || m.loadDetails(p) != nil {
		t.Fatal("a second details load for the same PR must be skipped while one is running")
	}
	if m.loadLogs(p, b.details[1]) == nil || m.loadLogs(p, b.details[1]) != nil {
		t.Fatal("a second log load for the same PR must be skipped while one is running")
	}
}

func sampleBuild() ado.Build {
	t := testNow
	return ado.Build{ID: 7, Number: "20261218.8", Status: "completed", Result: "failed", Definition: "sample",
		Branch: "refs/pull/1/merge", RequestedBy: "Stu", Queued: t.Add(-11 * time.Minute), Started: t.Add(-10 * time.Minute), Finished: t.Add(-time.Minute),
		Records: []ado.TimelineRecord{
			{ID: "s", Type: "Stage", Name: "Build stage", Order: 1, State: "completed", Result: "failed"},
			{ID: "j", ParentID: "s", Type: "Job", Name: "Build job", Order: 1, State: "completed", Result: "failed", LogID: 1, Start: t.Add(-10 * time.Minute), Finish: t.Add(-time.Minute)},
			{ID: "t1", ParentID: "j", Type: "Task", Name: "Restore", Order: 1, State: "completed", Result: "succeeded", LogID: 2, Start: t.Add(-9 * time.Minute), Finish: t.Add(-9*time.Minute + 4*time.Second)},
			{ID: "t2", ParentID: "j", Type: "Task", Name: "Compile", Order: 2, State: "completed", Result: "failed", LogID: 3, Errors: 1, Warnings: 2,
				Start: t.Add(-8 * time.Minute), Finish: t.Add(-6 * time.Minute),
				Issues: []ado.Issue{{Type: "error", Message: "CS1002 ; expected\nsecond line"}, {Type: "warning", Message: "careful"}}},
			{ID: "t3", ParentID: "j", Type: "Task", Name: "Publish", Order: 3, State: "completed", Result: "skipped"},
		}}
}

func (f *fakeBackend) AddReviewer(_ context.Context, _ ado.PR, who string, required bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviewerCalls = append(f.reviewerCalls, fmt.Sprintf("add:%s:%v", who, required))
	return f.reviewerErr
}

func (f *fakeBackend) RemoveReviewer(_ context.Context, _ ado.PR, who string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reviewerCalls = append(f.reviewerCalls, "remove:"+who)
	return f.reviewerErr
}

func (f *fakeBackend) Reviewers(_ context.Context, pr ado.PR) ([]ado.Reviewer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reviewersOf[pr.ID], f.reloadErr
}

func (f *fakeBackend) SearchPeople(_ context.Context, _ ado.PR, query string) ([]ado.Person, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches = append(f.searches, query)
	return f.people, f.peopleErr
}

func (f *fakeBackend) calledReviewers() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reviewerCalls...)
}

func (f *fakeBackend) searched() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.searches...)
}

func (f *fakeBackend) Pipelines(_ context.Context, hint string) ([]ado.Pipeline, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pipeHints = append(f.pipeHints, hint)
	return f.pipes, f.pipesErr
}

// Runs mimics the server: newest first, and "before" is inclusive.
func (f *fakeBackend) Runs(_ context.Context, p ado.Pipeline, before time.Time) (ado.RunPage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.runBefore = append(f.runBefore, before)
	if f.runsErr != nil {
		return ado.RunPage{}, f.runsErr
	}
	size := f.runsSize
	if size == 0 {
		size = 3
	}
	var page []ado.Run
	for _, r := range f.runsOf[p.ID] {
		if (before.IsZero() || !r.Queued.After(before)) && len(page) < size {
			page = append(page, r)
		}
	}
	return ado.RunPage{Runs: page, More: len(page) == size}, nil
}

func (f *fakeBackend) RunForm(_ context.Context, _ ado.Pipeline, branch string, params map[string]string) (ado.RunForm, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(params))
	for k, v := range params {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	f.formCalls = append(f.formCalls, branch+"|"+strings.Join(keys, ","))
	if f.formFn == nil {
		return ado.RunForm{DefaultBranch: "master", RepoID: "repo"}, nil
	}
	return f.formFn(branch, params)
}

func (f *fakeBackend) Branches(context.Context, string, string) ([]string, error) {
	return f.branchNames, f.branchErr
}

func (f *fakeBackend) QueueRun(_ context.Context, p ado.Pipeline, branch string, params map[string]string, skip []string) (ado.Run, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	keys := make([]string, 0, len(params))
	for k, v := range params {
		keys = append(keys, k+"="+v)
	}
	sort.Strings(keys)
	f.queued = append(f.queued, fmt.Sprintf("%d|%s|%s|%s", p.ID, branch, strings.Join(keys, ","), strings.Join(skip, ",")))
	return f.queuedRun, f.queueErr
}

func (f *fakeBackend) queuedRuns() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.queued...)
}

func (f *fakeBackend) forms() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.formCalls...)
}
