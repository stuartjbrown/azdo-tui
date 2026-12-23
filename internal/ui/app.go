package ui

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
	"github.com/stuartjbrown/azdo-tui/internal/agent"
)

// Backend is the Azure DevOps data source (implemented by *ado.Client).
type Backend interface {
	CurrentUser(ctx context.Context) (string, error)
	List(ctx context.Context, upn string, q ado.ListQuery) (ado.Page, error)
	AddReviewer(ctx context.Context, pr ado.PR, who string, required bool) error
	RemoveReviewer(ctx context.Context, pr ado.PR, who string) error
	Reviewers(ctx context.Context, pr ado.PR) ([]ado.Reviewer, error)
	SearchPeople(ctx context.Context, pr ado.PR, query string) ([]ado.Person, error)
	Details(ctx context.Context, pr ado.PR) ado.Details
	FailedBuild(ctx context.Context, pr ado.PR, buildID int) (*ado.FailedBuild, error)
	Build(ctx context.Context, pr ado.PR, buildID int) (ado.Build, error)
	BuildLog(ctx context.Context, pr ado.PR, buildID, logID int) (string, error)
	CompletePR(ctx context.Context, pr ado.PR, opts ado.CompleteOptions) (string, error)
	SetDraft(ctx context.Context, pr ado.PR, draft bool) error
	SetAutoComplete(ctx context.Context, pr ado.PR, on bool, opts ado.CompleteOptions) error
	AbandonPR(ctx context.Context, pr ado.PR) error
	Requeue(ctx context.Context, pr ado.PR, evaluationID string) error
	Pipelines(ctx context.Context, projectHint string) ([]ado.Pipeline, error)
	Runs(ctx context.Context, p ado.Pipeline, before time.Time) (ado.RunPage, error)
	RunForm(ctx context.Context, p ado.Pipeline, branch string, params map[string]string) (ado.RunForm, error)
	Branches(ctx context.Context, project, repoID string) ([]string, error)
	QueueRun(ctx context.Context, p ado.Pipeline, branch string, params map[string]string, skip []string) (ado.Run, error)
}

// Launcher starts an agent session for a PR (implemented by agent.Launcher).
type Launcher interface {
	Launch(ctx context.Context, pr ado.PR, d ado.Details, w, h int) (*agent.Session, string, error)
}

// Config wires the UI to its collaborators.
type Config struct {
	Backend     Backend
	Launcher    Launcher
	Opener      func(url string) error // opens a URL in the browser
	Now         func() time.Time
	Refresh     time.Duration // auto-refresh interval; 0 disables
	Concurrency int           // max parallel detail fetches
}

type screen int

const (
	screenList screen = iota
	screenDetail
	screenAgent
	screenBuild
	screenLog
	screenReviewers
	screenPipelines
	screenRuns
	screenRunForm
)

// detachKey leaves the agent screen without stopping the agent.
const detachKey = "ctrl+]"

type agentState struct {
	sess *agent.Session
	dir  string
	sig  string // agent.IssueSig of the issues Claude was last given
}

// Model is the root Bubble Tea model.
type Model struct {
	cfg Config
	w   int
	h   int

	screen screen
	tab    int
	cursor [numTabs]int
	offset [numTabs]int

	upn     string
	prs     [numTabs][]ado.PR
	pages   [numTabs]pager
	order   sortState // how the loaded PRs are sorted
	loading bool
	err     error

	details     map[int]ado.Details
	detailsAt   map[int]time.Time // when details were last fetched; absent = stale
	detailsBusy map[int]bool
	logs        map[int][]ado.FailedBuild
	logsSig     map[int]string // failed-build signature the cached logs belong to
	logsBusy    map[int]bool
	sem         chan struct{}
	root        context.Context // cancelled when quitting: stops every read
	stopReads   context.CancelFunc
	cancels     map[string]context.CancelFunc // the running load of each kind
	writes      writeCounter                  // writes that are running
	quitting    bool                          // quit was requested and waits for writes

	detailID int
	vp       viewport.Model

	sessions  map[int]*agentState
	launching map[int]bool
	agentID   int

	filter    textinput.Model
	filtering bool
	spin      spinner.Model
	showHelp  bool
	notice    string
	quitArmed bool

	bs      *buildState   // build drill-down (screenBuild / screenLog)
	rv      *reviewState  // reviewers screen
	pl      *pipeState    // pipelines list
	runs    *runsState    // runs of one pipeline
	rf      *runFormState // run form
	confirm *confirmState // pending confirmation, if any
	working string        // description of a running action, if any
}

