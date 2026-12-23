package ui

import (
	"fmt"
	"strings"
)

// viewDetail renders the scrollable PR detail inside a frame.
func (m *Model) viewDetail() string {
	title := styleDim.Render("pull request")
	if pr, ok := m.findPR(m.detailID); ok {
		title = styleTitle.Render(pr.Repository.Name)
	}
	right := styleDim.Render(fmt.Sprintf("%3.0f%%", m.vp.ScrollPercent()*100))
	if m.detailRefreshing() {
		right = m.loadingMark() + styleDim.Render(" · ") + right
	}
	return m.frame(title, right, strings.Split(m.vp.View(), "\n"))
}

// detailRefreshing reports whether anything shown on the detail screen is being (re)loaded:
// the PR's details or failed-build logs, or the whole list during a refresh.
func (m *Model) detailRefreshing() bool {
	return m.loading || m.detailsBusy[m.detailID] || m.logsBusy[m.detailID]
}

// viewAgent renders the embedded terminal between a title line and a footer.
// It is deliberately not framed so the terminal keeps every column.
func (m *Model) viewAgent() string {
	if _, ok := m.sessions[m.agentID]; !ok {
		return styleDim.Render("no agent session")
	}
	return strings.Join([]string{m.agentTitle(), m.sessions[m.agentID].sess.Render(), m.agentFooter()}, "\n")
}
