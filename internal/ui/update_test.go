package ui

import (
	"strings"
	"testing"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// agentModel loads the list with a launcher whose program is script, and stops its sessions when the test ends.
func agentModel(t *testing.T, b *fakeBackend, script string) *Model {
	t.Helper()
	m := loaded(t, b, &fakeLauncher{script: script})
	t.Cleanup(func() {
		for _, a := range m.sessions {
			a.sess.Close()
		}
	})
	return m
}

func TestChangedIssuesAreOfferedToARunningSession(t *testing.T) {
	m := agentModel(t, newBackend(), `cat`)
	press(m, "c", "ctrl+]")

	press(m, "c") // nothing changed since the launch: just attach
	if m.confirm != nil || m.screen != screenAgent {
		t.Fatalf("unchanged PR must attach without asking: confirm=%v screen=%v", m.confirm, m.screen)
	}
	press(m, "ctrl+]")

	m.details[1] = failingBuild(11) // a new build failed
	press(m, "c")
	if m.confirm == nil || m.confirm.kind != confirmIssues || m.screen != screenList {
		t.Fatalf("changed PR must ask first: confirm=%v screen=%v", m.confirm, m.screen)
	}
	if v := m.View(); !strings.Contains(v, "PR #1 changed since claude started") || !strings.Contains(v, "y send (not submitted)") {
		t.Fatalf("question not shown:\n%s", v)
	}
	press(m, "x") // other keys are ignored
	if m.confirm == nil {
		t.Fatal("unrelated key closed the question")
	}

	press(m, "esc") // cancel: nothing attached, asked again next time
	if m.confirm != nil || m.screen != screenList || m.notice != "cancelled" {
		t.Fatalf("esc: confirm=%v screen=%v notice=%q", m.confirm, m.screen, m.notice)
	}
	press(m, "c", "n") // n opens the session without sending ...
	if m.screen != screenAgent || m.confirm != nil {
		t.Fatalf("n: screen=%v", m.screen)
	}
	press(m, "ctrl+]", "c") // ... and doesn't ask again until something else changes
	if m.confirm != nil || m.screen != screenAgent {
		t.Fatal("asked again although nothing changed since n")
	}
}

func TestSendingIssuesUsesCachedLogs(t *testing.T) {
	b := newBackend()
	m := agentModel(t, b, `cat`)
	press(m, "c", "ctrl+]")
	fetched := len(b.logFetches())

	m.details[1] = failingBuild(12)
	m.logs[1] = []ado.FailedBuild{{BuildID: 12, Steps: []ado.FailedStep{{Name: "Deploy", Errors: []string{"deploy broke"}}}}}
	m.logsSig[1] = failedBuildSig(m.details[1])
	press(m, "c", "y")
	if m.screen != screenAgent || m.working != "" {
		t.Fatalf("screen=%v working=%q", m.screen, m.working)
	}
	pumpAgent(t, m, "the pasted update", func() bool { return strings.Contains(m.View(), "deploy broke") })
	if v := m.View(); !strings.Contains(v, "changed since you started") {
		t.Fatalf("intro missing:\n%s", v)
	}
	if got := len(b.logFetches()); got != fetched {
		t.Fatalf("cached logs must not be fetched again (%d -> %d)", fetched, got)
	}
	press(m, "ctrl+]", "c") // the session is now up to date
	if m.confirm != nil {
		t.Fatal("asked again right after sending")
	}
}

func TestSendingIssuesFetchesMissingLogs(t *testing.T) {
	b := newBackend()
	m := agentModel(t, b, `cat`)
	press(m, "c", "ctrl+]")

	m.details[1] = failingBuild(7) // logs for build 7 were never fetched (the detail screen was not opened)
	press(m, "c")
	_, cmd := m.Update(keyMsg("y"))
	if m.working == "" || !strings.Contains(m.View(), "collecting the issues of PR #1") || m.screen != screenList {
		t.Fatalf("a fetch should be shown while it runs: working=%q screen=%v", m.working, m.screen)
	}
	run(m, cmd)
	if m.working != "" || m.screen != screenAgent {
		t.Fatalf("after the fetch: working=%q screen=%v", m.working, m.screen)
	}
	pumpAgent(t, m, "the pasted update", func() bool { return strings.Contains(m.View(), "error CS1002") })
	if got := b.logFetches(); len(got) != 1 || got[0] != 7 {
		t.Fatalf("fetches = %v, want [7]", got)
	}
}

func TestNoQuestionWhenItCannotHelp(t *testing.T) {
	// A finished session cannot take input.
	m := agentModel(t, newBackend(), `exit 0`)
	press(m, "c", "ctrl+]")
	waitUntil(t, m, "the session to exit", func() bool { return !m.sessions[1].sess.Running() })
	m.details[1] = failingBuild(11)
	press(m, "c")
	if m.confirm != nil || m.screen != screenAgent {
		t.Fatalf("finished session: confirm=%v screen=%v", m.confirm, m.screen)
	}

	// Without loaded details there is nothing to compare.
	m = agentModel(t, newBackend(), `cat`)
	press(m, "c", "ctrl+]")
	delete(m.details, 1)
	press(m, "c")
	if m.confirm != nil || m.screen != screenAgent {
		t.Fatalf("unloaded details: confirm=%v screen=%v", m.confirm, m.screen)
	}
}

func TestIssueUpdateEdgeCases(t *testing.T) {
	m := loaded(t, newBackend(), nil)
	pr, _ := m.currentPR()

	// The session vanished: nothing to send, nothing breaks.
	if cmd := m.sendIssues(pr); cmd != nil || m.working != "" {
		t.Fatal("no session: nothing to do")
	}
	m.pasteIssues(pr, ado.Details{}, nil)
	m.onIssues(issuesMsg{pr: pr})
	if m.screen != screenList {
		t.Fatal("must stay on the list")
	}
	m.confirm = &confirmState{kind: confirmIssues, pr: pr}
	press(m, "n")
	if m.confirm != nil || m.screen != screenList {
		t.Fatal("n without a session just closes the question")
	}

	m2 := agentModel(t, newBackend(), `cat`)
	press(m2, "c", "ctrl+]")
	delete(m2.details, 1)
	if cmd := m2.sendIssues(pr); cmd != nil {
		t.Fatal("no details: nothing to send")
	}
	m2.details[1] = failingBuild(11)
	press(m2, "c")
	if cmd := press(m2, "ctrl+c"); cmd == nil {
		t.Fatal("ctrl+c quits even while the question is open")
	}
}
