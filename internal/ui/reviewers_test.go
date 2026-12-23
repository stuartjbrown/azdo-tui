package ui

import (
	"errors"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func who(id, name, mail string) ado.Identity {
	return ado.Identity{ID: id, DisplayName: name, UniqueName: mail}
}

// reviewerBackend: PR #1 is by Stu and reviewed by Beispiel (required, approved), Wald and the group Team Core.
// The other PRs add Adler, Zimmer, the group Team QA and a nameless reviewer to the people the app has seen.
func reviewerBackend() *fakeBackend {
	b := newBackend()
	b.mine[0].CreatedBy = who("gA", "Stu", "me@x.de")
	b.mine[0].Reviewers = []ado.Reviewer{
		{Identity: who("g1", "Beispiel, Konstanze", "beispiel@x.de"), Vote: ado.VoteApproved, IsRequired: true},
		{Identity: who("g2", "Wald, Emil", "wald@x.de")},
		{Identity: who("g3", "Team Core", "vstfs:///core"), IsContainer: true},
	}
	b.mine[1].Reviewers = []ado.Reviewer{
		{Identity: who("g4", "Adler, Anna", "adler@x.de")},
		{Identity: who("g1", "Beispiel, Konstanze", "beispiel@x.de")}, // seen twice
		{Identity: who("g7", "Beispiel K (alias)", "BEISPIEL@x.de")},  // same mail, other id
		{Identity: ado.Identity{}},                                    // nameless: never suggested
		{Identity: who("g6", "Team QA", "vstfs:///qa"), IsContainer: true},
	}
	b.rev[0].CreatedBy = who("g5", "Zimmer, Zoe", "zimmer@x.de")
	b.reviewersOf = map[int][]ado.Reviewer{}
	return b
}

func onReviewers(t *testing.T, b *fakeBackend) *Model {
	t.Helper()
	m := toDetail(t, b, 0)
	press(m, "v")
	if m.screen != screenReviewers {
		t.Fatalf("screen = %v, notice %q", m.screen, m.notice)
	}
	return m
}

// typeQuiet types into the add prompt and returns the commands it produced, without running them.
func typeQuiet(m *Model, text string) []tea.Cmd {
	var cmds []tea.Cmd
	for _, r := range text {
		_, c := m.Update(keyMsg(string(r)))
		cmds = append(cmds, c)
	}
	return cmds
}

func names(ps []ado.Person) string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Name)
	}
	return strings.Join(out, "|")
}

func mustContain(t *testing.T, got string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(got, w) {
			t.Errorf("missing %q in:\n%s", w, got)
		}
	}
}

func TestReviewersScreenListsAndMoves(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	mustContain(t, plain(m), "Reviewers · PR #1", "★", "Beispiel, Konstanze", "✔ approved", "Wald, Emil", "○ no vote", "Team Core (group)", "a add")
	assertFramed(t, m, "reviewers")

	press(m, "up") // clamped at the top
	if m.rv.cursor != 0 {
		t.Fatalf("cursor = %d", m.rv.cursor)
	}
	press(m, "down", "j", "j", "j")
	if m.rv.cursor != 2 {
		t.Fatalf("cursor = %d, want clamped to the last reviewer", m.rv.cursor)
	}
	if !strings.Contains(plain(m), "Team Core") {
		t.Fatal("the selected row must be visible")
	}
	press(m, "k")
	if m.rv.cursor != 1 {
		t.Fatalf("cursor = %d", m.rv.cursor)
	}
	press(m, "esc")
	if m.screen != screenDetail {
		t.Fatal("esc should return to the detail screen")
	}
}

func TestReviewersScreenIsOnlyForActivePRs(t *testing.T) {
	b := reviewerBackend()
	b.done = []ado.PR{pr(50, "done", "alpha", testNow)}
	b.done[0].Status = "completed"
	m := onCompleted(t, b, nil)
	press(m, "enter", "v")
	if m.screen != screenDetail || !strings.Contains(m.notice, "can only be viewed") {
		t.Fatalf("screen %v, notice %q", m.screen, m.notice)
	}
}

