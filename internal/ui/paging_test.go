package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// donePRs makes n completed PRs, newest completion first (the order the server returns them).
func donePRs(n int) []ado.PR {
	out := make([]ado.PR, n)
	for i := range out {
		p := pr(1000+i, fmt.Sprintf("done %d", i), "repo", testNow.Add(-time.Duration(100+i)*24*time.Hour))
		p.Status = "completed"
		p.ClosedDate = testNow.Add(-time.Duration(i+1) * time.Hour)
		out[i] = p
	}
	return out
}

// onCompleted loads the list and switches to the Completed tab.
func onCompleted(t *testing.T, b *fakeBackend, l Launcher) *Model {
	t.Helper()
	m := loaded(t, b, l)
	press(m, "tab", "tab")
	if m.tab != tabCompleted {
		t.Fatalf("tab = %d", m.tab)
	}
	return m
}

func plain(m *Model) string { return ansi.Strip(m.View()) }

func TestCompletedTabLoadsLazilyAndShowsClosedAge(t *testing.T) {
	b := newBackend()
	b.done = donePRs(3)
	m := loaded(t, b, nil)
	if got := b.listCallsFor("completed", ""); len(got) != 0 {
		t.Fatalf("completed PRs must not be requested at start-up: %v", got)
	}
	press(m, "tab", "tab")
	calls := b.listCallsFor("completed", "")
	if len(calls) != 1 || calls[0].Role != ado.RoleCreator || calls[0].Skip != 0 || calls[0].Top != 50 {
		t.Fatalf("calls = %+v", calls)
	}
	v := plain(m)
	for _, want := range []string{"Mine (3)", "Reviewing (1)", "Completed (3)", "#1000", "done 0", "Closed", "1h", "2h", "–"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q\n%s", want, v)
		}
	}
	if strings.Contains(v, " Age ") {
		t.Errorf("the age column is called Closed here\n%s", v)
	}
	for _, id := range b.loaded() {
		if id >= 1000 {
			t.Fatalf("details of completed PR #%d must not be loaded for the list", id)
		}
	}
	press(m, "tab", "tab", "tab") // back on Completed: no second request
	if got := b.listCallsFor("completed", ""); len(got) != 1 {
		t.Fatalf("revisiting must not reload: %v", got)
	}
}

func TestNextPagesLoadAsTheCursorApproachesTheEnd(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	if len(m.prs[tabCompleted]) != 50 || !strings.Contains(plain(m), "Completed (50+)") {
		t.Fatalf("first page: %d PRs\n%s", len(m.prs[tabCompleted]), plain(m))
	}
	press(m, "j")
	if got := len(b.listCallsFor("completed", "")); got != 1 {
		t.Fatalf("far from the end nothing is fetched, calls = %d", got)
	}

	m.cursor[tabCompleted] = 45
	press(m, "j")
	if len(m.prs[tabCompleted]) != 100 {
		t.Fatalf("second page not appended: %d", len(m.prs[tabCompleted]))
	}
	m.cursor[tabCompleted] = 95
	press(m, "j")
	if n := len(m.prs[tabCompleted]); n != 120 || m.pages[tabCompleted].more {
		t.Fatalf("third page: %d PRs, more=%v", n, m.pages[tabCompleted].more)
	}
	if !strings.Contains(plain(m), "Completed (120)") {
		t.Fatalf("the + must go once everything is loaded\n%s", plain(m))
	}
	calls := b.listCallsFor("completed", "")
	if len(calls) != 3 || calls[1].Skip != 50 || calls[2].Skip != 100 {
		t.Fatalf("calls = %+v", calls)
	}
	m.cursor[tabCompleted] = 119
	press(m, "j", "G")
	if got := len(b.listCallsFor("completed", "")); got != 3 {
		t.Fatalf("no more pages, no more requests: %d", got)
	}
}

