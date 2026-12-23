package ui

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// buildIssueLines is how many error/warning messages the build screen shows for the selected step.
const buildIssueLines = 5

type buildState struct {
	back    screen // where esc returns to: the PR detail or the runs screen
	url     string // web address of a pipeline run (PR builds derive theirs from the repository)
	pr      ado.PR
	id      int
	info    *ado.Build
	tree    []ado.TimelineRecord
	loading bool
	err     error
	cursor  int
	offset  int
	tickGen int // identifies the pending periodic refresh; older ticks are ignored

	logID      int
	logTitle   string
	logRaw     string
	logLoading bool
	logErr     error
	logVP      viewport.Model
}

type (
	buildMsg struct {
		id  int
		b   ado.Build
		err error
	}
	// buildTickMsg asks for a reload of a running build.
	buildTickMsg struct {
		id, gen int
	}
	buildLogMsg struct {
		buildID int
		logID   int
		text    string
		err     error
	}
)

// pickBuild chooses the build to show for a PR: the first failed build, else the first build.
func pickBuild(d ado.Details) int {
	first := 0
	for _, p := range d.Policies {
		switch {
		case !p.IsBuild():
		case p.Failed():
			return p.BuildID
		case first == 0:
			first = p.BuildID
		}
	}
	return first
}

func (m *Model) openBuild() tea.Cmd {
	pr, ok := m.currentPR()
	if !ok {
		return nil
	}
	id := pickBuild(m.details[pr.ID])
	if id == 0 {
		m.notice = fmt.Sprintf("PR #%d has no build", pr.ID)
		return nil
	}
	m.bs = &buildState{back: screenDetail, pr: pr, id: id, logVP: viewport.New(m.contentW(), m.innerH())}
	m.screen = screenBuild
	return m.loadBuild()
}

func (m *Model) loadBuild() tea.Cmd {
	bs, b := m.bs, m.cfg.Backend
	bs.loading = true
	pr, id := bs.pr, bs.id
	return m.load("build", 2*time.Minute, func(ctx context.Context) tea.Msg {
		build, err := b.Build(ctx, pr, id)
		return buildMsg{id: id, b: build, err: err}
	})
}

func (m *Model) onBuild(msg buildMsg) tea.Cmd {
	if m.bs == nil || m.bs.id != msg.id {
		return nil // the user left the screen or opened another build
	}
	m.bs.loading = false
	m.bs.err = msg.err
	if msg.err != nil {
		return nil
	}
	first := m.bs.info == nil
	m.bs.info = &msg.b
	m.bs.tree = msg.b.Tree()
	if first {
		m.bs.cursor = firstFailedStep(m.bs.tree) // land on the failure, not on the first row
	}
	return m.scheduleBuildRefresh()
}

// scheduleBuildRefresh reloads a build that has not finished after the refresh interval.
// Each call supersedes the one before, so a manual reload never starts a second chain.
func (m *Model) scheduleBuildRefresh() tea.Cmd {
	bs := m.bs
	bs.tickGen++
	if m.cfg.Refresh <= 0 || bs.info.Status == "completed" {
		return nil
	}
	id, gen := bs.id, bs.tickGen
	return tea.Tick(m.cfg.Refresh, func(time.Time) tea.Msg { return buildTickMsg{id: id, gen: gen} })
}

func (m *Model) onBuildTick(msg buildTickMsg) tea.Cmd {
	bs := m.bs
	if bs == nil || bs.id != msg.id || bs.tickGen != msg.gen || bs.loading {
		return nil // superseded, left, or a reload is already on its way
	}
	return m.loadBuild()
}

// firstFailedStep is the index of the first failed task, or 0 if none failed.
func firstFailedStep(tree []ado.TimelineRecord) int {
	for i, r := range tree {
		if r.Type == "Task" && r.Result == "failed" {
			return i
		}
	}
	return 0
}

// openLog loads the log of the selected build step.
func (m *Model) openLog() tea.Cmd {
	bs := m.bs
	if bs.cursor < 0 || bs.cursor >= len(bs.tree) {
		return nil
	}
	rec := bs.tree[bs.cursor]
	if rec.LogID == 0 {
		m.notice = fmt.Sprintf("“%s” has no log", rec.Name)
		return nil
	}
	bs.logID, bs.logTitle, bs.logRaw, bs.logErr, bs.logLoading = rec.LogID, rec.Name, "", nil, true
	m.screen = screenLog
	m.refreshLog()
	return m.fetchLog()
}

func (m *Model) fetchLog() tea.Cmd {
	b, pr, buildID, logID := m.cfg.Backend, m.bs.pr, m.bs.id, m.bs.logID
	m.bs.logLoading = true
	return m.load("log", 2*time.Minute, func(ctx context.Context) tea.Msg {
		text, err := b.BuildLog(ctx, pr, buildID, logID)
		return buildLogMsg{buildID: buildID, logID: logID, text: text, err: err}
	})
}

