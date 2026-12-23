package ui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// Pipelines view: every pipeline of the project with its latest run, and the
// runs of one pipeline. Starting a run lives in runform.go.

const (
	colPipeGlyph  = 2
	colPipeFolder = 18
	colPipeAge    = 8
	colPipeBranch = 22
	colPipeBy     = 18
	colPipeGaps   = 5

	prefetchRuns = 10 // fetch the next page of runs when the cursor is this close to the end
)

type pipeSortKey int

const (
	pipeSortLast pipeSortKey = iota
	pipeSortName
	pipeSortFolder
	numPipeSorts
)

var pipeSortNames = [numPipeSorts]string{"last run", "name", "folder"}

// pipeSort orders the pipelines. The zero value is the default: last run, newest first.
type pipeSort struct {
	key pipeSortKey
	asc bool
}

func (s pipeSort) label() string {
	if s.asc {
		return pipeSortNames[s.key] + " ↑"
	}
	return pipeSortNames[s.key] + " ↓"
}

// less orders a before b. Pipelines that never ran come last whatever the direction.
func (s pipeSort) less(a, b ado.Pipeline) bool {
	if s.key == pipeSortLast {
		if (a.Last == nil) != (b.Last == nil) {
			return a.Last != nil
		}
		if a.Last != nil && !a.Last.Queued.Equal(b.Last.Queued) {
			return a.Last.Queued.After(b.Last.Queued) != s.asc
		}
	} else {
		first, second := a.Name, b.Name
		if s.key == pipeSortFolder {
			first, second = a.Folder, b.Folder
		}
		if c := cmp.Compare(strings.ToLower(first), strings.ToLower(second)); c != 0 {
			return (c < 0) == s.asc
		}
	}
	if c := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
		return c < 0
	}
	return a.ID < b.ID
}

type pipeState struct {
	all       []ado.Pipeline
	loaded    bool
	loading   bool
	gen       int // bumped on every load: only the newest answer counts
	err       error
	sort      pipeSort
	filter    textinput.Model
	filtering bool
	cursor    int
	offset    int
}

type runsState struct {
	pipe   ado.Pipeline
	runs   []ado.Run
	more   bool
	busy   bool
	loaded bool
	err    error
	gen    int // bumped on reload: pages of an older generation are dropped
	cursor int
	offset int
}

type (
	pipelinesMsg struct {
		gen   int
		pipes []ado.Pipeline
		err   error
	}
	runsMsg struct {
		pipeID int
		gen    int
		first  bool
		page   ado.RunPage
		err    error
	}
)

// pipelinePR is the stand-in "PR" that carries a pipeline's project to the build screens.
func pipelinePR(p ado.Pipeline) ado.PR {
	var pr ado.PR
	pr.Repository.Project.Name = p.Project
	return pr
}

// projectHint is the project of the loaded PRs, for when none was configured.
func (m *Model) projectHint() string {
	for _, prs := range m.prs {
		for _, pr := range prs {
			if name := pr.Repository.Project.Name; name != "" {
				return name
			}
		}
	}
	return ""
}

func (m *Model) openPipelines() tea.Cmd {
	if m.pl == nil {
		ti := textinput.New()
		ti.Prompt = "/ "
		ti.Placeholder = "filter by name or folder"
		m.pl = &pipeState{filter: ti}
	}
	m.screen = screenPipelines
	if m.pl.loaded || m.pl.loading {
		return nil
	}
	return m.loadPipelines()
}

func (m *Model) loadPipelines() tea.Cmd {
	m.pl.loading = true
	m.pl.gen++
	b, hint, gen := m.cfg.Backend, m.projectHint(), m.pl.gen
	return m.load("pipelines", 3*time.Minute, func(ctx context.Context) tea.Msg {
		pipes, err := b.Pipelines(ctx, hint)
		return pipelinesMsg{gen: gen, pipes: pipes, err: err}
	})
}

