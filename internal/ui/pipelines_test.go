package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func runAt(id int, number, status, result, branch string, ago time.Duration) ado.Run {
	q := testNow.Add(-ago)
	return ado.Run{ID: id, Number: number, Status: status, Result: result, Branch: branch, By: "Stu", Reason: "manual",
		URL: fmt.Sprintf("https://dev.azure.com/o/Demo/_build/results?buildId=%d", id), Queued: q, Started: q.Add(time.Minute), Finished: q.Add(5 * time.Minute)}
}

// pipelineBackend has four pipelines: alpha (ran 1h ago), beta (running, 5m), gamma (never ran) and delta (disabled, 3d, failed).
func pipelineBackend() *fakeBackend {
	b := newBackend()
	b.mine[0].Repository.Project.Name = "Demo"
	alpha, beta, delta := runAt(7, "20261218.8", "completed", "succeeded", "refs/heads/master", time.Hour),
		runAt(20, "20261218.9", "inProgress", "", "refs/pull/5/merge", 5*time.Minute),
		runAt(30, "20261215.1", "completed", "failed", "refs/heads/old", 72*time.Hour)
	b.pipes = []ado.Pipeline{
		{ID: 1, Name: "alpha-api", Folder: "Backend", Project: "Demo", Last: &alpha},
		{ID: 2, Name: "beta-web", Folder: "Frontend", Project: "Demo", Last: &beta},
		{ID: 3, Name: "gamma", Project: "Demo"},
		{ID: 4, Name: "delta-old", Folder: "Archive", Project: "Demo", Disabled: true, Last: &delta},
	}
	b.runsOf = map[int][]ado.Run{1: {alpha,
		runAt(6, "20261218.7", "completed", "failed", "refs/heads/master", 2*time.Hour),
		runAt(5, "20261218.6", "completed", "partiallySucceeded", "refs/heads/feat/a", 3*time.Hour),
		runAt(4, "20261218.5", "notStarted", "", "refs/heads/feat/b", 4*time.Hour),
		runAt(3, "20261218.4", "completed", "canceled", "refs/heads/feat/c", 5*time.Hour),
		runAt(2, "20261218.3", "completed", "", "refs/heads/feat/d", 6*time.Hour),
		runAt(8, "20261218.2", "completed", "succeeded", "refs/heads/feat/e", 7*time.Hour)}}
	return b
}

func onPipelines(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := loaded(t, b, nil)
	press(m, "p")
	if m.screen != screenPipelines || !m.pl.loaded {
		t.Fatalf("screen %v loaded %v", m.screen, m.pl.loaded)
	}
	return m
}

// order returns the pipeline names in the order they are shown.
func order(m *Model) string {
	var out []string
	for _, p := range m.visiblePipelines() {
		out = append(out, p.Name)
	}
	return strings.Join(out, ",")
}

func TestPipelinesLoadLazilyOnceAndUseTheProjectOfThePRs(t *testing.T) {
	b := pipelineBackend()
	m := loaded(t, b, nil)
	if len(b.pipeHints) != 0 {
		t.Fatal("nothing is fetched before the view is opened")
	}
	_, c := m.Update(keyMsg("p"))
	if m.screen != screenPipelines {
		t.Fatal("p should open the view")
	}
	mustContain(t, plain(m), "loading pipelines…")
	assertFramed(t, m, "loading")
	run(m, c)
	mustContain(t, plain(m), "Pipelines (4)", "alpha-api", "beta-web", "Backend", "Frontend")
	assertFramed(t, m, "pipelines")
	if len(b.pipeHints) != 1 || b.pipeHints[0] != "Demo" {
		t.Fatalf("hints %v", b.pipeHints)
	}
	press(m, "esc")
	if m.screen != screenList {
		t.Fatal("esc returns to the PR list")
	}
	press(m, "p", "p")
	if m.screen != screenList || len(b.pipeHints) != 1 {
		t.Fatalf("p toggles; the pipelines stay loaded (%d fetches)", len(b.pipeHints))
	}
	press(m, "p", "q")
	if m.screen != screenList {
		t.Fatal("q returns too")
	}
}

