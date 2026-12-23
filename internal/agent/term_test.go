package agent

import (
	"strings"
	"testing"
	"time"
)

// waitFor polls cond until it holds or the timeout elapses.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func waitDone(t *testing.T, s *Session) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("session did not finish")
	}
}

func TestSessionRendersOutputAndForwardsInput(t *testing.T) {
	s, err := Start(t.TempDir(), 40, 10, "/bin/sh", "-c", `echo hello; read x; echo got:$x`)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	waitFor(t, "hello on screen", func() bool { return strings.Contains(s.Render(), "hello") })
	if !s.Running() {
		t.Fatal("should still be running, waiting for input")
	}
	s.Write([]byte("abc\r"))
	waitDone(t, s)
	if s.ExitCode() != 0 {
		t.Fatalf("exit code %d", s.ExitCode())
	}
	if !strings.Contains(s.Render(), "got:abc") {
		t.Fatalf("input not echoed by program:\n%s", s.Render())
	}
	select {
	case <-s.Notify():
	default:
		t.Fatal("expected a pending redraw notification")
	}
	// Input after exit is ignored rather than failing.
	s.Write([]byte("ignored"))
	s.Paste("ignored")
}

func TestSessionExitCodes(t *testing.T) {
	s, err := Start(t.TempDir(), 20, 5, "/bin/sh", "-c", "exit 7")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitDone(t, s)
	if s.ExitCode() != 7 {
		t.Fatalf("exit code = %d, want 7", s.ExitCode())
	}
}

func TestSessionKilledBySignalReportsExitCode(t *testing.T) {
	s, err := Start(t.TempDir(), 20, 5, "/bin/sh", "-c", "kill -9 $$")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitDone(t, s)
	if s.ExitCode() != -1 {
		t.Fatalf("exit code = %d, want -1 for a signalled process", s.ExitCode())
	}
}

func TestStartFailsForMissingProgram(t *testing.T) {
	if _, err := Start(t.TempDir(), 20, 5, "/definitely/not/here"); err == nil {
		t.Fatal("want error")
	}
}

func TestSessionAnswersTerminalQueries(t *testing.T) {
	// The program asks for the cursor position and prints the reply. This only
	// works if the emulator's replies are pumped back to the PTY.
	script := `printf '\033[6n'; IFS= read -r -s -d R pos; printf 'reply=%s' "$(printf %s "$pos" | tr -d '\033[')"`
	s, err := Start(t.TempDir(), 40, 10, "/bin/bash", "-c", script)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitDone(t, s)
	if !strings.Contains(s.Render(), "reply=") {
		t.Fatalf("no reply rendered:\n%s", s.Render())
	}
	if strings.Contains(s.Render(), "reply=\n") {
		t.Fatalf("empty reply:\n%s", s.Render())
	}
}

func TestSessionPasteAndResize(t *testing.T) {
	s, err := Start(t.TempDir(), 30, 8, "/bin/sh", "-c", `sleep 0.3; stty size; read x; echo pasted:$x`)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	s.Resize(0, 5) // ignored: invalid
	s.Resize(50, 12)
	waitFor(t, "resized tty size", func() bool { return strings.Contains(s.Render(), "12 50") })
	s.Paste("zzz\r")
	waitDone(t, s)
	if !strings.Contains(s.Render(), "pasted:zzz") {
		t.Fatalf("paste not delivered:\n%s", s.Render())
	}
}

func TestSessionCloseKillsAndIsIdempotent(t *testing.T) {
	s, err := Start(t.TempDir(), 20, 5, "/bin/sleep", "60")
	if err != nil {
		t.Fatal(err)
	}
	if !s.Running() {
		t.Fatal("should be running")
	}
	s.Close()
	if s.Running() {
		t.Fatal("Close must terminate the program")
	}
	s.Close()

	// Closing a session that already exited also works.
	done, err := Start(t.TempDir(), 20, 5, "/bin/sh", "-c", "true")
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, done)
	done.Close()
}