func (m *Model) onPipelines(msg pipelinesMsg) {
	if m.pl == nil || msg.gen != m.pl.gen {
		return // superseded by a newer reload
	}
	m.pl.loading, m.pl.err = false, msg.err
	if msg.err == nil {
		m.pl.all, m.pl.loaded = msg.pipes, true
	}
}

// visiblePipelines are the pipelines matching the filter, in the chosen order.
func (m *Model) visiblePipelines() []ado.Pipeline {
	q := strings.ToLower(strings.TrimSpace(m.pl.filter.Value()))
	out := make([]ado.Pipeline, 0, len(m.pl.all))
	for _, p := range m.pl.all {
		if q == "" || strings.Contains(strings.ToLower(p.Name), q) || strings.Contains(strings.ToLower(p.Folder), q) {
			out = append(out, p)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return m.pl.sort.less(out[i], out[j]) })
	return out
}

func (m *Model) selectedPipeline() (ado.Pipeline, bool) {
	v := m.visiblePipelines()
	if m.pl.cursor < 0 || m.pl.cursor >= len(v) {
		return ado.Pipeline{}, false
	}
	return v[m.pl.cursor], true
}

func (m *Model) pipelineRows() int { return max(m.innerH()-2, 1) }

func (m *Model) pipelinesKey(k tea.KeyMsg) tea.Cmd {
	ps := m.pl
	if ps.filtering {
		return m.pipelineFilterKey(k)
	}
	rows := m.pipelineRows()
	switch k.String() {
	case "ctrl+c":
		return m.quit()
	case "esc", "q", "p", "backspace":
		if k.String() == "esc" && ps.filter.Value() != "" {
			ps.filter.SetValue("")
		} else {
			m.screen = screenList
		}
	case "up", "k":
		ps.cursor--
	case "down", "j":
		ps.cursor++
	case "pgup":
		ps.cursor -= rows
	case "pgdown":
		ps.cursor += rows
	case "home", "g":
		ps.cursor = 0
	case "end", "G":
		ps.cursor = len(m.visiblePipelines()) - 1
	case "enter":
		return m.openRuns()
	case "n":
		return m.openRunForm()
	case "o":
		return m.openPipelineInBrowser()
	case "r":
		return m.loadPipelines() // also while one is running: a slow or hung request can be replaced
	case "s":
		ps.sort.key = (ps.sort.key + 1) % numPipeSorts
		ps.sort.asc = ps.sort.key != pipeSortLast
	case "S":
		ps.sort.asc = !ps.sort.asc
	case "/":
		ps.filtering = true
		return ps.filter.Focus()
	case "?":
		m.showHelp = !m.showHelp
	}
	ps.cursor = max(min(ps.cursor, len(m.visiblePipelines())-1), 0)
	return nil
}

func (m *Model) pipelineFilterKey(k tea.KeyMsg) tea.Cmd {
	ps := m.pl
	switch k.String() {
	case "enter":
		ps.filtering = false
		ps.filter.Blur()
		return nil
	case "esc":
		ps.filtering = false
		ps.filter.Blur()
		ps.filter.SetValue("")
		return nil
	}
	var cmd tea.Cmd
	ps.filter, cmd = ps.filter.Update(k)
	ps.cursor = 0
	return cmd
}

// openPipelineInBrowser opens the pipeline's page, derived from the URL of its latest run.
func (m *Model) openPipelineInBrowser() tea.Cmd {
	p, ok := m.selectedPipeline()
	if !ok || m.cfg.Opener == nil {
		return nil
	}
	base, _, found := strings.Cut(p.LastURL(), "/_build/")
	if !found {
		m.notice = fmt.Sprintf("%s has no run to derive its web address from", p.Name)
		return nil
	}
	return m.open(fmt.Sprintf("%s/_build?definitionId=%d", base, p.ID))
}

func (m *Model) open(url string) tea.Cmd {
	opener := m.cfg.Opener
	return func() tea.Msg { return openedMsg{err: opener(url)} }
}

// View of the pipelines list.