func TestReviewersScreenQuitsOnCtrlC(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	if _, cmd := m.Update(keyMsg("ctrl+c")); cmd == nil {
		t.Fatal("ctrl+c should quit")
	}
	m = onReviewers(t, reviewerBackend())
	press(m, "a")
	if _, cmd := m.Update(keyMsg("ctrl+c")); cmd == nil {
		t.Fatal("ctrl+c should quit from the add prompt too")
	}
}

func TestReviewersScreenWithNoReviewersAndAVanishedPR(t *testing.T) {
	b := reviewerBackend()
	b.mine[0].Reviewers = nil
	m := onReviewers(t, b)
	mustContain(t, plain(m), "no reviewers")
	press(m, "x", "t") // nothing to act on
	if m.confirm != nil {
		t.Fatal("there is nobody to remove or toggle")
	}

	m.detailID = 4242 // the PR is gone (e.g. completed elsewhere)
	if m.suggestions() != nil {
		t.Fatal("no suggestions without a PR")
	}
	mustContain(t, plain(m), "no longer active")
	press(m, "j")
	if m.screen != screenDetail {
		t.Fatal("a vanished PR sends the user back")
	}
}

func TestSuggestionsStartWithPeopleSeenAndLeaveOutAuthorAndReviewers(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	got := names(m.suggestions())
	if got != "Adler, Anna|Team QA|Zimmer, Zoe" {
		t.Fatalf("suggestions = %q", got)
	}
	mustContain(t, plain(m), "Add optional reviewer", "Adler, Anna", "group", "Zimmer, Zoe")
	assertFramed(t, m, "add prompt")
}

func TestSuggestionsNarrowWhileTypingAndMatchMailsToo(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "A")
	typeQuiet(m, "zim")
	if got := names(m.suggestions()); got != "Zimmer, Zoe" {
		t.Fatalf("by name: %q", got)
	}
	m.rv.input.SetValue("ADLER@")
	if got := names(m.suggestions()); got != "Adler, Anna" {
		t.Fatalf("by mail, case-insensitive: %q", got)
	}
	m.rv.input.SetValue("zzz")
	if len(m.suggestions()) != 0 {
		t.Fatal("nothing should match")
	}
	mustContain(t, plain(m), "no match — enter adds the text as typed")
}

func TestOrganizationResultsAreMergedAfterLocalOnes(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	typeQuiet(m, "an")
	_, _ = m.Update(peopleMsg{seq: m.rv.seq, people: []ado.Person{
		{Name: "Zimmer, Zoe", Mail: "ZIMMER@x.de"},                     // already known (same mail)
		{Name: "Beispiel, Konstanze", Mail: "beispiel@x.de", ID: "g1"}, // already reviewing
		{Name: "Stu", Mail: "me@x.de"},                                 // the author
		{Name: "Anders, Jan", Mail: "anders@x.de", ID: "g9"},
		{Name: "Anders, Jan", Mail: "anders@x.de", ID: "g9"}, // duplicate within the results
		{Name: "Team Ops", Group: true},
		{Name: "Team Ops", Group: true},
	}})
	if got := names(m.suggestions()); got != "Adler, Anna|Zimmer, Zoe|Anders, Jan|Team Ops" {
		t.Fatalf("suggestions = %q", got)
	}
	m.rv.input.SetValue("")
	if got := names(m.suggestions()); got != "Adler, Anna|Team QA|Zimmer, Zoe|Anders, Jan|Team Ops" {
		t.Fatalf("with an empty input the remote results stay below the known people: %q", got)
	}
}

