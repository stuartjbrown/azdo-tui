package ui

import (
	"errors"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// toBuild opens PR #1 (failed build 7) and drills into its build.
func toBuild(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := loaded(t, b, nil)
	press(m, "enter", "b")
	if m.screen != screenBuild {
		t.Fatalf("screen = %v, notice %q", m.screen, m.notice)
	}
	return m
}

func TestBuildScreenShowsTreeAndIssues(t *testing.T) {
	m := toBuild(t, newBackend())
	if m.bs.cursor != 3 {
		t.Fatalf("cursor should start on the failed step Compile (3), got %d", m.bs.cursor)
	}
	press(m, "home")
	v := m.View()
	for _, want := range []string{
		"Build 20261218.8", "#7", "sample", "failed",
		"pull/1/merge", "requested by Stu", "9m00s",
		"Build stage", "  Build job", "    Restore", "    Compile", "    Publish",
		"4s", "2m00s", "1✖ 2!",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("build screen missing %q\n%s", want, v)
		}
	}
	if !strings.Contains(v, "no errors or warnings on this step") {
		t.Errorf("issue panel for the stage:\n%s", v)
	}
	press(m, "down", "j", "j") // Build stage -> job -> Restore -> Compile
	v = m.View()
	if !strings.Contains(v, "✖ CS1002 ; expected") || !strings.Contains(v, "! careful") || strings.Contains(v, "second line") {
		t.Fatalf("issue panel for Compile (first line only):\n%s", v)
	}
	if n := len(strings.Split(v, "\n")); n > 30 {
		t.Fatalf("build view is %d lines", n)
	}
	press(m, "up", "k", "end")
	if m.bs.cursor != 4 {
		t.Fatalf("end: cursor = %d", m.bs.cursor)
	}
	press(m, "pgup", "home")
	m.View()
	if m.bs.cursor != 0 {
		t.Fatalf("home: cursor = %d", m.bs.cursor)
	}
	press(m, "pgdown", "g", "G", "up", "up")
	m.View()
	if m.bs.cursor != 2 {
		t.Fatalf("cursor = %d", m.bs.cursor)
	}
}

func TestBuildScreenScrollsLongTrees(t *testing.T) {
	b := newBackend()
	build := sampleBuild()
	for i := 0; i < 40; i++ {
		build.Records = append(build.Records, ado.TimelineRecord{ID: string(rune('A' + i)), ParentID: "j", Type: "Task", Name: "extra", Order: 10 + i, Result: "succeeded"})
	}
	b.builds[7] = build
	m := toBuild(t, b)
	press(m, "pgdown", "pgdown")
	m.View()
	if m.bs.offset == 0 {
		t.Fatal("tree should scroll")
	}
	press(m, "end")
	if !strings.Contains(m.View(), "extra") {
		t.Fatal("last rows should be visible")
	}
	press(m, "home")
	m.View()
	if m.bs.offset != 0 {
		t.Fatal("home should scroll back to the top")
	}
}

func TestBuildLogScreen(t *testing.T) {
	m := toBuild(t, newBackend())
	press(m, "enter") // the cursor starts on the failed step, Compile
	if m.screen != screenLog {
		t.Fatalf("screen = %v", m.screen)
	}
	v := m.View()
	for _, want := range []string{"Compile", "build 7 · log 3", "Starting: Compile", "plain line", "CS1002 ; expected", "careful", "grp", "    indented"} {
		if !strings.Contains(v, want) {
			t.Errorf("log missing %q\n%s", want, v)
		}
	}
	if strings.Contains(v, "2026-12-18T12:08") {
		t.Error("timestamps should be stripped")
	}
	press(m, "g")
	press(m, "G")
	press(m, "down", "pgup", "home", "end")
	press(m, "r")
	if !strings.Contains(m.View(), "plain line") {
		t.Fatal("reload should show the log again")
	}
	press(m, "esc")
	if m.screen != screenBuild {
		t.Fatal("esc leaves the log")
	}
	press(m, "up", "enter", "q")
	if m.screen != screenBuild {
		t.Fatal("q leaves the log")
	}
	press(m, "enter", "backspace")
	if m.screen != screenBuild {
		t.Fatal("backspace leaves the log")
	}
	press(m, "esc")
	if m.screen != screenDetail {
		t.Fatal("esc leaves the build screen")
	}
	press(m, "b", "q")
	if m.screen != screenDetail {
		t.Fatal("q leaves the build screen")
	}
	press(m, "b", "backspace")
	if m.screen != screenDetail {
		t.Fatal("backspace leaves the build screen")
	}
}