func (m *Model) viewPipelines() string {
	ps := m.pl
	vis := m.visiblePipelines()
	nameW := max(m.contentW()-(colPipeGlyph+colPipeFolder+colPipeAge+colPipeBranch+colPipeBy+colPipeGaps), 10)
	head := styleBold.Render(strings.Join([]string{fit("", colPipeGlyph), fit("Pipeline", nameW), fit("Folder", colPipeFolder),
		fit("Last run", colPipeAge), fit("Branch", colPipeBranch), fit("By", colPipeBy)}, " "))
	body := []string{head, styleBorder.Render(strings.Repeat("─", m.contentW()))}

	rows := m.pipelineRows()
	ps.cursor = max(min(ps.cursor, len(vis)-1), 0)
	if ps.cursor < ps.offset {
		ps.offset = ps.cursor
	}
	if ps.cursor >= ps.offset+rows {
		ps.offset = ps.cursor - rows + 1
	}
	ps.offset = max(min(ps.offset, max(len(vis)-rows, 0)), 0)
	for i := ps.offset; i < min(ps.offset+rows, len(vis)); i++ {
		body = append(body, m.pipelineRow(vis[i], i == ps.cursor, nameW))
	}
	switch {
	case ps.err != nil:
		body = append(body, styleRed.Render("  could not load the pipelines: "+errLine(ps.err, max(m.contentW()-34, 10))+" · r retries"))
	case len(vis) == 0 && (ps.loading || !ps.loaded):
		body = append(body, styleDim.Render("  loading pipelines…"))
	case len(vis) == 0:
		body = append(body, styleDim.Render("  no pipelines match"))
	}
	title := styleTitle.Render(fmt.Sprintf("Pipelines (%d)", len(vis)))
	return m.frame(title, m.pipelinesRight(), body)
}

func (m *Model) pipelinesRight() string {
	ps := m.pl
	var parts []string
	if f := ps.filter.Value(); f != "" && !ps.filtering {
		parts = append(parts, styleCyan.Render("filter: "+f))
	}
	parts = append(parts, styleDim.Render("sort: "+ps.sort.label()))
	if ps.loading {
		parts = append(parts, m.loadingMark())
	}
	return strings.Join(parts, styleDim.Render(" · "))
}

// runGlyph is the status symbol of a run: running, queued or its result.
func runGlyph(r ado.Run) (string, lipgloss.Style) {
	rec := ado.TimelineRecord{State: "completed", Result: r.Result}
	switch r.Status {
	case "inProgress", "cancelling":
		rec.State = "inProgress"
	case "notStarted", "postponed":
		rec.State = "pending"
	}
	return resultGlyph(rec)
}

func (m *Model) pipelineRow(p ado.Pipeline, selected bool, nameW int) string {
	glyph, gStyle := "·", styleDim
	last, by, branch := cell{"–", styleDim}, cell{}, cell{}
	if p.Last != nil {
		glyph, gStyle = runGlyph(*p.Last)
		last = cell{age(m.cfg.Now(), p.Last.Queued), styleDim}
		by, branch = cell{p.Last.By, styleDim}, cell{ado.Branch(p.Last.Branch), styleDim}
	}
	name := cell{p.Name, lipgloss.NewStyle()}
	if p.Disabled {
		name = cell{p.Name + " (disabled)", styleDim}
	}
	cells := []struct {
		c cell
		w int
	}{{cell{glyph, gStyle}, colPipeGlyph}, {name, nameW}, {cell{p.Folder, styleDim}, colPipeFolder}, {last, colPipeAge},
		{branch, colPipeBranch}, {by, colPipeBy}}
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = fit(c.c.text, c.w)
		if !selected {
			out[i] = c.c.style.Render(out[i])
		}
	}
	line := strings.Join(out, " ")
	if selected {
		return styleSel.Render(line)
	}
	return line
}

// Runs of one pipeline.

