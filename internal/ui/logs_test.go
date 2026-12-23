package ui

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func failingBuild(id int) ado.Details {
	return ado.Details{Policies: []ado.Policy{{Name: "Build", Status: "rejected", BuildID: id, EvaluationID: fmt.Sprintf("ev%d", id)}}}
}

func TestLogsNotRefetchedWhenNothingWasFound(t *testing.T) {
	b := newBackend()
	b.failed = map[int]*ado.FailedBuild{} // build 7 is failed but has no failed step
	m := toDetail(t, b, 0)
	if got := b.logFetches(); len(got) != 1 {
		t.Fatalf("first open should fetch once, fetched %v", got)
	}
	press(m, "esc", "enter", "esc", "enter")
	if got := b.logFetches(); len(got) != 1 {
		t.Fatalf("an empty result is still a result; refetched: %v", got)
	}
	if strings.Contains(m.View(), "last log lines") {
		t.Fatal("nothing to show")
	}
}

func TestLogsRefetchedWhenTheFailingBuildChanges(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	if !strings.Contains(m.View(), "error CS1002") {
		t.Fatalf("build 7 log expected:\n%s", m.View())
	}
	// The PR is pushed to / the build is re-queued: now build 11 is the failing one.
	b.details[1] = failingBuild(11)
	b.failed[11] = &ado.FailedBuild{BuildID: 11, Steps: []ado.FailedStep{{Name: "Deploy", LogTail: "deploy broke"}}}
	_, cmd := m.Update(refreshMsg{}) // automatic refresh while the detail screen is open
	run(m, cmd)
	v := m.View()
	if !strings.Contains(v, "deploy broke") || strings.Contains(v, "error CS1002") {
		t.Fatalf("expected only the new build's log:\n%s", v)
	}
	if got := b.logFetches(); len(got) != 2 || got[1] != 11 {
		t.Fatalf("fetches = %v, want [7 11]", got)
	}
}

func TestStaleLogsAreHiddenImmediately(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	m.details[1] = failingBuild(11) // details changed, logs for build 11 not fetched yet
	m.refreshDetailContent()
	if strings.Contains(m.View(), "error CS1002") {
		t.Fatal("the log of a different build must not be shown under the new failure")
	}
	m.details[1] = failingBuild(7)
	m.refreshDetailContent()
	if !strings.Contains(m.View(), "error CS1002") {
		t.Fatal("the cached log is valid again for the same failed build")
	}
}

func TestUnchangedFailuresKeepTheirLogsAcrossRefreshes(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	_, cmd := m.Update(refreshMsg{})
	run(m, cmd)
	if got := b.logFetches(); len(got) != 1 {
		t.Fatalf("same failure after a refresh must not refetch logs: %v", got)
	}
	if !strings.Contains(m.View(), "error CS1002") {
		t.Fatal("log should still be shown")
	}
}

func TestExplicitReloadRefetchesLogs(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "r")
	if got := b.logFetches(); len(got) != 2 {
		t.Fatalf("r should refetch logs, fetches = %v", got)
	}
}

func TestLogsFixedAfterBuildStopsFailing(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	b.details[1] = ado.Details{Policies: []ado.Policy{{Name: "Build", Status: "approved", BuildID: 12}}}
	_, cmd := m.Update(refreshMsg{})
	run(m, cmd)
	if strings.Contains(m.View(), "last log lines") || strings.Contains(m.View(), "error CS1002") {
		t.Fatalf("a passing build must not show failure logs:\n%s", m.View())
	}
	if got := b.logFetches(); len(got) != 1 {
		t.Fatalf("nothing failed, nothing to fetch: %v", got)
	}
}

