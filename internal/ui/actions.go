package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

type confirmKind int

const (
	confirmComplete confirmKind = iota
	confirmRequeue
	confirmIssues // send the PR's changed issues to its running claude session
	confirmAddReviewer
	confirmRemoveReviewer
	confirmRunPipeline
	confirmDraft // mark the PR as a draft, or publish it
	confirmAbandon
	confirmAutoComplete // turn auto-complete on or off
)

// confirmState is a pending, not yet confirmed, change to a PR.
type confirmState struct {
	kind  confirmKind
	pr    ado.PR
	opts  ado.CompleteOptions
	names []string // build policies to re-queue
	evals []string // their evaluation ids

	person   ado.Person // reviewer to add or remove
	required bool       // add as a required reviewer
	toggle   bool       // the add changes an existing reviewer between required and optional

	draft bool // confirmDraft: the state to set (true = make it a draft)
	auto  bool // confirmAutoComplete: the state to set

	pipe   ado.Pipeline      // pipeline to run
	branch string            // ... on this branch
	params map[string]string // ... with these changed parameters
	skip   []string          // ... skipping these stages
}

type actionMsg struct {
	kind   confirmKind
	id     int
	status string
	count  int
	draft  bool // confirmDraft: the state that was set
	auto   bool // confirmAutoComplete: the state that was set
	err    error

	done      string // reviewer actions: what was done, for the notice
	reviewers []ado.Reviewer
	reloadErr error // the change worked but the reviewers could not be reloaded

	pipe ado.Pipeline // a started run: its pipeline
	run  ado.Run
}

// actionPR is the PR an action applies to: the build's PR on the build
// screens, the detail PR otherwise.
func (m *Model) actionPR() (ado.PR, bool) {
	if m.bs != nil && (m.screen == screenBuild || m.screen == screenLog) {
		return m.bs.pr, true
	}
	return m.currentPR()
}

// askComplete opens the confirmation for completing (merging) the PR.
func (m *Model) askComplete() tea.Cmd {
	pr, ok := m.actionPR()
	switch {
	case !ok || m.working != "":
		return nil
	case m.readOnly(pr):
	case pr.IsDraft:
		m.notice = fmt.Sprintf("PR #%d is a draft — publish it before completing", pr.ID)
	default:
		// Squash merge and deleting the source branch are on by default; s and d toggle them.
		m.confirm = &confirmState{kind: confirmComplete, pr: pr, opts: ado.CompleteOptions{Squash: true, DeleteBranch: true}}
	}
	return nil
}

// askAutoComplete opens the confirmation for turning auto-complete on, or off if it is on.
func (m *Model) askAutoComplete() tea.Cmd {
	pr, ok := m.actionPR()
	switch {
	case !ok || m.working != "":
	case m.readOnly(pr):
	case pr.AutoComplete():
		m.confirm = &confirmState{kind: confirmAutoComplete, pr: pr}
	case pr.IsDraft:
		m.notice = fmt.Sprintf("PR #%d is a draft — publish it before turning on auto-complete", pr.ID)
	default:
		m.confirm = &confirmState{kind: confirmAutoComplete, pr: pr, auto: true, opts: ado.CompleteOptions{Squash: true, DeleteBranch: true}}
	}
	return nil
}

// askDraft opens the confirmation for turning the PR into a draft, or publishing it if it is one.
func (m *Model) askDraft() tea.Cmd {
	pr, ok := m.actionPR()
	if !ok || m.working != "" || m.readOnly(pr) {
		return nil
	}
	m.confirm = &confirmState{kind: confirmDraft, pr: pr, draft: !pr.IsDraft}
	return nil
}

// askAbandon opens the confirmation for abandoning (closing without merging) the PR.
func (m *Model) askAbandon() tea.Cmd {
	pr, ok := m.actionPR()
	if !ok || m.working != "" || m.readOnly(pr) {
		return nil
	}
	m.confirm = &confirmState{kind: confirmAbandon, pr: pr}
	return nil
}