// New creates the model.
func New(cfg Config) *Model {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Concurrency < 1 {
		cfg.Concurrency = 8 // each PR makes two or three requests at once
	}
	ti := textinput.New()
	ti.Prompt = "/ "
	ti.Placeholder = "filter by id, title, repo or author"
	root, stopReads := context.WithCancel(context.Background())
	return &Model{
		root:        root,
		stopReads:   stopReads,
		cfg:         cfg,
		w:           100,
		h:           30,
		details:     map[int]ado.Details{},
		detailsAt:   map[int]time.Time{},
		detailsBusy: map[int]bool{},
		logs:        map[int][]ado.FailedBuild{},
		logsSig:     map[int]string{},
		logsBusy:    map[int]bool{},
		sem:         make(chan struct{}, cfg.Concurrency),
		cancels:     map[string]context.CancelFunc{},
		sessions:    map[int]*agentState{},
		launching:   map[int]bool{},
		filter:      ti,
		spin:        spinner.New(spinner.WithSpinner(spinner.MiniDot)),
		vp:          viewport.New(100, 20),
	}
}

// Messages.
type (
	listMsg struct {
		upn       string
		mine      ado.Page
		reviewing ado.Page
		err       error
	}
	detailsMsg struct {
		id int
		d  ado.Details
	}
	logsMsg struct {
		id     int
		sig    string // failedBuildSig of the details the logs were fetched for
		failed []ado.FailedBuild
	}
	issuesMsg struct { // failed-build details gathered for an update to a running session
		pr     ado.PR
		d      ado.Details
		failed []ado.FailedBuild
	}
	launchedMsg struct {
		id   int
		sig  string // agent.IssueSig of the issues in the launch prompt
		sess *agent.Session
		dir  string
		err  error
	}
	agentTickMsg struct {
		id   int
		sess *agent.Session
	}
	refreshMsg struct{}
	openedMsg  struct{ err error }
)

// Init starts loading.
func (m *Model) Init() tea.Cmd {
	m.loading = true
	return tea.Batch(m.spin.Tick, m.loadList(), m.scheduleRefresh())
}

func (m *Model) scheduleRefresh() tea.Cmd {
	if m.cfg.Refresh <= 0 {
		return nil
	}
	return tea.Tick(m.cfg.Refresh, func(time.Time) tea.Msg { return refreshMsg{} })
}

func (m *Model) loadList() tea.Cmd {
	b, upn := m.cfg.Backend, m.upn
	return m.load("list", 90*time.Second, func(ctx context.Context) tea.Msg {
		if upn == "" {
			u, err := b.CurrentUser(ctx)
			if err != nil {
				return listMsg{err: err}
			}
			upn = u
		}
		msg := listMsg{upn: upn}
		var wg sync.WaitGroup
		var errMine, errRev error
		wg.Add(2)
		go func() { defer wg.Done(); msg.mine, errMine = b.List(ctx, upn, tabQuery(tabMine, 0)) }()
		go func() { defer wg.Done(); msg.reviewing, errRev = b.List(ctx, upn, tabQuery(tabReviewing, 0)) }()
		wg.Wait()
		msg.err = firstErr(errMine, errRev)
		return msg
	})
}

func firstErr(errs ...error) error {
	for _, e := range errs {
		if e != nil {
			return e
		}
	}
	return nil
}

func (m *Model) loadDetails(pr ado.PR) tea.Cmd {
	if m.detailsBusy[pr.ID] {
		return nil
	}
	m.detailsBusy[pr.ID] = true
	b := m.cfg.Backend
	// not cancelled by a reload (detailsBusy keeps one load per PR and a running one is as fresh as a new one), only by quitting
	return m.loadLimited(fmt.Sprintf("details:%d", pr.ID), 2*time.Minute, m.sem, func(ctx context.Context) tea.Msg {
		return detailsMsg{id: pr.ID, d: b.Details(ctx, pr)}
	})
}

