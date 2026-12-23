package ado

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"
)

const runJSON = `{"buildNumber":"20261218.8","status":"completed","result":"failed","sourceBranch":"refs/pull/5/merge",
 "queueTime":"2026-12-18T12:00:00Z","startTime":"2026-12-18T12:01:00Z","finishTime":"2026-12-18T12:11:00Z",
 "definition":{"name":"sample"},"requestedFor":{"displayName":"Stu"}}`

const buildTimelineJSON = `{"records":[
 {"id":"t2","parentId":"j1","type":"Task","name":"Second","order":2,"state":"completed","result":"failed","errorCount":1,"warningCount":2,
  "issues":[{"type":"error","message":"boom"}],"log":{"id":9},"startTime":"2026-12-18T12:02:00Z","finishTime":"2026-12-18T12:03:00Z"},
 {"id":"t1","parentId":"j1","type":"Task","name":"First","order":1,"state":"completed","result":"succeeded"},
 {"id":"j1","parentId":"p1","type":"Job","name":"Build","order":1},
 {"id":"p1","parentId":"s1","type":"Phase","name":"Phase","order":1},
 {"id":"s1","type":"Stage","name":"Stage","order":1},
 {"id":"c1","parentId":"s1","type":"Checkpoint.Approval","name":"Approve","order":2},
 {"id":"orphan","parentId":"gone","type":"Stage","name":"Orphan","order":5}
]}`

func TestBuild(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"runs show --id 77": runJSON, "timeline": buildTimelineJSON}}
	pr := PR{}
	pr.Repository.Project.Name = "Demo"
	b, err := NewClient(f, "", "").Build(context.Background(), pr, 77)
	if err != nil {
		t.Fatal(err)
	}
	if b.Number != "20261218.8" || b.Result != "failed" || b.Definition != "sample" || b.RequestedBy != "Stu" || b.Branch != "refs/pull/5/merge" {
		t.Fatalf("header: %+v", b)
	}
	if len(b.Records) != 7 {
		t.Fatalf("records: %d", len(b.Records))
	}
	var second TimelineRecord
	for _, r := range b.Records {
		if r.ID == "t2" {
			second = r
		}
	}
	if second.LogID != 9 || second.Errors != 1 || second.Warnings != 2 || len(second.Issues) != 1 || second.Issues[0].Message != "boom" {
		t.Fatalf("record: %+v", second)
	}
}

func TestBuildErrors(t *testing.T) {
	ok := map[string]string{"runs show": runJSON, "timeline": buildTimelineJSON}
	for name, errs := range map[string]map[string]error{
		"run":      {"runs show": errors.New("run failed")},
		"timeline": {"timeline": errors.New("timeline failed")},
	} {
		f := &fakeRunner{responses: ok, errs: errs}
		if _, err := NewClient(f, "", "Demo").Build(context.Background(), PR{}, 1); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestTreeOrderingNestingAndHiding(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"runs show": runJSON, "timeline": buildTimelineJSON}}
	b, err := NewClient(f, "", "Demo").Build(context.Background(), PR{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range b.Tree() {
		got = append(got, strings.Repeat(">", r.Depth)+r.Name)
	}
	want := "Stage,>Build,>>First,>>Second,Orphan"
	if strings.Join(got, ",") != want {
		t.Fatalf("tree = %v, want %s", got, want)
	}
}

func TestRecordDuration(t *testing.T) {
	now := time.Date(2026, 12, 18, 12, 10, 0, 0, time.UTC)
	start := now.Add(-5 * time.Minute)
	if (TimelineRecord{}).Duration(now) != 0 {
		t.Fatal("not started: zero")
	}
	if got := (TimelineRecord{Start: start}).Duration(now); got != 5*time.Minute {
		t.Fatalf("running: %v", got)
	}
	if got := (TimelineRecord{Start: start, Finish: start.Add(time.Minute)}).Duration(now); got != time.Minute {
		t.Fatalf("finished: %v", got)
	}
}

func TestBuildLog(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"logId=4": `{"value":["a","b","c"]}`}}
	pr := PR{}
	pr.Repository.Project.Name = "Demo"
	got, err := NewClient(f, "", "").BuildLog(context.Background(), pr, 77, 4)
	if err != nil || got != "a\nb\nc" {
		t.Fatalf("got %q, %v", got, err)
	}
	if !strings.Contains(f.calls[0], "buildId=77") {
		t.Fatalf("call: %s", f.calls[0])
	}
	bad := &fakeRunner{errs: map[string]error{"logs": errors.New("x")}}
	if _, err := NewClient(bad, "", "Demo").BuildLog(context.Background(), pr, 1, 1); err == nil {
		t.Fatal("want error")
	}
}