// askRequeue opens the confirmation for re-queuing the PR's builds: the failed
// ones, or every build if none failed.
func (m *Model) askRequeue() tea.Cmd {
	pr, ok := m.actionPR()
	if !ok || m.working != "" || m.readOnly(pr) {
		return nil
	}
	d, loaded := m.details[pr.ID]
	if !loaded {
		return m.needDetails(pr)
	}
	c := &confirmState{kind: confirmRequeue, pr: pr}
	for _, onlyFailed := range []bool{true, false} {
		for _, p := range d.Policies {
			if p.IsBuild() && p.EvaluationID != "" && (!onlyFailed || p.Failed()) {
				c.names = append(c.names, p.Name)
				c.evals = append(c.evals, p.EvaluationID)
			}
		}
		if len(c.evals) > 0 {
			break
		}
	}
	if len(c.evals) == 0 {
		m.notice = fmt.Sprintf("PR #%d has no build to re-queue", pr.ID)
		return nil
	}
	m.confirm = c
	return nil
}

// confirmKey handles keys while a confirmation is shown. Only `y` confirms.
func (m *Model) confirmKey(k tea.KeyMsg) tea.Cmd {
	c := m.confirm
	if c.kind == confirmIssues {
		return m.issuesKey(k, c)
	}
	switch k.String() {
	case "y":
		m.confirm = nil
		return m.runAction(c)
	case "n", "esc", "q":
		m.confirm = nil
		m.notice = "cancelled"
	case "s":
		if c.hasMergeOptions() {
			c.opts.Squash = !c.opts.Squash
		}
	case "d":
		if c.hasMergeOptions() {
			c.opts.DeleteBranch = !c.opts.DeleteBranch
		}
	case "ctrl+c":
		return m.quit()
	}
	return nil
}

// hasMergeOptions reports whether the prompt offers the squash and delete branch toggles.
func (c *confirmState) hasMergeOptions() bool {
	return c.kind == confirmComplete || (c.kind == confirmAutoComplete && c.auto)
}

func (m *Model) runAction(c *confirmState) tea.Cmd {
	b := m.cfg.Backend
	m.working = c.workingText()
	return m.write(2*time.Minute, func(ctx context.Context) tea.Msg {
		msg := actionMsg{kind: c.kind, id: c.pr.ID, count: len(c.evals), draft: c.draft, auto: c.auto, done: c.doneText(), pipe: c.pipe}
		switch c.kind {
		case confirmDraft:
			msg.err = b.SetDraft(ctx, c.pr, c.draft)
		case confirmAutoComplete:
			msg.err = b.SetAutoComplete(ctx, c.pr, c.auto, c.opts)
		case confirmAbandon:
			msg.err = b.AbandonPR(ctx, c.pr)
		case confirmRunPipeline:
			msg.run, msg.err = b.QueueRun(ctx, c.pipe, c.branch, c.params, c.skip)
		case confirmComplete:
			msg.status, msg.err = b.CompletePR(ctx, c.pr, c.opts)
		case confirmRequeue:
			msg.err = requeueAll(ctx, b, c)
		default:
			if msg.err = changeReviewer(ctx, b, c); msg.err == nil {
				msg.reviewers, msg.reloadErr = b.Reviewers(ctx, c.pr)
			}
		}
		return msg
	})
}

func requeueAll(ctx context.Context, b Backend, c *confirmState) error {
	for _, e := range c.evals {
		if err := b.Requeue(ctx, c.pr, e); err != nil {
			return err
		}
	}
	return nil
}

func changeReviewer(ctx context.Context, b Backend, c *confirmState) error {
	if c.kind == confirmRemoveReviewer {
		return b.RemoveReviewer(ctx, c.pr, c.person.Ref())
	}
	return b.AddReviewer(ctx, c.pr, c.person.Ref(), c.required)
}

// workingText is the footer text while the confirmed action runs.
func (c *confirmState) workingText() string {
	switch c.kind {
	case confirmComplete:
		return fmt.Sprintf("completing PR #%d…", c.pr.ID)
	case confirmRequeue:
		return fmt.Sprintf("re-queuing %d build(s) of PR #%d…", len(c.evals), c.pr.ID)
	case confirmRemoveReviewer:
		return fmt.Sprintf("removing %s from PR #%d…", c.person.Name, c.pr.ID)
	case confirmRunPipeline:
		return fmt.Sprintf("starting %s on %s…", c.pipe.Name, c.branch)
	case confirmAbandon:
		return fmt.Sprintf("abandoning PR #%d…", c.pr.ID)
	case confirmAutoComplete:
		return fmt.Sprintf("turning %s auto-complete of PR #%d…", onOff(c.auto), c.pr.ID)
	case confirmDraft:
		if c.draft {
			return fmt.Sprintf("marking PR #%d as a draft…", c.pr.ID)
		}
		return fmt.Sprintf("publishing PR #%d…", c.pr.ID)
	}
	return fmt.Sprintf("updating the reviewers of PR #%d…", c.pr.ID)
}

