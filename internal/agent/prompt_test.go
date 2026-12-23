package agent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

type fakeBuilds struct {
	results map[int]*ado.FailedBuild
	errs    map[int]error
	asked   []int
}

func (f *fakeBuilds) FailedBuild(_ context.Context, _ ado.PR, id int) (*ado.FailedBuild, error) {
	f.asked = append(f.asked, id)
	return f.results[id], f.errs[id]
}

func samplePR() ado.PR {
	return ado.PR{
		ID: 42, Title: "feat: thing", SourceRef: "refs/heads/feat/thing", TargetRef: "refs/heads/master",
		Repository: ado.Repository{Name: "sample-service"},
	}
}

func TestGather(t *testing.T) {
	d := ado.Details{Policies: []ado.Policy{
		{Name: "Build", Status: "rejected", BuildID: 1},
		{Name: "Build2", Status: "broken", BuildID: 2},
		{Name: "Build3", Status: "rejected", BuildID: 3},
		{Name: "Passing", Status: "approved", BuildID: 4},
		{Name: "Comments", Status: "rejected"},
	}}
	src := &fakeBuilds{
		results: map[int]*ado.FailedBuild{1: {BuildID: 1, Steps: []ado.FailedStep{{Name: "Compile", LogTail: "error CS1"}}}},
		errs:    map[int]error{2: errors.New("timeout")},
	}
	got := Gather(context.Background(), src, samplePR(), d)
	if len(got) != 2 {
		t.Fatalf("want 2 results (3 returned nil), got %+v", got)
	}
	if got[0].Steps[0].Name != "Compile" || got[0].Steps[0].LogTail != "error CS1" {
		t.Errorf("first: %+v", got[0])
	}
	if got[1].BuildID != 2 || !strings.Contains(got[1].Steps[0].LogTail, "could not fetch the build log: timeout") {
		t.Errorf("second: %+v", got[1])
	}
	if len(src.asked) != 3 {
		t.Errorf("only failed build policies should be queried, asked %v", src.asked)
	}
}

func TestBuildPromptFull(t *testing.T) {
	d := ado.Details{
		Policies: []ado.Policy{{Name: "Build", Status: "rejected", BuildID: 9}, {Name: "Status", Status: "approved"}},
		Threads: []ado.Thread{
			{ID: 1, Status: "active", FilePath: "/a.cs", Line: 12, Comments: []ado.Comment{{Author: "Rev", Content: "line one\nline two\n"}}},
			{ID: 2, Status: "pending", FilePath: "/b.cs", Comments: []ado.Comment{{Author: "Rev2", Content: "no line"}}},
			{ID: 3, Status: "active", Comments: []ado.Comment{{Author: "Rev3", Content: "general"}}},
			{ID: 4, Status: "fixed", FilePath: "/c.cs", Comments: []ado.Comment{{Author: "X", Content: "resolved already"}}},
		},
	}
	failed := []ado.FailedBuild{{BuildID: 9, Steps: []ado.FailedStep{{Name: "Compile", LogTail: "error CS1002"}}}}
	got := BuildPrompt(samplePR(), d, failed, "ado-pr/42")

	for _, want := range []string{
		`pull request #42 "feat: thing" in repository sample-service (feat/thing -> master)`,
		"local branch ado-pr/42, which tracks origin/feat/thing",
		"git push origin HEAD:feat/thing",
		"Do NOT push or reply",
		"- Build: rejected",
		`Build 9 failed in step "Compile"`,
		"error CS1002",
		"- /a.cs:12 (thread 1)",
		"  Rev: line one\n    line two",
		"- /b.cs (thread 2)",
		"- General comment (thread 3)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q\n---\n%s", want, got)
		}
	}
	for _, unwanted := range []string{"resolved already", "- Status: approved", "None."} {
		if strings.Contains(got, unwanted) {
			t.Errorf("prompt should not contain %q\n---\n%s", unwanted, got)
		}
	}
}

func TestBuildPromptNothingToFix(t *testing.T) {
	got := BuildPrompt(samplePR(), ado.Details{}, nil, "ado-pr/42")
	if strings.Count(got, "None.") != 2 {
		t.Fatalf("expected both sections to say None.\n%s", got)
	}
}