func TestOnlyOnePageIsInFlightAndDuplicatesAreDropped(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	m.cursor[tabCompleted] = 49
	first := m.maybeLoadMore()
	if first == nil || m.maybeLoadMore() != nil {
		t.Fatal("a second fetch must wait for the first")
	}
	run(m, first)
	// A page that overlaps what is already shown (the list shifted on the server) adds only the new PRs.
	m.Update(pageMsg{tab: tabCompleted, gen: m.pages[tabCompleted].gen, skip: 100,
		page: ado.Page{PRs: donePRs(105)[95:], Raw: 10, More: true}})
	if n := len(m.prs[tabCompleted]); n != 105 {
		t.Fatalf("got %d PRs, want 105 without duplicates", n)
	}
	ids := map[int]bool{}
	for _, p := range m.prs[tabCompleted] {
		if ids[p.ID] {
			t.Fatalf("duplicate #%d", p.ID)
		}
		ids[p.ID] = true
	}
}

func TestPagesFromBeforeAReloadAreDiscarded(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	m.cursor[tabCompleted] = 49
	stale := m.maybeLoadMore()
	press(m, "r") // reloads, so the page that was in flight belongs to the old state
	if len(m.prs[tabCompleted]) != 50 {
		t.Fatalf("after reload: %d PRs", len(m.prs[tabCompleted]))
	}
	run(m, stale)
	if n := len(m.prs[tabCompleted]); n != 50 {
		t.Fatalf("the stale page was merged: %d PRs", n)
	}
}

func TestFailedPageIsShownAndRetriedOnlyOnRequest(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	b.doneErr = errors.New("boom")
	m.cursor[tabCompleted] = 45
	press(m, "j")
	if !strings.Contains(plain(m), "could not load more") || len(m.prs[tabCompleted]) != 50 {
		t.Fatalf("failure not shown:\n%s", plain(m))
	}
	calls := len(b.listCallsFor("completed", ""))
	press(m, "j", "j")
	if got := len(b.listCallsFor("completed", "")); got != calls {
		t.Fatalf("a failed page must not be retried by scrolling (%d -> %d)", calls, got)
	}
	b.doneErr = nil
	press(m, "r")
	if m.pages[tabCompleted].err != nil || len(m.prs[tabCompleted]) != 50 || len(b.listCallsFor("completed", "")) != calls+1 {
		t.Fatalf("r should reload the tab: err=%v prs=%d", m.pages[tabCompleted].err, len(m.prs[tabCompleted]))
	}
}

func TestFirstPageErrorOnTheCompletedTab(t *testing.T) {
	b := newBackend()
	b.doneErr = errors.New("boom")
	m := onCompleted(t, b, nil)
	if v := plain(m); !strings.Contains(v, "error: boom") || !strings.Contains(v, "Completed (0)") {
		t.Fatalf("got:\n%s", v)
	}
}

func TestEmptyCompletedTabAndFilterMessages(t *testing.T) {
	m := onCompleted(t, newBackend(), nil)
	if !strings.Contains(plain(m), "no completed pull requests") {
		t.Fatalf("got:\n%s", plain(m))
	}

	b := newBackend()
	b.done = donePRs(400)
	m = onCompleted(t, b, nil)
	press(m, "/", "z", "z", "z", "enter")
	if v := plain(m); !strings.Contains(v, "no loaded pull request matches the filter") {
		t.Fatalf("with more pages the message must say 'loaded':\n%s", v)
	}
	if got := len(b.listCallsFor("completed", "")); got < 2 {
		t.Fatalf("typing a filter near the end of the list loads further pages, calls = %d", got)
	}

	b = newBackend()
	b.done = donePRs(3)
	m = onCompleted(t, b, nil)
	press(m, "/", "z", "enter")
	if !strings.Contains(plain(m), "no pull requests match the filter") {
		t.Fatalf("got:\n%s", plain(m))
	}
}

