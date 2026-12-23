package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func TestAutoCompleteAsksThenTurnsOn(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "a")
	if m.confirm == nil || len(b.autoSet) != 0 {
		t.Fatal("a must only ask")
	}
	for _, want := range []string{"Auto-complete PR #1", "once all policies pass", "squash [x] (s)", "delete source branch [x] (d)", "y confirm"} {
		if !strings.Contains(m.confirmText(), want) {
			t.Errorf("prompt missing %q: %s", want, m.confirmText())
		}
	}
	press(m, "enter", "a", "x")
	if m.confirm == nil || len(b.autoSet) != 0 {
		t.Fatal("only y confirms")
	}
	press(m, "y")
	want := autoCall{1, true, ado.CompleteOptions{Squash: true, DeleteBranch: true}}
	if len(b.autoSet) != 1 || b.autoSet[0] != want {
		t.Fatalf("calls: %+v", b.autoSet)
	}
	if m.screen != screenDetail || m.notice != "PR #1: auto-complete is on" || m.working != "" {
		t.Fatalf("screen=%v notice=%q working=%q", m.screen, m.notice, m.working)
	}
	if v := ansi.Strip(m.View()); !strings.Contains(v, "auto-complete: on (set by Auto Setter)") {
		t.Fatalf("the header should show it after the reload:\n%s", v)
	}
}

func TestAutoCompleteOptions(t *testing.T) {
	for keys, want := range map[string]ado.CompleteOptions{
		"s":  {DeleteBranch: true},
		"d":  {Squash: true},
		"sd": {},
	} {
		b := newBackend()
		m := toDetail(t, b, 0)
		press(m, "a")
		for _, k := range keys {
			press(m, string(k))
		}
		press(m, "y")
		if len(b.autoSet) != 1 || b.autoSet[0].opts != want {
			t.Errorf("toggling %q: %+v, want %+v", keys, b.autoSet, want)
		}
	}
}

func TestAutoCompleteTurnsOff(t *testing.T) {
	b := newBackend()
	b.mine[0].AutoCompleteSetBy = &ado.Identity{DisplayName: "Ada"}
	m := toDetail(t, b, 0)
	press(m, "a", "s", "d") // there are no merge options to toggle
	if got := m.confirmText(); got != "Turn off auto-complete of PR #1?  y confirm · n cancel" {
		t.Fatalf("prompt = %q", got)
	}
	press(m, "y")
	if len(b.autoSet) != 1 || b.autoSet[0] != (autoCall{id: 1}) {
		t.Fatalf("calls: %+v", b.autoSet)
	}
	if m.notice != "PR #1: auto-complete is off" || strings.Contains(m.View(), "auto-complete: on") {
		t.Fatalf("notice=%q\n%s", m.notice, m.View())
	}
}

func TestAutoCompleteShownBeforeReload(t *testing.T) {
	m := toDetail(t, newBackend(), 0)
	m.onAction(actionMsg{kind: confirmAutoComplete, id: 1, auto: true})
	v := ansi.Strip(m.View())
	if !strings.Contains(v, "auto-complete: on") || strings.Contains(v, "set by") {
		t.Fatalf("on, but by whom is not known yet:\n%s", v)
	}
	m.onAction(actionMsg{kind: confirmAutoComplete, id: 1})
	if pr, _ := m.findPR(1); pr.AutoComplete() {
		t.Fatal("the cached PR should have it off")
	}
}

func TestAutoCompleteFailure(t *testing.T) {
	for _, on := range []bool{true, false} {
		b := newBackend()
		b.autoErr = errors.New("denied\nsecond line")
		if !on {
			b.mine[0].AutoCompleteSetBy = &ado.Identity{}
		}
		m := toDetail(t, b, 0)
		press(m, "a", "y")
		if want := "turning " + onOff(on) + " auto-complete of PR #1 failed: denied"; m.notice != want {
			t.Errorf("notice = %q, want %q", m.notice, want)
		}
		if pr, _ := m.findPR(1); pr.AutoComplete() == on {
			t.Error("a failed change must leave the PR as it was")
		}
	}
}

func TestAutoCompleteGuards(t *testing.T) {
	b := newBackend()
	m := toDetail(t, b, 0)
	press(m, "a", "n")
	if m.confirm != nil || m.notice != "cancelled" {
		t.Fatal("n cancels")
	}
	m.working = "completing PR #1…"
	press(m, "a")
	if m.confirm != nil {
		t.Fatal("no confirmation while an action runs")
	}
	m.working = ""
	m.updatePR(1, func(pr *ado.PR) { pr.Status = "completed" })
	press(m, "a")
	if m.confirm != nil || !strings.Contains(m.notice, "can only be viewed") {
		t.Fatalf("read-only: confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.prs = [numTabs][]ado.PR{}
	press(m, "a")
	if m.confirm != nil || len(b.autoSet) != 0 {
		t.Fatal("vanished PR: nothing to confirm")
	}
}

func TestAutoCompleteDrafts(t *testing.T) {
	m := toDetail(t, newBackend(), 1) // PR #2 is a draft
	press(m, "a")
	if m.confirm != nil || !strings.Contains(m.notice, "publish it before turning on auto-complete") {
		t.Fatalf("confirm=%v notice=%q", m.confirm, m.notice)
	}
	m.updatePR(2, func(pr *ado.PR) { pr.AutoCompleteSetBy = &ado.Identity{} })
	press(m, "a")
	if m.confirm == nil || m.confirm.auto {
		t.Fatal("it can still be turned off on a draft")
	}
}

func TestAutoCompleteWorkingText(t *testing.T) {
	c := &confirmState{kind: confirmAutoComplete, pr: ado.PR{ID: 7}, auto: true}
	if got := c.workingText(); got != "turning on auto-complete of PR #7…" {
		t.Fatal(got)
	}
}

func TestAutoCompleteListMarker(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	off := m.prs[0][0]
	on := off
	on.AutoCompleteSetBy = &ado.Identity{}
	for _, launching := range []bool{false, true} {
		m.launching[off.ID] = launching
		agent := " "
		if launching {
			agent = "…"
		}
		rowOff, rowOn := ansi.Strip(m.row(off, false, 20)), ansi.Strip(m.row(on, false, 20))
		if !strings.HasPrefix(rowOff, agent+"  #1") || !strings.HasPrefix(rowOn, agent+"» #1") {
			t.Errorf("rows:\n%q\n%q", rowOff, rowOn)
		}
		if ansi.StringWidth(rowOff) != ansi.StringWidth(rowOn) {
			t.Error("the marker must not change the row width")
		}
	}
}