func (m *Model) loadLogs(pr ado.PR, d ado.Details) tea.Cmd {
	if m.logsBusy[pr.ID] {
		return nil
	}
	m.logsBusy[pr.ID] = true
	src, sig := m.cfg.Backend, failedBuildSig(d)
	return m.load(fmt.Sprintf("logs:%d", pr.ID), 2*time.Minute, func(ctx context.Context) tea.Msg {
		return logsMsg{id: pr.ID, sig: sig, failed: agent.Gather(ctx, src, pr, d)}
	})
}

// Update handles messages.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.resize(msg.Width, msg.Height)
	case tea.KeyMsg:
		cmd = m.handleKey(msg)
	case listMsg:
		cmd = m.onList(msg)
	case pageMsg:
		cmd = m.onPage(msg)
	case searchTickMsg:
		cmd = m.onSearchTick(msg)
	case peopleMsg:
		cmd = m.onPeople(msg)
	case reviewersMsg:
		m.onReviewersLoaded(msg)
	case pipelinesMsg:
		m.onPipelines(msg)
	case runsMsg:
		cmd = m.onRuns(msg)
	case formTickMsg:
		cmd = m.onFormTick(msg)
	case formMsg:
		cmd = m.onForm(msg)
	case branchesMsg:
		m.onBranches(msg)
	case detailsMsg:
		cmd = m.onDetails(msg)
	case logsMsg:
		cmd = m.onLogs(msg)
	case launchedMsg:
		cmd = m.onLaunched(msg)
	case issuesMsg:
		m.onIssues(msg)
	case actionMsg:
		cmd = m.onAction(msg)
	case buildMsg:
		cmd = m.onBuild(msg)
	case buildTickMsg:
		cmd = m.onBuildTick(msg)
	case buildLogMsg:
		m.onBuildLog(msg)
	case agentTickMsg:
		cmd = m.onAgentTick(msg)
	case writesDoneMsg:
		cmd = tea.Quit
	case refreshMsg:
		cmd = tea.Batch(m.reload(), m.scheduleRefresh())
	case openedMsg:
		if msg.err != nil {
			m.notice = "could not open browser: " + msg.err.Error()
		}
	case spinner.TickMsg:
		m.spin, cmd = m.spin.Update(msg)
	}
	return m, cmd
}

func (m *Model) resize(w, h int) {
	m.w, m.h = w, h
	m.vp.Width, m.vp.Height = m.contentW(), m.innerH()
	m.refreshDetailContent()
	if m.bs != nil {
		m.bs.logVP.Width, m.bs.logVP.Height = m.contentW(), m.innerH()
		m.refreshLog()
	}
	aw, ah := m.agentSize()
	for _, a := range m.sessions {
		a.sess.Resize(aw, ah)
	}
}

func (m *Model) agentSize() (int, int) { return max(m.w, 1), max(m.h-2, 1) }

// reload refreshes the PR list and marks every cached detail stale (the old
// values stay on screen until the new ones arrive).
func (m *Model) reload() tea.Cmd {
	m.loading = true
	m.detailsAt = map[int]time.Time{}
	return m.loadList()
}

// ensureDetails loads details for PRs whose details are missing or stale.
func (m *Model) ensureDetails(prs []ado.PR) tea.Cmd {
	var cmds []tea.Cmd
	for _, pr := range prs {
		if at, ok := m.detailsAt[pr.ID]; ok && (m.cfg.Refresh <= 0 || m.cfg.Now().Sub(at) < m.cfg.Refresh) {
			continue
		}
		cmds = append(cmds, m.loadDetails(pr))
	}
	return tea.Batch(cmds...)
}

func (m *Model) switchTab(delta int) tea.Cmd {
	m.tab = (m.tab + delta + numTabs) % numTabs
	return tea.Batch(m.tabDetails(m.tab), m.ensureTab(m.tab))
}

func (m *Model) onList(msg listMsg) tea.Cmd {
	m.loading = false
	if msg.err != nil {
		m.err = msg.err
		return nil
	}
	m.err = nil
	m.upn = msg.upn
	m.resetTab(tabMine, msg.mine)
	m.resetTab(tabReviewing, msg.reviewing)
	m.refreshDetailContent()
	// Only the visible tab is loaded eagerly; the other loads when first shown.
	cmds := []tea.Cmd{m.tabDetails(m.tab), m.ensureTab(m.tab)}
	if pr, ok := m.findPR(m.detailID); ok && m.screen == screenDetail {
		cmds = append(cmds, m.ensureDetails([]ado.PR{pr})) // keep the open PR fresh on tabs without eager details
	}
	return tea.Batch(cmds...)
}

