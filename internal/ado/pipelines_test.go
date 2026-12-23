package ado

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// bodyRunner is a fakeRunner that also keeps the content of the --in-file at call time (the file is removed afterwards).
type bodyRunner struct {
	fakeRunner
	bmu    sync.Mutex
	bodies []string
	files  []string
}

func (b *bodyRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	for i, a := range args {
		if a == "--in-file" && i+1 < len(args) {
			raw, _ := os.ReadFile(args[i+1])
			b.bmu.Lock()
			b.bodies = append(b.bodies, string(raw))
			b.files = append(b.files, args[i+1])
			b.bmu.Unlock()
		}
	}
	return b.fakeRunner.Run(ctx, args...)
}

const definitionsJSON = `{"count":3,"value":[
 {"id":54,"name":"sample-service","path":"\\Backend","queueStatus":"enabled","project":{"name":"Demo"},
  "latestBuild":{"id":900,"buildNumber":"20261221.1","status":"completed","result":"succeeded","sourceBranch":"refs/heads/master",
   "reason":"individualCI","queueTime":"2026-12-21T10:00:00Z","startTime":"2026-12-21T10:01:00Z","finishTime":"2026-12-21T10:09:00Z",
   "requestedFor":{"displayName":"Stu"},"_links":{"web":{"href":"https://dev.azure.com/o/Demo/_build/results?buildId=900"}}}},
 {"id":449,"name":"notify","path":"\\","queueStatus":"disabled","project":{"name":"Demo"}},
 {"id":7,"name":"nameless project","path":"","queueStatus":"paused"}]}`

func TestPipelinesListsDefinitionsWithLatestRun(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"--resource definitions": definitionsJSON}}
	got, err := NewClient(f, "https://dev.azure.com/o", "Demo").Pipelines(context.Background(), "ignored")
	if err != nil || len(got) != 3 {
		t.Fatalf("%v %+v", err, got)
	}
	for _, w := range []string{"--area build", "project=Demo", "--query-parameters includeLatestBuilds=true $top=1000", "--org https://dev.azure.com/o"} {
		if !strings.Contains(f.calls[0], w) {
			t.Errorf("missing %q in %s", w, f.calls[0])
		}
	}
	p := got[0]
	if p.Name != "sample-service" || p.Folder != "Backend" || p.Project != "Demo" || p.Disabled || p.Last == nil ||
		p.Last.ID != 900 || p.Last.Result != "succeeded" || p.Last.By != "Stu" || p.Last.URL == "" || p.Last.Finished.IsZero() {
		t.Fatalf("parsed wrongly: %+v %+v", p, p.Last)
	}
	if got[1].Folder != "" || !got[1].Disabled || got[1].Last != nil {
		t.Fatalf("%+v", got[1])
	}
	if got[2].Project != "Demo" || got[2].Disabled {
		t.Fatalf("the project falls back to the queried one: %+v", got[2])
	}
}

