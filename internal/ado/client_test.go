package ado

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeRunner returns canned output keyed by a substring of the joined args.
type fakeRunner struct {
	responses map[string]string
	errs      map[string]error
	mu        sync.Mutex
	calls     []string
}

func (f *fakeRunner) Run(_ context.Context, args ...string) ([]byte, error) {
	joined := strings.Join(args, " ")
	f.mu.Lock()
	f.calls = append(f.calls, joined)
	f.mu.Unlock()
	for key, err := range f.errs {
		if strings.Contains(joined, key) {
			return nil, err
		}
	}
	for key, out := range f.responses {
		if strings.Contains(joined, key) {
			return []byte(out), nil
		}
	}
	return nil, errors.New("unexpected call: " + joined)
}

const prListJSON = `[
 {"pullRequestId": 1, "title": "old", "creationDate": "2026-12-01T10:00:00Z",
  "createdBy": {"uniqueName": "me@x.de"}, "repository": {"id": "r1", "name": "repo"}},
 {"pullRequestId": 2, "title": "new", "creationDate": "2026-12-10T10:00:00Z",
  "createdBy": {"uniqueName": "ME@x.de"}, "repository": {"id": "r1", "name": "repo"}},
 {"pullRequestId": 3, "title": "theirs", "creationDate": "2026-12-05T10:00:00Z",
  "createdBy": {"uniqueName": "other@x.de"}, "repository": {"id": "r2", "name": "repo2"}}
]`

