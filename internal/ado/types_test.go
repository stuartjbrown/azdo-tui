package ado

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestCounts(t *testing.T) {
	pr := PR{Reviewers: []Reviewer{
		{Vote: VoteApproved}, {Vote: VoteApproved}, {Vote: VoteApprovedSuggestions},
		{Vote: VoteWaiting}, {Vote: VoteRejected}, {Vote: VoteNone},
	}}
	want := ReviewCounts{Approved: 2, Suggestions: 1, Waiting: 1, Rejected: 1, Pending: 1}
	if got := pr.Counts(); got != want {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestBranch(t *testing.T) {
	for in, want := range map[string]string{
		"refs/heads/feat/x": "feat/x",
		"refs/heads/":       "refs/heads/",
		"main":              "main",
	} {
		if got := Branch(in); got != want {
			t.Errorf("Branch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestChecks(t *testing.T) {
	tests := []struct {
		name     string
		policies []Policy
		want     CheckState
	}{
		{"none", nil, CheckNone},
		{"not applicable only", []Policy{{Status: "notApplicable"}}, CheckNone},
		{"passing", []Policy{{Status: "approved"}, {Status: "approved"}}, CheckPassing},
		{"running beats passing", []Policy{{Status: "approved"}, {Status: "running"}}, CheckRunning},
		{"queued counts as running", []Policy{{Status: "queued"}}, CheckRunning},
		{"running then queued stays running", []Policy{{Status: "running"}, {Status: "queued"}}, CheckRunning},
		{"rejected wins", []Policy{{Status: "running"}, {Status: "rejected"}}, CheckFailing},
		{"broken is failing", []Policy{{Status: "broken"}}, CheckFailing},
		{"passing after running keeps running", []Policy{{Status: "running"}, {Status: "approved"}}, CheckRunning},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := (Details{Policies: tc.policies}).Checks(); got != tc.want {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestThreadActive(t *testing.T) {
	for status, want := range map[string]bool{"active": true, "pending": true, "fixed": false, "closed": false, "": false} {
		if got := (Thread{Status: status}).Active(); got != want {
			t.Errorf("Active(%q) = %v", status, got)
		}
	}
}

func TestCommandErrorMessages(t *testing.T) {
	inner := errors.New("exit status 1")
	withStderr := &CommandError{Args: []string{"repos", "pr"}, Stderr: "not logged in", Err: inner}
	if got := withStderr.Error(); got != "az repos pr: not logged in" {
		t.Fatalf("got %q", got)
	}
	noStderr := &CommandError{Args: []string{"x"}, Err: inner}
	if got := noStderr.Error(); got != "az x: exit status 1" {
		t.Fatalf("got %q", got)
	}
	if !errors.Is(noStderr, inner) {
		t.Fatal("Unwrap should expose the inner error")
	}
}

func TestExecRunner(t *testing.T) {
	// Use /bin/sh as a stand-in for az: it echoes its args to stdout and warns on stderr.
	script := t.TempDir() + "/fake-az"
	body := "#!/bin/sh\necho warning >&2\necho \"$@\"\n"
	writeExecutable(t, script, body)
	out, err := ExecRunner{Binary: script}.Run(context.Background(), "repos", "pr")
	if err != nil {
		t.Fatal(err)
	}
	got := strings.TrimSpace(string(out))
	if got != "repos pr --detect false -o json" {
		t.Fatalf("stdout = %q (stderr must not leak, detect/json flags must be added)", got)
	}
	out, err = ExecRunner{Binary: script}.Run(context.Background(), "ad", "signed-in-user", "show")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "ad signed-in-user show -o json" {
		t.Fatalf("az ad must not get --detect: %q", got)
	}
	out, err = ExecRunner{Binary: script}.Run(context.Background(), "devops", "configure", "-l")
	if err != nil || strings.TrimSpace(string(out)) != "devops configure -l -o json" {
		t.Fatalf("az devops configure takes no --detect: %q, %v", out, err)
	}
	out, err = ExecRunner{Binary: script}.Run(context.Background(), "devops", "invoke")
	if err != nil || strings.TrimSpace(string(out)) != "devops invoke --detect false -o json" {
		t.Fatalf("other devops commands do: %q, %v", out, err)
	}
	out, err = ExecRunner{Binary: script}.Run(context.Background())
	if err != nil || strings.TrimSpace(string(out)) != "-o json" {
		t.Fatalf("no args: %q, %v", out, err)
	}

	fail := t.TempDir() + "/fail-az"
	writeExecutable(t, fail, "#!/bin/sh\necho 'please login' >&2\nexit 3\n")
	_, err = ExecRunner{Binary: fail}.Run(context.Background(), "x")
	var ce *CommandError
	if !errors.As(err, &ce) || ce.Stderr != "please login" {
		t.Fatalf("want CommandError with stderr, got %v", err)
	}
}

func TestExecRunnerDefaultsToAz(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := ExecRunner{}.Run(context.Background(), "x")
	var ce *CommandError
	if !errors.As(err, &ce) {
		t.Fatalf("want CommandError when az is missing, got %v", err)
	}
}

const realListRepoURL = "https://dev.azure.com/contoso/11111111-1111-1111-1111-111111111111/_apis/git/repositories/22222222-2222-2222-2222-222222222222"

func TestRepositoryURLsAreDerivedWhenTheListEndpointOmitsThem(t *testing.T) {
	r := Repository{Name: "sample-service", URL: realListRepoURL}
	r.Project.Name = "Demo"
	const want = "https://dev.azure.com/contoso/Demo/_git/sample-service"
	if r.Web() != want || r.Remote() != want {
		t.Fatalf("Web=%q Remote=%q, want %q", r.Web(), r.Remote(), want)
	}

	// Explicit values always win.
	r.WebURL, r.RemoteURL = "https://web", "https://remote"
	if r.Web() != "https://web" || r.Remote() != "https://remote" {
		t.Fatalf("explicit: Web=%q Remote=%q", r.Web(), r.Remote())
	}
	r.RemoteURL = ""
	if r.Remote() != "https://web" {
		t.Fatalf("Remote should fall back to the web URL, got %q", r.Remote())
	}

	// Names are path-escaped.
	spaced := Repository{Name: "my repo", URL: realListRepoURL}
	spaced.Project.Name = "My Project"
	if got := spaced.Web(); got != "https://dev.azure.com/contoso/My%20Project/_git/my%20repo" {
		t.Fatalf("escaping: %q", got)
	}
}

func TestRepositoryURLsUnderivable(t *testing.T) {
	named := func(url string) Repository {
		r := Repository{Name: "r", URL: url}
		r.Project.Name = "p"
		return r
	}
	for name, r := range map[string]Repository{
		"no url":          named(""),
		"not a rest url":  named("https://dev.azure.com/org/proj/_git/r"),
		"no scheme":       named("org/projectId/_apis/git/repositories/x"),
		"no project path": named("https://host/_apis/git/repositories/x"),
		"no repository":   {URL: realListRepoURL},
		"no project name": {Name: "r", URL: realListRepoURL},
		"project id only": named("https:///_apis/x"),
	} {
		if r.Web() != "" || r.Remote() != "" {
			t.Errorf("%s: Web=%q Remote=%q, want empty", name, r.Web(), r.Remote())
		}
	}
}

// listJSON is the repository part of a real `az repos pr list` item: remoteUrl is null and webUrl is absent.
const listJSON = `[{"pullRequestId": 12345, "title": "t", "creationDate": "2026-12-16T10:00:00Z",
 "createdBy": {"uniqueName": "me@x.de"},
 "repository": {"id": "22222222", "name": "sample-service", "remoteUrl": null, "sshUrl": null,
   "project": {"name": "Demo"}, "url": "` + realListRepoURL + `"}}]`

func TestListedPRsExposeDerivedRepositoryURLs(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--creator": listJSON}}
	page, err := NewClient(f, "", "").List(context.Background(), "me@x.de", ListQuery{Role: RoleCreator, Status: "active", Top: 100})
	prs := page.PRs
	if err != nil || len(prs) != 1 {
		t.Fatalf("got %v, %v", prs, err)
	}
	if got := prs[0].Repository.Remote(); got != "https://dev.azure.com/contoso/Demo/_git/sample-service" {
		t.Fatalf("Remote() = %q", got)
	}
}

func TestConflictDescribe(t *testing.T) {
	for typ, want := range map[string]string{
		"editEdit": "edited in both", "addAdd": "added in both", "editDelete": "edited and deleted",
		"deleteEdit": "edited and deleted", "renameRename": "renamed in both", "somethingNew": "somethingNew",
	} {
		if got := (Conflict{Type: typ}).Describe(); got != want {
			t.Errorf("%s: %q, want %q", typ, got, want)
		}
	}
	if !(PR{MergeStatus: "conflicts"}).HasConflicts() || (PR{MergeStatus: "succeeded"}).HasConflicts() {
		t.Fatal("HasConflicts")
	}
}
