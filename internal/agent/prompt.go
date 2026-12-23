package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// BuildSource fetches failing-build information (implemented by *ado.Client).
type BuildSource interface {
	FailedBuild(ctx context.Context, pr ado.PR, buildID int) (*ado.FailedBuild, error)
}

// Gather collects the failing step and log tail of every failed build policy.
// Failures to fetch a log are reported in the result rather than aborting, so
// the agent still learns that the build failed.
func Gather(ctx context.Context, src BuildSource, pr ado.PR, d ado.Details) []ado.FailedBuild {
	var out []ado.FailedBuild
	for _, p := range d.Policies {
		if ctx.Err() != nil {
			break // cancelled: the caller discards the result, so do not go on fetching builds
		}
		if !p.Failed() || !p.IsBuild() {
			continue
		}
		fb, err := src.FailedBuild(ctx, pr, p.BuildID)
		switch {
		case err != nil:
			out = append(out, ado.FailedBuild{BuildID: p.BuildID, Steps: []ado.FailedStep{{Name: "(unknown)", LogTail: "could not fetch the build log: " + err.Error()}}})
		case fb != nil:
			out = append(out, *fb)
		}
	}
	return out
}

// BuildPrompt renders the task given to Claude for a PR.
func BuildPrompt(pr ado.PR, d ado.Details, failed []ado.FailedBuild, localBranch string) string {
	var b strings.Builder
	source := ado.Branch(pr.SourceRef)
	fmt.Fprintf(&b, "You are working on Azure DevOps pull request #%d \"%s\" in repository %s (%s -> %s).\n",
		pr.ID, pr.Title, pr.Repository.Name, source, ado.Branch(pr.TargetRef))
	fmt.Fprintf(&b, "The working directory is a git worktree on local branch %s, which tracks origin/%s.\n\n", localBranch, source)
	b.WriteString("Goal: make the pull request mergeable by fixing the failing checks, resolving any merge conflicts and addressing the active review comments listed below.\n")
	b.WriteString("Work interactively: explain what you plan to change, make focused changes, and run the project's tests before committing.\n")
	fmt.Fprintf(&b, "Do NOT push or reply to/resolve review threads without asking me first. To push, use: git push origin HEAD:%s\n\n", source)

	b.WriteString(Issues(pr, d, failed))
	return b.String()
}

// Issues lists everything that currently stands in the way of merging the PR:
// merge conflicts or failure, failing checks with every failed build step,
// reviewers who object, and active review comments.
func Issues(pr ado.PR, d ado.Details, failed []ado.FailedBuild) string {
	var b strings.Builder
	writeConflicts(&b, pr, d)
	writeMergeFailure(&b, pr)
	writeFailures(&b, d, failed)
	writeReviewerFeedback(&b, pr)
	writeThreads(&b, d)
	return b.String()
}

func writeMergeFailure(b *strings.Builder, pr ado.PR) {
	if pr.MergeFailureMessage != "" {
		fmt.Fprintf(b, "## Merge failure\nAzure DevOps could not merge the branch: %s\n\n", strings.TrimSpace(pr.MergeFailureMessage))
	}
}

func writeReviewerFeedback(b *strings.Builder, pr ado.PR) {
	var lines []string
	for _, r := range pr.Reviewers {
		switch {
		case r.Vote <= ado.VoteRejected:
			lines = append(lines, fmt.Sprintf("- %s: rejected", r.DisplayName))
		case r.Objects():
			lines = append(lines, fmt.Sprintf("- %s: waiting for the author", r.DisplayName))
		}
	}
	if len(lines) > 0 {
		b.WriteString("## Reviewer feedback\n" + strings.Join(lines, "\n") + "\n\n")
	}
}

func writeConflicts(b *strings.Builder, pr ado.PR, d ado.Details) {
	if !pr.HasConflicts() {
		return
	}
	target := ado.Branch(pr.TargetRef)
	fmt.Fprintf(b, "## Merge conflicts\nThe branch conflicts with origin/%s.\n", target)
	if len(d.Conflicts) == 0 {
		b.WriteString("The conflicting files are unknown; the merge below will show them.\n")
	}
	for _, c := range d.Conflicts {
		fmt.Fprintf(b, "- %s (%s)\n", c.Path, c.Describe())
	}
	fmt.Fprintf(b, "Fetch and merge it into this branch (git fetch origin && git merge origin/%s), resolve the conflicts and run the tests. Do not push without asking.\n\n", target)
}

func writeFailures(b *strings.Builder, d ado.Details, failed []ado.FailedBuild) {
	b.WriteString("## Failing checks\n")
	var listed bool
	for _, p := range d.Policies {
		if p.Failed() {
			listed = true
			fmt.Fprintf(b, "- %s: %s\n", p.Name, p.Status)
		}
	}
	if !listed {
		b.WriteString("None.\n")
	}
	for _, f := range failed {
		for _, s := range f.Steps {
			writeStep(b, f.BuildID, s)
		}
	}
	b.WriteString("\n")
}

func writeStep(b *strings.Builder, buildID int, s ado.FailedStep) {
	fmt.Fprintf(b, "\nBuild %d failed in step %q.", buildID, s.Name)
	if len(s.Errors) > 0 {
		b.WriteString(" Errors:")
	}
	b.WriteString("\n")
	for _, e := range s.Errors {
		fmt.Fprintf(b, "- %s\n", e)
	}
	if s.LogTail != "" {
		fmt.Fprintf(b, "Last log lines:\n```\n%s\n```\n", s.LogTail)
	}
}

func writeThreads(b *strings.Builder, d ado.Details) {
	b.WriteString("## Active review comments\n")
	var listed bool
	for _, t := range d.Threads {
		if !t.Active() {
			continue
		}
		listed = true
		fmt.Fprintf(b, "- %s\n", threadLocation(t))
		for _, c := range t.Comments {
			fmt.Fprintf(b, "  %s: %s\n", c.Author, strings.ReplaceAll(strings.TrimSpace(c.Content), "\n", "\n    "))
		}
	}
	if !listed {
		b.WriteString("None.\n")
	}
}

func threadLocation(t ado.Thread) string {
	switch {
	case t.FilePath != "" && t.Line > 0:
		return fmt.Sprintf("%s:%d (thread %d)", t.FilePath, t.Line, t.ID)
	case t.FilePath != "":
		return fmt.Sprintf("%s (thread %d)", t.FilePath, t.ID)
	default:
		return fmt.Sprintf("General comment (thread %d)", t.ID)
	}
}
