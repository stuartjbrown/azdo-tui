package ado

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// RunsPageSize is how many runs of a pipeline one request returns.
const RunsPageSize = 50

// Run is one execution of a pipeline (an Azure DevOps build).
type Run struct {
	ID       int
	Number   string
	Status   string // notStarted, inProgress, completed, ...
	Result   string // succeeded, failed, canceled, partiallySucceeded (once completed)
	Branch   string // refs/heads/...
	By       string
	Reason   string // manual, individualCI, pullRequest, schedule, ...
	URL      string
	Queued   time.Time
	Started  time.Time
	Finished time.Time
}

// Pipeline is a build definition with its latest run (nil if it never ran).
type Pipeline struct {
	ID       int
	Name     string
	Folder   string
	Project  string
	Disabled bool
	Last     *Run
}

// RunPage is one page of a pipeline's runs, newest first.
type RunPage struct {
	Runs []Run
	More bool // the server returned a full page
}

// Param is a runtime parameter a pipeline declares.
type Param struct {
	Name    string
	Label   string
	Type    string // string, number, boolean, object, step, ...
	Default string
	Values  []string // the allowed values, if restricted
}

// Editable reports whether the TUI can edit the parameter (scalars only).
func (p Param) Editable() bool {
	switch p.Type {
	case "string", "number", "boolean":
		return true
	}
	return false
}

// Stage is a stage of the (expanded) pipeline.
type Stage struct{ Name, Label string }

// RunForm is what is needed to start a run: its parameters and stages for a
// branch, and where the pipeline's code lives.
type RunForm struct {
	Params        []Param
	Stages        []Stage
	RepoID        string
	DefaultBranch string // short name
}

type rawRun struct {
	ID           int       `json:"id"`
	Number       string    `json:"buildNumber"`
	Status       string    `json:"status"`
	Result       string    `json:"result"`
	Branch       string    `json:"sourceBranch"`
	Reason       string    `json:"reason"`
	QueueTime    time.Time `json:"queueTime"`
	StartTime    time.Time `json:"startTime"`
	FinishTime   time.Time `json:"finishTime"`
	RequestedFor struct {
		DisplayName string `json:"displayName"`
	} `json:"requestedFor"`
	Links struct {
		Web struct {
			Href string `json:"href"`
		} `json:"web"`
	} `json:"_links"`
}

func (r rawRun) run() Run {
	return Run{ID: r.ID, Number: r.Number, Status: r.Status, Result: r.Result, Branch: r.Branch, By: r.RequestedFor.DisplayName,
		Reason: r.Reason, URL: r.Links.Web.Href, Queued: r.QueueTime, Started: r.StartTime, Finished: r.FinishTime}
}

// LastURL is the web address of the latest run, "" if there is none.
func (p Pipeline) LastURL() string {
	if p.Last == nil {
		return ""
	}
	return p.Last.URL
}

// configured returns the defaults of `az devops configure`, read once ("" for what is not set).
func (c *Client) configured(ctx context.Context) (org, project string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.configRead {
		out, err := c.run.Run(ctx, "devops", "configure", "-l")
		c.configRead = ctx.Err() == nil // a cancelled read says nothing: the next caller asks again
		if err == nil {
			c.configOrg, c.configProject = parseConfig(string(out))
		}
	}
	return c.configOrg, c.configProject
}

func parseConfig(out string) (org, project string) {
	for _, line := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(line, "=")
		switch strings.TrimSpace(k) {
		case "organization":
			org = strings.TrimSpace(v)
		case "project":
			project = strings.TrimSpace(v)
		}
	}
	return org, project
}

// organization is the organization URL: the one given on the command line, else the az default.
func (c *Client) organization(ctx context.Context) string {
	if c.Org != "" {
		return c.Org
	}
	org, _ := c.configured(ctx)
	return org
}

// pipelineProject is the project to query: the one given on the command line, the az default, else the hint.
func (c *Client) pipelineProject(ctx context.Context, hint string) (string, error) {
	if c.Project != "" {
		return c.Project, nil
	}
	if _, p := c.configured(ctx); p != "" {
		return p, nil
	}
	if hint != "" {
		return hint, nil
	}
	return "", errors.New("no project known: start with -project or `az devops configure -d project=NAME`")
}

