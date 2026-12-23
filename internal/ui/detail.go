package ui

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

// renderDetail builds the scrollable content of the detail screen.
func renderDetail(pr ado.PR, d ado.Details, loaded bool, failed []ado.FailedBuild, now time.Time, width int) string {
	wrap := lipgloss.NewStyle().Width(max(width-2, 20))
	var b strings.Builder

	fmt.Fprintf(&b, "%s %s\n", styleCyan.Render(fmt.Sprintf("#%d", pr.ID)), styleBold.Render(pr.Title))
	fmt.Fprintf(&b, "%s  %s → %s\n", styleDim.Render(pr.Repository.Name), ado.Branch(pr.SourceRef), ado.Branch(pr.TargetRef))
	status := pr.Status
	if pr.IsDraft {
		status = "draft"
	}
	if !pr.ClosedDate.IsZero() {
		status += " " + age(now, pr.ClosedDate) + " ago"
	}
	fmt.Fprintf(&b, "%s · %s ago · status: %s · merge: %s\n", pr.CreatedBy.DisplayName, age(now, pr.CreationDate), status, mergeStyle(pr.MergeStatus).Render(pr.MergeStatus))
	if pr.AutoComplete() {
		b.WriteString(styleGreen.Render("auto-complete: on"))
		if by := pr.AutoCompleteSetBy.DisplayName; by != "" {
			b.WriteString(styleDim.Render(" (set by " + by + ")"))
		}
		b.WriteString("\n")
	}

	section(&b, "Description")
	if desc := strings.TrimSpace(pr.Description); desc != "" {
		b.WriteString(wrap.Render(desc) + "\n")
	} else {
		b.WriteString(styleDim.Render("(none)") + "\n")
	}

	section(&b, "Reviewers")
	anyRequired := false
	for _, r := range pr.Reviewers {
		text, style := voteText(r.Vote)
		marker := " "
		if r.IsRequired {
			marker, anyRequired = styleYellow.Render("★"), true
		}
		fmt.Fprintf(&b, "  %s %s %s\n", style.Render(fmt.Sprintf("%-28s", text)), marker, r.DisplayName)
	}
	if len(pr.Reviewers) == 0 {
		b.WriteString(styleDim.Render("  none") + "\n")
	}
	if anyRequired {
		b.WriteString(styleDim.Render("  ★ required reviewer") + "\n")
	}

	writeMerge(&b, pr, d, loaded)

	if !loaded {
		section(&b, "Checks & comments")
		b.WriteString(styleDim.Render("  loading…") + "\n")
		return b.String()
	}
	if d.Err != nil {
		b.WriteString("\n" + styleRed.Render("Could not load all details: "+d.Err.Error()) + "\n")
	}
	writePolicies(&b, d, failed, wrap)
	writeThreadsDetail(&b, d, wrap)
	return b.String()
}

// mergeStyle colours ADO's merge status: problems red, success green, anything else dim.
func mergeStyle(status string) lipgloss.Style {
	switch status {
	case "conflicts", "failure", "rejectedByPolicy":
		return styleRed
	case "succeeded":
		return styleGreen
	}
	return styleDim
}

// writeMerge lists the files that conflict with the target branch, or the merge failure ADO reports.
func writeMerge(b *strings.Builder, pr ado.PR, d ado.Details, loaded bool) {
	if !pr.HasConflicts() && pr.MergeFailureMessage == "" {
		return
	}
	title := "Merge problem"
	if pr.HasConflicts() {
		title = "Merge conflicts"
		if loaded && len(d.Conflicts) > 0 {
			title += fmt.Sprintf(" (%d)", len(d.Conflicts))
		}
	}
	section(b, title)
	if pr.MergeFailureMessage != "" {
		b.WriteString("  " + styleRed.Render(oneLine(pr.MergeFailureMessage, 200)) + "\n")
	}
	switch {
	case !pr.HasConflicts():
	case !loaded:
		b.WriteString(styleDim.Render("  loading…") + "\n")
	case len(d.Conflicts) == 0:
		b.WriteString(styleDim.Render("  conflicts with "+ado.Branch(pr.TargetRef)+" (file list unavailable)") + "\n")
	default:
		for _, c := range d.Conflicts {
			fmt.Fprintf(b, "  %s %s  %s\n", styleRed.Render("✖"), c.Path, styleDim.Render(c.Describe()))
		}
	}
}

func section(b *strings.Builder, title string) {
	b.WriteString("\n" + styleTitle.Render(title) + "\n")
}

