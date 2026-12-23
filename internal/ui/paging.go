package ui

import (
	"cmp"
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// The list tabs.
const (
	tabMine = iota
	tabReviewing
	tabCompleted
	numTabs
)

// prefetchRows is how close to the end of a tab's loaded PRs the cursor must get before the next page is fetched.
const prefetchRows = 10

// tabSpec describes what a tab lists and how it is loaded.
type tabSpec struct {
	name     string
	role     string // ado.RoleCreator or ado.RoleReviewer
	status   string // ADO pull request status
	pageSize int
	// history tabs list finished PRs: they load on first view, are not refreshed
	// periodically and cannot be acted on.
	history bool
	// checks tabs show the Checks and Comments columns and load their details eagerly;
	// other tabs load a PR's details only when it is opened or an action needs them.
	checks bool
	empty  string
}

var tabSpecs = [numTabs]tabSpec{
	{"Mine", ado.RoleCreator, "active", 100, false, true, "no open pull requests"},
	{"Reviewing", ado.RoleReviewer, "active", 100, false, false, "no open pull requests"},
	{"Completed", ado.RoleCreator, "completed", 50, true, false, "no completed pull requests"},
}

func tabQuery(tab, skip int) ado.ListQuery {
	s := tabSpecs[tab]
	return ado.ListQuery{Role: s.role, Status: s.status, Skip: skip, Top: s.pageSize}
}

// pager tracks the lazily loaded pages of one tab.
type pager struct {
	loaded bool  // the first page has arrived
	busy   bool  // a page is being fetched
	more   bool  // the server may have further pages
	skip   int   // PRs the server has returned so far
	gen    int   // bumped when the tab is reloaded, so pages from before are discarded
	err    error // the last page failed to load
}

// pageMsg carries one fetched page.
type pageMsg struct {
	tab, gen, skip int
	page           ado.Page
	err            error
}

// loadPage fetches the next page of a tab (the first when nothing is loaded yet).
func (m *Model) loadPage(tab int) tea.Cmd {
	p := &m.pages[tab]
	if p.busy || m.upn == "" {
		return nil
	}
	p.busy = true
	b, upn, gen, skip := m.cfg.Backend, m.upn, p.gen, p.skip
	return m.load(pageKind(tab), 90*time.Second, func(ctx context.Context) tea.Msg {
		page, err := b.List(ctx, upn, tabQuery(tab, skip))
		return pageMsg{tab: tab, gen: gen, skip: skip, page: page, err: err}
	})
}

// ensureTab loads a history tab the first time it is needed.
func (m *Model) ensureTab(tab int) tea.Cmd {
	if !tabSpecs[tab].history || m.pages[tab].loaded {
		return nil
	}
	return m.loadPage(tab)
}

// invalidate drops what is known about a tab's paging so it is loaded again
// from the first page; the PRs already shown stay until the new ones arrive.
// pageKind is the load kind of a tab's next-page request.
func pageKind(tab int) string { return fmt.Sprintf("page:%d", tab) }

func (m *Model) invalidate(tab int) {
	m.cancel(pageKind(tab)) // the page being fetched belongs to the old list
	m.pages[tab] = pager{gen: m.pages[tab].gen + 1}
}

// reloadHistory reloads the history tab, now if it is the one on screen.
func (m *Model) reloadHistory() tea.Cmd {
	m.invalidate(tabCompleted)
	return m.ensureTab(m.tab)
}

// maybeLoadMore fetches the next page when the cursor is near the end of the
// loaded PRs. A failed page is not retried automatically (r retries).
func (m *Model) maybeLoadMore() tea.Cmd {
	p := &m.pages[m.tab]
	if !p.loaded || !p.more || p.busy || p.err != nil {
		return nil
	}
	if len(m.visible())-m.cursor[m.tab] > prefetchRows {
		return nil
	}
	return m.loadPage(m.tab)
}

// withMore adds a next-page fetch, if one is due, to the result of a key.
func (m *Model) withMore(cmd tea.Cmd) tea.Cmd {
	return tea.Batch(cmd, m.maybeLoadMore())
}

func (m *Model) onPage(msg pageMsg) tea.Cmd {
	p := &m.pages[msg.tab]
	if msg.gen != p.gen {
		return nil // the tab was reloaded meanwhile
	}
	p.busy = false
	if msg.err != nil {
		p.err = msg.err
		return nil
	}
	m.applyPage(msg.tab, msg.skip, msg.page)
	if msg.tab == m.tab {
		return m.tabDetails(msg.tab)
	}
	return nil
}

// resetTab replaces a tab with a freshly loaded first page, discarding pages still in flight.
func (m *Model) resetTab(tab int, page ado.Page) {
	m.cancel(pageKind(tab))
	m.pages[tab].gen++
	m.applyPage(tab, 0, page)
}

// applyPage merges a page into a tab: the first page replaces what was shown,
// later pages are appended without duplicates.
func (m *Model) applyPage(tab, skip int, page ado.Page) {
	p := &m.pages[tab]
	p.err, p.loaded, p.busy, p.more = nil, true, false, page.More
	p.skip = skip + page.Raw
	selected := m.selectedID(tab)
	if skip == 0 {
		m.prs[tab] = nil
	}
	seen := make(map[int]bool, len(m.prs[tab]))
	for _, pr := range m.prs[tab] {
		seen[pr.ID] = true
	}
	for _, pr := range page.PRs {
		if !seen[pr.ID] {
			seen[pr.ID] = true
			m.prs[tab] = append(m.prs[tab], pr)
		}
	}
	m.sortTab(tab)
	m.restoreCursor(tab, selected)
}

// tabDetails loads check and comment details for a tab's PRs, only on tabs that show them.
func (m *Model) tabDetails(tab int) tea.Cmd {
	if !tabSpecs[tab].checks {
		return nil
	}
	return m.ensureDetails(m.prs[tab])
}

// selectedID is the id of the PR under a tab's cursor, or 0.
func (m *Model) selectedID(tab int) int {
	prs := m.tabVisible(tab)
	if c := m.cursor[tab]; c >= 0 && c < len(prs) {
		return prs[c].ID
	}
	return 0
}

// restoreCursor moves a tab's cursor back onto the PR with the given id, if it is still listed.
func (m *Model) restoreCursor(tab, id int) {
	if id == 0 {
		return
	}
	for i, pr := range m.tabVisible(tab) {
		if pr.ID == id {
			m.cursor[tab] = i
			return
		}
	}
}

// Sorting.

type sortKey int

const (
	sortDate sortKey = iota
	sortID
	sortRepo
	sortTitle
	sortAuthor
	numSortKeys
)

var sortNames = [numSortKeys]string{"date", "id", "repo", "title", "author"}

// sortState orders the loaded PRs. The zero value is the default: date, newest first.
type sortState struct {
	key sortKey
	asc bool
}

func (s sortState) label() string {
	if s.asc {
		return sortNames[s.key] + " ↑"
	}
	return sortNames[s.key] + " ↓"
}

// prDate is the date the "date" sort and the age column use: when a PR was closed on the history tab, else created.
func prDate(tab int, pr ado.PR) time.Time {
	if tabSpecs[tab].history && !pr.ClosedDate.IsZero() {
		return pr.ClosedDate
	}
	return pr.CreationDate
}

func (s sortState) compare(tab int, a, b ado.PR) int {
	text := func(x, y string) int { return cmp.Compare(strings.ToLower(x), strings.ToLower(y)) }
	switch s.key {
	case sortID:
		return cmp.Compare(a.ID, b.ID)
	case sortRepo:
		return text(a.Repository.Name, b.Repository.Name)
	case sortTitle:
		return text(a.Title, b.Title)
	case sortAuthor:
		return text(a.CreatedBy.DisplayName, b.CreatedBy.DisplayName)
	}
	return prDate(tab, a).Compare(prDate(tab, b))
}

func (s sortState) less(tab int, a, b ado.PR) bool {
	if c := s.compare(tab, a, b); c != 0 {
		return (c < 0) == s.asc
	}
	return false
}

func (m *Model) sortTab(tab int) {
	prs := m.prs[tab]
	sort.SliceStable(prs, func(i, j int) bool { return m.order.less(tab, prs[i], prs[j]) })
}

// resortAll applies the sort order to every tab, keeping each cursor on its PR.
func (m *Model) resortAll() {
	for tab := range m.prs {
		selected := m.selectedID(tab)
		m.sortTab(tab)
		m.restoreCursor(tab, selected)
	}
}

// cycleSort moves to the next sort key, in that key's natural direction.
func (m *Model) cycleSort() {
	m.order.key = (m.order.key + 1) % numSortKeys
	m.order.asc = m.order.key >= sortRepo // text sorts read A-Z; dates and ids newest first
	m.resortAll()
}

func (m *Model) flipSort() {
	m.order.asc = !m.order.asc
	m.resortAll()
}
