package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func toDetail(t *testing.T, b *fakeBackend, downs int) *Model {
	t.Helper()
	m := loaded(t, b, nil)
	for i := 0; i < downs; i++ {
		press(m, "down")
	}
	press(m, "enter")
	if m.screen != screenDetail {
		t.Fatal("not on the detail screen")
	}
	return m
}

func TestCompleteAsksBeforeActing(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "m")
	if m.confirm == nil || len(b.completed) != 0 {
		t.Fatal("m must only ask, not complete")
	}
	v := m.View()
	for _, want := range []string{"Complete PR #1", "first change", "master", "squash [x] (s)", "delete source branch [x] (d)", "y confirm"} {
		if !strings.Contains(v, want) {
			t.Errorf("prompt missing %q\n%s", want, v)
		}
	}
	// Unrelated keys, including enter, never confirm.
	press(m, "enter", "x", "m", "R", "j")
	if m.confirm == nil || len(b.completed) != 0 {
		t.Fatal("only y confirms")
	}
	press(m, "s", "d")
	if !strings.Contains(m.View(), "squash [ ] (s)") || !strings.Contains(m.View(), "delete source branch [ ] (d)") {
		t.Fatalf("toggles:\n%s", m.View())
	}
	press(m, "s", "d")
	if !strings.Contains(m.View(), "squash [x] (s)") || !strings.Contains(m.View(), "delete source branch [x] (d)") {
		t.Fatalf("toggling back:\n%s", m.View())
	}
	press(m, "n")
	if m.confirm != nil || len(b.completed) != 0 || m.notice != "cancelled" {
		t.Fatal("n cancels")
	}
	press(m, "m", "esc")
	press(m, "m", "q")
	if m.confirm != nil || len(b.completed) != 0 {
		t.Fatal("esc and q cancel")
	}
}

func TestCompleteSuccess(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "m", "y")
	if len(b.completed) != 1 || b.completed[0] != (ado.CompleteOptions{Squash: true, DeleteBranch: true}) {
		t.Fatalf("completed with %+v", b.completed)
	}
	if m.screen != screenList || !strings.Contains(m.notice, "PR #1: completion requested (status: completed)") || m.working != "" {
		t.Fatalf("screen=%v notice=%q working=%q", m.screen, m.notice, m.working)
	}
	if !strings.Contains(m.View(), "completion requested") {
		t.Fatal("notice should be visible")
	}
}

func TestCompleteOptionsCanBeSwitchedOff(t *testing.T) {
	for keys, want := range map[string]ado.CompleteOptions{
		"s":  {DeleteBranch: true},
		"d":  {Squash: true},
		"sd": {},
	} {
		b := newBackend()
		m := toDetail(t, b, 0)
		press(m, "m")
		for _, k := range keys {
			press(m, string(k))
		}
		press(m, "y")
		if len(b.completed) != 1 || b.completed[0] != want {
			t.Errorf("toggling %q: completed with %+v, want %+v", keys, b.completed, want)
		}
	}
}

func TestCompleteFailureKeepsDetailOpen(t *testing.T) {
	b := newBackend()
	b.completeErr = errors.New("TF401398: policy not satisfied\nsecond line")
	m := toDetail(t, b, 0)
	press(m, "m", "y")
	if m.screen != screenDetail || !strings.Contains(m.notice, "completing PR #1 failed: TF401398") || strings.Contains(m.notice, "second line") {
		t.Fatalf("screen=%v notice=%q", m.screen, m.notice)
	}
}

func TestCompleteRefusesDraftsAndMissingPR(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 1) // PR #2 is a draft
	press(m, "m")
	if m.confirm != nil || !strings.Contains(m.notice, "draft") {
		t.Fatalf("confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.prs = [numTabs][]ado.PR{}
	press(m, "m", "R")
	if m.confirm != nil {
		t.Fatal("vanished PR: nothing to confirm")
	}
}

func TestDraftToggleAsksThenMarksDraft(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0) // PR #1 is published
	press(m, "d")
	if m.confirm == nil || len(b.drafted) != 0 {
		t.Fatal("d must only ask")
	}
	if v := m.View(); !strings.Contains(v, "Mark PR #1") || !strings.Contains(v, "as a draft") {
		t.Fatalf("prompt:\n%s", v)
	}
	press(m, "enter", "x")
	if m.confirm == nil || len(b.drafted) != 0 {
		t.Fatal("only y confirms")
	}
	press(m, "y")
	if len(b.drafted) != 1 || !b.drafted[0] {
		t.Fatalf("SetDraft calls: %v", b.drafted)
	}
	if m.screen != screenDetail || m.notice != "PR #1 is now a draft" || m.working != "" {
		t.Fatalf("screen=%v notice=%q working=%q", m.screen, m.notice, m.working)
	}
}