// Pipelines lists every pipeline of the project with its latest run, in one request.
// projectHint is used when the client has no project configured.
func (c *Client) Pipelines(ctx context.Context, projectHint string) ([]Pipeline, error) {
	project, err := c.pipelineProject(ctx, projectHint)
	if err != nil {
		return nil, err
	}
	var resp struct {
		Value []struct {
			ID          int    `json:"id"`
			Name        string `json:"name"`
			Path        string `json:"path"`
			QueueStatus string `json:"queueStatus"`
			Project     struct {
				Name string `json:"name"`
			} `json:"project"`
			LatestBuild *rawRun `json:"latestBuild"`
		} `json:"value"`
	}
	r := request{
		path:  []string{project, "_apis", "build", "definitions"},
		query: neturl.Values{"includeLatestBuilds": {"true"}, "$top": {"1000"}},
		az: c.azCommand(append(c.invokeArgs("build", "definitions", "project="+project),
			"--query-parameters", "includeLatestBuilds=true", "$top=1000")...),
	}
	if err := c.read(ctx, &resp, r); err != nil {
		return nil, err
	}
	out := make([]Pipeline, 0, len(resp.Value))
	for _, d := range resp.Value {
		p := Pipeline{ID: d.ID, Name: d.Name, Folder: strings.Trim(strings.ReplaceAll(d.Path, `\`, "/"), "/"),
			Project: d.Project.Name, Disabled: d.QueueStatus == "disabled"}
		if p.Project == "" {
			p.Project = project
		}
		if d.LatestBuild != nil {
			r := d.LatestBuild.run()
			p.Last = &r
		}
		out = append(out, p)
	}
	return out, nil
}

// Runs returns a page of a pipeline's runs, newest first. When before is set,
// only runs queued up to that time are returned (the previous page's oldest run).
func (c *Client) Runs(ctx context.Context, p Pipeline, before time.Time) (RunPage, error) {
	var resp struct {
		Value []rawRun `json:"value"`
	}
	id, top := strconv.Itoa(p.ID), strconv.Itoa(RunsPageSize)
	query := neturl.Values{"definitions": {id}, "queryOrder": {"queueTimeDescending"}, "$top": {top}}
	args := append(c.invokeArgs("build", "builds", "project="+p.Project),
		"--query-parameters", "definitions="+id, "queryOrder=queueTimeDescending", "$top="+top)
	if !before.IsZero() {
		maxTime := before.UTC().Format(time.RFC3339Nano)
		query.Set("maxTime", maxTime)
		args = append(args, "maxTime="+maxTime)
	}
	r := request{path: []string{p.Project, "_apis", "build", "builds"}, query: query, az: c.azCommand(args...)}
	if err := c.read(ctx, &resp, r); err != nil {
		return RunPage{}, err
	}
	page := RunPage{More: len(resp.Value) >= RunsPageSize}
	for _, r := range resp.Value {
		page.Runs = append(page.Runs, r.run())
	}
	return page, nil
}

// pipelineMeta returns the repository id and default branch of a pipeline, cached.
func (c *Client) pipelineMeta(ctx context.Context, p Pipeline) (repoID, branch string, err error) {
	c.mu.Lock()
	m, ok := c.meta[p.ID]
	c.mu.Unlock()
	if ok {
		return m[0], m[1], nil
	}
	var show struct {
		Repository struct {
			ID            string `json:"id"`
			DefaultBranch string `json:"defaultBranch"`
		} `json:"repository"`
	}
	id := strconv.Itoa(p.ID)
	r := request{
		path: []string{p.Project, "_apis", "build", "definitions", id},
		az:   c.azCommand(c.orgProject(p.Project, "pipelines", "show", "--id", id)...),
	}
	if err = c.read(ctx, &show, r); err != nil {
		return "", "", err
	}
	repoID, branch = show.Repository.ID, strings.TrimPrefix(show.Repository.DefaultBranch, "refs/heads/")
	c.mu.Lock()
	if c.meta == nil {
		c.meta = map[int][2]string{}
	}
	c.meta[p.ID] = [2]string{repoID, branch}
	c.mu.Unlock()
	return repoID, branch, nil
}

// orgProject is scope with an explicit project.
func (c *Client) orgProject(project string, args ...string) []string {
	args = c.orgScope(args...)
	return append(args, "--project", project)
}

// Branches lists the branch names (without refs/heads/) of a repository, cached.
func (c *Client) Branches(ctx context.Context, project, repoID string) ([]string, error) {
	c.mu.Lock()
	cached, ok := c.branches[repoID]
	c.mu.Unlock()
	if ok {
		return cached, nil
	}
	var refs list[struct {
		Name string `json:"name"`
	}]
	r := request{
		path:  []string{project, "_apis", "git", "repositories", repoID, "refs"},
		query: neturl.Values{"filter": {"heads/"}},
		az:    c.azCommand(c.orgProject(project, "repos", "ref", "list", "--repository", repoID, "--filter", "heads/")...),
	}
	if err := c.read(ctx, &refs, r); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(refs))
	for _, r := range refs {
		names = append(names, strings.TrimPrefix(r.Name, "refs/heads/"))
	}
	c.mu.Lock()
	if c.branches == nil {
		c.branches = map[string][]string{}
	}
	c.branches[repoID] = names
	c.mu.Unlock()
	return names, nil
}

type runBody struct {
	PreviewRun         bool              `json:"previewRun,omitempty"`
	Resources          *runResources     `json:"resources,omitempty"`
	TemplateParameters map[string]string `json:"templateParameters,omitempty"`
	StagesToSkip       []string          `json:"stagesToSkip,omitempty"`
}

type runResources struct {
	Repositories map[string]map[string]string `json:"repositories"`
}

func newRunBody(branch string, params map[string]string) runBody {
	b := runBody{TemplateParameters: params}
	if branch != "" {
		b.Resources = &runResources{Repositories: map[string]map[string]string{"self": {"refName": "refs/heads/" + strings.TrimPrefix(branch, "refs/heads/")}}}
	}
	return b
}

// writeFile is os.WriteFile, replaced in tests to reach the error path.
var writeFile = os.WriteFile

// post sends body to a pipelines resource (runs, preview) of a pipeline through az and decodes the answer.
func (c *Client) post(ctx context.Context, p Pipeline, resource string, body runBody, out any) error {
	dir, err := os.MkdirTemp("", "azdo-tui-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	data, _ := json.Marshal(body) // cannot fail: only strings and booleans
	file := filepath.Join(dir, "body.json")
	if err := writeFile(file, data, 0o600); err != nil {
		return err
	}
	args := append(c.invokeArgs("pipelines", resource, "project="+p.Project, "pipelineId="+strconv.Itoa(p.ID)),
		"--http-method", "POST", "--in-file", file)
	return c.getJSON(ctx, out, args...)
}

// RunForm previews a run of the pipeline on a branch (nothing is queued) and returns
// the parameters and stages of the expanded pipeline. params are the values already chosen.
func (c *Client) RunForm(ctx context.Context, p Pipeline, branch string, params map[string]string) (RunForm, error) {
	repoID, def, err := c.pipelineMeta(ctx, p)
	if err != nil {
		return RunForm{}, err
	}
	if branch == "" {
		branch = def
	}
	body := newRunBody(branch, params)
	body.PreviewRun = true
	var resp struct {
		FinalYaml string `json:"finalYaml"`
	}
	data, _ := json.Marshal(body) // cannot fail: only strings and booleans
	r := request{                 // a POST, but a preview queues nothing
		path: []string{p.Project, "_apis", "pipelines", strconv.Itoa(p.ID), "preview"},
		body: data,
		az:   func(ctx context.Context, out any) error { return c.post(ctx, p, "preview", body, out) },
	}
	if err := c.read(ctx, &resp, r); err != nil {
		return RunForm{}, err
	}
	form, err := ParseRunForm(resp.FinalYaml)
	if err != nil {
		return RunForm{}, err
	}
	form.RepoID, form.DefaultBranch = repoID, def
	return form, nil
}

// QueueRun starts a run on a branch with parameter values, skipping the given stages.
func (c *Client) QueueRun(ctx context.Context, p Pipeline, branch string, params map[string]string, skip []string) (Run, error) {
	body := newRunBody(branch, params)
	body.StagesToSkip = skip
	var resp struct {
		ID    int    `json:"id"`
		Name  string `json:"name"`
		State string `json:"state"`
		Links struct {
			Web struct {
				Href string `json:"href"`
			} `json:"web"`
		} `json:"_links"`
	}
	if err := c.post(ctx, p, "runs", body, &resp); err != nil {
		return Run{}, err
	}
	return Run{ID: resp.ID, Number: resp.Name, Status: resp.State, Branch: "refs/heads/" + strings.TrimPrefix(branch, "refs/heads/"), URL: resp.Links.Web.Href}, nil
}

// ParseRunForm reads the parameters and stages out of an expanded pipeline YAML.
func ParseRunForm(finalYaml string) (RunForm, error) {
	var doc struct {
		Parameters []struct {
			Name        string `yaml:"name"`
			DisplayName string `yaml:"displayName"`
			Type        string `yaml:"type"`
			Default     any    `yaml:"default"`
			Values      []any  `yaml:"values"`
		} `yaml:"parameters"`
		Stages []struct {
			Stage       string `yaml:"stage"`
			DisplayName string `yaml:"displayName"`
		} `yaml:"stages"`
	}
	if err := yaml.Unmarshal([]byte(finalYaml), &doc); err != nil {
		return RunForm{}, fmt.Errorf("reading the pipeline YAML: %w", err)
	}
	var f RunForm
	for _, p := range doc.Parameters {
		param := Param{Name: p.Name, Label: p.DisplayName, Type: p.Type}
		if param.Type == "" {
			param.Type = "string"
		}
		if param.Label == "" {
			param.Label = p.Name
		}
		if p.Default != nil {
			param.Default = fmt.Sprint(p.Default)
		}
		for _, v := range p.Values {
			param.Values = append(param.Values, fmt.Sprint(v))
		}
		f.Params = append(f.Params, param)
	}
	for _, s := range doc.Stages {
		if s.Stage == "" {
			continue
		}
		st := Stage{Name: s.Stage, Label: s.DisplayName}
		if st.Label == "" {
			st.Label = s.Stage
		}
		f.Stages = append(f.Stages, st)
	}
	return f, nil
}