func TestBuildPromptMergeConflicts(t *testing.T) {
	pr := samplePR()
	pr.MergeStatus = "conflicts"
	d := ado.Details{Conflicts: []ado.Conflict{{Path: "/a.md", Type: "editEdit"}, {Path: "/b.cs", Type: "addAdd"}}}
	got := BuildPrompt(pr, d, nil, "ado-pr/42")
	for _, want := range []string{
		"resolving any merge conflicts",
		"## Merge conflicts", "conflicts with origin/master",
		"- /a.md (edited in both)", "- /b.cs (added in both)",
		"git fetch origin && git merge origin/master", "Do not push without asking",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt missing %q\n---\n%s", want, got)
		}
	}

	unknown := BuildPrompt(pr, ado.Details{}, nil, "ado-pr/42")
	if !strings.Contains(unknown, "conflicting files are unknown") {
		t.Errorf("unknown file list not explained:\n%s", unknown)
	}

	clean := BuildPrompt(samplePR(), d, nil, "ado-pr/42")
	if strings.Contains(clean, "## Merge conflicts") {
		t.Errorf("no conflict section for a mergeable PR:\n%s", clean)
	}
}

func TestIssuesListsEverythingThatBlocksTheMerge(t *testing.T) {
	pr := samplePR()
	pr.MergeStatus, pr.MergeFailureMessage = "conflicts", "Could not merge.\nSee the log."
	pr.Reviewers = []ado.Reviewer{
		{Identity: ado.Identity{DisplayName: "Rejecter"}, Vote: ado.VoteRejected},
		{Identity: ado.Identity{DisplayName: "Waiter"}, Vote: ado.VoteWaiting},
		{Identity: ado.Identity{DisplayName: "Happy"}, Vote: ado.VoteApproved},
		{Identity: ado.Identity{DisplayName: "Silent"}, Vote: ado.VoteNone},
	}
	d := ado.Details{
		Conflicts: []ado.Conflict{{Path: "/a.md", Type: "editEdit"}},
		Policies:  []ado.Policy{{Name: "Build", Status: "rejected", BuildID: 9}},
		Threads:   []ado.Thread{{ID: 1, Status: "active", FilePath: "/x.cs", Line: 3, Comments: []ado.Comment{{Author: "Rev", Content: "fix it"}}}},
	}
	failed := []ado.FailedBuild{{BuildID: 9, Steps: []ado.FailedStep{
		{Name: "Compile", Errors: []string{"CS1002: ; expected", "CS1513: } expected"}, LogTail: "tail one"},
		{Name: "Pack", Errors: []string{"nothing to pack"}},
		{Name: "Test", LogTail: "tail three"},
	}}}
	got := Issues(pr, d, failed)

	order := []string{
		"## Merge conflicts", "- /a.md (edited in both)",
		"## Merge failure", "Could not merge.\nSee the log.",
		"## Failing checks", "- Build: rejected",
		`Build 9 failed in step "Compile". Errors:`, "- CS1002: ; expected", "- CS1513: } expected", "Last log lines:\n```\ntail one\n```",
		`Build 9 failed in step "Pack". Errors:`, "- nothing to pack",
		`Build 9 failed in step "Test".` + "\nLast log lines:\n```\ntail three\n```",
		"## Reviewer feedback", "- Rejecter: rejected", "- Waiter: waiting for the author",
		"## Active review comments", "- /x.cs:3 (thread 1)", "  Rev: fix it",
	}
	pos := 0
	for _, want := range order {
		i := strings.Index(got[pos:], want)
		if i < 0 {
			t.Fatalf("%q missing or out of order after offset %d\n---\n%s", want, pos, got)
		}
		pos += i + len(want)
	}
	for _, unwanted := range []string{"Happy", "Silent", "Last log lines:\n```\n\n```"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("should not contain %q\n%s", unwanted, got)
		}
	}
	if !strings.Contains(BuildPrompt(pr, d, failed, "ado-pr/42"), got) {
		t.Error("the launch prompt must contain exactly these issues")
	}
}

