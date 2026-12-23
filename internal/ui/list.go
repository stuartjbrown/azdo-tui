package ui

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/lipgloss"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// column widths of the list; the title takes the remaining space.
const (
	colMarker   = 2
	colID       = 7
	colRepo     = 18
	colReviews  = 16
	colChecks   = 9
	colComments = 8
	colAge      = 6
	colGaps     = 7 // single-space gaps between the 8 columns
)

// tabsTitle renders the tab labels shown in the top edge of the frame.
func (m *Model) tabsTitle() string {
	parts := make([]string, 0, numTabs)
	for i, spec := range tabSpecs {
		more := ""
		if m.pages[i].more {
			more = "+"
		}
		label := fmt.Sprintf("%s (%d%s)", spec.name, len(m.prs[i]), more)
		if i == m.tab {
			parts = append(parts, styleTitle.Render(label))
		} else {
			parts = append(parts, styleDim.Render(label))
		}
	}
	return strings.Join(parts, styleBorder.Render(" │ "))
}

// statusRight renders user, loading progress and the active filter.
func (m *Model) statusRight() string {
	var parts []string
	if f := m.filter.Value(); f != "" && !m.filtering {
		parts = append(parts, styleCyan.Render("filter: "+f))
	}
	parts = append(parts, styleDim.Render("sort: "+m.order.label()))
	p := m.pages[m.tab]
	if p.err != nil && p.loaded {
		parts = append(parts, styleRed.Render("could not load more · r retries"))
	}
	if m.loading || p.busy || m.detailsLoading() > 0 { // also while a retry runs
		parts = append(parts, m.loadingMark())
	}
	if m.upn != "" {
		parts = append(parts, styleDim.Render(m.upn))
	}
	return strings.Join(parts, styleDim.Render(" · "))
}

func (m *Model) listHeader(titleW int) string {
	cols := []string{
		fit("", colMarker), fit("PR", colID), fit("Repo", colRepo), fit("Title", titleW), fit("Reviews", colReviews),
	}
	if tabSpecs[m.tab].checks {
		cols = append(cols, fit("Checks", colChecks), fit("Comments", colComments))
	}
	cols = append(cols, fit(m.ageHeader(), colAge))
	return styleBold.Render(strings.Join(cols, " "))
}

// titleWidth is what the title column gets: the width left after the other columns.
func (m *Model) titleWidth() int {
	fixed := colMarker + colID + colRepo + colReviews + colAge + colGaps - 2 // 6 columns, 5 gaps
	if tabSpecs[m.tab].checks {
		fixed += colChecks + colComments + 2 // the two columns and their gaps
	}
	return max(m.contentW()-fixed, 10)
}

// listBodyHeight is the number of PR rows that fit: the frame minus the column header and its rule.
func (m *Model) listBodyHeight() int { return max(m.innerH()-2, 1) }

func (m *Model) viewList() string {
	titleW := m.titleWidth()
	prs := m.visible()
	body := []string{m.listHeader(titleW), styleBorder.Render(strings.Repeat("─", m.contentW()))}

	rows := m.listBodyHeight()
	m.scrollTo(len(prs), rows)
	start := m.offset[m.tab]
	end := min(start+rows, len(prs))
	for i := start; i < end; i++ {
		body = append(body, m.row(prs[i], i == m.cursor[m.tab], titleW))
	}
	if len(prs) == 0 {
		body = append(body, m.emptyMessage())
	}
	return m.frame(m.tabsTitle(), m.statusRight(), body)
}

func (m *Model) emptyMessage() string {
	p := m.pages[m.tab]
	history := tabSpecs[m.tab].history
	err := p.err
	if err == nil && !history {
		err = m.err
	}
	switch {
	case p.busy || (m.loading && !(history && p.loaded)): // a history tab waits for the user lookup too
		return styleDim.Render("  loading pull requests…")
	case err != nil:
		return styleRed.Render("  error: " + oneLine(err.Error(), max(m.contentW()-9, 10)))
	case m.filter.Value() != "" && p.more:
		return styleDim.Render("  no loaded pull request matches the filter; scroll or press a key to load more")
	case m.filter.Value() != "":
		return styleDim.Render("  no pull requests match the filter")
	default:
		return styleDim.Render("  " + tabSpecs[m.tab].empty)
	}
}

// ageHeader names the age column: PRs on the history tab show when they were closed.
func (m *Model) ageHeader() string {
	if tabSpecs[m.tab].history {
		return "Closed"
	}
	return "Age"
}

// ageCell is how long ago the PR was created, or closed on the history tab.
func (m *Model) ageCell(pr ado.PR) cell {
	if t := prDate(m.tab, pr); !t.IsZero() {
		return cell{age(m.cfg.Now(), t), styleDim}
	}
	return cell{"–", styleDim}
}

// scrollTo keeps the cursor inside the visible window.
func (m *Model) scrollTo(total, rows int) {
	c := &m.cursor[m.tab]
	*c = max(min(*c, total-1), 0)
	off := &m.offset[m.tab]
	if *c < *off {
		*off = *c
	}
	if *c >= *off+rows {
		*off = *c - rows + 1
	}
	*off = max(min(*off, max(total-rows, 0)), 0)
}

func (m *Model) row(pr ado.PR, selected bool, titleW int) string {
	marker := cell{text: fit(m.agentMarker(pr.ID), 1) + autoCompleteMarker(pr), style: styleCyan}
	type sized struct {
		c cell
		w int
	}
	cells := []sized{
		{marker, colMarker},
		{cell{fmt.Sprintf("#%d", pr.ID), styleCyan}, colID},
		{cell{pr.Repository.Name, styleDim}, colRepo},
		{cell{pr.Title, lipgloss.NewStyle()}, titleW},
		{reviewCell(pr), colReviews},
	}
	if tabSpecs[m.tab].checks {
		d, loaded := m.details[pr.ID]
		cells = append(cells, sized{checkCell(pr, d, loaded), colChecks}, sized{commentCell(d, loaded), colComments})
	}
	cells = append(cells, sized{m.ageCell(pr), colAge})
	out := make([]string, len(cells))
	for i, c := range cells {
		text := fit(c.c.text, c.w)
		if !selected {
			text = c.c.style.Render(text)
		}
		out[i] = text
	}
	line := strings.Join(out, " ")
	if selected {
		return styleSel.Render(line)
	}
	return line
}

// agentMarker shows whether an agent session exists for the PR.
func (m *Model) agentMarker(id int) string {
	switch a, ok := m.sessions[id]; {
	case m.launching[id]:
		return "…"
	case !ok:
		return ""
	case a.sess.Running():
		return "◆"
	default:
		return "◇"
	}
}

// autoCompleteMarker shows whether the PR merges by itself once its policies pass.
func autoCompleteMarker(pr ado.PR) string {
	if pr.AutoComplete() {
		return "»"
	}
	return ""
}

// detailsLoading counts PRs whose details are being fetched.
func (m *Model) detailsLoading() int {
	n := 0
	for _, busy := range m.detailsBusy {
		if busy {
			n++
		}
	}
	return n
}