func TestOpenTabsPageToo(t *testing.T) {
	b := newBackend()
	b.mine = nil
	for i := range 130 {
		b.mine = append(b.mine, pr(5000+i, fmt.Sprintf("open %d", i), "repo", testNow.Add(-time.Duration(i+1)*time.Minute)))
	}
	m := loaded(t, b, nil)
	if !strings.Contains(plain(m), "Mine (100+)") {
		t.Fatalf("got:\n%s", plain(m))
	}
	m.cursor[tabMine] = 95
	press(m, "j")
	if len(m.prs[tabMine]) != 130 || !strings.Contains(plain(m), "Mine (130)") {
		t.Fatalf("second page of open PRs: %d", len(m.prs[tabMine]))
	}
	calls := b.listCallsFor("active", ado.RoleCreator)
	if len(calls) != 2 || calls[1].Skip != 100 || calls[1].Top != 100 {
		t.Fatalf("calls = %+v", calls)
	}
	// Details of the newly loaded PRs load too (the tab is on screen).
	found := false
	for _, id := range b.loaded() {
		found = found || id == 5129
	}
	if !found {
		t.Fatal("details for the second page should load")
	}
}

func TestReloadKeepsTheCursorOnTheSamePR(t *testing.T) {
	b := newBackend()
	m := loaded(t, b, nil)
	press(m, "j") // PR #2
	if id := m.selectedID(tabMine); id != 2 {
		t.Fatalf("selected %d", id)
	}
	b.mine = append([]ado.PR{pr(7, "brand new", "alpha", testNow.Add(-time.Minute))}, b.mine...)
	press(m, "r")
	if id := m.selectedID(tabMine); id != 2 || m.cursor[tabMine] != 2 {
		t.Fatalf("cursor should follow PR #2 to row 2, got id=%d row=%d", id, m.cursor[tabMine])
	}
}

func TestAutoRefreshLeavesTheCompletedTabAlone(t *testing.T) {
	b := newBackend()
	b.done = donePRs(3)
	m := onCompleted(t, b, nil)
	_, cmd := m.Update(refreshMsg{})
	run(m, cmd)
	if got := len(b.listCallsFor("completed", "")); got != 1 {
		t.Fatalf("periodic refresh must not reload completed PRs: %d calls", got)
	}
	if got := len(b.listCallsFor("active", ado.RoleCreator)); got != 2 {
		t.Fatalf("open PRs are refreshed: %d calls", got)
	}
	press(m, "r")
	if got := len(b.listCallsFor("completed", "")); got != 2 {
		t.Fatalf("r reloads the tab on screen: %d calls", got)
	}
	press(m, "shift+tab", "shift+tab") // on Mine: r only marks Completed for a lazy reload
	press(m, "r")
	if m.pages[tabCompleted].loaded || len(b.listCallsFor("completed", "")) != 2 {
		t.Fatal("an off-screen history tab reloads when it is next shown")
	}
	press(m, "tab", "tab")
	if got := len(b.listCallsFor("completed", "")); got != 3 {
		t.Fatalf("shown again: %d calls", got)
	}
}

func TestCompletedTabWaitsForTheUserLookup(t *testing.T) {
	b := newBackend()
	b.done = donePRs(3)
	m := newModel(t, b, nil)
	press(m, "tab", "tab") // before the list (and so the user) has loaded
	if len(b.listCallsFor("completed", "")) != 0 || m.pages[tabCompleted].busy {
		t.Fatal("nothing can be requested without a user")
	}
	m.loading = true // the list is on its way
	if !strings.Contains(plain(m), "loading pull requests…") {
		t.Fatalf("an unloaded history tab must say it is loading, not that it is empty:\n%s", plain(m))
	}
	run(m, m.Init())
	if len(m.prs[tabCompleted]) != 3 {
		t.Fatalf("the tab on screen loads as soon as the user is known: %d PRs", len(m.prs[tabCompleted]))
	}
}

