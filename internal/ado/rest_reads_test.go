package ado

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

const connectionJSON = `{"authenticatedUser":{"id":"me-id","properties":{"Account":{"$type":"System.String","$value":"me@x.de"}}}}`

// sameOverBoth runs a read over REST and through az and compares the results. It returns the REST calls.
func sameOverBoth[T any](t *testing.T, answers map[string][]answer, az map[string]string, read func(*Client) (T, error)) *fakeServer {
	t.Helper()
	c, server, runner := restSetup(answers, nil)
	got, err := read(c)
	if err != nil || len(runner.calls) != 0 {
		t.Fatalf("REST: %v, az calls %v", err, runner.calls)
	}
	want, err := read(NewClient(&fakeRunner{responses: az}, testOrg, "Demo"))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("%v\nREST %+v\naz   %+v", err, got, want)
	}
	return server
}

func wantCall(t *testing.T, s *fakeServer, want string) {
	t.Helper()
	if all := strings.Join(s.calls, "\n"); !strings.Contains(all, want) {
		t.Errorf("missing %s in\n%s", want, all)
	}
}

func TestCurrentUserOverRESTIsAskedOnce(t *testing.T) {
	c, server, runner := restSetup(map[string][]answer{"/_apis/connectionData": ok(connectionJSON)}, nil)
	for range 2 {
		if got, err := c.CurrentUser(context.Background()); err != nil || got != "me@x.de" {
			t.Fatalf("%q %v", got, err)
		}
	}
	if len(server.calls) != 1 || len(runner.calls) != 0 {
		t.Fatalf("%v %v", server.calls, runner.calls)
	}

	c, _, _ = restSetup(map[string][]answer{"/_apis/connectionData": {{status: 500}}}, map[string]string{"signed-in-user": `{"userPrincipalName":"me@x.de"}`})
	if got, err := c.CurrentUser(context.Background()); err != nil || got != "me@x.de" {
		t.Fatalf("the az lookup should answer instead: %q %v", got, err)
	}
}

func TestListOverREST(t *testing.T) {
	q := ListQuery{Role: RoleReviewer, Status: "active", Skip: 100, Top: 3}
	answers := map[string][]answer{"connectionData": ok(connectionJSON), "/git/pullrequests": ok(wrap(prListJSON))}
	server := sameOverBoth(t, answers, map[string]string{"pr list": prListJSON},
		func(c *Client) (Page, error) { return c.List(context.Background(), "ME@x.de", q) })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/git/pullrequests?%24skip=100&%24top=3&api-version=7.1&searchCriteria.reviewerId=me-id&searchCriteria.status=active")
}

func TestListOverRESTUsesTheConfiguredProjectOrTheWholeOrganization(t *testing.T) {
	for config, path := range map[string]string{"project = Cfg\n": "/o/Cfg/_apis/git/pullrequests", "": "/o/_apis/git/pullrequests"} {
		c, server, _ := restSetup(map[string][]answer{"connectionData": ok(connectionJSON), "/git/pullrequests": ok(wrap(prListJSON))},
			map[string]string{"devops configure": config})
		c.Project = ""
		if page, err := c.List(context.Background(), "me@x.de", ListQuery{Role: RoleCreator, Status: "active", Top: 9}); err != nil || page.Raw != 3 {
			t.Fatalf("%+v %v", page, err)
		}
		wantCall(t, server, path)
	}
}

func TestListOfSomeoneElseUsesAz(t *testing.T) {
	c, _, runner := restSetup(map[string][]answer{"connectionData": ok(connectionJSON)}, map[string]string{"--creator other@x.de": prListJSON})
	if page, err := c.List(context.Background(), "other@x.de", ListQuery{Role: RoleCreator, Status: "active", Top: 9}); err != nil || page.Raw != 3 || len(runner.calls) != 1 {
		t.Fatalf("%+v %v", page, err)
	}
}

func TestBuildsAndLogsOverREST(t *testing.T) {
	const run = `{"buildNumber":"1.2","status":"completed","result":"failed","definition":{"name":"ci"}}`
	const log = `{"count":2,"value":["a","b"]}`
	answers := map[string][]answer{"/builds/42?": ok(run), "/builds/42/timeline": ok(timelineJSON), "/builds/42/logs/5": ok(log)}
	az := map[string]string{"runs show": run, "timeline": timelineJSON, "logs": log}
	ctx, pr := context.Background(), restPR()
	server := sameOverBoth(t, answers, az, func(c *Client) (Build, error) { return c.Build(ctx, pr, 42) })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/build/builds/42?api-version=7.1")
	sameOverBoth(t, answers, az, func(c *Client) (*FailedBuild, error) { return c.FailedBuild(ctx, pr, 42) })
	server = sameOverBoth(t, answers, az, func(c *Client) (string, error) { return c.BuildLog(ctx, pr, 42, 5) })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/build/builds/42/logs/5?api-version=7.1")
}