func (m *Model) openRuns() tea.Cmd {
	p, ok := m.selectedPipeline()
	if !ok {
		return nil
	}
	return m.showRuns(p)
}

func (m *Model) showRuns(p ado.Pipeline) tea.Cmd {
	m.runs = &runsState{pipe: p}
	m.screen = screenRuns
	return m.loadRuns(true)
}

// loadRuns fetches the first page (first) or the one after the oldest run shown.
func (m *Model) loadRuns(first bool) tea.Cmd {
	rs := m.runs
	rs.busy = true
	var before time.Time
	if !first {
		before = rs.runs[len(rs.runs)-1].Queued
	}
	b, p, gen := m.cfg.Backend, rs.pipe, rs.gen
	return m.load("runs", 2*time.Minute, func(ctx context.Context) tea.Msg {
		page, err := b.Runs(ctx, p, before)
		return runsMsg{pipeID: p.ID, gen: gen, first: first, page: page, err: err}
	})
}

func (m *Model) onRuns(msg runsMsg) tea.Cmd {
	rs := m.runs
	if rs == nil || rs.pipe.ID != msg.pipeID || rs.gen != msg.gen {
		return nil // the screen was left or reloaded meanwhile
	}
	rs.busy, rs.err = false, msg.err
	if msg.err != nil {
		return nil
	}
	if msg.first {
		rs.runs = nil
	}
	seen := make(map[int]bool, len(rs.runs))
	for _, r := range rs.runs {
		seen[r.ID] = true
	}
	added := 0
	for _, r := range msg.page.Runs {
		if !seen[r.ID] {
			rs.runs = append(rs.runs, r)
			added++
		}
	}
	rs.loaded = true
	rs.more = msg.page.More && added > 0 // a page of only known runs would repeat forever
	return m.maybeLoadMoreRuns()
}

func (m *Model) maybeLoadMoreRuns() tea.Cmd {
	rs := m.runs
	if !rs.more || rs.busy || rs.err != nil || rs.cursor < len(rs.runs)-prefetchRuns {
		return nil
	}
	return m.loadRuns(false)
}

func (m *Model) runRows() int { return max(m.innerH()-2, 1) }

func (m *Model) runsKey(k tea.KeyMsg) tea.Cmd {
	rs := m.runs
	rows := m.runRows()
	switch k.String() {
	case "ctrl+c":
		return m.quit()
	case "esc", "q", "backspace":
		m.cancel("runs")
		m.screen = screenPipelines
	case "up", "k":
		rs.cursor--
	case "down", "j":
		rs.cursor++
	case "pgup":
		rs.cursor -= rows
	case "pgdown":
		rs.cursor += rows
	case "home", "g":
		rs.cursor = 0
	case "end", "G":
		rs.cursor = len(rs.runs) - 1
	case "enter":
		return m.openRunBuild()
	case "n":
		return m.openRunFormFor(rs.pipe, screenRuns)
	case "o":
		return m.openRunInBrowser()
	case "r":
		rs.gen++
		rs.err, rs.more = nil, false
		return m.loadRuns(true)
	}
	rs.cursor = max(min(rs.cursor, len(rs.runs)-1), 0)
	return m.maybeLoadMoreRuns()
}

func (m *Model) selectedRun() (ado.Run, bool) {
	rs := m.runs
	if rs.cursor < 0 || rs.cursor >= len(rs.runs) {
		return ado.Run{}, false
	}
	return rs.runs[rs.cursor], true
}

// openRunBuild shows the selected run on the build screen.
func (m *Model) openRunBuild() tea.Cmd {
	r, ok := m.selectedRun()
	if !ok {
		return nil
	}
	return m.showRunBuild(m.runs.pipe, r)
}

func (m *Model) showRunBuild(p ado.Pipeline, r ado.Run) tea.Cmd {
	m.bs = &buildState{pr: pipelinePR(p), id: r.ID, back: screenRuns, url: r.URL, logVP: viewport.New(m.contentW(), m.innerH())}
	m.screen = screenBuild
	return m.loadBuild()
}