func TestTypingSearchesTheOrganizationAfterAPause(t *testing.T) {
	b := reviewerBackend()
	b.people = []ado.Person{{Name: "Konstantin Groß", Mail: "k.gross@x.de", ID: "g8"}}
	m := onReviewers(t, b)
	press(m, "a")
	cmds := typeQuiet(m, "kon")
	for _, c := range cmds {
		if c == nil {
			t.Fatal("every changed character should start the pause timer")
		}
	}
	if len(b.searched()) != 0 {
		t.Fatal("nothing may be searched while typing")
	}
	stale := m.rv.seq - 1
	if _, c := m.Update(searchTickMsg{seq: stale}); c != nil {
		t.Fatal("a tick of an older input must be ignored")
	}
	_, c := m.Update(searchTickMsg{seq: m.rv.seq})
	if c == nil || !m.rv.searching {
		t.Fatal("the current tick should start the search")
	}
	mustContain(t, plain(m), "loading")
	run(m, c)
	if got := b.searched(); len(got) != 1 || got[0] != "kon" {
		t.Fatalf("searched %v", got)
	}
	if m.rv.searching || names(m.rv.remote) != "Konstantin Groß" {
		t.Fatalf("searching=%v remote=%v", m.rv.searching, m.rv.remote)
	}
	mustContain(t, plain(m), "Konstantin Groß", "k.gross@x.de")
}

func TestShortQueriesAreNotSearchedAndClearOldResults(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	typeQuiet(m, "an")
	m.Update(peopleMsg{seq: m.rv.seq, people: []ado.Person{{Name: "Anders, Jan"}}})
	press(m, "backspace")
	if m.rv.remote != nil {
		t.Fatal("results of the longer query must go once the input is too short")
	}
	if c := m.searchPeople(); c != nil || m.rv.searching {
		t.Fatal("a one-character query must not be searched")
	}
}

func TestANewKeystrokeCancelsTheRunningSearchAndTheNewestInputWins(t *testing.T) {
	b := reviewerBackend()
	b.people = []ado.Person{{Name: "Late, Lena"}}
	m := onReviewers(t, b)
	press(m, "a")
	typeQuiet(m, "ab")
	_, c := m.Update(searchTickMsg{seq: m.rv.seq})
	if c == nil || !m.rv.searching {
		t.Fatal("first search should start")
	}
	firstSeq := m.rv.seq

	typeQuiet(m, "c") // typed on while the first search runs: it is not wanted any more
	if m.rv.searching {
		t.Fatal("the running search is cancelled and its spinner goes")
	}
	if msg := c(); msg != nil {
		t.Fatalf("a cancelled search reports nothing: %#v", msg)
	}
	// an answer of the old input that is already on its way is ignored
	m.Update(peopleMsg{seq: firstSeq, people: []ado.Person{{Name: "Stale, Sam"}}})
	if len(m.rv.remote) != 0 {
		t.Fatal("stale answer shown")
	}
	_, next := m.Update(searchTickMsg{seq: m.rv.seq})
	run(m, next)
	if got := b.searched(); got[len(got)-1] != "abc" || names(m.rv.remote) != "Late, Lena" {
		t.Fatalf("searched %v, remote %v", got, m.rv.remote)
	}
}

func TestStaleResultsAreDroppedAfterLeavingThePrompt(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	typeQuiet(m, "ab")
	_, c := m.Update(searchTickMsg{seq: m.rv.seq})
	seq := m.rv.seq
	press(m, "esc")
	if m.rv.searching {
		t.Fatal("esc stops the search")
	}
	if msg := c(); msg != nil {
		t.Fatalf("a cancelled search reports nothing: %#v", msg)
	}
	if _, c := m.Update(peopleMsg{seq: seq, people: []ado.Person{{Name: "Ghost"}}}); c != nil || len(m.rv.remote) != 0 {
		t.Fatal("after esc nothing may show")
	}
	if _, c := m.Update(searchTickMsg{seq: m.rv.seq}); c != nil {
		t.Fatal("ticks after esc are ignored")
	}
}

func TestSearchFailureKeepsLocalMatches(t *testing.T) {
	b := reviewerBackend()
	b.peopleErr = errors.New("offline\nsecond line")
	m := onReviewers(t, b)
	press(m, "a")
	typeQuiet(m, "zi")
	_, c := m.Update(searchTickMsg{seq: m.rv.seq})
	run(m, c)
	if m.rv.searchErr == nil {
		t.Fatal("the error should be kept")
	}
	v := plain(m)
	mustContain(t, v, "search failed: offline", "Zimmer, Zoe")
	if strings.Contains(v, "second line") {
		t.Fatal("the error must be one line")
	}
	typeQuiet(m, "m")
	if m.rv.searchErr != nil {
		t.Fatal("typing clears the error")
	}
}