func TestAQueuedBuildWithoutATimelineIsNotAnError(t *testing.T) {
	c, _, runner := restSetup(map[string][]answer{"/timeline": {{status: 204}}, "/builds/42?": ok(`{"status":"notStarted"}`)}, nil)
	if b, err := c.Build(context.Background(), restPR(), 42); err != nil || b.Status != "notStarted" || b.Records != nil || len(runner.calls) != 0 {
		t.Fatalf("%+v %v", b, err)
	}
}

func TestPipelineReadsOverREST(t *testing.T) {
	ctx, pipe := context.Background(), Pipeline{ID: 54, Project: "My Project"}
	server := sameOverBoth(t, map[string][]answer{"/build/definitions": ok(definitionsJSON)}, map[string]string{"definitions": definitionsJSON},
		func(c *Client) ([]Pipeline, error) { return c.Pipelines(ctx, "") })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/build/definitions?%24top=1000&api-version=7.1&includeLatestBuilds=true")

	const runs = `{"value":[{"id":1,"result":"failed"}]}`
	before := time.Date(2026, 12, 20, 7, 0, 0, 0, time.UTC)
	server = sameOverBoth(t, map[string][]answer{"/build/builds": ok(runs)}, map[string]string{"--resource builds": runs},
		func(c *Client) (RunPage, error) { return c.Runs(ctx, pipe, before) })
	wantCall(t, server, "GET https://dev.azure.com/o/My%20Project/_apis/build/builds?%24top=50&api-version=7.1&definitions=54&maxTime=2026-12-20T07%3A00%3A00Z&queryOrder=queueTimeDescending")

	const refs = `[{"name":"refs/heads/master"},{"name":"refs/heads/feat/a"}]`
	server = sameOverBoth(t, map[string][]answer{"/refs": ok(wrap(refs))}, map[string]string{"ref list": refs},
		func(c *Client) ([]string, error) { return c.Branches(ctx, "Demo", "repo-1") })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/git/repositories/repo-1/refs?api-version=7.1&filter=heads%2F")
}

func TestRunFormPreviewsOverRESTAndStillQueuesThroughAz(t *testing.T) {
	ctx, pipe := context.Background(), Pipeline{ID: 54, Project: "Demo"}
	server := sameOverBoth(t, map[string][]answer{"/build/definitions/54": ok(showJSON), "/pipelines/54/preview": ok(previewResponse(previewYAML))},
		map[string]string{"pipelines show": showJSON, "--resource preview": previewResponse(previewYAML)},
		func(c *Client) (RunForm, error) { return c.RunForm(ctx, pipe, "", nil) })
	wantCall(t, server, "POST https://dev.azure.com/o/Demo/_apis/pipelines/54/preview?api-version=7.1")
	var body runBody
	if err := json.Unmarshal([]byte(server.bodies[1]), &body); err != nil || !body.PreviewRun {
		t.Fatalf("a preview must say so, or it would start a run: %v %s", err, server.bodies[1])
	}
}

func TestReviewersAndPeopleOverREST(t *testing.T) {
	const reviewers = `[{"displayName":"A","id":"g1","vote":10,"isRequired":true}]`
	ctx := context.Background()
	server := sameOverBoth(t, map[string][]answer{"/reviewers": ok(wrap(reviewers))}, map[string]string{"reviewer list": reviewers},
		func(c *Client) ([]Reviewer, error) { return c.Reviewers(ctx, restPR()) })
	wantCall(t, server, "GET https://dev.azure.com/o/Demo/_apis/git/repositories/r1/pullRequests/9/reviewers?api-version=7.1")
	server = sameOverBoth(t, map[string][]answer{"IdentityPicker": ok(peopleJSON)}, map[string]string{"IdentityPicker": peopleJSON},
		func(c *Client) ([]Person, error) { return c.SearchPeople(ctx, restPR(), "konst") })
	wantCall(t, server, "POST https://dev.azure.com/o/_apis/IdentityPicker/Identities?api-version=7.1-preview.1")
	if !strings.Contains(server.bodies[0], `"query":"konst"`) {
		t.Fatal(server.bodies[0])
	}
}

// Changes must never go over REST: a lost connection would leave it unknown whether they were applied, and the
// fallback would apply them a second time.
func TestChangesOnlyEverUseAz(t *testing.T) {
	c, server, runner := restSetup(nil, map[string]string{"": `{}`})
	ctx, pr := context.Background(), restPR()
	_, errComplete := c.CompletePR(ctx, pr, CompleteOptions{})
	_, errQueue := c.QueueRun(ctx, Pipeline{ID: 1, Project: "Demo"}, "b", nil, nil)
	err := errors.Join(errComplete, errQueue, c.SetDraft(ctx, pr, true), c.SetAutoComplete(ctx, pr, true, CompleteOptions{}), c.AbandonPR(ctx, pr), c.Requeue(ctx, pr, "e"),
		c.AddReviewer(ctx, pr, "x", false), c.RemoveReviewer(ctx, pr, "x"))
	if err != nil || len(server.calls) != 0 || runner.issued != 0 || len(runner.calls) != 8 {
		t.Fatalf("%v http=%v az=%v", err, server.calls, runner.calls)
	}
}
