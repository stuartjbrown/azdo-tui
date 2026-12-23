package ui

import (
	"context"
	"fmt"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
	"github.com/stuartjbrown/azdo-tui/internal/agent"
)

func (m *Model) handleKey(k tea.KeyMsg) tea.Cmd {
	if m.confirm != nil {
		return m.confirmKey(k)
	}
	switch m.screen {
	case screenAgent:
		return m.agentKey(k)
	case screenBuild:
		m.notice = ""
		return m.buildKey(k)
	case screenLog:
		m.notice = ""
		return m.logKey(k)
	case screenReviewers:
		m.notice = ""
		return m.reviewersKey(k)
	case screenPipelines:
		m.notice = ""
		return m.pipelinesKey(k)
	case screenRuns:
		m.notice = ""
		return m.runsKey(k)
	case screenRunForm:
		m.notice = ""
		return m.runFormKey(k)
	case screenDetail:
		m.notice = ""
		return m.detailKey(k)
	}
	if m.filtering {
		return m.withMore(m.filterKey(k))
	}
	m.notice = ""
	return m.withMore(m.listKey(k))
}

func (m *Model) listKey(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if key != "q" {
		m.quitArmed = false
	}
	rows := m.listBodyHeight()
	switch key {
	case "q":
		return m.tryQuit()
	case "ctrl+c":
		return m.quit()
	case "tab", "right", "l":
		return m.switchTab(1)
	case "shift+tab", "left", "h":
		return m.switchTab(-1)
	case "up", "k":
		m.cursor[m.tab]--
	case "down", "j":
		m.cursor[m.tab]++
	case "pgup":
		m.cursor[m.tab] -= rows
	case "pgdown":
		m.cursor[m.tab] += rows
	case "home", "g":
		m.cursor[m.tab] = 0
	case "end", "G":
		m.cursor[m.tab] = len(m.visible()) - 1
	case "enter":
		return m.openDetail()
	case "c":
		return m.startAgent()
	case "p":
		return m.openPipelines()
	case "o":
		return m.openBrowser()
	case "r":
		return tea.Batch(m.reload(), m.reloadHistory())
	case "s":
		m.cycleSort()
	case "S":
		m.flipSort()
	case "/":
		m.filtering = true
		return m.filter.Focus()
	case "?":
		m.showHelp = !m.showHelp
	case "esc":
		m.filter.SetValue("")
	}
	return nil
}

func (m *Model) tryQuit() tea.Cmd {
	if n := m.runningAgents(); n > 0 && !m.quitArmed {
		m.quitArmed = true
		m.notice = fmt.Sprintf("%d agent(s) still running — press q again to stop them and quit", n)
		return nil
	}
	return m.quit()
}

func (m *Model) filterKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "enter":
		m.filtering = false
		m.filter.Blur()
		return nil
	case "esc":
		m.filtering = false
		m.filter.Blur()
		m.filter.SetValue("")
		return nil
	}
	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(k)
	m.cursor[m.tab] = 0
	return cmd
}

func (m *Model) detailKey(k tea.KeyMsg) tea.Cmd {
	switch k.String() {
	case "esc", "q", "backspace":
		m.screen = screenList
	case "ctrl+c":
		return m.quit()
	case "c":
		return m.startAgent()
	case "v":
		return m.openReviewers()
	case "o":
		return m.openBrowser()
	case "r":
		return m.reloadDetail()
	case "b":
		return m.openBuild()
	case "m":
		return m.askComplete()
	case "a":
		return m.askAutoComplete()
	case "R":
		return m.askRequeue()
	case "d":
		return m.askDraft()
	case "X":
		return m.askAbandon()
	case "g", "home":
		m.vp.GotoTop()
	case "G", "end":
		m.vp.GotoBottom()
	default:
		var cmd tea.Cmd
		m.vp, cmd = m.vp.Update(k)
		return cmd
	}
	return nil
}