func (m *Model) onDetails(msg detailsMsg) tea.Cmd {
	m.details[msg.id] = msg.d
	m.detailsAt[msg.id] = m.cfg.Now()
	m.detailsBusy[msg.id] = false
	var cmd tea.Cmd
	if m.screen == screenDetail && m.detailID == msg.id {
		cmd = m.maybeLoadLogs()
	}
	m.refreshDetailContent()
	return cmd
}

// failedBuildSig identifies the set of failed builds of a PR ("" if none). Cached
// logs are only valid for the signature they were fetched for, so a new or
// different failing build invalidates them.
func failedBuildSig(d ado.Details) string {
	var ids []string
	for _, p := range d.Policies {
		if p.Failed() && p.IsBuild() {
			ids = append(ids, strconv.Itoa(p.BuildID))
		}
	}
	return strings.Join(ids, ",")
}

// onLogs stores fetched logs. If the PR's failed builds changed while the
// fetch was running, the result is stale and is fetched again.
func (m *Model) onLogs(msg logsMsg) tea.Cmd {
	m.logs[msg.id] = msg.failed
	m.logsSig[msg.id] = msg.sig
	m.logsBusy[msg.id] = false
	var cmd tea.Cmd
	if m.screen == screenDetail && m.detailID == msg.id {
		cmd = m.maybeLoadLogs()
	}
	m.refreshDetailContent()
	return cmd
}

// currentLogs returns the cached failure logs of a PR, or nil if they belong to different builds than the current ones.
func (m *Model) currentLogs(id int, d ado.Details) []ado.FailedBuild {
	if m.logsSig[id] != failedBuildSig(d) {
		return nil
	}
	return m.logs[id]
}

// maybeLoadLogs fetches failing-build logs for the PR shown on the detail
// screen unless the cached ones (even an empty result) are for the same failed builds.
func (m *Model) maybeLoadLogs() tea.Cmd {
	pr, ok := m.findPR(m.detailID)
	d, loaded := m.details[m.detailID]
	if !ok || !loaded {
		return nil
	}
	if sig := failedBuildSig(d); sig == "" || m.logsSig[pr.ID] == sig {
		return nil
	}
	return m.loadLogs(pr, d)
}

func (m *Model) findPR(id int) (ado.PR, bool) {
	for _, list := range m.prs {
		for _, pr := range list {
			if pr.ID == id {
				return pr, true
			}
		}
	}
	return ado.PR{}, false
}

// visible returns the PRs of the current tab that match the filter.
func (m *Model) visible() []ado.PR { return m.tabVisible(m.tab) }

// tabVisible returns the PRs of a tab that match the filter.
func (m *Model) tabVisible(tab int) []ado.PR {
	q := strings.ToLower(strings.TrimSpace(m.filter.Value()))
	if q == "" {
		return m.prs[tab]
	}
	var out []ado.PR
	for _, pr := range m.prs[tab] {
		hay := strings.ToLower(fmt.Sprintf("%d %s %s %s", pr.ID, pr.Title, pr.Repository.Name, pr.CreatedBy.DisplayName))
		if strings.Contains(hay, q) {
			out = append(out, pr)
		}
	}
	return out
}

func (m *Model) selected() (ado.PR, bool) {
	prs := m.visible()
	c := m.cursor[m.tab]
	if c < 0 || c >= len(prs) {
		return ado.PR{}, false
	}
	return prs[c], true
}

// currentPR is the PR the user is acting on: the detail PR on the detail
// screen, the selected row otherwise.
func (m *Model) currentPR() (ado.PR, bool) {
	if m.screen == screenDetail {
		return m.findPR(m.detailID)
	}
	return m.selected()
}