func TestPipelinesFailureAndReload(t *testing.T) {
	b := pipelineBackend()
	b.pipesErr = errors.New("offline\nmore")
	m := onPipelinesAllowFail(t, b)
	v := plain(m)
	mustContain(t, v, "could not load the pipelines: offline", "r retries")
	if strings.Contains(v, "more") {
		t.Fatal("the error must be a single line")
	}
	b.pipesErr = nil
	press(m, "r")
	mustContain(t, plain(m), "alpha-api")

	// a reload keeps the old rows and shows a spinner
	_, c := m.Update(keyMsg("r"))
	mustContain(t, plain(m), "alpha-api", "loading")
	// r also works while a (possibly hung) load runs: the newer load replaces it, the older answer is ignored
	_, c2 := m.Update(keyMsg("r"))
	if c2 == nil {
		t.Fatal("r must always start a load")
	}
	m.Update(pipelinesMsg{gen: m.pl.gen - 1, pipes: nil, err: errors.New("late")})
	if !m.pl.loading || m.pl.err != nil || len(m.pl.all) != 4 {
		t.Fatal("an old answer must be ignored")
	}
	run(m, c) // the first load's answer arrives late as well
	if !m.pl.loading {
		t.Fatal("the first answer is stale: the newest load is still running")
	}
	run(m, c2)
	if m.pl.loading || len(m.pl.all) != 4 {
		t.Fatal("reload should have finished")
	}
}

func TestErrLineShowsTheCauseOfAnAzFailure(t *testing.T) {
	ce := &ado.CommandError{Args: []string{"devops", "invoke"}, Err: errors.New("exit 1"),
		Stderr: "ERROR: The command failed\nTraceback (most recent call last):\n  File x\nERROR: HTTPSConnectionPool: Read timed out.\n"}
	if got := errLine(ce, 80); got != "ERROR: HTTPSConnectionPool: Read timed out." {
		t.Fatal(got)
	}
	if got := errLine(&ado.CommandError{Args: []string{"x"}, Err: errors.New("exit 1")}, 80); !strings.Contains(got, "exit 1") {
		t.Fatalf("no stderr: %s", got)
	}
	if got := errLine(errors.New("plain\nsecond"), 80); got != "plain" {
		t.Fatal(got)
	}
	if got := errLine(ce, 10); len(got) > 12 {
		t.Fatalf("truncated: %q", got)
	}
}

func onPipelinesAllowFail(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := loaded(t, b, nil)
	press(m, "p")
	return m
}

func TestPipelinesAreOrderedByLastRunAndCanBeResorted(t *testing.T) {
	m := onPipelines(t, pipelineBackend())
	if got := order(m); got != "beta-web,alpha-api,delta-old,gamma" {
		t.Fatalf("default order: %s", got)
	}
	mustContain(t, plain(m), "sort: last run ↓")
	press(m, "S")
	if got := order(m); got != "delta-old,alpha-api,beta-web,gamma" {
		t.Fatalf("oldest first, never-run still last: %s", got)
	}
	press(m, "s")
	if got := order(m); got != "alpha-api,beta-web,delta-old,gamma" {
		t.Fatalf("name ascending: %s", got)
	}
	mustContain(t, plain(m), "sort: name ↑")
	press(m, "S")
	if got := order(m); got != "gamma,delta-old,beta-web,alpha-api" {
		t.Fatalf("name descending: %s", got)
	}
	press(m, "s")
	press(m, "S", "S")
	if got := order(m); got != "gamma,delta-old,alpha-api,beta-web" {
		t.Fatalf("folder ascending, ties by name: %s", got)
	}
	press(m, "S")
	if got := order(m); got != "beta-web,alpha-api,delta-old,gamma" {
		t.Fatalf("folder descending: %s", got)
	}
	press(m, "s")
	if got := order(m); got != "beta-web,alpha-api,delta-old,gamma" || m.pl.sort.asc {
		t.Fatalf("cycling returns to last run descending: %s", got)
	}
}