func TestCurrentUser(t *testing.T) {
	tests := []struct {
		name    string
		runner  *fakeRunner
		want    string
		wantErr string
	}{
		{"ok", &fakeRunner{responses: map[string]string{"signed-in-user": `{"userPrincipalName":"me@x.de"}`}}, "me@x.de", ""},
		{"empty upn", &fakeRunner{responses: map[string]string{"signed-in-user": `{}`}}, "", "az login"},
		{"az fails", &fakeRunner{errs: map[string]error{"signed-in-user": errors.New("boom")}}, "", "boom"},
		{"bad json", &fakeRunner{responses: map[string]string{"signed-in-user": `nope`}}, "", "decoding output"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewClient(tc.runner, "", "").CurrentUser(context.Background())
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestListPassesScopeStatusAndPaging(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--creator me@x.de": prListJSON}}
	page, err := NewClient(f, "https://dev.azure.com/o", "Demo").List(context.Background(), "me@x.de",
		ListQuery{Role: RoleCreator, Status: "completed", Skip: 100, Top: 50})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--org https://dev.azure.com/o", "--project Demo", "--status completed", "--top 50", "--skip 100"} {
		if !strings.Contains(f.calls[0], want) {
			t.Errorf("missing %q in %s", want, f.calls[0])
		}
	}
	// The server's order is kept: sorting is the caller's business.
	if len(page.PRs) != 3 || page.PRs[0].ID != 1 || page.PRs[2].ID != 3 || page.Raw != 3 {
		t.Fatalf("unexpected page: %+v", page)
	}
}

func TestListMoreMeansTheServerFilledThePage(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--creator": prListJSON}} // 3 PRs
	c := NewClient(f, "", "")
	for top, want := range map[int]bool{3: true, 2: true, 4: false, 100: false} {
		page, err := c.List(context.Background(), "me@x.de", ListQuery{Role: RoleCreator, Status: "active", Top: top})
		if err != nil || page.More != want {
			t.Errorf("top=%d: More=%v err=%v, want %v", top, page.More, err, want)
		}
	}
	if page, _ := c.List(context.Background(), "me@x.de", ListQuery{Role: RoleCreator, Status: "active"}); page.More {
		t.Error("a zero page size can never have more")
	}
}

func TestListReviewerDropsOwnPRsButCountsThemForPaging(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--reviewer me@x.de": prListJSON}}
	page, err := NewClient(f, "", "").List(context.Background(), "me@x.de", ListQuery{Role: RoleReviewer, Status: "active", Top: 3})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.PRs) != 1 || page.PRs[0].ID != 3 {
		t.Fatalf("got %+v, want only PR 3", page.PRs)
	}
	if page.Raw != 3 || !page.More {
		t.Fatalf("paging must use the unfiltered count: Raw=%d More=%v", page.Raw, page.More)
	}
}

func TestListParsesClosedDate(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--status completed": `[{"pullRequestId": 5, "status": "completed",
	  "creationDate": "2026-12-01T10:00:00Z", "closedDate": "2026-12-03T12:30:00Z", "createdBy": {"uniqueName": "me@x.de"}}]`}}
	page, err := NewClient(f, "", "").List(context.Background(), "me@x.de", ListQuery{Role: RoleCreator, Status: "completed", Top: 50})
	if err != nil || len(page.PRs) != 1 || page.PRs[0].ClosedDate.Format(time.RFC3339) != "2026-12-03T12:30:00Z" {
		t.Fatalf("got %+v, %v", page, err)
	}
}

func TestListErrors(t *testing.T) {
	f := &fakeRunner{errs: map[string]error{"pr list": errors.New("no auth")}}
	if _, err := NewClient(f, "", "").List(context.Background(), "a", ListQuery{Role: RoleCreator, Status: "active", Top: 1}); err == nil {
		t.Fatal("want error")
	}
	if _, err := NewClient(f, "", "").List(context.Background(), "a", ListQuery{Role: "owner", Status: "active", Top: 1}); err == nil ||
		!strings.Contains(err.Error(), "unknown role") {
		t.Fatalf("unknown role not rejected: %v", err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("an invalid query must not call az: %v", f.calls)
	}
}

func TestCurrentUserFallsBackToTheAccountName(t *testing.T) {
	graphDown := map[string]error{"signed-in-user": errors.New("graph token expired")}
	ok := &fakeRunner{errs: graphDown, responses: map[string]string{"account show": `{"user":{"name":"me@x.de","type":"user"}}`}}
	if got, err := NewClient(ok, "", "").CurrentUser(context.Background()); err != nil || got != "me@x.de" {
		t.Fatalf("got %q, %v", got, err)
	}
	for name, r := range map[string]*fakeRunner{
		"account fails":   {errs: map[string]error{"signed-in-user": errors.New("graph token expired"), "account show": errors.New("x")}},
		"account empty":   {errs: graphDown, responses: map[string]string{"account show": `{"user":{}}`}},
		"account no json": {errs: graphDown, responses: map[string]string{"account show": `nope`}},
	} {
		_, err := NewClient(r, "", "").CurrentUser(context.Background())
		if err == nil || !strings.Contains(err.Error(), "graph token expired") {
			t.Errorf("%s: the original Graph error should be reported, got %v", name, err)
		}
	}
}

const policiesJSON = `[
 {"status":"running","configuration":{"isBlocking":true,"type":{"displayName":"Build"}},"context":{"buildId":42}},
 {"status":"approved","configuration":{"isBlocking":false,"type":{"displayName":"Status"}},"context":null}
]`

const threadsJSON = `{"value":[
 {"id":1,"comments":[{"commentType":"system","content":"updated"}]},
 {"id":2,"status":"active","threadContext":{"filePath":"/a.cs","rightFileStart":{"line":7}},
  "comments":[{"commentType":"text","content":"fix this","author":{"displayName":"Rev"}},
              {"commentType":"text","content":"gone","isDeleted":true}]},
 {"id":3,"status":"fixed","threadContext":{"filePath":"/b.cs"},"comments":[{"commentType":"text","content":"done"}]},
 {"id":4,"status":"active","comments":[{"commentType":"text","content":"general"}]}
]}`

func TestPolicies(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"policy list --id 9": policiesJSON}}
	ps, err := NewClient(f, "", "").Policies(context.Background(), PR{ID: 9})
	if err != nil {
		t.Fatal(err)
	}
	if len(ps) != 2 || ps[0].BuildID != 42 || !ps[0].IsBuild() || !ps[0].IsBlocking || ps[0].Name != "Build" || ps[1].IsBuild() {
		t.Fatalf("unexpected policies: %+v", ps)
	}
	if _, err := NewClient(&fakeRunner{errs: map[string]error{"policy": errors.New("x")}}, "", "").Policies(context.Background(), PR{ID: 9}); err == nil {
		t.Fatal("want error")
	}
}

func TestThreadsFiltersSystemAndDeleted(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"pullRequestThreads": threadsJSON}}
	pr := PR{ID: 9, Repository: Repository{ID: "r1"}}
	pr.Repository.Project.Name = "Demo"
	c := NewClient(f, "org", "")
	ts, err := c.Threads(context.Background(), pr)
	if err != nil {
		t.Fatal(err)
	}
	if len(ts) != 3 {
		t.Fatalf("got %d threads, want 3: %+v", len(ts), ts)
	}
	if ts[0].FilePath != "/a.cs" || ts[0].Line != 7 || len(ts[0].Comments) != 1 || ts[0].Comments[0].Author != "Rev" {
		t.Fatalf("thread 0: %+v", ts[0])
	}
	if !strings.Contains(f.calls[0], "project=Demo repositoryId=r1 pullRequestId=9") || !strings.Contains(f.calls[0], "--org org") {
		t.Fatalf("route params wrong: %s", f.calls[0])
	}
	if _, err := NewClient(&fakeRunner{errs: map[string]error{"pullRequestThreads": errors.New("x")}}, "", "Demo").Threads(context.Background(), pr); err == nil {
		t.Fatal("want error")
	}
}

func TestProjectForPrefersClientProject(t *testing.T) {
	pr := PR{}
	pr.Repository.Project.Name = "FromPR"
	if got := NewClient(nil, "", "Cfg").projectFor(pr); got != "Cfg" {
		t.Fatalf("got %q", got)
	}
	if got := NewClient(nil, "", "").projectFor(pr); got != "FromPR" {
		t.Fatalf("got %q", got)
	}
}

func TestDetails(t *testing.T) {
	ok := &fakeRunner{responses: map[string]string{"policy list": policiesJSON, "pullRequestThreads": threadsJSON}}
	pr := PR{ID: 9}
	d := NewClient(ok, "", "Demo").Details(context.Background(), pr)
	if d.Err != nil || len(d.Policies) != 2 || len(d.Threads) != 3 {
		t.Fatalf("unexpected: %+v", d)
	}
	if active, total := d.CommentCounts(); active != 2 || total != 3 {
		t.Fatalf("counts = %d/%d", active, total)
	}

	polErr := &fakeRunner{errs: map[string]error{"policy list": errors.New("p")}, responses: map[string]string{"pullRequestThreads": threadsJSON}}
	if d := NewClient(polErr, "", "Demo").Details(context.Background(), pr); d.Err == nil || !strings.Contains(d.Err.Error(), "p") {
		t.Fatalf("policy error not surfaced: %v", d.Err)
	}
	thrErr := &fakeRunner{errs: map[string]error{"pullRequestThreads": errors.New("t")}, responses: map[string]string{"policy list": policiesJSON}}
	if d := NewClient(thrErr, "", "Demo").Details(context.Background(), pr); d.Err == nil {
		t.Fatal("thread error not surfaced")
	}
}

const timelineJSON = `{"records":[
 {"name":"ok","type":"Task","result":"succeeded","log":{"id":1}},
 {"name":"Stage","type":"Stage","result":"failed"},
 {"name":"nolog","type":"Task","result":"failed"},
 {"name":"Build","type":"Task","result":"failed","log":{"id":5}}
]}`

func TestFailedBuild(t *testing.T) {
	var lines []string
	for i := 0; i < 200; i++ {
		lines = append(lines, "line"+string(rune('A'+i%26)))
	}
	logJSON := `{"value":["` + strings.Join(lines, `","`) + `"]}`
	f := &fakeRunner{responses: map[string]string{"timeline": timelineJSON, "logs": logJSON}}
	fb, err := NewClient(f, "", "Demo").FailedBuild(context.Background(), PR{}, 42)
	if err != nil || fb == nil {
		t.Fatalf("got %v, %v", fb, err)
	}
	if len(fb.Steps) != 1 || fb.Steps[0].Name != "Build" || fb.BuildID != 42 || strings.Count(fb.Steps[0].LogTail, "\n") != logTailLines-1 {
		t.Fatalf("unexpected: %+v", fb.Steps)
	}
	if !strings.Contains(f.calls[1], "logId=5") {
		t.Fatalf("wrong log requested: %s", f.calls[1])
	}
}

func TestFailedBuildShortLogAndNoFailure(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"timeline": timelineJSON, "logs": `{"value":["a","b"]}`}}
	fb, err := NewClient(f, "", "Demo").FailedBuild(context.Background(), PR{}, 1)
	if err != nil || len(fb.Steps) != 1 || fb.Steps[0].LogTail != "a\nb" {
		t.Fatalf("got %+v, %v", fb, err)
	}
	none := &fakeRunner{responses: map[string]string{"timeline": `{"records":[{"name":"x","type":"Task","result":"succeeded"}]}`}}
	if fb, err := NewClient(none, "", "Demo").FailedBuild(context.Background(), PR{}, 1); fb != nil || err != nil {
		t.Fatalf("want nil,nil got %v,%v", fb, err)
	}
}

func TestFailedBuildErrors(t *testing.T) {
	tlErr := &fakeRunner{errs: map[string]error{"timeline": errors.New("t")}}
	if _, err := NewClient(tlErr, "", "Demo").FailedBuild(context.Background(), PR{}, 1); err == nil {
		t.Fatal("timeline error not surfaced")
	}
	logErr := &fakeRunner{responses: map[string]string{"timeline": timelineJSON}, errs: map[string]error{"logs": errors.New("l")}}
	if _, err := NewClient(logErr, "", "Demo").FailedBuild(context.Background(), PR{}, 1); err == nil {
		t.Fatal("log error not surfaced")
	}
}

// conflictsJSON is the shape of the real pullRequestConflicts response (unresolved conflicts have a null resolutionStatus).
const conflictsJSON = `{"count": 3, "value": [
 {"conflictId": 2, "conflictPath": "/ContractTests/approved-differences.md", "conflictType": "editEdit", "resolutionStatus": null},
 {"conflictId": 3, "conflictPath": "/done.cs", "conflictType": "addAdd", "resolutionStatus": "resolved"},
 {"conflictId": 4, "conflictType": "editDelete", "resolutionStatus": "unresolved"}
]}`

func TestConflicts(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"pullRequestConflicts": conflictsJSON}}
	got, err := NewClient(f, "", "Demo").Conflicts(context.Background(), PR{ID: 9, Repository: Repository{ID: "repo-id"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []Conflict{
		{ID: 2, Path: "/ContractTests/approved-differences.md", Type: "editEdit"},
		{ID: 4, Path: "(unknown file)", Type: "editDelete"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	if call := f.calls[0]; !strings.Contains(call, "repositoryId=repo-id") || !strings.Contains(call, "pullRequestId=9") || !strings.Contains(call, "project=Demo") {
		t.Fatalf("route parameters missing: %s", call)
	}

	if _, err := NewClient(&fakeRunner{errs: map[string]error{"pullRequestConflicts": errors.New("boom")}}, "", "Demo").Conflicts(context.Background(), PR{}); err == nil {
		t.Fatal("error expected")
	}
}

func TestDetailsFetchConflictsOnlyForConflictedPRs(t *testing.T) {
	responses := map[string]string{"policy list": policiesJSON, "pullRequestThreads": threadsJSON, "pullRequestConflicts": conflictsJSON}

	clean := &fakeRunner{responses: responses}
	if d := NewClient(clean, "", "Demo").Details(context.Background(), PR{ID: 9, MergeStatus: "succeeded"}); d.Err != nil || d.Conflicts != nil {
		t.Fatalf("clean PR: %+v", d)
	}
	for _, call := range clean.calls {
		if strings.Contains(call, "pullRequestConflicts") {
			t.Fatalf("no conflicts call expected for a clean PR: %v", clean.calls)
		}
	}

	conflicted := &fakeRunner{responses: responses}
	d := NewClient(conflicted, "", "Demo").Details(context.Background(), PR{ID: 9, MergeStatus: "conflicts"})
	if d.Err != nil || len(d.Conflicts) != 2 || len(d.Policies) != 2 || len(d.Threads) != 3 {
		t.Fatalf("conflicted PR: %+v", d)
	}

	failing := &fakeRunner{responses: responses, errs: map[string]error{"pullRequestConflicts": errors.New("no conflicts api")}}
	d = NewClient(failing, "", "Demo").Details(context.Background(), PR{ID: 9, MergeStatus: "conflicts"})
	if d.Err == nil || !strings.Contains(d.Err.Error(), "no conflicts api") || len(d.Policies) != 2 {
		t.Fatalf("conflict error should be reported without losing the rest: %+v", d)
	}
}

// multiStepJSON: 7 failed tasks. "Compile" has error and warning issues (one multi-line, one blank), "Pack" has errors but no log,
// "Orphan" has neither (skipped), and the 6th and 7th failures exceed the cap.
const multiStepJSON = `{"records":[
 {"name":"Compile","type":"Task","result":"failed","log":{"id":11},"issues":[
   {"type":"error","message":"CS1002: ; expected\n  at Foo.cs(1)"},
   {"type":"warning","message":"CS0168: unused"},
   {"type":"error","message":"\n \n"},
   {"type":"error","message":"CS1513: } expected"}]},
 {"name":"Pack","type":"Task","result":"failed","issues":[{"type":"error","message":"nothing to pack"}]},
 {"name":"Orphan","type":"Task","result":"failed"},
 {"name":"Test","type":"Task","result":"failed","log":{"id":12}},
 {"name":"Lint","type":"Task","result":"failed","log":{"id":13}},
 {"name":"Scan","type":"Task","result":"failed","log":{"id":14}},
 {"name":"Publish","type":"Task","result":"failed","log":{"id":15}},
 {"name":"Cleanup","type":"Task","result":"failed","log":{"id":16}}
]}`

func TestFailedBuildReportsEveryFailedStepWithBoundedOutput(t *testing.T) {
	var lines []string
	for i := 0; i < 200; i++ {
		lines = append(lines, fmt.Sprintf("l%d", i))
	}
	f := &fakeRunner{responses: map[string]string{"timeline": multiStepJSON, "logs": `{"value":["` + strings.Join(lines, `","`) + `"]}`}}
	fb, err := NewClient(f, "", "Demo").FailedBuild(context.Background(), PR{}, 5)
	if err != nil || fb == nil {
		t.Fatalf("got %v, %v", fb, err)
	}
	var names []string
	for _, s := range fb.Steps {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "Compile,Pack,Test,Lint,Scan" {
		t.Fatalf("steps = %s (orphan without log/errors is skipped, at most %d steps)", got, maxFailedSteps)
	}
	compile, pack, test := fb.Steps[0], fb.Steps[1], fb.Steps[2]
	if want := []string{"CS1002: ; expected", "CS1513: } expected"}; !reflect.DeepEqual(compile.Errors, want) {
		t.Fatalf("errors = %q, want %q (first line only, errors only, blanks skipped)", compile.Errors, want)
	}
	if strings.Count(compile.LogTail, "\n")+1 != logTailLines || strings.Count(test.LogTail, "\n")+1 != otherStepTailLines {
		t.Fatalf("tails: first %d lines, other %d lines", strings.Count(compile.LogTail, "\n")+1, strings.Count(test.LogTail, "\n")+1)
	}
	if !strings.HasSuffix(test.LogTail, "l199") {
		t.Fatalf("the tail must be the end of the log: %q", test.LogTail[len(test.LogTail)-10:])
	}
	if pack.LogTail != "" || !reflect.DeepEqual(pack.Errors, []string{"nothing to pack"}) {
		t.Fatalf("a step without a log keeps its errors only: %+v", pack)
	}
}

func TestFailedBuildCapsErrorsPerStep(t *testing.T) {
	var issues []string
	for i := 0; i < maxStepErrors+10; i++ {
		issues = append(issues, fmt.Sprintf(`{"type":"error","message":"e%d"}`, i))
	}
	tl := `{"records":[{"name":"Compile","type":"Task","result":"failed","issues":[` + strings.Join(issues, ",") + `]}]}`
	fb, err := NewClient(&fakeRunner{responses: map[string]string{"timeline": tl}}, "", "Demo").FailedBuild(context.Background(), PR{}, 1)
	if err != nil || len(fb.Steps[0].Errors) != maxStepErrors || fb.Steps[0].Errors[maxStepErrors-1] != fmt.Sprintf("e%d", maxStepErrors-1) {
		t.Fatalf("got %+v, %v", fb, err)
	}
}

func TestReviewerObjects(t *testing.T) {
	for vote, want := range map[int]bool{VoteApproved: false, VoteApprovedSuggestions: false, VoteNone: false, VoteWaiting: true, VoteRejected: true} {
		if got := (Reviewer{Vote: vote}).Objects(); got != want {
			t.Errorf("vote %d: %v, want %v", vote, got, want)
		}
	}
}