func (m *Model) refreshDetailContent() {
	if m.screen != screenDetail {
		return
	}
	pr, ok := m.findPR(m.detailID)
	if !ok {
		m.vp.SetContent(styleDim.Render("This pull request is no longer active."))
		return
	}
	d, loaded := m.details[pr.ID]
	m.vp.SetContent(renderDetail(pr, d, loaded, m.currentLogs(pr.ID, d), m.cfg.Now(), m.contentW()))
}

func (m *Model) runningAgents() int {
	n := 0
	for _, a := range m.sessions {
		if a.sess.Running() {
			n++
		}
	}
	return n
}

// View renders the current screen.
func (m *Model) View() string {
	switch m.screen {
	case screenDetail:
		return clampHeight(m.viewDetail(), m.h)
	case screenAgent:
		return clampHeight(m.viewAgent(), m.h)
	case screenBuild:
		return clampHeight(m.viewBuild(), m.h)
	case screenLog:
		return clampHeight(m.viewLog(), m.h)
	case screenReviewers:
		return clampHeight(m.viewReviewers(), m.h)
	case screenPipelines:
		return clampHeight(m.viewPipelines(), m.h)
	case screenRuns:
		return clampHeight(m.viewRuns(), m.h)
	case screenRunForm:
		return clampHeight(m.viewRunForm(), m.h)
	default:
		return clampHeight(m.viewList(), m.h)
	}
}

func (m *Model) footer() string {
	var line string
	switch {
	case m.confirm != nil:
		return styleConfirm.Render(fit(" "+m.confirmText(), m.w))
	case m.working != "":
		line = m.spin.View() + " " + m.working
	case m.screen == screenPipelines && m.pl.filtering:
		line = m.pl.filter.View()
	case m.filtering:
		line = m.filter.View()
		if len(m.launching) > 0 {
			line += "   " + m.spin.View() + styleDim.Render(" preparing worktree and starting claude…")
		}
	case len(m.launching) > 0:
		line = m.spin.View() + " preparing worktree and starting claude…"
	case m.notice != "":
		line = styleYellow.Render(m.notice)
	default:
		line = m.helpText()
	}
	if m.showHelp && !m.filtering {
		line += "\n" + styleDim.Render(fullHelp)
	}
	return line
}

const fullHelp = "p pipelines · enter detail · c resolve with claude (worktree) · o open in browser · r refresh · s sort key · S reverse · / filter · tab switch list · more pages load as you scroll · ◆ agent running  ◇ agent finished  » auto-complete on"

func (m *Model) helpText() string {
	switch m.screen {
	case screenDetail:
		return helpLine("↑↓", "scroll", "b", "build", "v", "reviewers", "R", "re-queue build", "m", "complete PR", "a", "auto-complete", "d", "draft/publish", "X", "abandon", "c", "claude", "o", "browser", "r", "reload", "esc", "back")
	case screenBuild:
		if m.bs != nil && m.bs.pr.ID == 0 { // a pipeline run, not a PR build
			return helpLine("↑↓", "move", "enter", "step log", "o", "browser", "r", "reload", "esc", "back")
		}
		return helpLine("↑↓", "move", "enter", "step log", "R", "re-queue", "o", "browser", "r", "reload", "esc", "back")
	case screenPipelines:
		return helpLine("↑↓", "move", "enter", "runs", "n", "new run", "o", "browser", "s", "sort", "/", "filter", "r", "reload", "esc", "back")
	case screenRuns:
		return helpLine("↑↓", "move", "enter", "run details", "n", "new run", "o", "browser", "r", "reload", "esc", "back")
	case screenRunForm:
		return helpLine("tab/↑↓", "move", "space", "toggle/change", "←→", "choose", "ctrl+n/p", "branch hints", "ctrl+s", "run", "esc", "back")
	case screenLog:
		return helpLine("↑↓", "scroll", "g/G", "top/bottom", "r", "reload", "esc", "back")
	case screenReviewers:
		if m.rv.adding {
			return helpLine("type", "search", "↑↓", "choose", "enter", "add", "esc", "cancel")
		}
		return helpLine("↑↓", "move", "a", "add", "A", "add required", "x", "remove", "t", "toggle required", "r", "reload", "esc", "back")
	default:
		return helpLine("↑↓", "move", "enter", "detail", "c", "claude", "p", "pipelines", "o", "browser", "r", "refresh", "s", "sort", "/", "filter", "tab", "switch", "?", "help", "q", "quit")
	}
}