func TestPipelineOrderBreaksTiesByNameThenID(t *testing.T) {
	same := runAt(1, "n", "completed", "succeeded", "refs/heads/m", time.Hour)
	b := pipelineBackend()
	b.pipes = []ado.Pipeline{
		{ID: 9, Name: "same", Project: "Demo", Last: &same},
		{ID: 8, Name: "same", Project: "Demo", Last: &same},
		{ID: 7, Name: "Other", Project: "Demo", Last: &same},
	}
	m := onPipelines(t, b)
	ids := []int{}
	for _, p := range m.visiblePipelines() {
		ids = append(ids, p.ID)
	}
	if fmt.Sprint(ids) != "[7 8 9]" {
		t.Fatalf("%v", ids)
	}
	press(m, "s") // by name: equal names fall back to the id as well
	ids = nil
	for _, p := range m.visiblePipelines() {
		ids = append(ids, p.ID)
	}
	if fmt.Sprint(ids) != "[7 8 9]" {
		t.Fatalf("%v", ids)
	}
}

func TestPipelinesFilter(t *testing.T) {
	m := onPipelines(t, pipelineBackend())
	press(m, "/")
	if !m.pl.filtering {
		t.Fatal("/ starts filtering")
	}
	for _, r := range "FRONT" {
		m.Update(keyMsg(string(r)))
	}
	if got := order(m); got != "beta-web" {
		t.Fatalf("the folder matches, case-insensitive: %s", got)
	}
	mustContain(t, plain(m), "/ FRONT")
	press(m, "enter")
	if m.pl.filtering {
		t.Fatal("enter ends the input")
	}
	mustContain(t, plain(m), "filter: FRONT", "Pipelines (1)")
	press(m, "esc")
	if m.pl.filter.Value() != "" || m.screen != screenPipelines {
		t.Fatal("the first esc only clears the filter")
	}
	press(m, "/")
	for _, r := range "zzz" {
		m.Update(keyMsg(string(r)))
	}
	mustContain(t, plain(m), "no pipelines match")
	press(m, "esc")
	if m.pl.filtering || m.pl.filter.Value() != "" {
		t.Fatal("esc cancels the filter input")
	}
	press(m, "/")
	for _, r := range "gam" {
		m.Update(keyMsg(string(r)))
	}
	if got := order(m); got != "gamma" || m.pl.cursor != 0 {
		t.Fatalf("by name: %s", got)
	}
}

func TestPipelinesNavigationAndHelp(t *testing.T) {
	b := pipelineBackend()
	for i := 10; i < 80; i++ {
		b.pipes = append(b.pipes, ado.Pipeline{ID: i, Name: fmt.Sprintf("p%02d", i), Project: "Demo"})
	}
	m := onPipelines(t, b)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 12})
	press(m, "up", "k")
	if m.pl.cursor != 0 {
		t.Fatal("clamped at the top")
	}
	press(m, "down", "j")
	if m.pl.cursor != 2 {
		t.Fatalf("cursor %d", m.pl.cursor)
	}
	press(m, "pgdown")
	rows := m.pipelineRows()
	if m.pl.cursor != 2+rows {
		t.Fatalf("cursor %d rows %d", m.pl.cursor, rows)
	}
	mustContain(t, plain(m), fmt.Sprintf("p%02d", 10+m.pl.cursor-4))
	press(m, "G")
	if m.pl.cursor != 73 {
		t.Fatalf("cursor %d", m.pl.cursor)
	}
	press(m, "pgup", "g")
	plain(m) // the offset follows the cursor when drawing
	if m.pl.cursor != 0 || m.pl.offset != 0 {
		t.Fatalf("cursor %d offset %d", m.pl.cursor, m.pl.offset)
	}
	press(m, "end", "home")
	assertFramed(t, m, "pipelines")
	press(m, "?")
	mustContain(t, plain(m), "p pipelines")
	press(m, "?")
	if _, cmd := m.Update(keyMsg("ctrl+c")); cmd == nil {
		t.Fatal("ctrl+c quits")
	}
}