func TestMessagesWithoutAReviewersScreenAreIgnored(t *testing.T) {
	m := loaded(t, reviewerBackend(), nil)
	if _, c := m.Update(searchTickMsg{seq: 1}); c != nil {
		t.Fatal("tick")
	}
	if _, c := m.Update(peopleMsg{seq: 1}); c != nil {
		t.Fatal("people")
	}
	m.Update(reviewersMsg{id: 1, revs: nil}) // must not panic
}

func TestAddingASuggestedPersonUsesTheirIDAndNeedsConfirmation(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = []ado.Reviewer{{Identity: who("g4", "Adler, Anna", "adler@x.de"), IsRequired: true}}
	m := onReviewers(t, b)
	press(m, "A")
	typeQuiet(m, "adl")
	press(m, "enter")
	if m.confirm == nil || m.rv.adding {
		t.Fatal("enter should ask for confirmation and close the prompt")
	}
	mustContain(t, m.confirmText(), "Add Adler, Anna as a required reviewer of PR #1")
	mustContain(t, plain(m), "y confirm")
	if len(b.calledReviewers()) != 0 {
		t.Fatal("nothing may happen before y")
	}
	press(m, "y")
	if got := b.calledReviewers(); len(got) != 1 || got[0] != "add:g4:true" {
		t.Fatalf("calls %v", got)
	}
	if !strings.Contains(m.notice, "Adler, Anna is now a required reviewer") {
		t.Fatalf("notice %q", m.notice)
	}
	if rs := m.prs[tabMine][0].Reviewers; len(rs) != 1 || rs[0].DisplayName != "Adler, Anna" {
		t.Fatalf("reviewers not refreshed: %+v", rs)
	}
	mustContain(t, plain(m), "Adler, Anna")
}

func TestAddingAnOptionalReviewerAndCancelling(t *testing.T) {
	b := reviewerBackend()
	m := onReviewers(t, b)
	press(m, "a", "down", "down", "down", "enter") // Zimmer is the third suggestion; "down" clamps there
	mustContain(t, m.confirmText(), "Add Zimmer, Zoe as an optional reviewer of PR #1")
	press(m, "n")
	if m.confirm != nil || m.notice != "cancelled" || len(b.calledReviewers()) != 0 {
		t.Fatalf("cancel failed: %q %v", m.notice, b.calledReviewers())
	}
	press(m, "a", "enter", "y")
	if got := b.calledReviewers(); len(got) != 1 || got[0] != "add:g4:false" {
		t.Fatalf("calls %v", got)
	}
}

func TestAddingTypedTextWhenNothingMatches(t *testing.T) {
	b := reviewerBackend()
	m := onReviewers(t, b)
	press(m, "a")
	typeQuiet(m, "new.person@x.de")
	press(m, "enter")
	mustContain(t, m.confirmText(), "Add new.person@x.de as an optional reviewer")
	press(m, "y")
	if got := b.calledReviewers(); len(got) != 1 || got[0] != "add:new.person@x.de:false" {
		t.Fatalf("calls %v", got)
	}
}

func TestEnterOnAnEmptyPromptWithNobodyToSuggestDoesNothing(t *testing.T) {
	b := reviewerBackend()
	b.mine, b.rev = b.mine[:1], nil // only the author and the current reviewers are known
	m := onReviewers(t, b)
	press(m, "a")
	mustContain(t, plain(m), "nobody to suggest yet")
	press(m, "enter")
	if m.confirm != nil || !m.rv.adding {
		t.Fatal("an empty prompt stays open")
	}
	press(m, "up", "down", "left") // no suggestions: moving is harmless; left does not change the input
	press(m, "esc")
	if m.rv.adding {
		t.Fatal("esc closes the prompt")
	}
}

func TestPromptNavigationKeysAndCtrlShortcuts(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlN})
	if m.rv.sel != 2 {
		t.Fatalf("sel = %d", m.rv.sel)
	}
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlP})
	if m.rv.sel != 1 {
		t.Fatalf("sel = %d", m.rv.sel)
	}
	typeQuiet(m, "a")
	if m.rv.sel != 0 {
		t.Fatal("typing moves the highlight back to the first match")
	}
}