// policyLabel words an ADO policy status for the kind of policy. ADO reuses
// one vocabulary (approved, rejected, queued, ...) for everything, which reads
// badly for builds ("approved") and reviewers ("queued").
func policyLabel(p ado.Policy) string {
	switch p.Status {
	case "notApplicable":
		return "n/a"
	case "broken":
		return "error"
	}
	name := strings.ToLower(p.Name)
	switch {
	case p.IsBuild() || name == "build":
		return pick(p.Status, "passed", "failed", "queued", "running")
	case strings.Contains(name, "reviewers"):
		return pick(p.Status, "approved", "rejected", "waiting for reviews", "running")
	case strings.Contains(name, "comment"):
		return pick(p.Status, "all resolved", "unresolved comments", "pending", "running")
	default:
		return pick(p.Status, "passed", "failed", "pending", "running")
	}
}

// pick returns the label for an approved/rejected/queued/running status, or the raw status if unknown.
func pick(status, approved, rejected, queued, running string) string {
	switch status {
	case "approved":
		return approved
	case "rejected":
		return rejected
	case "queued":
		return queued
	case "running":
		return running
	}
	return status
}

func policyStyle(p ado.Policy) lipgloss.Style {
	switch {
	case p.Failed():
		return styleRed
	case p.Status == "approved":
		return styleGreen
	case p.Status == "running" || p.Status == "queued":
		return styleYellow
	default:
		return styleDim
	}
}

func writePolicies(b *strings.Builder, d ado.Details, failed []ado.FailedBuild, wrap lipgloss.Style) {
	section(b, "Checks")
	if len(d.Policies) == 0 {
		b.WriteString(styleDim.Render("  none") + "\n")
	}
	for _, p := range d.Policies {
		blocking := ""
		if p.IsBlocking {
			blocking = styleDim.Render(" (blocking)")
		}
		build := ""
		if p.IsBuild() {
			build = styleDim.Render(fmt.Sprintf(" build %d", p.BuildID))
		}
		fmt.Fprintf(b, "  %s %s%s%s\n", policyStyle(p).Render(fmt.Sprintf("%-20s", policyLabel(p))), p.Name, blocking, build)
	}
	for _, f := range failed {
		for _, s := range f.Steps {
			writeFailedStep(b, f.BuildID, s, wrap)
		}
	}
}

func writeFailedStep(b *strings.Builder, buildID int, s ado.FailedStep, wrap lipgloss.Style) {
	fmt.Fprintf(b, "\n  %s\n", styleRed.Render(fmt.Sprintf("Build %d failed in step %q", buildID, s.Name)))
	for _, e := range s.Errors {
		b.WriteString(wrap.Render("    "+styleRed.Render("✖ ")+e) + "\n")
	}
	if s.LogTail == "" {
		return
	}
	b.WriteString(styleDim.Render("    last log lines:") + "\n")
	for _, line := range strings.Split(s.LogTail, "\n") {
		b.WriteString(wrap.Render(styleDim.Render("      "+line)) + "\n")
	}
}

func writeThreadsDetail(b *strings.Builder, d ado.Details, wrap lipgloss.Style) {
	active, total := d.CommentCounts()
	section(b, fmt.Sprintf("Comments (%d active of %d)", active, total))
	if total == 0 {
		b.WriteString(styleDim.Render("  none") + "\n")
	}
	for _, t := range d.Threads {
		style := styleDim
		if t.Active() {
			style = styleRed
		}
		fmt.Fprintf(b, "\n  %s %s\n", style.Render("["+threadStatus(t)+"]"), threadWhere(t))
		for _, c := range t.Comments {
			fmt.Fprintf(b, "    %s %s\n", styleBold.Render(c.Author), styleDim.Render(c.Published.Format("2006-01-02 15:04")))
			b.WriteString(indent(wrap.Render(strings.TrimSpace(c.Content)), "      ") + "\n")
		}
	}
}

func threadStatus(t ado.Thread) string {
	if t.Status == "" {
		return "unknown"
	}
	return t.Status
}

func threadWhere(t ado.Thread) string {
	switch {
	case t.FilePath != "" && t.Line > 0:
		return fmt.Sprintf("%s:%d", t.FilePath, t.Line)
	case t.FilePath != "":
		return t.FilePath
	default:
		return "general"
	}
}

func indent(s, prefix string) string {
	return prefix + strings.ReplaceAll(s, "\n", "\n"+prefix)
}