func TestIssuesOmitsSectionsWithoutProblems(t *testing.T) {
	got := Issues(samplePR(), ado.Details{}, nil)
	for _, unwanted := range []string{"## Merge", "## Reviewer feedback"} {
		if strings.Contains(got, unwanted) {
			t.Errorf("unexpected %q\n%s", unwanted, got)
		}
	}
	if strings.Count(got, "None.") != 2 {
		t.Errorf("checks and comments say None.\n%s", got)
	}
}

func TestIssueSig(t *testing.T) {
	base := func() (ado.PR, ado.Details) {
		pr := samplePR()
		pr.MergeStatus = "succeeded"
		pr.Reviewers = []ado.Reviewer{{Identity: ado.Identity{DisplayName: "R"}, Vote: ado.VoteNone}}
		return pr, ado.Details{
			Policies: []ado.Policy{{Name: "Build", Status: "rejected", BuildID: 1}, {Name: "Status", Status: "approved"}},
			Threads:  []ado.Thread{{ID: 1, Status: "active", Comments: []ado.Comment{{Content: "a"}}}, {ID: 2, Status: "fixed"}},
		}
	}
	pr0, d0 := base()
	want := IssueSig(pr0, d0)
	if again := IssueSig(base()); again != want {
		t.Fatalf("not stable: %q vs %q", again, want)
	}

	for name, mutate := range map[string]func(*ado.PR, *ado.Details){
		"merge status":         func(p *ado.PR, _ *ado.Details) { p.MergeStatus = "conflicts" },
		"merge failure":        func(p *ado.PR, _ *ado.Details) { p.MergeFailureMessage = "x" },
		"conflict":             func(_ *ado.PR, d *ado.Details) { d.Conflicts = []ado.Conflict{{Path: "/a"}} },
		"new failing policy":   func(_ *ado.PR, d *ado.Details) { d.Policies[1].Status = "rejected" },
		"another build":        func(_ *ado.PR, d *ado.Details) { d.Policies[0].BuildID = 2 },
		"new comment":          func(_ *ado.PR, d *ado.Details) { d.Threads[0].Comments = append(d.Threads[0].Comments, ado.Comment{}) },
		"thread reactivated":   func(_ *ado.PR, d *ado.Details) { d.Threads[1].Status = "active" },
		"reviewer objects":     func(p *ado.PR, _ *ado.Details) { p.Reviewers[0].Vote = ado.VoteWaiting },
		"reviewer now rejects": func(p *ado.PR, _ *ado.Details) { p.Reviewers[0].Vote = ado.VoteRejected },
	} {
		pr, d := base()
		mutate(&pr, &d)
		if IssueSig(pr, d) == want {
			t.Errorf("%s must change the signature", name)
		}
	}

	for name, mutate := range map[string]func(*ado.PR, *ado.Details){
		"approval":        func(p *ado.PR, _ *ado.Details) { p.Reviewers[0].Vote = ado.VoteApproved },
		"passing policy":  func(_ *ado.PR, d *ado.Details) { d.Policies[1].Status = "running" },
		"resolved thread": func(_ *ado.PR, d *ado.Details) { d.Threads[1].Comments = []ado.Comment{{}} },
	} {
		pr, d := base()
		mutate(&pr, &d)
		if IssueSig(pr, d) != want {
			t.Errorf("%s is not an issue and must not change the signature", name)
		}
	}
}

func TestUpdateMessage(t *testing.T) {
	got := UpdateMessage(samplePR(), ado.Details{}, nil)
	if !strings.HasPrefix(got, "The pull request has changed since you started.") || !strings.Contains(got, "## Failing checks") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestGatherStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	src := &fakeBuilds{results: map[int]*ado.FailedBuild{1: {BuildID: 1}, 2: {BuildID: 2}}}
	d := ado.Details{Policies: []ado.Policy{
		{Name: "Build", Status: "rejected", BuildID: 1, IsBlocking: true},
		{Name: "Build", Status: "rejected", BuildID: 2, IsBlocking: true},
	}}
	cancel()
	if got := Gather(ctx, src, samplePR(), d); len(got) != 0 || len(src.asked) != 0 {
		t.Fatalf("a cancelled gather fetches nothing: %v %v", got, src.asked)
	}
}