func TestEnterIsIgnoredWhileAnotherActionRuns(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "a")
	m.working = "something…"
	press(m, "enter")
	if m.confirm != nil {
		t.Fatal("no confirmation while busy")
	}
	m.rv.adding = false
	press(m, "x", "t")
	if m.confirm != nil {
		t.Fatal("no confirmation while busy")
	}
}

func TestRemovingAReviewer(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = b.mine[0].Reviewers[1:]
	m := onReviewers(t, b)
	press(m, "x")
	mustContain(t, m.confirmText(), "Remove Beispiel, Konstanze from the reviewers of PR #1", "vote")
	press(m, "y")
	if got := b.calledReviewers(); len(got) != 1 || got[0] != "remove:g1" {
		t.Fatalf("calls %v", got)
	}
	if !strings.Contains(m.notice, "removed Beispiel, Konstanze") || len(m.prs[tabMine][0].Reviewers) != 2 {
		t.Fatalf("notice %q, reviewers %+v", m.notice, m.prs[tabMine][0].Reviewers)
	}
}

func TestRemovingTheLastReviewerClampsTheCursor(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = b.mine[0].Reviewers[:2]
	m := onReviewers(t, b)
	press(m, "down", "down", "x", "y") // remove the group
	if m.rv.cursor != 1 {
		t.Fatalf("cursor = %d", m.rv.cursor)
	}
	if got := b.calledReviewers(); len(got) != 1 || got[0] != "remove:g3" {
		t.Fatalf("calls %v", got)
	}
}

func TestTogglingRequiredAndOptional(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = b.mine[0].Reviewers
	m := onReviewers(t, b)
	press(m, "down", "t")
	mustContain(t, m.confirmText(), "Make Wald, Emil a required reviewer of PR #1")
	press(m, "y")
	press(m, "up", "t")
	mustContain(t, m.confirmText(), "Make Beispiel, Konstanze an optional reviewer")
	press(m, "y")
	if got := strings.Join(b.calledReviewers(), ","); got != "add:g2:true,add:g1:false" {
		t.Fatalf("calls %s", got)
	}
}

func TestReviewerChangeFailuresAreReported(t *testing.T) {
	b := reviewerBackend()
	b.reviewerErr = errors.New("TF401: not allowed\nmore")
	m := onReviewers(t, b)
	press(m, "x", "y")
	mustContain(t, m.notice, "removing a reviewer from PR #1 failed: TF401: not allowed")
	press(m, "a", "enter", "y")
	mustContain(t, m.notice, "adding a reviewer to PR #1 failed")
	if len(m.prs[tabMine][0].Reviewers) != 3 {
		t.Fatal("reviewers must stay as they were")
	}
}

func TestReviewerChangeSucceedsEvenIfTheReloadFails(t *testing.T) {
	b := reviewerBackend()
	b.reloadErr = errors.New("slow network")
	m := onReviewers(t, b)
	press(m, "x", "y")
	mustContain(t, m.notice, "removed Beispiel, Konstanze, but reloading the reviewers failed")
	if len(m.prs[tabMine][0].Reviewers) != 3 {
		t.Fatal("the old reviewers stay until a reload works")
	}
}

func TestReloadingTheReviewers(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = []ado.Reviewer{{Identity: who("g1", "Beispiel, Konstanze", "beispiel@x.de"), Vote: ado.VoteRejected}}
	m := onReviewers(t, b)
	_, c := m.Update(keyMsg("r"))
	if !m.rv.loading {
		t.Fatal("loading flag")
	}
	mustContain(t, plain(m), "loading")
	c2 := m.loadReviewers(m.prs[tabMine][0]) // r again while one runs: the newer load replaces it
	if c2 == nil {
		t.Fatal("r must always start a load")
	}
	if msg := c(); msg != nil {
		t.Fatalf("the replaced load reports nothing: %#v", msg)
	}
	run(m, c2)
	if m.rv.loading || len(m.prs[tabMine][0].Reviewers) != 1 {
		t.Fatalf("loading=%v reviewers=%+v", m.rv.loading, m.prs[tabMine][0].Reviewers)
	}
	mustContain(t, plain(m), "✖ rejected")

	b.reloadErr = errors.New("offline")
	press(m, "r")
	mustContain(t, m.notice, "could not load the reviewers of PR #1: offline")
	if m.rv.loading {
		t.Fatal("loading must end on error")
	}
}