func TestLateLogsForOldBuildsTriggerARefetch(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	b.failed[11] = &ado.FailedBuild{BuildID: 11, Steps: []ado.FailedStep{{Name: "Deploy", LogTail: "deploy broke"}}}
	m.details[1] = failingBuild(11) // details changed while an old fetch was in flight

	_, cmd := m.Update(logsMsg{id: 1, sig: "7", failed: []ado.FailedBuild{{BuildID: 7, Steps: []ado.FailedStep{{Name: "Compile", LogTail: "old"}}}}})
	if cmd == nil {
		t.Fatal("a result for outdated builds must trigger a fresh fetch")
	}
	run(m, cmd)
	if v := m.View(); !strings.Contains(v, "deploy broke") || strings.Contains(v, "old") {
		t.Fatalf("view:\n%s", v)
	}

	_, cmd = m.Update(logsMsg{id: 1, sig: "11", failed: m.logs[1]})
	if cmd != nil {
		t.Fatal("an up-to-date result needs no follow-up")
	}
	m.screen = screenList // late result while not on the detail screen: just cached
	if _, cmd = m.Update(logsMsg{id: 1, sig: "7"}); cmd != nil {
		t.Fatal("no follow-up outside the detail screen")
	}
}

func TestFailedBuildSig(t *testing.T) {
	if failedBuildSig(ado.Details{}) != "" {
		t.Fatal("no policies")
	}
	d := ado.Details{Policies: []ado.Policy{
		{Status: "rejected", BuildID: 3}, {Status: "approved", BuildID: 4}, {Status: "rejected"}, {Status: "broken", BuildID: 5},
	}}
	if got := failedBuildSig(d); got != "3,5" {
		t.Fatalf("sig = %q, want 3,5", got)
	}
}

func TestLaunchSpinnerStaysVisibleWhileFiltering(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	press(m, "/")
	m.launching[1] = true
	v := m.View()
	if !strings.Contains(v, "preparing worktree") || !strings.Contains(v, "/ ") {
		t.Fatalf("both the filter prompt and the launch indicator expected:\n%s", v)
	}
	assertFramed(t, m, "filtering while launching")
}

func TestRequiredReviewerMarker(t *testing.T) {
	pr := ado.PR{ID: 1, Title: "t", Reviewers: []ado.Reviewer{
		{Identity: ado.Identity{DisplayName: "Req"}, Vote: ado.VoteApproved, IsRequired: true},
		{Identity: ado.Identity{DisplayName: "Opt"}, Vote: ado.VoteNone},
	}}
	lines := strings.Split(ansi.Strip(renderDetail(pr, ado.Details{}, true, nil, testNow, 100)), "\n")
	col := map[string]int{}
	for _, l := range lines {
		for _, n := range []string{"Req", "Opt"} {
			if strings.HasSuffix(l, " "+n) {
				col[n] = ansi.StringWidth(l[:strings.LastIndex(l, n)])
				if (n == "Req") != strings.Contains(l, "★ Req") {
					t.Fatalf("marker on the wrong line: %q", l)
				}
			}
		}
	}
	if len(col) != 2 || col["Req"] != col["Opt"] {
		t.Fatalf("names must align, got %v", col)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "★ required reviewer") {
		t.Fatal("legend expected")
	}

	pr.Reviewers[0].IsRequired = false
	if strings.Contains(ansi.Strip(renderDetail(pr, ado.Details{}, true, nil, testNow, 100)), "★") {
		t.Fatal("no star or legend when nobody is required")
	}
}

func conflictedPR() ado.PR {
	return ado.PR{ID: 3, Title: "t", MergeStatus: "conflicts", TargetRef: "refs/heads/master"}
}