// doneText says what a reviewer action did.
func (c *confirmState) doneText() string {
	switch {
	case c.kind == confirmRemoveReviewer:
		return "removed " + c.person.Name
	case c.required:
		return c.person.Name + " is now a required reviewer"
	}
	return c.person.Name + " is now an optional reviewer"
}

// actionVerb phrases a failed action: "<verb> PR #N failed".
func actionVerb(msg actionMsg) string {
	switch msg.kind {
	case confirmAutoComplete:
		return "turning " + onOff(msg.auto) + " auto-complete of"
	case confirmAbandon:
		return "abandoning"
	case confirmDraft:
		if msg.draft {
			return "marking as draft"
		}
		return "publishing"
	case confirmRequeue:
		return "re-queuing"
	case confirmAddReviewer:
		return "adding a reviewer to"
	case confirmRemoveReviewer:
		return "removing a reviewer from"
	}
	return "completing"
}

func (m *Model) onAction(msg actionMsg) tea.Cmd {
	m.working = ""
	if msg.kind == confirmRunPipeline {
		return m.onRunAction(msg)
	}
	if msg.err != nil {
		m.notice = fmt.Sprintf("%s PR #%d failed: %s", actionVerb(msg), msg.id, oneLine(msg.err.Error(), max(m.contentW()-30, 20)))
		return nil
	}
	if msg.kind == confirmAddReviewer || msg.kind == confirmRemoveReviewer {
		m.onReviewerChanged(msg)
		return nil
	}
	if msg.kind == confirmDraft {
		return m.onDraftChanged(msg)
	}
	if msg.kind == confirmAutoComplete {
		return m.onAutoCompleteChanged(msg)
	}
	if msg.kind == confirmAbandon {
		m.notice = fmt.Sprintf("PR #%d abandoned", msg.id)
		m.screen = screenList
		return m.reload()
	}
	if msg.kind == confirmComplete {
		m.invalidate(tabCompleted) // the PR now belongs on the Completed tab
		m.notice = fmt.Sprintf("PR #%d: completion requested (status: %s)", msg.id, msg.status)
		m.screen = screenList
		return m.reload()
	}
	m.notice = fmt.Sprintf("PR #%d: re-queued %d build(s)", msg.id, msg.count)
	delete(m.detailsAt, msg.id)
	var cmds []tea.Cmd
	if pr, ok := m.findPR(msg.id); ok {
		cmds = append(cmds, m.loadDetails(pr))
	}
	if m.bs != nil && m.bs.pr.ID == msg.id {
		cmds = append(cmds, m.loadBuild())
	}
	return tea.Batch(cmds...)
}

// onDraftChanged shows the new draft state at once and reloads the lists to confirm it.
func (m *Model) onDraftChanged(msg actionMsg) tea.Cmd {
	m.updatePR(msg.id, func(pr *ado.PR) { pr.IsDraft = msg.draft })
	m.notice = fmt.Sprintf("PR #%d published", msg.id)
	if msg.draft {
		m.notice = fmt.Sprintf("PR #%d is now a draft", msg.id)
	}
	return m.reload()
}

// onAutoCompleteChanged shows the new auto-complete state at once and reloads the lists to confirm it
// (they also say who set it, and whether the PR was merged right away).
func (m *Model) onAutoCompleteChanged(msg actionMsg) tea.Cmd {
	var by *ado.Identity
	if msg.auto {
		by = &ado.Identity{}
	}
	m.updatePR(msg.id, func(pr *ado.PR) { pr.AutoCompleteSetBy = by })
	m.notice = fmt.Sprintf("PR #%d: auto-complete is %s", msg.id, onOff(msg.auto))
	return m.reload()
}

// updatePR changes a loaded PR on every tab and redraws the detail screen.
func (m *Model) updatePR(id int, change func(*ado.PR)) {
	for _, list := range m.prs {
		for i := range list {
			if list[i].ID == id {
				change(&list[i])
			}
		}
	}
	m.refreshDetailContent()
}