func (m *Model) reloadDetail() tea.Cmd {
	pr, ok := m.findPR(m.detailID)
	if !ok {
		return nil
	}
	delete(m.logs, pr.ID)
	delete(m.logsSig, pr.ID) // an explicit reload refetches the logs too
	return m.loadDetails(pr)
}

func (m *Model) openDetail() tea.Cmd {
	pr, ok := m.selected()
	if !ok {
		return nil
	}
	m.screen = screenDetail
	m.detailID = pr.ID
	m.vp.Width, m.vp.Height = m.contentW(), m.innerH()
	m.refreshDetailContent()
	m.vp.GotoTop()
	cmds := []tea.Cmd{m.maybeLoadLogs()}
	if !tabSpecs[m.tab].checks { // these rows carry no details yet
		cmds = append(cmds, m.ensureDetails([]ado.PR{pr}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) openBrowser() tea.Cmd {
	pr, ok := m.currentPR()
	if !ok || m.cfg.Opener == nil {
		return nil
	}
	web := pr.Repository.Web()
	if web == "" {
		m.notice = fmt.Sprintf("cannot determine the web URL of PR #%d", pr.ID)
		return nil
	}
	url := fmt.Sprintf("%s/pullrequest/%d", web, pr.ID)
	opener := m.cfg.Opener
	return func() tea.Msg { return openedMsg{err: opener(url)} }
}

// startAgent attaches to the PR's agent session, or launches a new one.
func (m *Model) startAgent() tea.Cmd {
	pr, ok := m.currentPR()
	if !ok || m.cfg.Launcher == nil || m.launching[pr.ID] {
		return nil
	}
	if a, exists := m.sessions[pr.ID]; exists {
		return m.attachAgent(pr, a)
	}
	if m.readOnly(pr) {
		return nil
	}
	d, loaded := m.details[pr.ID]
	if !loaded {
		return m.needDetails(pr)
	}
	m.launching[pr.ID] = true
	w, h := m.agentSize()
	l, sig := m.cfg.Launcher, agent.IssueSig(pr, d)
	return m.load(fmt.Sprintf("launch:%d", pr.ID), 10*time.Minute, func(ctx context.Context) tea.Msg {
		s, dir, err := l.Launch(ctx, pr, d, w, h)
		return launchedMsg{id: pr.ID, sig: sig, sess: s, dir: dir, err: err}
	})
}

// attachAgent shows the PR's running session. If the PR's issues changed since
// Claude last got them, it first offers to send the current list.
func (m *Model) attachAgent(pr ado.PR, a *agentState) tea.Cmd {
	if d, loaded := m.details[pr.ID]; loaded && a.sess.Running() && agent.IssueSig(pr, d) != a.sig {
		m.confirm = &confirmState{kind: confirmIssues, pr: pr}
		return nil
	}
	m.showAgent(pr.ID)
	return nil
}

func (m *Model) showAgent(id int) {
	m.agentID = id
	m.screen = screenAgent
}

// issuesKey handles the "PR changed since claude started" confirmation:
// y sends the current issues, n just opens the session, esc/q cancels.
func (m *Model) issuesKey(k tea.KeyMsg, c *confirmState) tea.Cmd {
	switch k.String() {
	case "y":
		m.confirm = nil
		return m.sendIssues(c.pr)
	case "n":
		m.confirm = nil
		if a, ok := m.sessions[c.pr.ID]; ok {
			a.sig = agent.IssueSig(c.pr, m.details[c.pr.ID]) // don't ask again until something else changes
			m.showAgent(c.pr.ID)
		}
	case "esc", "q":
		m.confirm = nil
		m.notice = "cancelled"
	case "ctrl+c":
		return m.quit()
	}
	return nil
}

// sendIssues pastes the PR's current issues into its running session. The
// failed-build logs are reused when already fetched for the same failures.
func (m *Model) sendIssues(pr ado.PR) tea.Cmd {
	d, loaded := m.details[pr.ID]
	if _, ok := m.sessions[pr.ID]; !ok || !loaded {
		return nil
	}
	if m.logsSig[pr.ID] == failedBuildSig(d) {
		m.pasteIssues(pr, d, m.logs[pr.ID])
		return nil
	}
	m.working = fmt.Sprintf("collecting the issues of PR #%d for claude…", pr.ID)
	src := m.cfg.Backend
	return m.load("issues", 2*time.Minute, func(ctx context.Context) tea.Msg {
		return issuesMsg{pr: pr, d: d, failed: agent.Gather(ctx, src, pr, d)}
	})
}

func (m *Model) onIssues(msg issuesMsg) {
	m.working = ""
	m.pasteIssues(msg.pr, msg.d, msg.failed)
}

// pasteIssues types the issue list into the session's input (it is not submitted) and shows the session.
func (m *Model) pasteIssues(pr ado.PR, d ado.Details, failed []ado.FailedBuild) {
	a, ok := m.sessions[pr.ID]
	if !ok {
		return
	}
	a.sess.Paste(agent.UpdateMessage(pr, d, failed))
	a.sig = agent.IssueSig(pr, d)
	m.showAgent(pr.ID)
}

func (m *Model) onLaunched(msg launchedMsg) tea.Cmd {
	delete(m.launching, msg.id)
	if msg.err != nil {
		m.notice = fmt.Sprintf("could not start agent for #%d: %v", msg.id, msg.err)
		return nil
	}
	m.sessions[msg.id] = &agentState{sess: msg.sess, dir: msg.dir, sig: msg.sig}
	m.agentID = msg.id
	m.screen = screenAgent
	return waitAgent(msg.id, msg.sess)
}

// waitAgent blocks until the session's screen changes (or it exits), then
// pauses briefly so bursts of output coalesce into one redraw.
func waitAgent(id int, s *agent.Session) tea.Cmd {
	return func() tea.Msg {
		select {
		case <-s.Notify():
		case <-s.Done():
		}
		time.Sleep(16 * time.Millisecond)
		return agentTickMsg{id: id, sess: s}
	}
}

func (m *Model) onAgentTick(msg agentTickMsg) tea.Cmd {
	a, ok := m.sessions[msg.id]
	if !ok || a.sess != msg.sess || !msg.sess.Running() {
		return nil
	}
	return waitAgent(msg.id, msg.sess)
}

func (m *Model) agentKey(k tea.KeyMsg) tea.Cmd {
	a, ok := m.sessions[m.agentID]
	if !ok {
		m.screen = screenList
		return nil
	}
	if k.String() == detachKey {
		m.screen = screenList
		return nil
	}
	if !a.sess.Running() {
		return m.finishedAgentKey(k)
	}
	if k.Paste {
		a.sess.Paste(string(k.Runes))
		return nil
	}
	if b := agent.KeyBytes(k); b != nil {
		a.sess.Write(b)
	}
	return nil
}

// finishedAgentKey handles keys once claude has exited: esc closes the pane.
func (m *Model) finishedAgentKey(k tea.KeyMsg) tea.Cmd {
	if k.String() == "esc" || k.String() == "q" {
		m.sessions[m.agentID].sess.Close()
		delete(m.sessions, m.agentID)
		m.screen = screenList
	}
	return nil
}

// agentTitle is shown above the terminal.
func (m *Model) agentTitle() string {
	a := m.sessions[m.agentID]
	pr, _ := m.findPR(m.agentID)
	title := fmt.Sprintf("claude · PR #%d %s", m.agentID, pr.Title)
	if pr.ID == 0 {
		title = fmt.Sprintf("claude · PR #%d", m.agentID)
	}
	return styleBold.Render(title) + "  " + styleDim.Render(a.dir)
}

func (m *Model) agentFooter() string {
	a := m.sessions[m.agentID]
	if a.sess.Running() {
		return styleDim.Render(detachKey + " back to the list (agent keeps running)")
	}
	return styleYellow.Render(fmt.Sprintf("claude exited with code %d — esc closes this pane · %s goes back", a.sess.ExitCode(), detachKey))
}