func TestDraftToggleCancelAndFlag(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "d", "n")
	if m.confirm != nil || len(b.drafted) != 0 || m.notice != "cancelled" {
		t.Fatal("n cancels")
	}
	m.onAction(actionMsg{kind: confirmDraft, id: 1, draft: true})
	if pr, _ := m.findPR(1); !pr.IsDraft {
		t.Fatal("the cached PR should now be a draft")
	}
	if !strings.Contains(m.View(), "status: draft") {
		t.Fatalf("detail should show the draft status:\n%s", m.View())
	}
}

func TestDraftTogglePublishes(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 1) // PR #2 is a draft
	press(m, "d")
	if v := m.View(); !strings.Contains(v, "Publish draft PR #2") || !strings.Contains(v, "Reviewers will be notified") {
		t.Fatalf("prompt:\n%s", v)
	}
	press(m, "y")
	if len(b.drafted) != 1 || b.drafted[0] {
		t.Fatalf("SetDraft calls: %v", b.drafted)
	}
	if m.notice != "PR #2 published" {
		t.Fatalf("notice = %q", m.notice)
	}
	if pr, _ := m.findPR(2); pr.IsDraft {
		t.Fatal("the cached PR should be published")
	}
}

func TestDraftToggleFailure(t *testing.T) {
	for draft, want := range map[int]string{0: "marking as draft PR #1 failed: denied", 1: "publishing PR #2 failed: denied"} {
		b := newBackend()
		b.draftErr = errors.New("denied\nsecond line")
		m := toDetail(t, b, draft)
		press(m, "d", "y")
		if !strings.Contains(m.notice, want) || strings.Contains(m.notice, "second line") {
			t.Errorf("notice = %q, want %q", m.notice, want)
		}
		if pr, _ := m.findPR(draft + 1); pr.IsDraft != (draft == 1) {
			t.Error("a failed change must leave the PR as it was")
		}
	}
}

func TestDraftToggleGuards(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	m.working = "completing PR #1…"
	press(m, "d")
	if m.confirm != nil {
		t.Fatal("no confirmation while an action runs")
	}
	m.working = ""
	m.prs[tabMine][0].Status = "completed"
	press(m, "d")
	if m.confirm != nil || !strings.Contains(m.notice, "can only be viewed") {
		t.Fatalf("confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.prs = [numTabs][]ado.PR{}
	press(m, "d")
	if m.confirm != nil {
		t.Fatal("vanished PR: nothing to confirm")
	}
}

func TestAbandonAsksThenAbandons(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "X")
	if m.confirm == nil || len(b.abandoned) != 0 {
		t.Fatal("X must only ask")
	}
	if v := m.View(); !strings.Contains(v, "Abandon PR #1") || !strings.Contains(v, "first change") {
		t.Fatalf("prompt:\n%s", v)
	}
	press(m, "enter", "x")
	if m.confirm == nil || len(b.abandoned) != 0 {
		t.Fatal("only y confirms")
	}
	press(m, "n")
	if m.confirm != nil || len(b.abandoned) != 0 || m.notice != "cancelled" {
		t.Fatal("n cancels")
	}
	press(m, "X", "y")
	if len(b.abandoned) != 1 || b.abandoned[0] != 1 {
		t.Fatalf("abandoned %v", b.abandoned)
	}
	if m.screen != screenList || m.notice != "PR #1 abandoned" || m.working != "" {
		t.Fatalf("screen=%v notice=%q working=%q", m.screen, m.notice, m.working)
	}
	if _, ok := m.findPR(1); ok {
		t.Fatal("the abandoned PR should be gone from the list")
	}
}

func TestAbandonDraft(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 1) // PR #2 is a draft
	press(m, "X", "y")
	if len(b.abandoned) != 1 || b.abandoned[0] != 2 {
		t.Fatalf("abandoned %v", b.abandoned)
	}
}

func TestAbandonFailureKeepsDetailOpen(t *testing.T) {
	b := newBackend()
	b.abandonErr = errors.New("denied\nsecond line")
	m := toDetail(t, b, 0)
	press(m, "X", "y")
	if m.screen != screenDetail || !strings.Contains(m.notice, "abandoning PR #1 failed: denied") || strings.Contains(m.notice, "second line") {
		t.Fatalf("screen=%v notice=%q", m.screen, m.notice)
	}
}