func (m *Model) openRunInBrowser() tea.Cmd {
	r, ok := m.selectedRun()
	if !ok || m.cfg.Opener == nil {
		return nil
	}
	if r.URL == "" {
		m.notice = fmt.Sprintf("run %s has no web address", r.Number)
		return nil
	}
	return m.open(r.URL)
}

func (m *Model) viewRuns() string {
	rs := m.runs
	numW, reasonW, byW, ageW, durW := 14, 14, 18, 6, 8
	branchW := max(m.contentW()-(colPipeGlyph+numW+reasonW+byW+ageW+durW+6), 10)
	head := styleBold.Render(strings.Join([]string{fit("", colPipeGlyph), fit("Run", numW), fit("Branch", branchW), fit("Reason", reasonW),
		fit("By", byW), fit("Queued", ageW), fit("Took", durW)}, " "))
	body := []string{head, styleBorder.Render(strings.Repeat("─", m.contentW()))}

	rows := m.runRows()
	rs.cursor = max(min(rs.cursor, len(rs.runs)-1), 0)
	if rs.cursor < rs.offset {
		rs.offset = rs.cursor
	}
	if rs.cursor >= rs.offset+rows {
		rs.offset = rs.cursor - rows + 1
	}
	rs.offset = max(min(rs.offset, max(len(rs.runs)-rows, 0)), 0)
	for i := rs.offset; i < min(rs.offset+rows, len(rs.runs)); i++ {
		body = append(body, m.runRow(rs.runs[i], i == rs.cursor, [...]int{numW, branchW, reasonW, byW, ageW, durW}))
	}
	switch {
	case rs.err != nil:
		body = append(body, styleRed.Render("  could not load runs: "+errLine(rs.err, max(m.contentW()-30, 10))+" · r retries"))
	case !rs.loaded:
		body = append(body, styleDim.Render("  loading runs…"))
	case len(rs.runs) == 0:
		body = append(body, styleDim.Render("  this pipeline has no runs yet — n starts one"))
	}
	more := ""
	if rs.more {
		more = "+"
	}
	title := styleTitle.Render(fmt.Sprintf("Runs of %s (%d%s)", rs.pipe.Name, len(rs.runs), more))
	right := ""
	if rs.busy {
		right = m.loadingMark()
	}
	return m.frame(title, right, body)
}

func (m *Model) runRow(r ado.Run, selected bool, w [6]int) string {
	glyph, gStyle := runGlyph(r)
	took := ""
	if !r.Started.IsZero() && !r.Finished.IsZero() {
		took = fmtDuration(r.Finished.Sub(r.Started))
	}
	cells := []struct {
		c cell
		w int
	}{{cell{glyph, gStyle}, colPipeGlyph}, {cell{r.Number, styleCyan}, w[0]}, {cell{ado.Branch(r.Branch), lipgloss.NewStyle()}, w[1]},
		{cell{r.Reason, styleDim}, w[2]}, {cell{r.By, styleDim}, w[3]}, {cell{age(m.cfg.Now(), r.Queued), styleDim}, w[4]}, {cell{took, styleDim}, w[5]}}
	out := make([]string, len(cells))
	for i, c := range cells {
		out[i] = fit(c.c.text, c.w)
		if !selected {
			out[i] = c.c.style.Render(out[i])
		}
	}
	line := strings.Join(out, " ")
	if selected {
		return styleSel.Render(line)
	}
	return line
}

// errLine is the cause of an error on one line. For a failed az command that is the last line az printed
// (its stderr ends with the actual error, after any traceback), not the command line.
func errLine(err error, w int) string {
	var ce *ado.CommandError
	if errors.As(err, &ce) {
		lines := strings.Split(strings.TrimSpace(ce.Stderr), "\n")
		if last := strings.TrimSpace(lines[len(lines)-1]); last != "" {
			return oneLine(last, w)
		}
	}
	return oneLine(err.Error(), w)
}