func TestPipelinesProjectPrefersTheAzDefaultThenTheHint(t *testing.T) {
	last := func(f *fakeRunner) string { return f.calls[len(f.calls)-1] }
	// az has a default project: it wins over the hint, and is read only once
	f := &fakeRunner{responses: map[string]string{"definitions": `{"value":[]}`,
		"devops configure": "[defaults]\norganization = https://dev.azure.com/o\nproject = Demo\n\nUse git alias = No\n"}}
	c := NewClient(f, "", "")
	for i := 0; i < 2; i++ {
		if _, err := c.Pipelines(context.Background(), "FromHint"); err != nil || !strings.Contains(last(f), "project=Demo ") {
			t.Fatalf("%v %v", err, f.calls)
		}
	}
	configures := 0
	for _, call := range f.calls {
		if strings.HasPrefix(call, "devops configure -l") {
			configures++
		}
	}
	if configures != 1 {
		t.Fatalf("configure read %d times", configures)
	}

	// no default configured (or az cannot tell): the hint is used
	for name, r := range map[string]*fakeRunner{
		"no project line": {responses: map[string]string{"definitions": `{"value":[]}`, "devops configure": "[defaults]\norganization = x\n"}},
		"configure fails": {responses: map[string]string{"definitions": `{"value":[]}`}, errs: map[string]error{"devops configure": errors.New("x")}},
	} {
		if _, err := NewClient(r, "", "").Pipelines(context.Background(), "FromHint"); err != nil || !strings.Contains(last(r), "project=FromHint") {
			t.Fatalf("%s: %v %v", name, err, r.calls)
		}
	}
	if _, err := NewClient(f, "", "").Pipelines(context.Background(), ""); err != nil {
		t.Fatalf("the configured default needs no hint: %v", err)
	}
	none := &fakeRunner{responses: map[string]string{"devops configure": "[defaults]\n"}}
	if _, err := NewClient(none, "", "").Pipelines(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "no project") {
		t.Fatalf("%v", err)
	}
	bad := &fakeRunner{errs: map[string]error{"definitions": errors.New("down")}}
	if _, err := NewClient(bad, "", "Demo").Pipelines(context.Background(), ""); err == nil {
		t.Fatal("error expected")
	}
}

func TestRunsPagesWithMaxTime(t *testing.T) {
	var items []string
	for i := 0; i < RunsPageSize; i++ {
		items = append(items, `{"id":`+string(rune('1'+i%9))+`,"buildNumber":"n","status":"completed","result":"failed","requestedFor":{"displayName":"X"}}`)
	}
	f := &fakeRunner{responses: map[string]string{"--resource builds": `{"value":[` + strings.Join(items, ",") + `]}`}}
	c := NewClient(f, "", "")
	pipe := Pipeline{ID: 54, Project: "Demo"}
	page, err := c.Runs(context.Background(), pipe, time.Time{})
	if err != nil || !page.More || len(page.Runs) != RunsPageSize || page.Runs[0].Result != "failed" {
		t.Fatalf("%v %+v", err, page.More)
	}
	if strings.Contains(f.calls[0], "maxTime") || !strings.Contains(f.calls[0], "definitions=54 queryOrder=queueTimeDescending $top=50") || !strings.Contains(f.calls[0], "project=Demo") {
		t.Fatalf("first page args: %s", f.calls[0])
	}
	before := time.Date(2026, 12, 20, 8, 0, 0, 0, time.FixedZone("x", 3600))
	f.responses["--resource builds"] = `{"value":[{"id":1}]}`
	page, err = c.Runs(context.Background(), pipe, before)
	if err != nil || page.More || len(page.Runs) != 1 || !strings.Contains(f.calls[1], "maxTime=2026-12-20T07:00:00Z") {
		t.Fatalf("%v %+v %s", err, page, f.calls[1])
	}
	bad := &fakeRunner{errs: map[string]error{"builds": errors.New("x")}}
	if _, err := NewClient(bad, "", "").Runs(context.Background(), pipe, time.Time{}); err == nil {
		t.Fatal("error expected")
	}
}

const showJSON = `{"repository":{"id":"repo-1","defaultBranch":"refs/heads/master"}}`

const previewYAML = `trigger: none
parameters:
- name: skipTrivyCheck
  displayName: "Skip Trivy Security Check?"
  type: boolean
  default: false
- name: env
  type: string
  default: dev
  values:
  - dev
  - prod
- name: count
  type: number
  default: 3
- name: noType
- name: obj
  type: object
  default:
    a: 1
stages:
- template: ignored.yml
- stage: Build
  displayName: Build stage
- stage: Dev
jobs: []
`

func previewResponse(yaml string) string {
	b, _ := json.Marshal(map[string]string{"finalYaml": yaml})
	return string(b)
}

