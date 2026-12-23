// Package agent runs an interactive `claude` session inside the TUI: a PTY
// whose output is interpreted by a terminal emulator that the UI can render.
package agent

import (
	"io"
	"os"
	"os/exec"
	"sync"

	"github.com/charmbracelet/x/vt"
	"github.com/creack/pty"
)

// Session is a program running on a PTY and mirrored into a terminal emulator.
type Session struct {
	emu  *vt.SafeEmulator
	ptmx *os.File
	cmd  *exec.Cmd

	notify chan struct{}
	done   chan struct{}

	mu       sync.Mutex
	exitCode int
	closed   bool
}

// Start launches name with args in dir on a new PTY of the given size.
func Start(dir string, w, h int, name string, args ...string) (*Session, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "TERM=xterm-256color", "COLORTERM=truecolor")
	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Cols: uint16(w), Rows: uint16(h)})
	if err != nil {
		return nil, err
	}
	s := &Session{
		emu:    vt.NewSafeEmulator(w, h),
		ptmx:   ptmx,
		cmd:    cmd,
		notify: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	// The emulator answers terminal queries (cursor position, device
	// attributes, ...) on an io.Pipe that blocks until read, so its replies
	// must be pumped back to the program continuously.
	go func() { _, _ = io.Copy(ptmx, s.emu) }()
	go s.pump()
	return s, nil
}

// pump copies program output into the emulator until the program exits.
func (s *Session) pump() {
	buf := make([]byte, 32*1024)
	for {
		n, err := s.ptmx.Read(buf)
		if n > 0 {
			_, _ = s.emu.Write(buf[:n])
			s.signal()
		}
		if err != nil {
			break
		}
	}
	_ = s.cmd.Wait() // a non-zero exit is reported through ProcessState below
	s.mu.Lock()
	s.exitCode = s.cmd.ProcessState.ExitCode() // -1 when killed by a signal
	s.mu.Unlock()
	close(s.done)
	s.signal()
}

func (s *Session) signal() {
	select {
	case s.notify <- struct{}{}:
	default:
	}
}

// Notify receives a value whenever the screen may have changed.
func (s *Session) Notify() <-chan struct{} { return s.notify }

// Done is closed when the program has exited.
func (s *Session) Done() <-chan struct{} { return s.done }

// Running reports whether the program is still alive.
func (s *Session) Running() bool {
	select {
	case <-s.done:
		return false
	default:
		return true
	}
}

// ExitCode returns the program's exit code (valid once Done is closed).
func (s *Session) ExitCode() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.exitCode
}

// Render returns the current screen as an ANSI string.
func (s *Session) Render() string { return s.emu.Render() }

// Write sends raw input to the program.
func (s *Session) Write(p []byte) {
	if s.Running() {
		_, _ = s.ptmx.Write(p)
	}
}

// Paste sends text as a paste, honouring the program's bracketed-paste mode.
func (s *Session) Paste(text string) {
	if s.Running() {
		s.emu.Paste(text)
	}
}

// Resize changes the PTY and emulator size.
func (s *Session) Resize(w, h int) {
	if w <= 0 || h <= 0 {
		return
	}
	s.emu.Resize(w, h)
	_ = pty.Setsize(s.ptmx, &pty.Winsize{Cols: uint16(w), Rows: uint16(h)})
}

// Close terminates the program (if running) and releases resources. It is safe to call repeatedly.
func (s *Session) Close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.mu.Unlock()
	if s.Running() {
		_ = s.cmd.Process.Kill()
	}
	<-s.done
	_ = s.ptmx.Close()
	_ = s.emu.Close()
}
