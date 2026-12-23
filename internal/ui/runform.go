package ui

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// The run form: branch, parameters and stages of a pipeline run. The pipeline is
// previewed (nothing is queued) to learn its parameters and stages, again whenever
// the branch or a parameter changes, because both can change the expanded pipeline.

const maxBranchHints = 5

// previewDelay is the typing pause before the preview is refreshed (a variable so tests can shorten it).
var previewDelay = 500 * time.Millisecond

type formRowKind int

const (
	rowBranch formRowKind = iota
	rowParam
	rowStage
	rowRun
)

type formRow struct {
	kind formRowKind
	idx  int // index into form.Params / form.Stages
}

type runFormState struct {
	pipe ado.Pipeline
	back screen

	form            *ado.RunForm
	loading         bool // a preview is due or running
	branchesLoading bool // the branch suggestions are being fetched
	err             error
	branches        []string

	branch textinput.Model
	vals   map[string]string
	inputs map[string]*textinput.Model
	skip   map[string]bool

	cursor int
	hint   int // highlighted branch suggestion
	seq    int // bumped on every change: only the newest preview counts
}

type (
	formTickMsg struct{ seq int }
	formMsg     struct {
		seq    int
		pipeID int
		form   ado.RunForm
		err    error
	}
	branchesMsg struct {
		pipeID int
		names  []string
	}
)

func (m *Model) openRunForm() tea.Cmd {
	p, ok := m.selectedPipeline()
	if !ok {
		return nil
	}
	return m.openRunFormFor(p, screenPipelines)
}

func (m *Model) openRunFormFor(p ado.Pipeline, back screen) tea.Cmd {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "default branch"
	ti.CharLimit = 200
	m.rf = &runFormState{pipe: p, back: back, branch: ti, vals: map[string]string{}, inputs: map[string]*textinput.Model{},
		skip: map[string]bool{}, loading: true, seq: 1}
	m.screen = screenRunForm
	return tea.Batch(m.rf.branch.Focus(), m.fetchForm())
}

// fetchForm previews the run for the current branch and the changed parameters.
func (m *Model) fetchForm() tea.Cmd {
	rf := m.rf
	rf.loading = true
	b, p, seq := m.cfg.Backend, rf.pipe, rf.seq
	branch, params := strings.TrimSpace(rf.branch.Value()), rf.changed()
	return m.load("form", 2*time.Minute, func(ctx context.Context) tea.Msg {
		form, err := b.RunForm(ctx, p, branch, params)
		return formMsg{seq: seq, pipeID: p.ID, form: form, err: err}
	})
}

// changed are the parameter values that differ from their defaults.
func (rf *runFormState) changed() map[string]string {
	if rf.form == nil {
		return nil
	}
	out := map[string]string{}
	for _, p := range rf.form.Params {
		if v, ok := rf.vals[p.Name]; ok && p.Editable() && v != p.Default {
			out[p.Name] = v
		}
	}
	return out
}

// touched is called after every change of the branch or a parameter: the preview is refreshed after a pause.
func (m *Model) touched() tea.Cmd {
	rf := m.rf
	rf.seq++
	rf.loading = true
	rf.hint = 0
	m.cancel("form") // the preview of the old values is not wanted any more
	seq := rf.seq
	return tea.Tick(previewDelay, func(time.Time) tea.Msg { return formTickMsg{seq: seq} })
}

func (m *Model) onFormTick(msg formTickMsg) tea.Cmd {
	if m.rf == nil || msg.seq != m.rf.seq {
		return nil
	}
	return m.fetchForm()
}

func (m *Model) onForm(msg formMsg) tea.Cmd {
	rf := m.rf
	if rf == nil || rf.pipe.ID != msg.pipeID || rf.seq != msg.seq {
		return nil // changed again meanwhile
	}
	rf.loading, rf.err = false, msg.err
	if msg.err != nil {
		return nil
	}
	first := rf.form == nil
	form := msg.form
	rf.form = &form
	rf.syncValues()
	rf.cursor = max(min(rf.cursor, len(rf.rows())-1), 0)
	if !first {
		return nil
	}
	rf.branch.SetValue(form.DefaultBranch)
	rf.branch.CursorEnd()
	rf.branchesLoading = true
	b, project, repo, id := m.cfg.Backend, rf.pipe.Project, form.RepoID, rf.pipe.ID
	return m.load("branches", time.Minute, func(ctx context.Context) tea.Msg {
		names, err := b.Branches(ctx, project, repo)
		if err != nil {
			names = nil // suggestions are a convenience: typing a branch still works
		}
		return branchesMsg{pipeID: id, names: names}
	})
}