func TestRunFormParsesParametersAndStagesAndCachesMeta(t *testing.T) {
	f := &bodyRunner{fakeRunner: fakeRunner{responses: map[string]string{"pipelines show": showJSON, "--resource preview": previewResponse(previewYAML)}}}
	c := NewClient(f, "https://dev.azure.com/o", "")
	pipe := Pipeline{ID: 54, Project: "Demo"}
	form, err := c.RunForm(context.Background(), pipe, "feature/x", map[string]string{"env": "prod"})
	if err != nil {
		t.Fatal(err)
	}
	if form.RepoID != "repo-1" || form.DefaultBranch != "master" || len(form.Params) != 5 || len(form.Stages) != 2 {
		t.Fatalf("%+v", form)
	}
	p := form.Params
	if p[0].Type != "boolean" || p[0].Label != "Skip Trivy Security Check?" || p[0].Default != "false" || !p[0].Editable() {
		t.Fatalf("%+v", p[0])
	}
	if len(p[1].Values) != 2 || p[1].Values[1] != "prod" || p[2].Default != "3" || p[3].Type != "string" || p[3].Label != "noType" || p[4].Editable() {
		t.Fatalf("%+v", p)
	}
	if form.Stages[0].Label != "Build stage" || form.Stages[1].Label != "Dev" {
		t.Fatalf("%+v", form.Stages)
	}

	var body struct {
		PreviewRun bool `json:"previewRun"`
		Resources  struct {
			Repositories map[string]map[string]string `json:"repositories"`
		} `json:"resources"`
		TemplateParameters map[string]string `json:"templateParameters"`
	}
	if err := json.Unmarshal([]byte(f.bodies[0]), &body); err != nil || !body.PreviewRun || body.Resources.Repositories["self"]["refName"] != "refs/heads/feature/x" || body.TemplateParameters["env"] != "prod" {
		t.Fatalf("%v %s", err, f.bodies[0])
	}
	call := f.calls[len(f.calls)-1]
	for _, w := range []string{"--resource preview", "project=Demo pipelineId=54", "--http-method POST", "--org https://dev.azure.com/o"} {
		if !strings.Contains(call, w) {
			t.Errorf("missing %q in %s", w, call)
		}
	}
	if _, err := os.Stat(f.files[0]); !os.IsNotExist(err) {
		t.Fatal("the temporary body file must be removed")
	}

	// the default branch is used when none is given; the show call is cached
	if _, err := c.RunForm(context.Background(), pipe, "", nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.bodies[1], "refs/heads/master") || strings.Contains(f.bodies[1], "templateParameters") {
		t.Fatalf("%s", f.bodies[1])
	}
	shows := 0
	for _, call := range f.calls {
		if strings.Contains(call, "pipelines show") {
			shows++
		}
	}
	if shows != 1 || !strings.Contains(f.calls[0], "--id 54 --org https://dev.azure.com/o --project Demo") {
		t.Fatalf("show calls %d: %v", shows, f.calls)
	}
}

func TestRunFormErrors(t *testing.T) {
	ctx, pipe := context.Background(), Pipeline{ID: 1, Project: "Demo"}
	cases := map[string]*fakeRunner{
		"show fails":    {errs: map[string]error{"pipelines show": errors.New("x")}},
		"preview fails": {responses: map[string]string{"pipelines show": showJSON}, errs: map[string]error{"--resource preview": errors.New("x")}},
		"bad yaml":      {responses: map[string]string{"pipelines show": showJSON, "--resource preview": previewResponse("a: [")}},
	}
	for name, f := range cases {
		if _, err := NewClient(f, "", "").RunForm(ctx, pipe, "", nil); err == nil {
			t.Errorf("%s: error expected", name)
		}
	}
}

