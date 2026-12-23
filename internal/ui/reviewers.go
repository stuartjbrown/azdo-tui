package ui

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

const minSearchLen = 2

// searchDelay is the pause in typing before the organization is searched (a variable so tests can shorten it).
var searchDelay = 300 * time.Millisecond

// reviewState is the reviewers screen: the list of reviewers, and the "add
// reviewer" prompt with its type-ahead suggestions.
type reviewState struct {
	cursor  int
	loading bool // the reviewers are being reloaded

	adding   bool
	required bool // the reviewer being added becomes a required one
	input    textinput.Model
	sel      int // highlighted suggestion

	remote    []ado.Person // organization search results
	seq       int          // bumped on every change of the input; only the newest search counts
	searching bool         // a search is in flight
	searchErr error
}

type (
	searchTickMsg struct{ seq int } // the typing pause after change number seq is over
	peopleMsg     struct {
		seq    int
		people []ado.Person
		err    error
	}
	reviewersMsg struct {
		id   int
		revs []ado.Reviewer
		err  error
	}
)

// reviewersPR is the PR whose reviewers are shown: the one opened on the detail screen.
func (m *Model) reviewersPR() (ado.PR, bool) { return m.findPR(m.detailID) }

func (m *Model) openReviewers() tea.Cmd {
	pr, ok := m.currentPR()
	if !ok || m.readOnly(pr) {
		return nil
	}
	ti := textinput.New()
	ti.Prompt = "  > "
	ti.Placeholder = "part of a name or email"
	ti.CharLimit = 120
	m.rv = &reviewState{input: ti}
	m.screen = screenReviewers
	return nil
}

func (m *Model) reviewersKey(k tea.KeyMsg) tea.Cmd {
	if m.rv.adding {
		return m.addKey(k)
	}
	pr, ok := m.reviewersPR()
	if !ok {
		m.screen = screenDetail
		return nil
	}
	switch k.String() {
	case "esc", "q", "backspace":
		m.cancel("reviewers", "people")
		m.screen = screenDetail
	case "ctrl+c":
		return m.quit()
	case "up", "k":
		m.rv.cursor--
	case "down", "j":
		m.rv.cursor++
	case "a":
		return m.startAdd(false)
	case "A":
		return m.startAdd(true)
	case "x":
		m.askRemoveReviewer(pr)
	case "t":
		m.askToggleReviewer(pr)
	case "r":
		return m.loadReviewers(pr)
	}
	m.rv.cursor = max(min(m.rv.cursor, len(pr.Reviewers)-1), 0)
	return nil
}

func (m *Model) startAdd(required bool) tea.Cmd {
	rv := m.rv
	rv.adding, rv.required = true, required
	rv.input.SetValue("")
	rv.sel, rv.remote, rv.searchErr = 0, nil, nil
	rv.seq++
	return rv.input.Focus()
}

func (m *Model) stopAdd() {
	m.rv.adding = false
	m.rv.input.Blur()
	m.rv.seq++
	m.rv.searching = false
	m.cancel("people") // a search still running is not wanted any more
}

func (m *Model) addKey(k tea.KeyMsg) tea.Cmd {
	rv := m.rv
	switch k.String() {
	case "esc":
		m.stopAdd()
		return nil
	case "ctrl+c":
		return m.quit()
	case "up", "ctrl+p":
		rv.sel--
	case "down", "ctrl+n":
		rv.sel++
	case "enter":
		m.confirmAdd()
		return nil
	default:
		before := rv.input.Value()
		var cmd tea.Cmd
		rv.input, cmd = rv.input.Update(k)
		if rv.input.Value() == before {
			return cmd
		}
		rv.sel = 0
		return tea.Batch(cmd, m.queryChanged())
	}
	rv.sel = max(min(rv.sel, len(m.suggestions())-1), 0)
	return nil
}

// queryChanged starts the typing-pause timer for the new input.
func (m *Model) queryChanged() tea.Cmd {
	rv := m.rv
	rv.seq++
	rv.searchErr = nil
	m.cancel("people") // the search for the previous text is not wanted any more
	rv.searching = false
	if utf8.RuneCountInString(strings.TrimSpace(rv.input.Value())) < minSearchLen {
		rv.remote = nil
	}
	seq := rv.seq
	return tea.Tick(searchDelay, func(time.Time) tea.Msg { return searchTickMsg{seq: seq} })
}

func (m *Model) onSearchTick(msg searchTickMsg) tea.Cmd {
	rv := m.rv
	if rv == nil || !rv.adding || msg.seq != rv.seq {
		return nil // typed on meanwhile
	}
	return m.searchPeople()
}