func (m *Model) onBuildLog(msg buildLogMsg) {
	bs := m.bs
	if bs == nil || bs.id != msg.buildID || bs.logID != msg.logID {
		return
	}
	bs.logLoading, bs.logErr, bs.logRaw = false, msg.err, msg.text
	m.refreshLog()
	bs.logVP.GotoBottom() // the interesting part of a failed step is at the end
}

func (m *Model) refreshLog() {
	bs := m.bs
	if bs == nil {
		return
	}
	switch {
	case bs.logLoading:
		bs.logVP.SetContent(styleDim.Render("loading log…"))
	case bs.logErr != nil:
		bs.logVP.SetContent(styleRed.Render("Could not load the log: " + oneLine(bs.logErr.Error(), max(m.contentW()-26, 10))))
	default:
		bs.logVP.SetContent(formatLog(bs.logRaw, m.contentW()))
	}
}

func (m *Model) buildKey(k tea.KeyMsg) tea.Cmd {
	bs := m.bs
	rows := m.buildRows()
	switch k.String() {
	case "esc", "q", "backspace":
		m.cancel("build", "log") // nobody waits for them any more
		m.screen = bs.back
	case "ctrl+c":
		return m.quit()
	case "up", "k":
		bs.cursor--
	case "down", "j":
		bs.cursor++
	case "pgup":
		bs.cursor -= rows
	case "pgdown":
		bs.cursor += rows
	case "home", "g":
		bs.cursor = 0
	case "end", "G":
		bs.cursor = len(bs.tree) - 1
	case "enter":
		return m.openLog()
	case "r":
		return m.loadBuild()
	case "R":
		if bs.pr.ID == 0 {
			m.notice = "only builds of a pull request can be re-queued — press esc, then n to start a new run"
			return nil
		}
		return m.askRequeue()
	case "o":
		return m.openBuildInBrowser()
	}
	return nil
}

func (m *Model) logKey(k tea.KeyMsg) tea.Cmd {
	bs := m.bs
	switch k.String() {
	case "esc", "q", "backspace":
		m.cancel("log")
		m.screen = screenBuild
	case "ctrl+c":
		return m.quit()
	case "g", "home":
		bs.logVP.GotoTop()
	case "G", "end":
		bs.logVP.GotoBottom()
	case "r":
		m.refreshLog()
		return m.fetchLog()
	default:
		var cmd tea.Cmd
		bs.logVP, cmd = bs.logVP.Update(k)
		return cmd
	}
	return nil
}

// buildURL is the web page of a build, derived from the repository URL.
func buildURL(pr ado.PR, buildID int) string {
	base := pr.Repository.Web()
	if i := strings.Index(base, "/_git/"); i >= 0 {
		base = base[:i]
	}
	return fmt.Sprintf("%s/_build/results?buildId=%d", base, buildID)
}

func (m *Model) openBuildInBrowser() tea.Cmd {
	if m.cfg.Opener == nil {
		return nil
	}
	url := m.bs.url
	if url == "" {
		url = buildURL(m.bs.pr, m.bs.id)
	}
	return m.open(url)
}

// buildRows is the number of step rows that fit on the build screen.
func (m *Model) buildRows() int { return max(m.innerH()-(buildIssueLines+2), 1) }

func (m *Model) viewBuild() string {
	bs := m.bs
	body := []string{m.buildMeta()}
	switch {
	case bs.loading && bs.info == nil:
		body = append(body, "", styleDim.Render("  loading build…"))
	case bs.err != nil:
		body = append(body, "", styleRed.Render("  error: "+oneLine(bs.err.Error(), max(m.contentW()-9, 10))))
	default:
		body = append(body, m.stepRows()...)
	}
	rows := m.buildRows()
	for len(body) < rows+1 {
		body = append(body, "")
	}
	body = append(body[:rows+1], m.issueLines()...)
	right := ""
	if bs.loading {
		right = m.loadingMark()
	}
	return m.frame(m.buildTitle(), right, body)
}

func (m *Model) buildTitle() string {
	bs := m.bs
	title := fmt.Sprintf("Build %d", bs.id)
	if bs.info == nil {
		return styleBold.Render(title) + styleDim.Render(fmt.Sprintf(" · PR #%d", bs.pr.ID))
	}
	result := bs.info.Result
	if bs.info.Status != "completed" {
		result = bs.info.Status
	}
	style := map[string]lipgloss.Style{"succeeded": styleGreen, "failed": styleRed}[result]
	return fmt.Sprintf("%s %s · %s · %s", styleBold.Render("Build "+bs.info.Number), styleDim.Render(fmt.Sprintf("#%d", bs.id)),
		bs.info.Definition, style.Render(result))
}

func (m *Model) buildMeta() string {
	bs := m.bs
	if bs.info == nil {
		return ""
	}
	i := bs.info
	end := i.Finished
	if end.IsZero() {
		end = m.cfg.Now()
	}
	meta := fmt.Sprintf("%s · requested by %s · %s", ado.Branch(i.Branch), i.RequestedBy, fmtDuration(end.Sub(i.Started)))
	if i.Started.IsZero() {
		meta = fmt.Sprintf("%s · requested by %s · queued", ado.Branch(i.Branch), i.RequestedBy)
	}
	return styleDim.Render(meta)
}