func TestBuildStepWithoutLog(t *testing.T) {
	m := toBuild(t, newBackend())
	press(m, "end", "enter") // Publish has no log
	if m.screen != screenBuild || !strings.Contains(m.notice, "has no log") {
		t.Fatalf("screen=%v notice=%q", m.screen, m.notice)
	}
	if !strings.Contains(m.View(), "has no log") {
		t.Fatal("notice should be shown in the footer")
	}
}

func TestBuildAndLogErrors(t *testing.T) {
	b := newBackend()
	b.buildErr = errors.New("build api down\nmore")
	m := toBuild(t, b)
	v := m.View()
	if !strings.Contains(v, "error: build api down") || strings.Contains(v, "more") {
		t.Fatalf("build error:\n%s", v)
	}
	press(m, "enter") // nothing to open
	if m.screen != screenBuild {
		t.Fatal("no steps: enter does nothing")
	}

	b = newBackend()
	b.buildLogErr = errors.New("log unavailable")
	m = toBuild(t, b)
	press(m, "enter")
	if !strings.Contains(m.View(), "Could not load the log: log unavailable") {
		t.Fatalf("log error:\n%s", m.View())
	}
}

func TestBuildLoadingStaleMessagesAndReload(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "enter")
	_, cmd := m.Update(keyMsg("b"))
	if !strings.Contains(m.View(), "loading build…") || !strings.Contains(m.View(), "Build 7") {
		t.Fatalf("loading state:\n%s", m.View())
	}
	run(m, cmd)
	m.Update(buildMsg{id: 99, b: ado.Build{Number: "stale"}}) // another build: ignored
	m.Update(buildLogMsg{buildID: 99, logID: 1, text: "stale"})
	if strings.Contains(m.View(), "stale") {
		t.Fatal("stale messages must be ignored")
	}
	press(m, "r")
	if m.bs.loading || m.bs.info == nil {
		t.Fatal("reload should finish")
	}
	// Leaving the screens then receiving late messages is harmless.
	m.bs = nil
	m.Update(buildMsg{id: 7})
	m.Update(buildLogMsg{buildID: 7})
	m.refreshLog()
	m.resize(100, 30)
}

func TestBuildTitlesAndMeta(t *testing.T) {
	m := toBuild(t, newBackend())
	m.bs.info.Status, m.bs.info.Result = "inProgress", ""
	m.bs.info.Finished = time.Time{}
	if v := m.View(); !strings.Contains(v, "inProgress") || !strings.Contains(v, "10m00s") {
		t.Fatalf("running build:\n%s", v)
	}
	m.bs.info.Status, m.bs.info.Result = "completed", "succeeded"
	m.bs.info.Started = time.Time{}
	if v := m.View(); !strings.Contains(v, "succeeded") || !strings.Contains(v, "queued") {
		t.Fatalf("queued build:\n%s", v)
	}
	m.bs.info = nil
	if v := m.View(); !strings.Contains(v, "Build 7") || !strings.Contains(v, "PR #1") {
		t.Fatalf("no info yet:\n%s", v)
	}
	m.bs.tree = nil
	m.bs.info = &ado.Build{}
	if len(m.issueLines()) != buildIssueLines+1 {
		t.Fatal("issue panel keeps its height without steps")
	}
	m.stepRows()
}