func TestCompletingAPRMarksTheCompletedTabForReload(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	m.pages[tabCompleted].loaded = true
	gen := m.pages[tabCompleted].gen
	press(m, "m", "y")
	if m.pages[tabCompleted].loaded || m.pages[tabCompleted].gen == gen {
		t.Fatal("a newly completed PR must appear on the Completed tab")
	}
}

func TestSortKeysAndDirection(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	order := func() string {
		var ids []string
		for _, p := range m.prs[tabMine] {
			ids = append(ids, fmt.Sprint(p.ID))
		}
		return strings.Join(ids, ",")
	}
	if order() != "1,2,3" || !strings.Contains(plain(m), "sort: date ↓") {
		t.Fatalf("default is date, newest first: %s\n%s", order(), plain(m))
	}
	steps := []struct{ key, label, order string }{
		{"s", "sort: id ↓", "3,2,1"},
		{"s", "sort: repo ↑", "1,2,3"},
		{"s", "sort: title ↑", "1,2,3"},
		{"s", "sort: author ↑", "1,2,3"},
		{"s", "sort: date ↓", "1,2,3"},
		{"S", "sort: date ↑", "3,2,1"},
		{"S", "sort: date ↓", "1,2,3"},
	}
	for _, s := range steps {
		press(m, s.key)
		if order() != s.order || !strings.Contains(plain(m), s.label) {
			t.Fatalf("after %q: order=%s want %s, label %q\n%s", s.key, order(), s.order, s.label, plain(m))
		}
	}

	press(m, "s") // id, newest first: PR #1 moves to the bottom and the cursor goes with it
	if id := m.selectedID(tabMine); id != 1 || m.cursor[tabMine] != 2 {
		t.Fatalf("cursor should follow PR #1: id=%d row=%d", id, m.cursor[tabMine])
	}
}

func TestDateSortUsesTheClosedDateOnTheCompletedTab(t *testing.T) {
	b := newBackend()
	b.done = donePRs(3) // created long ago in reverse order of closing
	b.done[0].CreationDate, b.done[2].CreationDate = b.done[2].CreationDate, b.done[0].CreationDate
	m := onCompleted(t, b, nil)
	if m.prs[tabCompleted][0].ID != 1000 {
		t.Fatalf("newest closed first, got #%d", m.prs[tabCompleted][0].ID)
	}
	press(m, "S")
	if m.prs[tabCompleted][0].ID != 1002 {
		t.Fatalf("oldest closed first, got #%d", m.prs[tabCompleted][0].ID)
	}
}

func TestSortCompare(t *testing.T) {
	a := ado.PR{ID: 1, Title: "apple", Repository: ado.Repository{Name: "Alpha"}, CreatedBy: ado.Identity{DisplayName: "Ann"}, CreationDate: testNow}
	z := ado.PR{ID: 2, Title: "Zebra", Repository: ado.Repository{Name: "zeta"}, CreatedBy: ado.Identity{DisplayName: "Zoe"}, CreationDate: testNow.Add(time.Hour)}
	for key := range numSortKeys {
		asc := sortState{key: key, asc: true}
		if !asc.less(tabMine, a, z) || asc.less(tabMine, z, a) {
			t.Errorf("%s ascending", sortNames[key])
		}
		desc := sortState{key: key}
		if desc.less(tabMine, a, z) || !desc.less(tabMine, z, a) {
			t.Errorf("%s descending", sortNames[key])
		}
		if asc.less(tabMine, a, a) || desc.less(tabMine, z, z) {
			t.Errorf("%s: equal PRs are not less than each other", sortNames[key])
		}
	}
}