func TestPipelinesBrowserLinks(t *testing.T) {
	b := pipelineBackend()
	m := onPipelines(t, b)
	var got []string
	m.cfg.Opener = func(u string) error { got = append(got, u); return nil }
	press(m, "o")
	if len(got) != 1 || got[0] != "https://dev.azure.com/o/Demo/_build?definitionId=2" {
		t.Fatalf("%v", got)
	}
	press(m, "down", "down", "down") // gamma never ran
	press(m, "o")
	mustContain(t, m.notice, "gamma has no run")
	m.cfg.Opener = nil
	press(m, "o")
	press(m, "/", "q", "z", "x", "enter")
	press(m, "o") // nothing selected
}

func TestRunsOfAPipelineArePagedAndDeduplicated(t *testing.T) {
	b := pipelineBackend()
	b.runsSize = 3
	m := onPipelines(t, b)
	press(m, "down", "enter") // alpha-api
	if m.screen != screenRuns {
		t.Fatalf("screen %v", m.screen)
	}
	if len(m.runs.runs) != 7 || m.runs.more {
		t.Fatalf("got %d runs, more=%v", len(m.runs.runs), m.runs.more)
	}
	seen := map[int]bool{}
	for _, r := range m.runs.runs {
		if seen[r.ID] {
			t.Fatalf("run %d twice", r.ID)
		}
		seen[r.ID] = true
	}
	if !b.runBefore[0].IsZero() || !b.runBefore[1].Equal(b.runsOf[1][2].Queued) {
		t.Fatalf("the next page starts at the oldest run shown: %v", b.runBefore)
	}
	v := plain(m)
	mustContain(t, v, "Runs of alpha-api (7)", "20261218.8", "master", "feat/a", "manual", "Stu", "1h", "4m00s")
	assertFramed(t, m, "runs")
	press(m, "esc")
	if m.screen != screenPipelines {
		t.Fatal("esc goes back to the pipelines")
	}
}

func TestRunsAreFetchedLazilyWhileScrolling(t *testing.T) {
	b := pipelineBackend()
	var many []ado.Run
	for i := 0; i < 30; i++ {
		many = append(many, runAt(100+i, fmt.Sprintf("r%d", i), "completed", "succeeded", "refs/heads/m", time.Duration(i+1)*time.Hour))
	}
	b.runsOf[1], b.runsSize = many, 3
	m := onPipelines(t, b)
	press(m, "down", "enter")
	if len(m.runs.runs) != 11 || !m.runs.more {
		t.Fatalf("only enough runs to fill the screen and the look-ahead: %d more=%v", len(m.runs.runs), m.runs.more)
	}
	mustContain(t, plain(m), "(11+)")
	press(m, "G")
	if len(m.runs.runs) <= 11 {
		t.Fatalf("scrolling to the end loads more: %d", len(m.runs.runs))
	}
	press(m, "end", "end", "end", "end", "end", "end", "end", "end", "end", "end")
	if len(m.runs.runs) != 30 || m.runs.more {
		t.Fatalf("%d more=%v", len(m.runs.runs), m.runs.more)
	}
	press(m, "pgup", "pgdown", "home", "up", "down", "j", "k")
}

func TestRunsStopWhenAPageHasNothingNew(t *testing.T) {
	b := pipelineBackend()
	same := runAt(50, "x", "completed", "succeeded", "refs/heads/m", time.Hour)
	b.runsOf[1] = []ado.Run{same, {ID: 51, Number: "y", Queued: same.Queued}, {ID: 52, Number: "z", Queued: same.Queued}, {ID: 53, Number: "w", Queued: same.Queued}}
	b.runsSize = 3 // every page repeats the same three runs
	m := onPipelines(t, b)
	press(m, "down", "enter")
	if len(m.runs.runs) != 3 || m.runs.more || len(b.runBefore) != 2 {
		t.Fatalf("runs %d more %v fetches %d", len(m.runs.runs), m.runs.more, len(b.runBefore))
	}
}