// searchPeople searches the organization for the current input.
func (m *Model) searchPeople() tea.Cmd {
	rv := m.rv
	query := strings.TrimSpace(rv.input.Value())
	pr, ok := m.reviewersPR()
	if !ok || utf8.RuneCountInString(query) < minSearchLen {
		return nil
	}
	rv.searching = true
	b, seq := m.cfg.Backend, rv.seq
	return m.load("people", 30*time.Second, func(ctx context.Context) tea.Msg {
		people, err := b.SearchPeople(ctx, pr, query)
		return peopleMsg{seq: seq, people: people, err: err}
	})
}

func (m *Model) onPeople(msg peopleMsg) tea.Cmd {
	rv := m.rv
	if rv == nil {
		return nil
	}
	if msg.seq != rv.seq {
		return nil // the input changed while this search ran
	}
	rv.searching = false
	rv.remote, rv.searchErr = msg.people, msg.err
	rv.sel = max(min(rv.sel, len(m.suggestions())-1), 0)
	return nil
}

// personKeys identify a person across sources: by id and by mail address.
func personKeys(p ado.Person) []string {
	var keys []string
	if p.ID != "" {
		keys = append(keys, "id:"+p.ID)
	}
	if p.Mail != "" {
		keys = append(keys, "mail:"+strings.ToLower(p.Mail))
	}
	if len(keys) == 0 {
		keys = append(keys, "name:"+strings.ToLower(p.Name))
	}
	return keys
}

func identityPerson(id ado.Identity, group bool) ado.Person {
	return ado.Person{Name: id.DisplayName, Mail: id.UniqueName, ID: id.ID, Group: group}
}