func TestBuildResizeKeepsLogLayout(t *testing.T) {
	m := toBuild(t, newBackend())
	press(m, "enter")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 15})
	if m.bs.logVP.Width != 56 || m.bs.logVP.Height != 12 {
		t.Fatalf("log viewport %dx%d", m.bs.logVP.Width, m.bs.logVP.Height)
	}
	if n := len(strings.Split(m.View(), "\n")); n > 15 {
		t.Fatalf("log view is %d lines", n)
	}
}

func TestOpenBuildInBrowser(t *testing.T) {
	b := newBackend()
	var got string
	m := New(Config{Backend: b, Now: func() time.Time { return testNow }, Opener: func(u string) error { got = u; return nil }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	run(m, m.Init())
	press(m, "enter", "b", "o")
	if got != "https://dev.azure.com/o/Demo/_build/results?buildId=7" {
		t.Fatalf("url = %q", got)
	}
	m.cfg.Opener = nil
	if m.openBuildInBrowser() != nil {
		t.Fatal("no opener: nothing to do")
	}
	if buildURL(ado.PR{Repository: ado.Repository{WebURL: "https://x/y"}}, 3) != "https://x/y/_build/results?buildId=3" {
		t.Fatal("URL without /_git/ is used as is")
	}
}

func TestOpenBuildGuards(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	press(m, "down", "enter", "b") // PR #2 has a build policy without a build id
	if m.screen != screenDetail || !strings.Contains(m.notice, "has no build") {
		t.Fatalf("screen=%v notice=%q", m.screen, m.notice)
	}
	m.prs = [numTabs][]ado.PR{}
	m.screen = screenDetail
	if m.openBuild() != nil {
		t.Fatal("vanished PR: nothing to open")
	}
}

func TestPickBuild(t *testing.T) {
	cases := map[string]struct {
		d    ado.Details
		want int
	}{
		"none":             {ado.Details{Policies: []ado.Policy{{Name: "Status"}}}, 0},
		"first build":      {ado.Details{Policies: []ado.Policy{{BuildID: 4, Status: "approved"}, {BuildID: 5, Status: "approved"}}}, 4},
		"failed wins":      {ado.Details{Policies: []ado.Policy{{BuildID: 4, Status: "approved"}, {BuildID: 5, Status: "rejected"}}}, 5},
		"skips non-builds": {ado.Details{Policies: []ado.Policy{{Status: "rejected"}, {BuildID: 6, Status: "running"}}}, 6},
	}
	for name, c := range cases {
		if got := pickBuild(c.d); got != c.want {
			t.Errorf("%s: got %d, want %d", name, got, c.want)
		}
	}
}

func TestBuildHelpers(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "", -time.Second: "", 500 * time.Millisecond: "<1s", 4 * time.Second: "4s",
		125 * time.Second: "2m05s", 63 * time.Minute: "1h03m",
	} {
		if got := fmtDuration(d); got != want {
			t.Errorf("fmtDuration(%v) = %q, want %q", d, got, want)
		}
	}
	for _, c := range []struct {
		rec  ado.TimelineRecord
		want string
	}{
		{ado.TimelineRecord{State: "inProgress"}, "●"},
		{ado.TimelineRecord{State: "pending"}, "○"},
		{ado.TimelineRecord{Result: "succeeded"}, "✔"},
		{ado.TimelineRecord{Result: "failed"}, "✖"},
		{ado.TimelineRecord{Result: "partiallySucceeded"}, "~"},
		{ado.TimelineRecord{Result: "succeededWithIssues"}, "~"},
		{ado.TimelineRecord{Result: "canceled"}, "–"},
		{ado.TimelineRecord{Result: "skipped"}, "–"},
		{ado.TimelineRecord{Result: "abandoned"}, "–"},
		{ado.TimelineRecord{State: "completed", Result: "weird-value"}, "?"},
	} {
		if got, _ := resultGlyph(c.rec); got != c.want {
			t.Errorf("resultGlyph(%+v) = %q, want %q", c.rec, got, c.want)
		}
	}
	out := formatLog("2026-12-18T12:00:00.1234567Z hello\r\n\tx\n"+strings.Repeat("y", 50), 20)
	if strings.Contains(out, "2026") || strings.Contains(out, "\t") || !strings.Contains(out, "…") {
		t.Fatalf("formatLog: %q", out)
	}
}

func TestCtrlCQuitsFromBuildAndLogScreens(t *testing.T) {
	m := toBuild(t, newBackend())
	if cmd := press(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c should quit from the build screen")
	}
	press(m, "enter")
	if m.screen != screenLog {
		t.Fatal("expected the log screen")
	}
	if cmd := press(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c should quit from the log screen")
	}
}

func TestBuildCursorLandsOnFailureOnlyOnFirstLoad(t *testing.T) {
	m := toBuild(t, newBackend())
	press(m, "up", "up") // Restore
	press(m, "r")
	if m.bs.cursor != 1 {
		t.Fatalf("reload must keep the user's position, cursor = %d", m.bs.cursor)
	}
	ok := newBackend()
	build := ok.builds[7]
	build.Records = build.Records[:3] // no failed task
	ok.builds[7] = build
	if m := toBuild(t, ok); m.bs.cursor != 0 {
		t.Fatalf("no failure: cursor = %d, want 0", m.bs.cursor)
	}
}

func TestBrowserLinksWorkWhenTheListOmitsWebURL(t *testing.T) {
	b := newBackend()
	for i := range b.mine {
		b.mine[i].Repository.WebURL = ""
		b.mine[i].Repository.URL = "https://dev.azure.com/o/proj-guid/_apis/git/repositories/r"
		b.mine[i].Repository.Project.Name = "Demo"
	}
	var got []string
	m := New(Config{Backend: b, Now: func() time.Time { return testNow }, Opener: func(u string) error { got = append(got, u); return nil }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	run(m, m.Init())
	press(m, "o") // list: PR link
	press(m, "enter", "b", "o")
	want := []string{
		"https://dev.azure.com/o/Demo/_git/alpha/pullrequest/1",
		"https://dev.azure.com/o/Demo/_build/results?buildId=7",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("opened %v, want %v", got, want)
	}
}

func TestBrowserWithoutAnyKnownURLSaysSo(t *testing.T) {
	b := newBackend()
	b.mine[0].Repository.WebURL = ""
	m := New(Config{Backend: b, Now: func() time.Time { return testNow }, Opener: func(string) error { t.Fatal("must not open"); return nil }})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 30})
	run(m, m.Init())
	press(m, "o")
	if !strings.Contains(m.notice, "cannot determine the web URL of PR #1") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestReloadIndicatorOnDetailScreen(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	if strings.Contains(m.View(), "loading") {
		t.Fatal("no indicator while idle")
	}
	_, cmd := m.Update(keyMsg("r")) // manual reload: the fetch is in flight until the command runs
	if !strings.Contains(m.View(), "loading") {
		t.Fatalf("manual reload not indicated:\n%s", m.View())
	}
	run(m, cmd)
	if strings.Contains(m.View(), "loading") {
		t.Fatalf("indicator should disappear once loaded:\n%s", m.View())
	}

	_, cmd = m.Update(refreshMsg{}) // automatic refresh
	if !strings.Contains(m.View(), "loading") {
		t.Fatalf("automatic refresh not indicated:\n%s", m.View())
	}
	run(m, cmd)
	if strings.Contains(m.View(), "loading") {
		t.Fatalf("indicator should disappear after the refresh:\n%s", m.View())
	}

	m.logsBusy[1] = true // failed-build logs still loading
	if !strings.Contains(m.View(), "loading") {
		t.Fatal("log loading should be indicated too")
	}
}

func TestReloadIndicatorOnBuildAndLogScreens(t *testing.T) {
	m := toBuild(t, newBackend())
	if strings.Contains(m.View(), "loading") {
		t.Fatal("no indicator while idle")
	}
	_, cmd := m.Update(keyMsg("r"))
	if !strings.Contains(m.View(), "loading") {
		t.Fatalf("build reload not indicated:\n%s", m.View())
	}
	run(m, cmd)
	if strings.Contains(m.View(), "loading") {
		t.Fatal("build indicator should clear")
	}

	press(m, "enter")
	if strings.Contains(m.View(), "loading ·") {
		t.Fatal("no indicator once the log is shown")
	}
	_, cmd = m.Update(keyMsg("r"))
	if !strings.Contains(m.View(), "loading ·") {
		t.Fatalf("log reload not indicated:\n%s", m.View())
	}
	run(m, cmd)
	if strings.Contains(m.View(), "loading ·") {
		t.Fatal("log indicator should clear")
	}
}

func runningBuild(b *fakeBackend) {
	build := sampleBuild()
	build.Status = "inProgress"
	b.builds[7] = build
}

func TestRunningBuildRefreshesPeriodically(t *testing.T) {
	b := newBackend()
	runningBuild(b)
	m := loaded(t, b, nil)
	m.cfg.Refresh = time.Millisecond
	press(m, "enter")
	cmd := m.openBuild()
	if cmd == nil {
		t.Fatal("no build to open")
	}
	msg := cmd()
	tick := m.onBuild(msg.(buildMsg))
	if tick == nil {
		t.Fatal("a running build schedules a refresh")
	}
	got, ok := tick().(buildTickMsg)
	if !ok {
		t.Fatalf("tick message = %T", got)
	}
	if m.onBuildTick(buildTickMsg{id: got.id, gen: got.gen - 1}) != nil {
		t.Fatal("a superseded tick is ignored")
	}
	if m.onBuildTick(buildTickMsg{id: got.id + 1, gen: got.gen}) != nil {
		t.Fatal("a tick for another build is ignored")
	}
	if m.onBuildTick(got) == nil || !m.bs.loading {
		t.Fatal("the tick reloads the build")
	}
	if m.onBuildTick(got) != nil {
		t.Fatal("no second reload while one is running")
	}
	m.bs.loading = false
	m.bs = nil
	if m.onBuildTick(got) != nil {
		t.Fatal("a tick after leaving the screen is ignored")
	}
}

func TestFinishedBuildOrNoIntervalDoesNotRefresh(t *testing.T) {
	b := newBackend()
	m := toBuild(t, b) // completed build, no interval
	if m.scheduleBuildRefresh() != nil {
		t.Fatal("no refresh without an interval")
	}
	m.cfg.Refresh = time.Millisecond
	if m.scheduleBuildRefresh() != nil {
		t.Fatal("a completed build is not refreshed")
	}
	if m.onBuild(buildMsg{id: m.bs.id, err: errors.New("x")}) != nil {
		t.Fatal("a failed load does not schedule a refresh")
	}
	if m.onBuild(buildMsg{id: 99}) != nil {
		t.Fatal("a build for another screen is ignored")
	}
}

func TestBuildTickIsRoutedThroughUpdate(t *testing.T) {
	b := newBackend()
	runningBuild(b)
	m := toBuild(t, b)
	m.Update(buildTickMsg{id: m.bs.id, gen: m.bs.tickGen})
	if !m.bs.loading {
		t.Fatal("Update must reload the build on its tick")
	}
}

func TestListShowsAFailedDetailsLoadOnMine(t *testing.T) {
	b := newBackend()
	b.details[2] = ado.Details{Err: errors.New("details failed")}
	m := loaded(t, b, nil)
	if !strings.Contains(plain(m), "?") {
		t.Fatalf("a failed details load shows ? in the check column:\n%s", plain(m))
	}
}

func TestBuildScreenShowsLoadingWhileItRefreshes(t *testing.T) {
	b := newBackend()
	runningBuild(b)
	m := toBuild(t, b)
	if strings.Contains(plain(m), "loading") {
		t.Fatalf("idle build screen:\n%s", plain(m))
	}
	m.Update(buildTickMsg{id: m.bs.id, gen: m.bs.tickGen}) // the periodic reload starts
	if !strings.Contains(plain(m), "loading") {
		t.Fatalf("a reloading build screen must show the loading mark:\n%s", plain(m))
	}
}