func TestHistoryDateFallsBackToCreationAndDashWhenUnknown(t *testing.T) {
	p := ado.PR{CreationDate: testNow.Add(-48 * time.Hour)}
	if !prDate(tabCompleted, p).Equal(p.CreationDate) {
		t.Fatal("without a closed date the creation date is used")
	}
	m := loaded(t, newBackend(), nil)
	m.tab = tabCompleted
	if c := m.ageCell(ado.PR{}); c.text != "–" {
		t.Fatalf("unknown date: %q", c.text)
	}
}

func TestCompletedPRsAreReadOnly(t *testing.T) {
	b := newBackend()
	b.done = donePRs(2)
	l := &fakeLauncher{script: `sleep 5`}
	m := onCompleted(t, b, l)

	press(m, "enter")
	if m.screen != screenDetail {
		t.Fatal("completed PRs can be opened")
	}
	waitUntil(t, m, "details of the completed PR", func() bool { _, ok := m.details[1000]; return ok })
	if v := plain(m); !strings.Contains(v, "status: completed 1h ago") {
		t.Fatalf("header should say when it closed:\n%s", v)
	}
	for _, key := range []string{"c", "m", "R"} {
		press(m, key)
		if m.confirm != nil || m.working != "" || !strings.Contains(m.notice, "PR #1000 is completed") {
			t.Fatalf("%s: confirm=%v notice=%q", key, m.confirm, m.notice)
		}
	}
	if l.calls != 0 {
		t.Fatal("no agent may start for a completed PR")
	}
	press(m, "esc", "c")
	if !strings.Contains(m.notice, "is completed") || l.calls != 0 {
		t.Fatalf("list: notice=%q", m.notice)
	}
}

func TestCompletedTabFitsTheFrame(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	for _, size := range [][2]int{{120, 30}, {80, 24}, {50, 14}, {200, 50}} {
		m := New(Config{Backend: b, Now: func() time.Time { return testNow }})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		run(m, m.Init())
		press(m, "tab", "tab")
		assertFramed(t, m, fmt.Sprintf("completed %v", size))
		press(m, "s", "?")
		assertFramed(t, m, fmt.Sprintf("completed sorted with help %v", size))
		m.pages[tabCompleted].err = errors.New("a very long error " + strings.Repeat("x", 300))
		assertFramed(t, m, fmt.Sprintf("completed with a page error %v", size))
	}
}

func TestLoadingMoreIsIndicatedWhileAPageIsInFlight(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	m.cursor[tabCompleted] = 49
	cmd := m.maybeLoadMore()
	if v := plain(m); !strings.Contains(v, "loading") || !strings.Contains(v, "Completed (50+)") {
		t.Fatalf("in-flight page not indicated:\n%s", v)
	}
	run(m, cmd)
	if strings.Contains(plain(m), "loading") {
		t.Fatal("indicator should clear once the page arrived")
	}
}

func TestPageForATabThatIsNotOnScreenIsMergedQuietly(t *testing.T) {
	b := newBackend()
	b.done = donePRs(3)
	m := onCompleted(t, b, nil)
	extra := pr(9001, "from page two", "repo", testNow.Add(-time.Hour))
	cmd := m.onPage(pageMsg{tab: tabMine, gen: m.pages[tabMine].gen, skip: 3,
		page: ado.Page{PRs: []ado.PR{extra}, Raw: 1}})
	if cmd != nil || len(m.prs[tabMine]) != 4 {
		t.Fatalf("cmd=%v mine=%d", cmd, len(m.prs[tabMine]))
	}
}

func TestSpinnerShowsWhileRetryingAFailedPage(t *testing.T) {
	b := newBackend()
	b.done = donePRs(120)
	m := onCompleted(t, b, nil)
	b.doneErr = errors.New("boom")
	m.cursor[tabCompleted] = 45
	press(m, "j")
	m.pages[tabCompleted].busy = true // a retry is on its way and the error is still shown
	v := plain(m)
	if !strings.Contains(v, "loading") || !strings.Contains(v, "could not load more") {
		t.Fatalf("the corner must show loading during a retry:\n%s", v)
	}
}