func (m *Model) onBranches(msg branchesMsg) {
	if m.rf != nil && m.rf.pipe.ID == msg.pipeID {
		m.rf.branchesLoading = false
		m.rf.branches = msg.names
	}
}

// syncValues keeps typed values for parameters that still exist and starts new ones at their default.
func (rf *runFormState) syncValues() {
	vals, inputs := map[string]string{}, map[string]*textinput.Model{}
	for _, p := range rf.form.Params {
		v, ok := rf.vals[p.Name]
		if !ok {
			v = p.Default
		}
		vals[p.Name] = v
		if in := rf.inputs[p.Name]; in != nil {
			inputs[p.Name] = in
		} else {
			ti := textinput.New()
			ti.Prompt = ""
			ti.CharLimit = 500
			ti.SetValue(v)
			inputs[p.Name] = &ti
		}
	}
	skip := map[string]bool{}
	for _, s := range rf.form.Stages {
		if rf.skip[s.Name] {
			skip[s.Name] = true
		}
	}
	rf.vals, rf.inputs, rf.skip = vals, inputs, skip
}

func (rf *runFormState) rows() []formRow {
	rows := []formRow{{kind: rowBranch}}
	if rf.form != nil {
		for i := range rf.form.Params {
			rows = append(rows, formRow{kind: rowParam, idx: i})
		}
		for i := range rf.form.Stages {
			rows = append(rows, formRow{kind: rowStage, idx: i})
		}
	}
	return append(rows, formRow{kind: rowRun})
}

func (rf *runFormState) current() formRow {
	rows := rf.rows()
	return rows[max(min(rf.cursor, len(rows)-1), 0)]
}

// hints are the branches matching the input, best first (prefix matches before substrings).
func (rf *runFormState) hints() []string {
	q := strings.ToLower(strings.TrimSpace(rf.branch.Value()))
	var prefix, inner []string
	for _, b := range rf.branches {
		lower := strings.ToLower(b)
		switch {
		case lower == q:
		case strings.HasPrefix(lower, q):
			prefix = append(prefix, b)
		case strings.Contains(lower, q):
			inner = append(inner, b)
		}
	}
	sort.Strings(prefix)
	sort.Strings(inner)
	all := append(prefix, inner...)
	return all[:min(len(all), maxBranchHints)]
}

func (m *Model) runFormKey(k tea.KeyMsg) tea.Cmd {
	rf := m.rf
	switch k.String() {
	case "ctrl+c":
		return m.quit()
	case "esc":
		m.cancel("form", "branches")
		m.screen = rf.back
		return nil
	case "ctrl+s":
		m.askRun()
		return nil
	case "ctrl+r":
		rf.seq++
		return m.fetchForm()
	case "tab", "down":
		return m.moveRow(1)
	case "shift+tab", "up":
		return m.moveRow(-1)
	}
	row := rf.current()
	switch row.kind {
	case rowBranch:
		return m.branchKey(k)
	case rowParam:
		return m.paramKey(k, rf.form.Params[row.idx])
	case rowStage:
		m.stageKey(k, rf.form.Stages[row.idx])
	default:
		if k.String() == "enter" {
			m.askRun()
		}
	}
	return nil
}

func (m *Model) moveRow(d int) tea.Cmd {
	rf := m.rf
	rf.cursor = max(min(rf.cursor+d, len(rf.rows())-1), 0)
	rf.hint = 0
	rf.branch.Blur()
	for _, in := range rf.inputs {
		in.Blur()
	}
	switch row := rf.current(); row.kind {
	case rowBranch:
		return rf.branch.Focus()
	case rowParam:
		if p := rf.form.Params[row.idx]; p.Editable() && p.Type != "boolean" && len(p.Values) == 0 {
			return rf.inputs[p.Name].Focus()
		}
	}
	return nil
}