func TestRunsErrorsReloadAndStalePages(t *testing.T) {
	b := pipelineBackend()
	b.runsErr = errors.New("boom\nx")
	m := onPipelines(t, b)
	press(m, "down", "enter")
	mustContain(t, plain(m), "could not load runs: boom", "r retries")
	b.runsErr = nil
	press(m, "r")
	if len(m.runs.runs) != 7 || m.runs.err != nil {
		t.Fatalf("%d %v", len(m.runs.runs), m.runs.err)
	}

	// a page of an older generation (before the reload) is dropped
	gen := m.runs.gen
	m.Update(runsMsg{pipeID: 1, gen: gen - 1, first: true, page: ado.RunPage{Runs: []ado.Run{{ID: 999}}}})
	m.Update(runsMsg{pipeID: 77, gen: gen, first: true, page: ado.RunPage{Runs: []ado.Run{{ID: 998}}}})
	if len(m.runs.runs) != 7 {
		t.Fatal("stale pages must be ignored")
	}
	m.runs = nil
	if _, c := m.Update(runsMsg{pipeID: 1}); c != nil {
		t.Fatal("no screen, no effect")
	}
}

func TestRunsLaterPageFailureIsNotRetriedAutomatically(t *testing.T) {
	b := pipelineBackend()
	var many []ado.Run
	for i := 0; i < 30; i++ {
		many = append(many, runAt(100+i, "r", "completed", "succeeded", "refs/heads/m", time.Duration(i+1)*time.Hour))
	}
	b.runsOf[1], b.runsSize = many, 3
	m := onPipelines(t, b)
	press(m, "down", "enter")
	b.runsErr = errors.New("later")
	press(m, "G")
	calls := len(b.runBefore)
	press(m, "G", "up", "down")
	if len(b.runBefore) != calls {
		t.Fatal("a failed page must not be retried while scrolling")
	}
	mustContain(t, plain(m), "could not load runs: later")
}

func TestRunsScreenEmptyLoadingAndKeys(t *testing.T) {
	b := pipelineBackend()
	m := onPipelines(t, b)
	press(m, "down", "down", "enter") // gamma: no runs
	mustContain(t, plain(m), "no runs yet")
	press(m, "enter", "o") // nothing selected
	if m.screen != screenRuns {
		t.Fatal("enter without runs does nothing")
	}
	press(m, "esc", "esc", "p")

	m = onPipelines(t, b)
	press(m, "down")
	_, c := m.Update(keyMsg("enter"))
	mustContain(t, plain(m), "loading runs…")
	assertFramed(t, m, "loading runs")
	run(m, c)
	if _, c := m.Update(keyMsg("ctrl+c")); c == nil {
		t.Fatal("ctrl+c quits")
	}

	var opened []string
	m.cfg.Opener = func(u string) error { opened = append(opened, u); return nil }
	press(m, "o")
	if len(opened) != 1 || !strings.Contains(opened[0], "buildId=7") {
		t.Fatalf("%v", opened)
	}
	m.runs.runs[0].URL = ""
	press(m, "o")
	mustContain(t, m.notice, "has no web address")
	m.cfg.Opener = nil
	press(m, "o")
}

func TestOpeningARunShowsTheBuildAndItsLogsAndGoesBack(t *testing.T) {
	b := pipelineBackend()
	b.runsOf[1][0].ID = 7 // sampleBuild and the logs are keyed by build 7
	m := onPipelines(t, b)
	press(m, "down", "enter", "enter")
	if m.screen != screenBuild || m.bs.back != screenRuns || m.bs.pr.ID != 0 || m.bs.pr.Repository.Project.Name != "Demo" {
		t.Fatalf("screen %v bs %+v", m.screen, m.bs)
	}
	mustContain(t, plain(m), "Compile")
	if strings.Contains(m.helpText(), "re-queue") {
		t.Fatal("a pipeline run cannot be re-queued like a PR build")
	}
	press(m, "R")
	mustContain(t, m.notice, "only builds of a pull request")
	if m.confirm != nil {
		t.Fatal("no confirmation")
	}
	var opened string
	m.cfg.Opener = func(u string) error { opened = u; return nil }
	press(m, "o")
	if !strings.Contains(opened, "buildId=7") {
		t.Fatalf("the run's own address is used: %q", opened)
	}
	press(m, "enter")
	if m.screen != screenLog {
		t.Fatalf("screen %v", m.screen)
	}
	press(m, "esc", "esc")
	if m.screen != screenRuns {
		t.Fatalf("back to the runs, got %v", m.screen)
	}
}

