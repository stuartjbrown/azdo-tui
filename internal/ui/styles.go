// Package ui is the Bubble Tea front end: PR list, PR detail and the embedded agent screen.
package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

var (
	styleDim    = lipgloss.NewStyle().Faint(true)
	styleGreen  = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleRed    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleYellow = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleCyan   = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	styleBold   = lipgloss.NewStyle().Bold(true)
	styleSel    = lipgloss.NewStyle().Reverse(true)
)

// cell is a table cell: plain text plus the style applied when the row is not selected.
type cell struct {
	text  string
	style lipgloss.Style
}

// fit truncates or pads s to exactly w terminal columns.
func fit(s string, w int) string {
	if w <= 0 {
		return ""
	}
	if ansi.StringWidth(s) > w {
		s = ansi.Truncate(s, w, "…")
	}
	return s + strings.Repeat(" ", w-ansi.StringWidth(s))
}

func reviewCell(pr ado.PR) cell {
	c := pr.Counts()
	var parts []string
	add := func(glyph string, n int) {
		if n > 0 {
			parts = append(parts, fmt.Sprintf("%s%d", glyph, n))
		}
	}
	add("✔", c.Approved)
	add("~", c.Suggestions)
	add("!", c.Waiting)
	add("✖", c.Rejected)
	add("○", c.Pending)
	text := strings.Join(parts, " ")
	if text == "" {
		text = "–"
	}
	if pr.IsDraft {
		text = "DRAFT " + text
	}
	style := styleDim
	switch {
	case c.Rejected > 0:
		style = styleRed
	case c.Waiting > 0:
		style = styleYellow
	case c.Approved+c.Suggestions > 0:
		style = styleGreen
	}
	return cell{text, style}
}

func checkCell(pr ado.PR, d ado.Details, loaded bool) cell {
	if !loaded {
		return cell{"…", styleDim}
	}
	if d.Err != nil {
		return cell{"?", styleRed}
	}
	var c cell
	switch d.Checks() {
	case ado.CheckFailing:
		c = cell{"✖ fail", styleRed}
	case ado.CheckRunning:
		c = cell{"● run", styleYellow}
	case ado.CheckPassing:
		c = cell{"✔ pass", styleGreen}
	default:
		c = cell{"–", styleDim}
	}
	if pr.HasConflicts() {
		c.text += " ⚠"
		c.style = styleRed
	}
	return c
}

func commentCell(d ado.Details, loaded bool) cell {
	if !loaded || d.Err != nil {
		return cell{"…", styleDim}
	}
	active, total := d.CommentCounts()
	switch {
	case active > 0:
		return cell{fmt.Sprintf("%d/%d", active, total), styleRed}
	case total > 0:
		return cell{fmt.Sprintf("0/%d", total), styleDim}
	default:
		return cell{"–", styleDim}
	}
}

// age formats the time elapsed since t compactly (45m, 5h, 3d).
func age(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Hour:
		return fmt.Sprintf("%dm", max(int(d.Minutes()), 0))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

// voteText describes a reviewer vote.
func voteText(v int) (string, lipgloss.Style) {
	switch {
	case v >= ado.VoteApproved:
		return "✔ approved", styleGreen
	case v >= ado.VoteApprovedSuggestions:
		return "~ approved with suggestions", styleGreen
	case v <= ado.VoteRejected:
		return "✖ rejected", styleRed
	case v <= ado.VoteWaiting:
		return "! waiting for author", styleYellow
	default:
		return "○ no vote", styleDim
	}
}

// oneLine collapses s to its first non-empty line, truncated to w columns.
func oneLine(s string, w int) string {
	for _, line := range strings.Split(s, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			return ansi.Truncate(line, w, "…")
		}
	}
	return ""
}

// clampHeight keeps a rendered screen within h lines so the terminal never scrolls.
func clampHeight(view string, h int) string {
	lines := strings.Split(view, "\n")
	if len(lines) <= h {
		return view
	}
	return strings.Join(lines[:h], "\n")
}