func (m *Model) branchKey(k tea.KeyMsg) tea.Cmd {
	rf := m.rf
	hints := rf.hints()
	switch k.String() {
	case "ctrl+n":
		rf.hint = max(min(rf.hint+1, len(hints)-1), 0)
		return nil
	case "ctrl+p":
		rf.hint = max(rf.hint-1, 0)
		return nil
	case "enter":
		if rf.hint < len(hints) {
			rf.branch.SetValue(hints[rf.hint])
			rf.branch.CursorEnd()
			return tea.Batch(m.touched(), m.moveRow(1))
		}
		return m.moveRow(1)
	}
	before := rf.branch.Value()
	var cmd tea.Cmd
	rf.branch, cmd = rf.branch.Update(k)
	if rf.branch.Value() == before {
		return cmd
	}
	return tea.Batch(cmd, m.touched())
}

func (m *Model) paramKey(k tea.KeyMsg, p ado.Param) tea.Cmd {
	rf := m.rf
	switch {
	case !p.Editable():
		return nil
	case len(p.Values) > 0:
		return m.cycle(p, p.Values, k)
	case p.Type == "boolean":
		return m.cycle(p, []string{"false", "true"}, k)
	}
	in := rf.inputs[p.Name]
	before := in.Value()
	var cmd tea.Cmd
	*in, cmd = in.Update(k)
	if in.Value() == before {
		return cmd
	}
	rf.vals[p.Name] = in.Value()
	return tea.Batch(cmd, m.touched())
}

// cycle moves a parameter through its choices with space, enter or the arrow keys.
func (m *Model) cycle(p ado.Param, choices []string, k tea.KeyMsg) tea.Cmd {
	rf := m.rf
	step := 0
	switch k.String() {
	case " ", "enter", "right", "l":
		step = 1
	case "left", "h":
		step = -1
	default:
		return nil
	}
	at := 0
	for i, c := range choices {
		if strings.EqualFold(c, rf.vals[p.Name]) {
			at = i
		}
	}
	rf.vals[p.Name] = choices[(at+step+len(choices))%len(choices)]
	return m.touched()
}

func (m *Model) stageKey(k tea.KeyMsg, s ado.Stage) {
	rf := m.rf
	if key := k.String(); key != " " && key != "enter" {
		return
	}
	if rf.skip[s.Name] {
		delete(rf.skip, s.Name)
		return
	}
	if len(rf.skip)+1 >= len(rf.form.Stages) {
		m.notice = "at least one stage has to run"
		return
	}
	rf.skip[s.Name] = true
}

// skipped are the unchecked stages, in pipeline order.
func (rf *runFormState) skipped() []string {
	var out []string
	for _, s := range rf.form.Stages {
		if rf.skip[s.Name] {
			out = append(out, s.Name)
		}
	}
	return out
}

// askRun validates the form and asks for confirmation.
func (m *Model) askRun() {
	rf := m.rf
	switch {
	case m.working != "":
		return
	case rf.form == nil:
		m.notice = "the pipeline's parameters are still loading"
		return
	}
	for _, p := range rf.form.Params {
		if _, err := strconv.ParseFloat(strings.TrimSpace(rf.vals[p.Name]), 64); p.Type == "number" && err != nil {
			m.notice = fmt.Sprintf("parameter %s has to be a number", p.Name)
			return
		}
	}
	branch := strings.TrimSpace(rf.branch.Value())
	if branch == "" {
		branch = rf.form.DefaultBranch
	}
	m.confirm = &confirmState{kind: confirmRunPipeline, pipe: rf.pipe, branch: branch, params: rf.changed(), skip: rf.skipped()}
}

func (c *confirmState) runText() string {
	text := fmt.Sprintf("Run %s on %s", c.pipe.Name, c.branch)
	var extras []string
	if n := len(c.params); n > 0 {
		extras = append(extras, fmt.Sprintf("%d parameter(s) changed", n))
	}
	if len(c.skip) > 0 {
		extras = append(extras, "skipping "+strings.Join(c.skip, ", "))
	}
	if len(extras) > 0 {
		text += " (" + strings.Join(extras, ", ") + ")"
	}
	return text + "?  y confirm · n cancel"
}

