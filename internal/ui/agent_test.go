package ui

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func waitUntil(t *testing.T, m *Model, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s\n%s", what, m.View())
}

// pumpAgent feeds agent redraw ticks into the model until cond holds.
func pumpAgent(t *testing.T, m *Model, what string, cond func() bool) {
	t.Helper()
	a := m.sessions[m.agentID]
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		_, cmd := m.Update(agentTickMsg{id: m.agentID, sess: a.sess})
		run(m, cmd)
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s\n%s", what, m.View())
}

func TestAgentLaunchTypeDetachAndReattach(t *testing.T) {
	l := &fakeLauncher{script: `echo ready; read x; echo got:$x; sleep 30`}
	m := loaded(t, newBackend(), l)
	press(m, "c")
	if m.screen != screenAgent || l.calls != 1 {
		t.Fatalf("screen=%v calls=%d notice=%q", m.screen, l.calls, m.notice)
	}
	pumpAgent(t, m, "ready", func() bool { return strings.Contains(m.View(), "ready") })
	v := m.View()
	for _, want := range []string{"claude · PR #1 first change", "/work/tree", "back to the list"} {
		if !strings.Contains(v, want) {
			t.Errorf("agent view missing %q\n%s", want, v)
		}
	}
	if n := len(strings.Split(v, "\n")); n > 30 {
		t.Errorf("agent view is %d lines", n)
	}

	// Keystrokes go to the program, including Alt and unmapped keys (ignored).
	for _, k := range []tea.KeyMsg{keyMsg("h"), keyMsg("i"), keyMsg("enter"), {Type: tea.KeyF20}} {
		m.Update(k)
	}
	pumpAgent(t, m, "echo of input", func() bool { return strings.Contains(m.View(), "got:hi") })

	// Detach: the agent keeps running and the list shows the marker.
	press(m, "ctrl+]")
	if m.screen != screenList || !strings.Contains(m.View(), "◆") {
		t.Fatalf("detach failed:\n%s", m.View())
	}
	if _, cmd := m.Update(keyMsg("q")); cmd != nil {
		t.Fatal("first q only arms the confirmation, it must not quit")
	}
	if !strings.Contains(m.View(), "1 agent(s) still running") {
		t.Fatalf("quit confirmation missing:\n%s", m.View())
	}
	press(m, "down") // any other key disarms
	if m.quitArmed {
		t.Fatal("quit confirmation should reset")
	}

	// Reattach with history intact; no second launch.
	press(m, "up", "c")
	if m.screen != screenAgent || l.calls != 1 {
		t.Fatalf("reattach: screen=%v calls=%d", m.screen, l.calls)
	}
	if !strings.Contains(m.View(), "got:hi") {
		t.Fatal("history lost after reattach")
	}
	// Reattach from the detail screen too.
	press(m, "ctrl+]", "enter", "c")
	if m.screen != screenAgent {
		t.Fatal("c on the detail screen should attach")
	}
	press(m, "ctrl+]")
	press(m, "q", "q") // second q stops the agent and quits
	if m.sessions[1].sess.Running() {
		t.Fatal("quit must stop running agents")
	}
}

func TestAgentPasteAndExit(t *testing.T) {
	l := &fakeLauncher{script: `read x; echo pasted:$x; exit 3`}
	m := loaded(t, newBackend(), l)
	press(m, "c")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("abc\r"), Paste: true})
	pumpAgent(t, m, "exit banner", func() bool { return strings.Contains(m.View(), "exited with code 3") })
	if !strings.Contains(m.View(), "pasted:abc") {
		t.Fatalf("paste not delivered:\n%s", m.View())
	}
	// Once finished, other keys are ignored and the list marker is hollow.
	m.Update(keyMsg("x"))
	if m.screen != screenAgent {
		t.Fatal("random key must not leave the pane")
	}
	press(m, "ctrl+]")
	if !strings.Contains(m.View(), "◇") {
		t.Fatalf("finished marker missing:\n%s", m.View())
	}
	press(m, "c", "esc")
	if _, still := m.sessions[1]; still || m.screen != screenList {
		t.Fatal("esc should close a finished pane")
	}
	// A finished agent can be restarted, and q also closes the pane.
	press(m, "c")
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("z\r"), Paste: true})
	pumpAgent(t, m, "exit banner", func() bool { return strings.Contains(m.View(), "exited with code 3") })
	m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("q")})
	if m.screen != screenList {
		t.Fatal("q should close a finished pane")
	}
	if cmd := press(m, "q"); cmd == nil {
		t.Fatal("no agents left: q quits")
	}
}