func TestPRBuildsStillGoBackToTheDetailAndKeepRequeue(t *testing.T) {
	m := toDetail(t, newBackend(), 0)
	press(m, "b")
	if m.screen != screenBuild || m.bs.back != screenDetail || !strings.Contains(m.helpText(), "re-queue") {
		t.Fatal("PR build screen changed")
	}
	press(m, "esc")
	if m.screen != screenDetail {
		t.Fatal("esc returns to the detail")
	}
}

func TestRunGlyphs(t *testing.T) {
	for run, want := range map[string]string{
		"inProgress": "●", "cancelling": "●", "notStarted": "○", "postponed": "○",
	} {
		if g, _ := runGlyph(ado.Run{Status: run}); g != want {
			t.Errorf("%s: %s", run, g)
		}
	}
	if g, _ := runGlyph(ado.Run{Status: "completed", Result: "failed"}); g != "✖" {
		t.Fatal(g)
	}
	if g, _ := runGlyph(ado.Run{Status: "completed", Result: "succeeded"}); g != "✔" {
		t.Fatal(g)
	}
}

func TestPipelinesMessagesWithoutTheView(t *testing.T) {
	m := loaded(t, pipelineBackend(), nil)
	m.Update(pipelinesMsg{pipes: []ado.Pipeline{{ID: 1}}}) // must not panic
	if m.pl != nil {
		t.Fatal("no state is created by a stray message")
	}
}

func TestPipelineViewsFitAtSeveralSizes(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 12}, {40, 8}, {20, 6}} {
		m := onPipelines(t, pipelineBackend())
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFramed(t, m, "pipelines")
		press(m, "/", "a", "enter")
		assertFramed(t, m, "filtered")
		press(m, "esc", "enter")
		assertFramed(t, m, "runs")
		press(m, "esc", "n")
		assertFramed(t, m, "form")
	}
}

func TestPipelinesWithoutAKnownProjectAskForNone(t *testing.T) {
	b := pipelineBackend()
	b.mine[0].Repository.Project.Name = ""
	onPipelines(t, b)
	if len(b.pipeHints) != 1 || b.pipeHints[0] != "" {
		t.Fatalf("%v", b.pipeHints)
	}
}

func TestEnterWithNoPipelineSelectedOpensNothing(t *testing.T) {
	m := onPipelines(t, pipelineBackend())
	press(m, "/", "z", "z", "enter", "enter")
	if m.screen != screenPipelines || m.runs != nil {
		t.Fatal("nothing to open")
	}
}

func TestRunsScrollWithTheCursorAndShowLoadingMore(t *testing.T) {
	b := pipelineBackend()
	var many []ado.Run
	for i := 0; i < 40; i++ {
		many = append(many, runAt(100+i, fmt.Sprintf("r%02d", i), "completed", "succeeded", "refs/heads/m", time.Duration(i+1)*time.Hour))
	}
	b.runsOf[1], b.runsSize = many, 50
	m := onPipelines(t, b)
	m.Update(tea.WindowSizeMsg{Width: 100, Height: 10})
	press(m, "down", "enter", "G")
	mustContain(t, plain(m), "r39")
	press(m, "g")
	mustContain(t, plain(m), "r00")
	m.runs.busy = true
	mustContain(t, plain(m), "loading")
	assertFramed(t, m, "runs")
}

func TestLeftOnTheBranchInputChangesNothing(t *testing.T) {
	b := formBackend()
	m := onForm(t, b)
	seq := m.rf.seq
	press(m, "left", "home", "end")
	if m.rf.seq != seq {
		t.Fatal("cursor movement is not an edit")
	}
}