func TestCompletePR(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"repos pr update": `{"status":"completed"}`}}
	c := NewClient(f, "org", "Demo")
	status, err := c.CompletePR(context.Background(), PR{ID: 5}, CompleteOptions{})
	if err != nil || status != "completed" {
		t.Fatalf("got %q, %v", status, err)
	}
	if strings.Contains(f.calls[0], "--squash") || strings.Contains(f.calls[0], "--delete-source-branch") {
		t.Fatalf("options must be absent by default: %s", f.calls[0])
	}
	if _, err := c.CompletePR(context.Background(), PR{ID: 5}, CompleteOptions{Squash: true, DeleteBranch: true}); err != nil {
		t.Fatal(err)
	}
	last := f.calls[1]
	for _, want := range []string{"--id 5", "--status completed", "--squash true", "--delete-source-branch true", "--org org", "--project Demo"} {
		if !strings.Contains(last, want) {
			t.Errorf("call missing %q: %s", want, last)
		}
	}
	bad := &fakeRunner{errs: map[string]error{"pr update": errors.New("TF401398: policies not met")}}
	if _, err := NewClient(bad, "", "").CompletePR(context.Background(), PR{ID: 5}, CompleteOptions{}); err == nil || !strings.Contains(err.Error(), "TF401398") {
		t.Fatalf("got %v", err)
	}
}

func TestSetDraft(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"repos pr update": ""}} // empty output must not be an error
	c := NewClient(f, "org", "Demo")
	for i, draft := range []bool{true, false} {
		if err := c.SetDraft(context.Background(), PR{ID: 5}, draft); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"--id 5", "--draft " + strconv.FormatBool(draft), "--org org", "--project Demo"} {
			if !strings.Contains(f.calls[i], want) {
				t.Errorf("call missing %q: %s", want, f.calls[i])
			}
		}
	}
	bad := &fakeRunner{errs: map[string]error{"pr update": errors.New("denied")}}
	if err := NewClient(bad, "", "").SetDraft(context.Background(), PR{ID: 5}, true); err == nil {
		t.Fatal("want error")
	}
}

func TestSetAutoComplete(t *testing.T) {
	for _, tc := range []struct {
		on   bool
		opts CompleteOptions
		want string
	}{
		{true, CompleteOptions{Squash: true, DeleteBranch: true}, "--auto-complete true --squash true --delete-source-branch true"},
		{true, CompleteOptions{Squash: true}, "--auto-complete true --squash true --delete-source-branch false"},
		{true, CompleteOptions{DeleteBranch: true}, "--auto-complete true --squash false --delete-source-branch true"},
		{false, CompleteOptions{Squash: true}, "--auto-complete false"},
	} {
		f := &fakeRunner{responses: map[string]string{"repos pr update": ""}} // empty output must not be an error
		if err := NewClient(f, "org", "Demo").SetAutoComplete(context.Background(), PR{ID: 5}, tc.on, tc.opts); err != nil {
			t.Fatal(err)
		}
		// The scope flags may stand anywhere; compare the call without them.
		got := strings.NewReplacer(" --org org", "", " --project Demo", "").Replace(f.calls[0])
		if !strings.Contains(got, "--id 5 "+tc.want) || strings.Contains(got, "--squash") != tc.on || got == f.calls[0] {
			t.Errorf("%+v: call %s", tc, f.calls[0])
		}
	}
	bad := &fakeRunner{errs: map[string]error{"pr update": errors.New("denied")}}
	if err := NewClient(bad, "", "").SetAutoComplete(context.Background(), PR{ID: 5}, true, CompleteOptions{}); err == nil {
		t.Fatal("want error")
	}
}

func TestAutoCompleteParsing(t *testing.T) {
	for in, want := range map[string]string{
		`{"pullRequestId":1}`:                                             "",
		`{"pullRequestId":1,"autoCompleteSetBy":null}`:                    "",
		`{"pullRequestId":1,"autoCompleteSetBy":{"displayName":"Ada L"}}`: "Ada L",
	} {
		var pr PR
		if err := json.Unmarshal([]byte(in), &pr); err != nil {
			t.Fatal(err)
		}
		if pr.AutoComplete() != (want != "") || (want != "" && pr.AutoCompleteSetBy.DisplayName != want) {
			t.Errorf("%s: %+v", in, pr.AutoCompleteSetBy)
		}
	}
}

func TestAbandonPR(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"repos pr update": ""}} // empty output must not be an error
	if err := NewClient(f, "org", "Demo").AbandonPR(context.Background(), PR{ID: 5}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"--id 5", "--status abandoned", "--org org", "--project Demo"} {
		if !strings.Contains(f.calls[0], want) {
			t.Errorf("call missing %q: %s", want, f.calls[0])
		}
	}
	bad := &fakeRunner{errs: map[string]error{"pr update": errors.New("denied")}}
	if err := NewClient(bad, "", "").AbandonPR(context.Background(), PR{ID: 5}); err == nil {
		t.Fatal("want error")
	}
}

func TestRequeue(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"policy queue": ""}} // empty output must not be an error
	if err := NewClient(f, "", "Demo").Requeue(context.Background(), PR{ID: 5}, "eval-1"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.calls[0], "policy queue --id 5 --evaluation-id eval-1") {
		t.Fatalf("call: %s", f.calls[0])
	}
	bad := &fakeRunner{errs: map[string]error{"policy queue": errors.New("denied")}}
	if err := NewClient(bad, "", "").Requeue(context.Background(), PR{ID: 5}, "e"); err == nil {
		t.Fatal("want error")
	}
}

func TestPoliciesCarryEvaluationID(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"policy list": `[{"status":"rejected","evaluationId":"ev-9","configuration":{"type":{"displayName":"Build"}},"context":{"buildId":3}}]`}}
	ps, err := NewClient(f, "", "").Policies(context.Background(), PR{ID: 1})
	if err != nil || ps[0].EvaluationID != "ev-9" {
		t.Fatalf("got %+v, %v", ps, err)
	}
}