// knownPeople lists the people seen on the loaded PRs (authors and reviewers), by name.
func (m *Model) knownPeople() []ado.Person {
	seen := map[string]bool{}
	var out []ado.Person
	add := func(p ado.Person) {
		keys := personKeys(p)
		if p.Name == "" || seen[keys[0]] {
			return
		}
		for _, k := range keys {
			seen[k] = true
		}
		out = append(out, p)
	}
	for _, prs := range m.prs {
		for _, pr := range prs {
			add(identityPerson(pr.CreatedBy, false))
			for _, r := range pr.Reviewers {
				add(identityPerson(r.Identity, r.IsContainer))
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

func matchesQuery(p ado.Person, q string) bool {
	return strings.Contains(strings.ToLower(p.Name), q) || strings.Contains(strings.ToLower(p.Mail), q)
}

// suggestions are the people to choose from while adding a reviewer: those seen
// on your PRs that match the input (all of them while it is empty), then the
// organization search results. The PR's author and its reviewers are left out.
func (m *Model) suggestions() []ado.Person {
	pr, ok := m.reviewersPR()
	if !ok {
		return nil
	}
	taken := map[string]bool{}
	for _, k := range personKeys(identityPerson(pr.CreatedBy, false)) {
		taken[k] = true
	}
	for _, r := range pr.Reviewers {
		for _, k := range personKeys(identityPerson(r.Identity, r.IsContainer)) {
			taken[k] = true
		}
	}
	q := strings.ToLower(strings.TrimSpace(m.rv.input.Value()))
	var out []ado.Person
	add := func(p ado.Person) {
		keys := personKeys(p)
		for _, k := range keys {
			if taken[k] {
				return
			}
		}
		for _, k := range keys {
			taken[k] = true
		}
		out = append(out, p)
	}
	for _, p := range m.knownPeople() {
		if q == "" || matchesQuery(p, q) {
			add(p)
		}
	}
	for _, p := range m.rv.remote {
		add(p)
	}
	return out
}

// confirmAdd asks for confirmation to add the highlighted suggestion, or the text as typed when nothing matches.
func (m *Model) confirmAdd() {
	pr, ok := m.reviewersPR()
	if !ok || m.working != "" {
		return
	}
	var who ado.Person
	if s := m.suggestions(); len(s) > 0 {
		who = s[max(min(m.rv.sel, len(s)-1), 0)]
	} else if text := strings.TrimSpace(m.rv.input.Value()); text != "" {
		who = ado.Person{Name: text, Mail: text}
	} else {
		return
	}
	required := m.rv.required
	m.stopAdd()
	m.confirm = &confirmState{kind: confirmAddReviewer, pr: pr, person: who, required: required}
}

func (m *Model) askRemoveReviewer(pr ado.PR) {
	if m.working != "" || m.rv.cursor >= len(pr.Reviewers) {
		return
	}
	r := pr.Reviewers[m.rv.cursor]
	m.confirm = &confirmState{kind: confirmRemoveReviewer, pr: pr, person: identityPerson(r.Identity, r.IsContainer)}
}

func (m *Model) askToggleReviewer(pr ado.PR) {
	if m.working != "" || m.rv.cursor >= len(pr.Reviewers) {
		return
	}
	r := pr.Reviewers[m.rv.cursor]
	m.confirm = &confirmState{kind: confirmAddReviewer, pr: pr, person: identityPerson(r.Identity, r.IsContainer),
		required: !r.IsRequired, toggle: true}
}

func (m *Model) loadReviewers(pr ado.PR) tea.Cmd {
	m.rv.loading = true // also while one runs: the newer load replaces it
	b := m.cfg.Backend
	return m.load("reviewers", time.Minute, func(ctx context.Context) tea.Msg {
		revs, err := b.Reviewers(ctx, pr)
		return reviewersMsg{id: pr.ID, revs: revs, err: err}
	})
}

func (m *Model) onReviewersLoaded(msg reviewersMsg) {
	if m.rv != nil {
		m.rv.loading = false
	}
	if msg.err != nil {
		m.notice = fmt.Sprintf("could not load the reviewers of PR #%d: %s", msg.id, oneLine(msg.err.Error(), max(m.contentW()-40, 20)))
		return
	}
	m.setReviewers(msg.id, msg.revs)
}

// setReviewers replaces the reviewers of a PR wherever it is listed.
func (m *Model) setReviewers(id int, revs []ado.Reviewer) {
	for tab := range m.prs {
		for i := range m.prs[tab] {
			if m.prs[tab][i].ID == id {
				m.prs[tab][i].Reviewers = revs
			}
		}
	}
	if m.rv != nil {
		m.rv.cursor = max(min(m.rv.cursor, len(revs)-1), 0)
	}
	m.refreshDetailContent()
}

// onReviewerChanged reports a finished add/remove and shows the new reviewers.
func (m *Model) onReviewerChanged(msg actionMsg) {
	if msg.reloadErr != nil {
		m.notice = fmt.Sprintf("PR #%d: %s, but reloading the reviewers failed (r retries)", msg.id, msg.done)
		return
	}
	m.setReviewers(msg.id, msg.reviewers)
	m.notice = fmt.Sprintf("PR #%d: %s", msg.id, msg.done)
}

// View.

func (m *Model) viewReviewers() string {
	pr, ok := m.reviewersPR()
	title := styleBold.Render(fmt.Sprintf("Reviewers · PR #%d", pr.ID)) + " " + styleDim.Render(pr.Title)
	var right string
	if m.rv.searching || m.rv.loading {
		right = m.loadingMark()
	}
	switch {
	case !ok:
		return m.frame(title, right, []string{styleDim.Render("This pull request is no longer active.")})
	case m.rv.adding:
		return m.frame(title, right, m.addBody())
	}
	return m.frame(title, right, m.reviewerRows(pr))
}

func (m *Model) reviewerRows(pr ado.PR) []string {
	if len(pr.Reviewers) == 0 {
		return []string{styleDim.Render("  no reviewers — a adds an optional one, A a required one")}
	}
	rows := m.innerH()
	start := max(m.rv.cursor-rows+1, 0)
	var out []string
	for i := start; i < min(start+rows, len(pr.Reviewers)); i++ {
		out = append(out, m.reviewerRow(pr.Reviewers[i], i == m.rv.cursor))
	}
	return out
}

func (m *Model) reviewerRow(r ado.Reviewer, selected bool) string {
	text, style := voteText(r.Vote)
	name := r.DisplayName
	if r.IsContainer {
		name += " (group)"
	}
	marker := " "
	if r.IsRequired {
		marker = "★"
	}
	if selected {
		return styleSel.Render(fit(fmt.Sprintf(" %s %-28s %s", marker, text, name), m.contentW()))
	}
	if r.IsRequired {
		marker = styleYellow.Render(marker)
	}
	return fmt.Sprintf(" %s %s %s", marker, style.Render(fmt.Sprintf("%-28s", text)), name)
}

func (m *Model) addBody() []string {
	rv := m.rv
	kind := "optional"
	if rv.required {
		kind = "required"
	}
	body := []string{
		styleBold.Render("Add "+kind+" reviewer") + styleDim.Render(" — type part of a name or email"),
		rv.input.View(),
		"",
	}
	sug := m.suggestions()
	switch {
	case len(sug) == 0 && strings.TrimSpace(rv.input.Value()) == "":
		body = append(body, styleDim.Render("  nobody to suggest yet — type to search the organization"))
	case len(sug) == 0 && !rv.searching:
		body = append(body, styleDim.Render("  no match — enter adds the text as typed (an email works best)"))
	}
	rows := max(m.innerH()-5, 1)
	start := max(rv.sel-rows+1, 0)
	for i := start; i < min(start+rows, len(sug)); i++ {
		body = append(body, m.personRow(sug[i], i == rv.sel))
	}
	if rv.searchErr != nil {
		body = append(body, "", styleRed.Render("  search failed: "+oneLine(rv.searchErr.Error(), max(m.contentW()-20, 10))))
	}
	return body
}

func (m *Model) personRow(p ado.Person, selected bool) string {
	detail := p.Mail
	if p.Group {
		detail = strings.TrimSpace("group " + detail)
	}
	if selected {
		return styleSel.Render(fit(fmt.Sprintf("  %s  %s", p.Name, detail), m.contentW()))
	}
	return "  " + p.Name + "  " + styleDim.Render(detail)
}
