package ui

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// Every read runs under a context derived from the model's root context, so quitting stops all of them, and is
// registered under a "kind": starting the next load of a kind, or leaving the screen it belongs to, cancels the
// previous one (which also kills its az/git process). A cancelled load produces no message at all, so it never
// shows an error and never overwrites newer data. Writes are different: they are never cancelled by a reload or by
// leaving a screen, and quitting waits for them (see write).

// quitWait is how long quitting waits for writes that are still running (a variable so tests can shorten it).
var quitWait = 30 * time.Second

// writesDoneMsg ends the program once the writes that were running at quit time are finished (or the wait is over).
type writesDoneMsg struct{}

// begin starts a load of the given kind: the previous load of that kind is cancelled.
func (m *Model) begin(kind string) (context.Context, context.CancelFunc) {
	m.cancel(kind)
	ctx, cancel := context.WithCancel(m.root)
	m.cancels[kind] = cancel
	return ctx, cancel
}

// cancel stops the running loads of the given kinds.
func (m *Model) cancel(kinds ...string) {
	for _, kind := range kinds {
		if cancel := m.cancels[kind]; cancel != nil {
			cancel()
			delete(m.cancels, kind)
		}
	}
}

// superseded reports whether a load was cancelled (replaced, its screen left, or the program is quitting).
func superseded(ctx context.Context) bool { return errors.Is(ctx.Err(), context.Canceled) }

// load returns a command that runs fn under a context of the given kind and timeout.
func (m *Model) load(kind string, timeout time.Duration, fn func(ctx context.Context) tea.Msg) tea.Cmd {
	return m.loadVia(kind, timeout, nil, fn)
}

// loadLimited is load for work that is limited to cap(slots) at a time. The timeout starts once a slot is held, and
// a load that is cancelled while it waits for a slot gives it up without ever running.
func (m *Model) loadLimited(kind string, timeout time.Duration, slots chan struct{}, fn func(ctx context.Context) tea.Msg) tea.Cmd {
	return m.loadVia(kind, timeout, slots, fn)
}

func (m *Model) loadVia(kind string, timeout time.Duration, slots chan struct{}, fn func(ctx context.Context) tea.Msg) tea.Cmd {
	base, cancel := m.begin(kind)
	return func() tea.Msg {
		defer cancel()
		if slots != nil {
			select {
			case slots <- struct{}{}:
				defer func() { <-slots }()
			case <-base.Done():
				return nil
			}
		}
		ctx, stop := context.WithTimeout(base, timeout)
		defer stop()
		msg := fn(ctx)
		if superseded(base) {
			return nil
		}
		return msg
	}
}

// write returns a command that runs a change (queue a run, complete a PR, edit reviewers). It is independent of
// the root context: neither a reload nor leaving a screen nor quitting cancels it, because an aborted write
// leaves it unknown whether it was applied. Quitting waits for it instead.
func (m *Model) write(timeout time.Duration, fn func(ctx context.Context) tea.Msg) tea.Cmd {
	return func() tea.Msg {
		m.writes.Add(1)
		defer m.writes.Add(-1)
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		return fn(ctx)
	}
}

// quit stops every read and closes the Claude sessions. When writes are still running it waits for them
// (at most quitWait) before the program ends; quitting a second time ends it at once.
func (m *Model) quit() tea.Cmd {
	m.stopReads()
	for _, a := range m.sessions {
		a.sess.Close()
	}
	if m.writes.Load() == 0 || m.quitting {
		return tea.Quit
	}
	m.quitting = true
	m.working = "finishing the running change before quitting… (ctrl+c quits now)"
	writes, wait := &m.writes, quitWait
	return func() tea.Msg {
		for deadline := time.Now().Add(wait); writes.Load() > 0 && time.Now().Before(deadline); {
			time.Sleep(20 * time.Millisecond)
		}
		return writesDoneMsg{}
	}
}

// writeCounter is the number of writes that are running.
type writeCounter = atomic.Int32