func TestAbandonGuards(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	m.working = "completing PR #1…"
	press(m, "X")
	if m.confirm != nil {
		t.Fatal("no confirmation while an action runs")
	}
	m.working = ""
	m.prs[tabMine][0].Status = "completed"
	press(m, "X")
	if m.confirm != nil || !strings.Contains(m.notice, "can only be viewed") {
		t.Fatalf("confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.prs = [numTabs][]ado.PR{}
	press(m, "X")
	if m.confirm != nil {
		t.Fatal("vanished PR: nothing to confirm")
	}
}

func TestAbandonTexts(t *testing.T) {
	c := &confirmState{kind: confirmAbandon, pr: ado.PR{ID: 4}}
	if got := c.workingText(); got != "abandoning PR #4…" {
		t.Fatal(got)
	}
	if actionVerb(actionMsg{kind: confirmAbandon}) != "abandoning" {
		t.Fatal("verb")
	}
}

func TestDraftWorkingText(t *testing.T) {
	for draft, want := range map[bool]string{true: "marking PR #4 as a draft…", false: "publishing PR #4…"} {
		c := &confirmState{kind: confirmDraft, pr: ado.PR{ID: 4}, draft: draft}
		if got := c.workingText(); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestRequeueFailedBuilds(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "R")
	if m.confirm == nil || len(b.requeued) != 0 {
		t.Fatal("R must only ask")
	}
	if v := m.View(); !strings.Contains(v, "Re-queue 1 build(s) of PR #1 (Build)") {
		t.Fatalf("prompt:\n%s", v)
	}
	press(m, "s", "d") // complete-only toggles are ignored here
	if m.confirm.opts != (ado.CompleteOptions{}) {
		t.Fatal("toggles must not apply to re-queue")
	}
	detailsBefore := len(b.loaded())
	press(m, "y")
	if strings.Join(b.requeued, ",") != "ev7" {
		t.Fatalf("requeued %v", b.requeued)
	}
	if !strings.Contains(m.notice, "PR #1: re-queued 1 build(s)") {
		t.Fatalf("notice = %q", m.notice)
	}
	if len(b.loaded()) != detailsBefore+1 {
		t.Fatal("details should be reloaded to show the new build state")
	}
}

func TestRequeueAllBuildsWhenNoneFailed(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 2) // PR #3: its build is running, nothing failed
	press(m, "R", "y")
	if strings.Join(b.requeued, ",") != "ev8" {
		t.Fatalf("requeued %v", b.requeued)
	}
}

func TestRequeueGuards(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 1) // PR #2: build policy without build id/evaluation
	press(m, "R")
	if m.confirm != nil || !strings.Contains(m.notice, "no build to re-queue") {
		t.Fatalf("confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.details = map[int]ado.Details{}
	press(m, "R")
	if m.confirm != nil || !strings.Contains(m.notice, "still loading") {
		t.Fatalf("notice=%q", m.notice)
	}
}

func TestRequeueFailureStopsAtFirstError(t *testing.T) {
	b := newBackend()
	d := b.details[1]
	d.Policies = append(d.Policies, ado.Policy{Name: "Build 2", Status: "broken", BuildID: 9, EvaluationID: "ev9"})
	b.details[1] = d
	b.requeueErr = errors.New("denied")
	m := toDetail(t, b, 0)
	press(m, "R")
	if !strings.Contains(m.View(), "Re-queue 2 build(s) of PR #1 (Build, Build 2)") {
		t.Fatalf("prompt:\n%s", m.View())
	}
	press(m, "y")
	if len(b.requeued) != 1 {
		t.Fatalf("must stop after the first failure, requeued %v", b.requeued)
	}
	if !strings.Contains(m.notice, "re-queuing PR #1 failed: denied") {
		t.Fatalf("notice = %q", m.notice)
	}
}

func TestRequeueFromBuildScreenReloadsBuild(t *testing.T) {
	b := newBackend()
	m := toBuild(t, b)
	press(m, "R")
	if m.confirm == nil {
		t.Fatal("R on the build screen should ask")
	}
	press(m, "y")
	if strings.Join(b.requeued, ",") != "ev7" || m.bs == nil || m.bs.loading {
		t.Fatalf("requeued %v, bs=%+v", b.requeued, m.bs)
	}
	// Completing from the build screen uses the build's PR too.
	press(m, "m", "n")
	if m.confirm != nil {
		t.Fatal("cancelled")
	}
}

func TestWorkingBlocksSecondAction(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	m.working = "completing PR #1…"
	press(m, "m", "R")
	if m.confirm != nil {
		t.Fatal("no new confirmation while an action runs")
	}
	if !strings.Contains(m.View(), "completing PR #1…") {
		t.Fatalf("working indicator missing:\n%s", m.View())
	}
}

func TestConfirmCtrlCQuits(t *testing.T) {
	m := toDetail(t, newBackend(), 0)
	press(m, "m")
	if cmd := press(m, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c should quit even with a confirmation open")
	}
}

func TestDetailHelpMentionsNewKeys(t *testing.T) {
	m := toDetail(t, newBackend(), 0)
	v := m.View()
	for _, want := range []string{"b build", "R re-queue build", "m complete PR", "d draft/publish", "X abandon"} {
		if !strings.Contains(v, want) {
			t.Errorf("detail help missing %q", want)
		}
	}
	press(m, "b")
	if !strings.Contains(m.View(), "enter step log") {
		t.Fatal("build help missing")
	}
	press(m, "enter")
	if !strings.Contains(m.View(), "g/G top/bottom") {
		t.Fatal("log help missing")
	}
}
