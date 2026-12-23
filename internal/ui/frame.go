package ui

import (
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

var (
	styleBorder = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	styleTitle  = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	styleKey    = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true)
	// styleConfirm makes a pending confirmation impossible to miss.
	styleConfirm = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("0")).Background(lipgloss.Color("3"))
)

// contentW is the usable width inside a frame (border and one space of padding on each side).
func (m *Model) contentW() int { return max(m.w-4, 10) }

func (m *Model) footerLines() int { return strings.Count(m.footer(), "\n") + 1 }

// innerH is the number of body rows inside a frame: the terminal minus the two
// border rows and the footer.
func (m *Model) innerH() int { return max(m.h-2-m.footerLines(), 3) }

// frame draws body inside a rounded border whose top edge carries title (left)
// and right, followed by the footer.
func (m *Model) frame(title, right string, body []string) string {
	w := max(m.w, 12)
	rows := m.innerH()
	side := styleBorder.Render("│")
	var b strings.Builder
	b.WriteString(topEdge(title, right, w))
	b.WriteByte('\n')
	for i := 0; i < rows; i++ {
		line := ""
		if i < len(body) {
			line = body[i]
		}
		b.WriteString(side + " " + fit(line, w-4) + " " + side + "\n")
	}
	b.WriteString(styleBorder.Render("╰"+strings.Repeat("─", w-2)+"╯") + "\n")
	b.WriteString(m.footer())
	return b.String()
}

// topEdge renders ╭─ title ──────── right ─╮ exactly w columns wide. When both
// do not fit, the right side keeps at most half and the title gets the rest.
func topEdge(title, right string, w int) string {
	left := " " + title + " "
	r := ""
	if right != "" {
		r = " " + right + " "
	}
	budget := w - 4
	if ansi.StringWidth(left)+ansi.StringWidth(r) > budget {
		if maxR := budget / 2; ansi.StringWidth(r) > maxR {
			r = ansi.Truncate(r, maxR, "…")
		}
		if ansi.StringWidth(left)+ansi.StringWidth(r) > budget {
			left = ansi.Truncate(left, max(budget-ansi.StringWidth(r), 3), "…")
		}
	}
	free := max(budget-ansi.StringWidth(left)-ansi.StringWidth(r), 0)
	return styleBorder.Render("╭─") + left + styleBorder.Render(strings.Repeat("─", free)) + r + styleBorder.Render("─╮")
}

// loadingMark is the frame-corner indicator every view shows while any part of it is loading.
func (m *Model) loadingMark() string { return m.spin.View() + styleDim.Render(" loading") }

// helpLine renders "key desc" pairs with highlighted keys.
func helpLine(pairs ...string) string {
	parts := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		parts = append(parts, styleKey.Render(pairs[i])+" "+styleDim.Render(pairs[i+1]))
	}
	return strings.Join(parts, styleDim.Render(" · "))
}