func TestMergeConflictSection(t *testing.T) {
	render := func(pr ado.PR, d ado.Details, loaded bool) string {
		return ansi.Strip(renderDetail(pr, d, loaded, nil, testNow, 100))
	}
	d := ado.Details{Conflicts: []ado.Conflict{
		{Path: "/ContractTests/approved-differences.md", Type: "editEdit"}, {Path: "/b.cs", Type: "addAdd"},
	}}
	v := render(conflictedPR(), d, true)
	for _, want := range []string{"merge: conflicts", "Merge conflicts (2)",
		"✖ /ContractTests/approved-differences.md  edited in both", "✖ /b.cs  added in both"} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q\n%s", want, v)
		}
	}

	if v := render(conflictedPR(), ado.Details{}, false); !strings.Contains(v, "Merge conflicts\n  loading…") {
		t.Errorf("loading state:\n%s", v)
	}
	if v := render(conflictedPR(), ado.Details{Err: errors.New("x")}, true); !strings.Contains(v, "conflicts with master (file list unavailable)") ||
		strings.Contains(v, "Merge conflicts (") {
		t.Errorf("unavailable state:\n%s", v)
	}

	failed := conflictedPR()
	failed.MergeStatus, failed.MergeFailureMessage = "failure", "The merge failed.\nSecond line"
	v = render(failed, ado.Details{}, true)
	if !strings.Contains(v, "Merge problem\n  The merge failed.") || strings.Contains(v, "Second line") || strings.Contains(v, "file list") {
		t.Errorf("failure message:\n%s", v)
	}
	both := conflictedPR()
	both.MergeFailureMessage = "also failed"
	if v := render(both, d, true); !strings.Contains(v, "Merge conflicts (2)\n  also failed") {
		t.Errorf("conflicts plus message:\n%s", v)
	}

	clean := conflictedPR()
	clean.MergeStatus = "succeeded"
	if v := render(clean, ado.Details{}, true); strings.Contains(v, "Merge") {
		t.Errorf("no section for a clean PR:\n%s", v)
	}
}

func TestMergeStatusColours(t *testing.T) {
	for status, want := range map[string]lipgloss.Style{
		"conflicts": styleRed, "failure": styleRed, "rejectedByPolicy": styleRed,
		"succeeded": styleGreen, "queued": styleDim, "": styleDim,
	} {
		if mergeStyle(status).GetForeground() != want.GetForeground() {
			t.Errorf("%q has the wrong colour", status)
		}
	}
}

func TestConflictedDetailFitsTheFrame(t *testing.T) {
	b := newBackend()
	b.details[3] = ado.Details{Conflicts: []ado.Conflict{{Path: "/" + strings.Repeat("deep/", 40) + "file.md", Type: "editEdit"}}}
	for _, size := range [][2]int{{120, 30}, {80, 24}, {50, 14}} {
		m := New(Config{Backend: b, Now: func() time.Time { return testNow }})
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		run(m, m.Init())
		press(m, "down", "down", "enter")
		if m.screen != screenDetail || !strings.Contains(ansi.Strip(m.View()), "Merge conflicts (1)") {
			t.Fatalf("%v: conflicts not shown:\n%s", size, m.View())
		}
		assertFramed(t, m, fmt.Sprintf("conflicted detail %v", size))
	}
}

func TestDetailShowsEveryFailedStepWithItsErrors(t *testing.T) {
	d := failingBuild(7)
	failed := []ado.FailedBuild{{BuildID: 7, Steps: []ado.FailedStep{
		{Name: "Compile", Errors: []string{"CS1002: ; expected", "CS1513: } expected"}, LogTail: "line a\nline b"},
		{Name: "Pack", Errors: []string{"nothing to pack"}},
	}}}
	v := ansi.Strip(renderDetail(ado.PR{ID: 1, Title: "t"}, d, true, failed, testNow, 100))
	for _, want := range []string{
		`Build 7 failed in step "Compile"`, "✖ CS1002: ; expected", "✖ CS1513: } expected", "last log lines:", "line a", "line b",
		`Build 7 failed in step "Pack"`, "✖ nothing to pack",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("missing %q\n%s", want, v)
		}
	}
	if strings.Count(v, "last log lines:") != 1 {
		t.Errorf("a step without a log has no log section\n%s", v)
	}
}