func TestAgentLaunchGuards(t *testing.T) {
	l := &fakeLauncher{script: "sleep 30"}
	m := newModel(t, newBackend(), l)
	m.Update(listMsg{upn: "u", mine: ado.Page{PRs: newBackend().mine}})
	press(m, "c")
	if l.calls != 0 || !strings.Contains(m.notice, "still loading") {
		t.Fatalf("launch before details: calls=%d notice=%q", l.calls, m.notice)
	}

	m = loaded(t, newBackend(), nil)
	press(m, "c")
	if m.screen != screenList {
		t.Fatal("no launcher configured: c does nothing")
	}

	l = &fakeLauncher{err: errors.New("clone failed")}
	m = loaded(t, newBackend(), l)
	press(m, "c")
	if !strings.Contains(m.View(), "could not start agent for #1: clone failed") || m.screen != screenList {
		t.Fatalf("launch error not shown:\n%s", m.View())
	}

	// While launching, the marker and spinner line show and a second c is ignored.
	m = loaded(t, newBackend(), &fakeLauncher{script: "sleep 30"})
	m.launching[1] = true
	if !strings.Contains(m.View(), "preparing worktree") || !strings.Contains(m.agentMarker(1), "…") {
		t.Fatal("launching indicators missing")
	}
	if cmd := m.startAgent(); cmd != nil {
		t.Fatal("c while launching must be ignored")
	}
}

func TestAgentStaleTicksAndMissingSession(t *testing.T) {
	l := &fakeLauncher{script: "echo hi; exit 0"}
	m := loaded(t, newBackend(), l)
	press(m, "c")
	a := m.sessions[1]
	waitUntil(t, m, "exit", func() bool { return !a.sess.Running() })
	if _, cmd := m.Update(agentTickMsg{id: 1, sess: a.sess}); cmd != nil {
		t.Fatal("no re-arm once the session exited")
	}
	if _, cmd := m.Update(agentTickMsg{id: 42, sess: a.sess}); cmd != nil {
		t.Fatal("ticks for unknown sessions are dropped")
	}
	// A key on the agent screen whose session vanished returns to the list.
	delete(m.sessions, 1)
	m.Update(keyMsg("x"))
	if m.screen != screenList {
		t.Fatal("missing session should fall back to the list")
	}
	m.screen, m.agentID = screenAgent, 1
	if !strings.Contains(m.View(), "no agent session") {
		t.Fatal("empty agent view")
	}
}

func TestAgentTitleWithoutPR(t *testing.T) {
	l := &fakeLauncher{script: "sleep 30"}
	m := loaded(t, newBackend(), l)
	press(m, "c")
	m.prs = [numTabs][]ado.PR{}
	if got := m.agentTitle(); !strings.Contains(got, "PR #1") || strings.Contains(got, "first change") {
		t.Fatalf("title = %q", got)
	}
	m.quit()
}

func TestOpenBrowserRefusesNonHTTP(t *testing.T) {
	if err := OpenBrowser("-a Calculator"); err == nil {
		t.Fatal("flag-like URL must be refused")
	}
	if err := OpenBrowser("file:///etc/passwd"); err == nil {
		t.Fatal("non-http scheme must be refused")
	}
}

func TestOpenBrowserRunsOpener(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "args")
	script := "#!/bin/sh\necho \"$@\" > " + out + "\n"
	for _, name := range []string{"open", "xdg-open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if err := OpenBrowser("https://example.com/pr/1"); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(out); err == nil && strings.Contains(string(b), "https://example.com/pr/1") {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("opener was not invoked with the URL")
}

func TestOpenBrowserStartFailure(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if err := OpenBrowser("https://example.com"); err == nil {
		t.Fatal("want error when no opener binary exists")
	}
}