func (m *Model) stepRows() []string {
	bs := m.bs
	rows := m.buildRows()
	bs.cursor = max(min(bs.cursor, len(bs.tree)-1), 0)
	if bs.cursor < bs.offset {
		bs.offset = bs.cursor
	}
	if bs.cursor >= bs.offset+rows {
		bs.offset = bs.cursor - rows + 1
	}
	bs.offset = max(min(bs.offset, max(len(bs.tree)-rows, 0)), 0)
	end := min(bs.offset+rows, len(bs.tree))
	nameW := max(m.contentW()-21, 10)
	out := make([]string, 0, rows)
	for i := bs.offset; i < end; i++ {
		out = append(out, m.stepRow(bs.tree[i], i == bs.cursor, nameW))
	}
	return out
}

func (m *Model) stepRow(r ado.TimelineRecord, selected bool, nameW int) string {
	glyph, style := resultGlyph(r)
	counts := ""
	if r.Errors > 0 {
		counts += fmt.Sprintf("%d✖ ", r.Errors)
	}
	if r.Warnings > 0 {
		counts += fmt.Sprintf("%d! ", r.Warnings)
	}
	name := fit(strings.Repeat("  ", r.Depth)+r.Name, nameW)
	dur := fit(fmtDuration(r.Duration(m.cfg.Now())), 8)
	line := glyph + " " + name + " " + dur + " " + fit(strings.TrimSpace(counts), 8)
	if selected {
		return styleSel.Render(" " + line)
	}
	return " " + style.Render(glyph) + line[len(glyph):]
}

func (m *Model) issueLines() []string {
	bs := m.bs
	out := []string{styleDim.Render(strings.Repeat("─", m.contentW()))}
	if bs.cursor < 0 || bs.cursor >= len(bs.tree) {
		return append(out, make([]string, buildIssueLines)...)
	}
	rec := bs.tree[bs.cursor]
	var msgs []string
	for _, is := range rec.Issues {
		style, glyph := styleYellow, "!"
		if is.Type == "error" {
			style, glyph = styleRed, "✖"
		}
		msgs = append(msgs, style.Render(glyph)+" "+ansi.Truncate(oneLine(is.Message, 1000), max(m.contentW()-2, 10), "…"))
	}
	if len(msgs) == 0 {
		msgs = []string{styleDim.Render("no errors or warnings on this step · enter shows its log")}
	}
	for len(msgs) < buildIssueLines {
		msgs = append(msgs, "")
	}
	return append(out, msgs[:buildIssueLines]...)
}

func (m *Model) viewLog() string {
	bs := m.bs
	right := styleDim.Render(fmt.Sprintf("build %d · log %d · %3.0f%%", bs.id, bs.logID, bs.logVP.ScrollPercent()*100))
	if bs.logLoading {
		right = m.loadingMark() + styleDim.Render(" · ") + right
	}
	return m.frame(styleBold.Render(bs.logTitle), right, strings.Split(bs.logVP.View(), "\n"))
}

var logTimestamp = regexp.MustCompile(`^\d{4}-\d\d-\d\dT[\d:.]+Z `)

// formatLog strips timestamps, highlights Azure Pipelines markers and
// truncates lines to width.
func formatLog(raw string, width int) string {
	lines := strings.Split(strings.ReplaceAll(raw, "\r", ""), "\n")
	out := make([]string, len(lines))
	for i, line := range lines {
		line = logTimestamp.ReplaceAllString(line, "")
		line = ansi.Truncate(strings.ReplaceAll(line, "\t", "    "), max(width, 10), "…")
		switch {
		case strings.Contains(line, "##[error]"):
			line = styleRed.Render(line)
		case strings.Contains(line, "##[warning]"):
			line = styleYellow.Render(line)
		case strings.Contains(line, "##[section]"):
			line = styleBold.Render(line)
		case strings.Contains(line, "##[group]"), strings.Contains(line, "##[command]"):
			line = styleDim.Render(line)
		}
		out[i] = line
	}
	return strings.Join(out, "\n")
}

// resultGlyph picks the status symbol and colour of a timeline record.
func resultGlyph(r ado.TimelineRecord) (string, lipgloss.Style) {
	switch {
	case r.State == "inProgress":
		return "●", styleYellow
	case r.State == "pending":
		return "○", styleDim
	}
	switch r.Result {
	case "succeeded":
		return "✔", styleGreen
	case "failed":
		return "✖", styleRed
	case "partiallySucceeded", "succeededWithIssues":
		return "~", styleYellow
	case "canceled", "skipped", "abandoned":
		return "–", styleDim
	}
	return "?", styleDim
}

// fmtDuration formats a duration compactly (4s, 2m05s, 1h03m); zero is blank.
func fmtDuration(d time.Duration) string {
	switch {
	case d <= 0:
		return ""
	case d < time.Second:
		return "<1s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(d.Minutes()), int(d.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(d.Hours()), int(d.Minutes())%60)
	}
}