func TestChangeFinishingAfterLeavingTheScreenStillUpdatesThePR(t *testing.T) {
	b := reviewerBackend()
	b.reviewersOf[1] = nil
	m := onReviewers(t, b)
	m.rv = nil
	m.setReviewers(1, []ado.Reviewer{{Identity: who("g1", "Only", "o@x.de")}})
	if len(m.prs[tabMine][0].Reviewers) != 1 {
		t.Fatal("reviewers should be replaced")
	}
}

func TestReviewerScreensFitAtSeveralSizes(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 14}, {50, 9}, {30, 8}} {
		m := onReviewers(t, reviewerBackend())
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFramed(t, m, "list")
		press(m, "a")
		typeQuiet(m, "a")
		m.rv.remote = []ado.Person{{Name: "A very long name indeed, quite long, even longer than the terminal", Mail: "long.mail@example.org", Group: true}}
		assertFramed(t, m, "prompt")
		m.rv.searchErr = errors.New(strings.Repeat("x", 200))
		assertFramed(t, m, "prompt with error")
		press(m, "esc")
		press(m, "x")
		assertFramed(t, m, "confirm")
	}
}

func TestSelectedRowsAreHighlightedAndGroupsAreTagged(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	press(m, "down", "down")
	if v := m.View(); !strings.Contains(v, "\x1b[7m") && !strings.Contains(plain(m), "Team Core (group)") {
		t.Fatal("selected group row missing")
	}
	press(m, "a")
	m.rv.remote = []ado.Person{{Name: "Team Ops", Group: true}, {Name: "Solo", Mail: "s@x.de"}}
	m.rv.input.SetValue("team")
	mustContain(t, plain(m), "Team QA", "Team Ops")
	m.rv.sel = 0
	mustContain(t, plain(m), "group")
}

func TestPersonKeysAndMatching(t *testing.T) {
	if got := personKeys(ado.Person{Name: "Only Name"}); len(got) != 1 || got[0] != "name:only name" {
		t.Fatalf("%v", got)
	}
	if got := personKeys(ado.Person{ID: "g", Mail: "A@B.de"}); len(got) != 2 || got[1] != "mail:a@b.de" {
		t.Fatalf("%v", got)
	}
	if !matchesQuery(ado.Person{Name: "Jane", Mail: "j@x.de"}, "x.de") || matchesQuery(ado.Person{Name: "Jane"}, "x") {
		t.Fatal("matchesQuery")
	}
}

func TestConfirmationTextAndVerbsForReviewerActions(t *testing.T) {
	c := &confirmState{kind: confirmAddReviewer, pr: ado.PR{ID: 3}, person: ado.Person{Name: "N"}}
	if got := c.workingText(); !strings.Contains(got, "updating the reviewers of PR #3") {
		t.Fatal(got)
	}
	c.kind = confirmRemoveReviewer
	if got := c.workingText(); !strings.Contains(got, "removing N from PR #3") {
		t.Fatal(got)
	}
	if actionVerb(actionMsg{kind: confirmComplete}) != "completing" || actionVerb(actionMsg{kind: confirmRequeue}) != "re-queuing" {
		t.Fatal("verbs")
	}
	if got := (&confirmState{kind: confirmComplete, pr: ado.PR{ID: 3}}).workingText(); !strings.Contains(got, "completing") {
		t.Fatal(got)
	}
	if got := (&confirmState{kind: confirmRequeue, pr: ado.PR{ID: 3}, evals: []string{"a"}}).workingText(); !strings.Contains(got, "re-queuing 1") {
		t.Fatal(got)
	}
}

func TestReviewerHelpLines(t *testing.T) {
	m := onReviewers(t, reviewerBackend())
	mustContain(t, plain(m), "A add required", "x remove", "t toggle required")
	press(m, "a")
	mustContain(t, plain(m), "type search", "enter add")
}