// confirmText is the prompt shown while a confirmation is pending.
func (m *Model) confirmText() string {
	c := m.confirm
	if c.kind == confirmIssues {
		return fmt.Sprintf("PR #%d changed since claude started — send the current issues to it?  y send (not submitted) · n just open · esc cancel", c.pr.ID)
	}
	switch c.kind {
	case confirmAddReviewer:
		return c.addReviewerText()
	case confirmRunPipeline:
		return c.runText()
	case confirmDraft:
		return c.draftText()
	case confirmAutoComplete:
		return c.autoCompleteText()
	case confirmAbandon:
		return fmt.Sprintf("Abandon PR #%d “%s” (it is closed without merging; reviewers are notified)?  y confirm · n cancel", c.pr.ID, c.pr.Title)
	case confirmRemoveReviewer:
		return fmt.Sprintf("Remove %s from the reviewers of PR #%d (a vote they cast is dropped)?  y confirm · n cancel", c.person.Name, c.pr.ID)
	}
	if c.kind == confirmRequeue {
		return fmt.Sprintf("Re-queue %d build(s) of PR #%d (%s)?  y confirm · n cancel",
			len(c.evals), c.pr.ID, strings.Join(c.names, ", "))
	}
	return fmt.Sprintf("Complete PR #%d “%s” into %s?  %s",
		c.pr.ID, c.pr.Title, ado.Branch(c.pr.TargetRef), c.mergeOptionsText())
}

// mergeOptionsText lists the merge option toggles and the keys of the prompt.
func (c *confirmState) mergeOptionsText() string {
	return fmt.Sprintf("squash %s (s) · delete source branch %s (d) · y confirm · n cancel", checkbox(c.opts.Squash), checkbox(c.opts.DeleteBranch))
}

// autoCompleteText leaves out the PR's title so that the keys fit on the line.
func (c *confirmState) autoCompleteText() string {
	if !c.auto {
		return fmt.Sprintf("Turn off auto-complete of PR #%d?  y confirm · n cancel", c.pr.ID)
	}
	return fmt.Sprintf("Auto-complete PR #%d (merges once all policies pass, maybe at once)?  %s", c.pr.ID, c.mergeOptionsText())
}

func onOff(on bool) string {
	if on {
		return "on"
	}
	return "off"
}

func (c *confirmState) draftText() string {
	if c.draft {
		return fmt.Sprintf("Mark PR #%d “%s” as a draft?  y confirm · n cancel", c.pr.ID, c.pr.Title)
	}
	return fmt.Sprintf("Publish draft PR #%d “%s”? Reviewers will be notified.  y confirm · n cancel", c.pr.ID, c.pr.Title)
}

func checkbox(on bool) string {
	if on {
		return "[x]"
	}
	return "[ ]"
}

// readOnly reports (and explains) that a PR is no longer active, so it cannot be fixed, completed or rebuilt.
func (m *Model) readOnly(pr ado.PR) bool {
	if pr.Status == "active" {
		return false
	}
	m.notice = fmt.Sprintf("PR #%d is %s — it can only be viewed", pr.ID, pr.Status)
	return true
}

func (c *confirmState) addReviewerText() string {
	kind := "an optional"
	if c.required {
		kind = "a required"
	}
	if c.toggle {
		return fmt.Sprintf("Make %s %s reviewer of PR #%d?  y confirm · n cancel", c.person.Name, kind, c.pr.ID)
	}
	return fmt.Sprintf("Add %s as %s reviewer of PR #%d?  y confirm · n cancel", c.person.Name, kind, c.pr.ID)
}

func (m *Model) onRunAction(msg actionMsg) tea.Cmd {
	if msg.err != nil { // the form stays open with its values
		m.notice = fmt.Sprintf("starting %s failed: %s", msg.pipe.Name, oneLine(msg.err.Error(), max(m.contentW()-30, 20)))
		return nil
	}
	return m.onRunQueued(msg.pipe, msg.run)
}

// needDetails tells the user an action has to wait for the PR's details and starts loading them
// (tabs without the check columns do not load details in the background).
func (m *Model) needDetails(pr ado.PR) tea.Cmd {
	m.notice = "PR details are still loading — try again in a moment"
	return m.loadDetails(pr)
}
