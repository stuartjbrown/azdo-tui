package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// assertFramed checks that the frame is a perfect rectangle: every line above
// the footer is exactly the terminal width and the whole view fits the height.
func assertFramed(t *testing.T, m *Model, what string) {
	t.Helper()
	lines := strings.Split(m.View(), "\n")
	if len(lines) > m.h {
		t.Errorf("%s: %d lines in a %d-row terminal", what, len(lines), m.h)
	}
	frame := len(lines) - m.footerLines()
	for i := 0; i < frame && i < len(lines); i++ {
		if w := ansi.StringWidth(lines[i]); w != m.w {
			t.Errorf("%s: line %d is %d columns, want %d: %q", what, i, w, m.w, ansi.Strip(lines[i]))
		}
	}
	first, last := ansi.Strip(lines[0]), ansi.Strip(lines[frame-1])
	if !strings.HasPrefix(first, "╭") || !strings.HasSuffix(first, "╮") || !strings.HasPrefix(last, "╰") || !strings.HasSuffix(last, "╯") {
		t.Errorf("%s: frame corners wrong:\n%s\n%s", what, first, last)
	}
}

func TestFramesAreRectanglesAtAnySize(t *testing.T) {
	for _, size := range [][2]int{{120, 30}, {80, 24}, {50, 14}, {200, 50}} {
		m := loaded(t, newBackend(), nil)
		m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		assertFramed(t, m, "list")
		press(m, "?")
		assertFramed(t, m, "list with expanded help")
		press(m, "?", "/", "s")
		assertFramed(t, m, "list while filtering")
		press(m, "esc", "enter")
		assertFramed(t, m, "detail")
		press(m, "m")
		assertFramed(t, m, "detail with confirmation")
		press(m, "n", "b")
		assertFramed(t, m, "build")
		press(m, "enter")
		assertFramed(t, m, "log")
	}
}

func TestTopEdgeWidthAndTruncation(t *testing.T) {
	for _, c := range []struct{ title, right string }{
		{"short", ""}, {"short", "right"}, {strings.Repeat("long title ", 20), "right side"}, {"t", strings.Repeat("r", 100)},
	} {
		if got := ansi.StringWidth(topEdge(c.title, c.right, 40)); got != 40 {
			t.Errorf("topEdge(%q, %q) is %d wide, want 40", c.title, c.right, got)
		}
	}
}

func TestHelpLineIgnoresTrailingKeyWithoutDescription(t *testing.T) {
	if got := ansi.Strip(helpLine("a", "alpha", "b")); got != "a alpha" {
		t.Fatalf("got %q", got)
	}
}

func TestConfirmBarIsFullWidth(t *testing.T) {
	m := toDetail(t, newBackend(), 0)
	press(m, "m")
	lines := strings.Split(m.View(), "\n")
	if w := ansi.StringWidth(lines[len(lines)-1]); w != m.w {
		t.Fatalf("confirm bar is %d columns, want %d", w, m.w)
	}
}

func TestPolicyLabels(t *testing.T) {
	for _, c := range []struct {
		name, status string
		build        int
		want         string
	}{
		{"Build", "approved", 5, "passed"},
		{"Build", "rejected", 5, "failed"},
		{"Build", "queued", 5, "queued"},
		{"Build", "running", 5, "running"},
		{"Build", "approved", 0, "passed"},
		{"CI pipeline", "rejected", 7, "failed"},
		{"Minimum number of reviewers", "approved", 0, "approved"},
		{"Minimum number of reviewers", "rejected", 0, "rejected"},
		{"Required reviewers", "queued", 0, "waiting for reviews"},
		{"Required reviewers", "running", 0, "running"},
		{"Comment requirements", "approved", 0, "all resolved"},
		{"Comment requirements", "rejected", 0, "unresolved comments"},
		{"Comment requirements", "queued", 0, "pending"},
		{"Comment requirements", "running", 0, "running"},
		{"Status", "approved", 0, "passed"},
		{"Status", "rejected", 0, "failed"},
		{"Status", "queued", 0, "pending"},
		{"Status", "running", 0, "running"},
		{"Whatever", "broken", 0, "error"},
		{"Build", "notApplicable", 5, "n/a"},
		{"Status", "somethingNew", 0, "somethingNew"},
	} {
		got := policyLabel(ado.Policy{Name: c.name, Status: c.status, BuildID: c.build})
		if got != c.want {
			t.Errorf("%s/%s: got %q, want %q", c.name, c.status, got, c.want)
		}
	}
}