// onRunQueued shows the run that was just started on the build screen.
func (m *Model) onRunQueued(pipe ado.Pipeline, run ado.Run) tea.Cmd {
	m.notice = fmt.Sprintf("started run %s of %s", run.Number, pipe.Name)
	return tea.Batch(m.showRuns(pipe), m.showRunBuild(pipe, run))
}

// View.

func (m *Model) viewRunForm() string {
	rf := m.rf
	title := styleBold.Render("Run "+rf.pipe.Name) + styleDim.Render(" · parameters")
	right := ""
	switch {
	case rf.loading || rf.branchesLoading:
		right = m.loadingMark()
	case rf.err != nil:
		right = styleRed.Render("preview failed")
	}
	lines, sel := m.formLines()
	rows := m.innerH()
	start := max(min(sel-rows/2, len(lines)-rows), 0)
	end := min(start+rows, len(lines))
	return m.frame(title, right, lines[start:end])
}

// formLines renders the form and returns the index of the line holding the cursor.
func (m *Model) formLines() ([]string, int) {
	rf := m.rf
	const labelW = 34
	var lines []string
	sel := 0
	focus := rf.current()
	row := func(r formRow, label, value string) {
		mark := "  "
		if r == focus {
			sel = len(lines)
			mark = styleCyan.Render("▸ ")
		}
		lines = append(lines, mark+fit(label, labelW)+" "+value)
	}
	row(formRow{kind: rowBranch}, "Branch", m.branchValue(focus.kind == rowBranch))
	if focus.kind == rowBranch {
		for i, h := range rf.hints() {
			text := "    " + fit(h, labelW+1)
			if i == rf.hint {
				text = styleSel.Render(text)
			}
			lines = append(lines, text)
		}
	}
	if rf.err != nil {
		lines = append(lines, styleRed.Render("  preview failed: "+oneLine(rf.err.Error(), max(m.contentW()-20, 10))))
	}
	switch {
	case rf.form == nil && rf.err != nil:
		lines = append(lines, "", styleRed.Render("  could not load the parameters and stages · ctrl+r retries"))
	case rf.form == nil:
		lines = append(lines, "", styleDim.Render("  loading the pipeline's parameters and stages…"))
	default:
		lines = append(lines, "", styleBold.Render("Parameters"))
		if len(rf.form.Params) == 0 {
			lines = append(lines, styleDim.Render("  (the pipeline declares none)"))
		}
		for i, p := range rf.form.Params {
			r := formRow{kind: rowParam, idx: i}
			row(r, p.Label, m.paramValue(p, r == focus))
		}
		lines = append(lines, "", styleBold.Render("Stages"))
		if len(rf.form.Stages) == 0 {
			lines = append(lines, styleDim.Render("  (no stages: the pipeline runs as a whole)"))
		}
		for i, s := range rf.form.Stages {
			box := "[x]"
			if rf.skip[s.Name] {
				box = "[ ]"
			}
			row(formRow{kind: rowStage, idx: i}, box+" "+s.Label, "")
		}
	}
	lines = append(lines, "")
	run := "[ Run ]"
	if focus.kind == rowRun {
		run = styleSel.Render(run)
	}
	row(formRow{kind: rowRun}, run, styleDim.Render("ctrl+s anywhere"))
	return lines, sel
}

func (m *Model) branchValue(focused bool) string {
	if focused {
		return m.rf.branch.View()
	}
	if v := m.rf.branch.Value(); v != "" {
		return v
	}
	return styleDim.Render("default branch")
}

func (m *Model) paramValue(p ado.Param, focused bool) string {
	rf := m.rf
	v := rf.vals[p.Name]
	switch {
	case !p.Editable():
		return styleDim.Render(oneLine(p.Default, 24) + "  (" + p.Type + " — edit in the browser)")
	case len(p.Values) > 0 || p.Type == "boolean":
		return "◂ " + v + " ▸" + changedMark(v, p.Default)
	case focused:
		return rf.inputs[p.Name].View() + changedMark(v, p.Default)
	}
	return v + changedMark(v, p.Default)
}

func changedMark(v, def string) string {
	if v == def {
		return ""
	}
	return styleYellow.Render("  (default: " + def + ")")
}
