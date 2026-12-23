package agent

import (
	"fmt"
	"strings"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// IssueSig fingerprints the problems of a PR: two equal signatures mean the
// set of issues given to Claude has not changed. It covers the merge state,
// failed checks (including which build failed), active comment threads
// (including how many comments they hold) and objecting reviewers.
func IssueSig(pr ado.PR, d ado.Details) string {
	parts := []string{"merge:" + pr.MergeStatus + ":" + pr.MergeFailureMessage}
	for _, c := range d.Conflicts {
		parts = append(parts, "conflict:"+c.Path)
	}
	for _, p := range d.Policies {
		if p.Failed() {
			parts = append(parts, fmt.Sprintf("policy:%s:%s:%d", p.Name, p.Status, p.BuildID))
		}
	}
	for _, t := range d.Threads {
		if t.Active() {
			parts = append(parts, fmt.Sprintf("thread:%d:%d", t.ID, len(t.Comments)))
		}
	}
	for _, r := range pr.Reviewers {
		if r.Objects() {
			parts = append(parts, fmt.Sprintf("reviewer:%s:%d", r.DisplayName, r.Vote))
		}
	}
	return strings.Join(parts, "|")
}

// UpdateMessage is pasted into a running session when the PR's issues changed since it started.
func UpdateMessage(pr ado.PR, d ado.Details, failed []ado.FailedBuild) string {
	return "The pull request has changed since you started. These are its current issues:\n\n" + Issues(pr, d, failed)
}