func TestQueueRunSendsBranchParametersAndSkippedStages(t *testing.T) {
	f := &bodyRunner{fakeRunner: fakeRunner{responses: map[string]string{"--resource runs": `{"id":901,"name":"20261221.2","state":"inProgress","_links":{"web":{"href":"https://x/901"}}}`}}}
	c := NewClient(f, "", "")
	run, err := c.QueueRun(context.Background(), Pipeline{ID: 54, Project: "Demo"}, "refs/heads/feature/x", map[string]string{"a": "b"}, []string{"Prod"})
	if err != nil || run.ID != 901 || run.Number != "20261221.2" || run.Status != "inProgress" || run.Branch != "refs/heads/feature/x" || run.URL != "https://x/901" {
		t.Fatalf("%v %+v", err, run)
	}
	var body map[string]any
	if json.Unmarshal([]byte(f.bodies[0]), &body) != nil || body["previewRun"] != nil ||
		body["stagesToSkip"].([]any)[0] != "Prod" || body["templateParameters"].(map[string]any)["a"] != "b" || !strings.Contains(f.bodies[0], "refs/heads/feature/x") {
		t.Fatalf("%s", f.bodies[0])
	}
	if !strings.Contains(f.calls[0], "--resource runs") || !strings.Contains(f.calls[0], "--http-method POST") {
		t.Fatal(f.calls[0])
	}
	// no branch → the pipeline's default (no resources in the body)
	if _, err := c.QueueRun(context.Background(), Pipeline{ID: 54, Project: "Demo"}, "", nil, nil); err != nil || strings.Contains(f.bodies[1], "resources") {
		t.Fatalf("%v %s", err, f.bodies[1])
	}
	bad := &fakeRunner{errs: map[string]error{"runs": errors.New("denied")}}
	if _, err := NewClient(bad, "", "").QueueRun(context.Background(), Pipeline{}, "", nil, nil); err == nil {
		t.Fatal("error expected")
	}
}

func TestBranchesTrimAndCache(t *testing.T) {
	f := &fakeRunner{responses: map[string]string{"repos ref list": `[{"name":"refs/heads/master"},{"name":"refs/heads/feat/a"}]`}}
	c := NewClient(f, "https://dev.azure.com/o", "")
	for i := 0; i < 2; i++ {
		got, err := c.Branches(context.Background(), "Demo", "repo-1")
		if err != nil || strings.Join(got, ",") != "master,feat/a" {
			t.Fatalf("%v %v", err, got)
		}
	}
	if len(f.calls) != 1 || !strings.Contains(f.calls[0], "--repository repo-1 --filter heads/ --org https://dev.azure.com/o --project Demo") {
		t.Fatalf("%v", f.calls)
	}
	bad := &fakeRunner{errs: map[string]error{"ref list": errors.New("x")}}
	if _, err := NewClient(bad, "", "").Branches(context.Background(), "Demo", "r"); err == nil {
		t.Fatal("error expected")
	}
}

func TestPostFailsWhenTheTempFileCannotBeCreated(t *testing.T) {
	good := t.TempDir()
	t.Setenv("TMPDIR", "/nonexistent-dir-for-test")
	f := &fakeRunner{}
	if _, err := NewClient(f, "", "").QueueRun(context.Background(), Pipeline{}, "", nil, nil); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v %v", err, f.calls)
	}
	t.Setenv("TMPDIR", good)
	orig := writeFile
	defer func() { writeFile = orig }()
	writeFile = func(string, []byte, os.FileMode) error { return errors.New("disk full") }
	if _, err := NewClient(f, "", "").QueueRun(context.Background(), Pipeline{}, "", nil, nil); err == nil || len(f.calls) != 0 {
		t.Fatalf("%v %v", err, f.calls)
	}
}

func TestParseRunFormTolerance(t *testing.T) {
	f, err := ParseRunForm("")
	if err != nil || len(f.Params) != 0 || len(f.Stages) != 0 {
		t.Fatalf("%v %+v", err, f)
	}
	if _, err := ParseRunForm("parameters: 5"); err == nil {
		t.Fatal("a parameters scalar is invalid")
	}
}

func TestPipelineLastURL(t *testing.T) {
	if (Pipeline{}).LastURL() != "" {
		t.Fatal("no run, no address")
	}
	if got := (Pipeline{Last: &Run{URL: "https://x/1"}}).LastURL(); got != "https://x/1" {
		t.Fatal(got)
	}
}
