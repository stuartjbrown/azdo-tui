package ado

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	neturl "net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	logTailLines       = 150 // log lines kept for the first failed step of a build
	otherStepTailLines = 50  // ... and for each further failed step
	maxFailedSteps     = 5   // failed steps reported per build
	maxStepErrors      = 20  // error messages reported per step
)

// Client fetches pull request data through a Runner, and over REST once EnableREST was called.
type Client struct {
	run       Runner
	rest      *restClient   // nil: every read goes through az
	fallbacks chan struct{} // a slot for each az process that stands in for a REST read
	Org       string
	Project   string

	mu            sync.Mutex
	me            identity            // the user the REST token belongs to
	configRead    bool                // `az devops configure -l` was read
	configOrg     string              // ... its organization URL
	configProject string              // ... and its project
	meta          map[int][2]string   // pipeline id → repository id, default branch
	branches      map[string][]string // repository id → branch names
}

// NewClient returns a Client. Empty org/project fall back to `az devops configure` defaults.
func NewClient(r Runner, org, project string) *Client {
	return &Client{run: r, fallbacks: make(chan struct{}, maxFallbackRuns), Org: org, Project: project}
}

func (c *Client) scope(args ...string) []string {
	if c.Org != "" {
		args = append(args, "--org", c.Org)
	}
	if c.Project != "" {
		args = append(args, "--project", c.Project)
	}
	return args
}

func (c *Client) getJSON(ctx context.Context, out any, args ...string) error {
	raw, err := c.run.Run(ctx, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("az %s: decoding output: %w", strings.Join(args, " "), err)
	}
	return nil
}

// CurrentUser returns the UPN of the logged-in az user. Over REST Azure DevOps
// itself tells who is signed in. Otherwise it asks Microsoft Graph first; when that token is unavailable or expired it falls back to the
// account name `az account show` reports, which needs no Graph access.
func (c *Client) CurrentUser(ctx context.Context) (string, error) {
	if me := c.connectedUser(ctx); me.account != "" {
		return me.account, nil
	}
	upn, err := c.graphUser(ctx)
	if err == nil {
		return upn, nil
	}
	var acct struct {
		User struct {
			Name string `json:"name"`
		} `json:"user"`
	}
	if c.getJSON(ctx, &acct, "account", "show") != nil || acct.User.Name == "" {
		return "", err
	}
	return acct.User.Name, nil
}

// identity is the signed-in user as Azure DevOps knows them.
type identity struct{ id, account string }

// connectedUser returns the user the REST token belongs to, asked once; it is empty when REST is unavailable.
func (c *Client) connectedUser(ctx context.Context) identity {
	c.mu.Lock()
	me := c.me
	c.mu.Unlock()
	if me.id != "" || c.rest == nil {
		return me
	}
	var data struct {
		User struct {
			ID         string `json:"id"`
			Properties struct {
				Account struct {
					Value string `json:"$value"`
				} `json:"Account"`
			} `json:"properties"`
		} `json:"authenticatedUser"`
	}
	r := request{org: c.organization(ctx), path: []string{"_apis", "connectionData"}, query: neturl.Values{"api-version": {"7.1-preview"}}}
	if c.rest.do(ctx, r, &data) != nil {
		return identity{} // the caller has another way to find out, which reports its own error
	}
	me = identity{id: data.User.ID, account: data.User.Properties.Account.Value}
	c.mu.Lock()
	c.me = me
	c.mu.Unlock()
	return me
}

func (c *Client) graphUser(ctx context.Context) (string, error) {
	var u struct {
		UPN string `json:"userPrincipalName"`
	}
	if err := c.getJSON(ctx, &u, "ad", "signed-in-user", "show"); err != nil {
		return "", err
	}
	if u.UPN == "" {
		return "", fmt.Errorf("az did not return a user principal name; run `az login`")
	}
	return u.UPN, nil
}

// Roles a user can have on a PR, for ListQuery.
const (
	RoleCreator  = "creator"
	RoleReviewer = "reviewer"
)

// ListQuery selects one page of a user's PRs.
type ListQuery struct {
	Role      string // RoleCreator or RoleReviewer
	Status    string // active, completed, abandoned or all
	Skip, Top int
}

// Page is one page of PRs in the order the server returned them.
type Page struct {
	PRs  []PR
	Raw  int  // PRs the server returned, before dropping the user's own reviews; advance Skip by this
	More bool // the server filled the page, so another one may follow
}

// List returns one page of PRs where the user has the given role. For the
// reviewer role the user's own PRs are dropped from the page.
func (c *Client) List(ctx context.Context, upn string, q ListQuery) (Page, error) {
	if q.Role != RoleCreator && q.Role != RoleReviewer {
		return Page{}, fmt.Errorf("unknown role %q", q.Role)
	}
	var prs list[PR]
	if err := c.read(ctx, &prs, c.listRead(ctx, upn, q)); err != nil {
		return Page{}, err
	}
	page := Page{Raw: len(prs), More: q.Top > 0 && len(prs) >= q.Top}
	for _, p := range prs {
		if q.Role == RoleReviewer && strings.EqualFold(p.CreatedBy.UniqueName, upn) {
			continue
		}
		page.PRs = append(page.PRs, p)
	}
	return page, nil
}

// listRead describes reading a page of PRs. REST selects people by id, which is only known for the signed-in user.
func (c *Client) listRead(ctx context.Context, upn string, q ListQuery) request {
	top, skip := strconv.Itoa(q.Top), strconv.Itoa(q.Skip)
	r := request{az: c.azCommand(c.scope("repos", "pr", "list", "--status", q.Status, "--"+q.Role, upn, "--top", top, "--skip", skip)...)}
	me := c.connectedUser(ctx)
	if me.id == "" || !strings.EqualFold(me.account, upn) {
		return r
	}
	project := c.Project
	if project == "" {
		_, project = c.configured(ctx)
	}
	if project != "" { // without one, the whole organization is listed
		r.path = append(r.path, project)
	}
	r.path = append(r.path, "_apis", "git", "pullrequests")
	r.query = neturl.Values{"searchCriteria.status": {q.Status}, "searchCriteria." + q.Role + "Id": {me.id}, "$top": {top}, "$skip": {skip}}
	return r
}

// Details loads policies and comment threads for a PR concurrently.
func (c *Client) Details(ctx context.Context, pr PR) Details {
	var d Details
	var errPolicies, errThreads, errConflicts error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); d.Policies, errPolicies = c.Policies(ctx, pr) }()
	go func() { defer wg.Done(); d.Threads, errThreads = c.Threads(ctx, pr) }()
	if pr.HasConflicts() { // an extra call only where it is needed: the network can be slow
		wg.Add(1)
		go func() { defer wg.Done(); d.Conflicts, errConflicts = c.Conflicts(ctx, pr) }()
	}
	wg.Wait()
	d.Err = errors.Join(errPolicies, errThreads, errConflicts)
	return d
}

// Policies returns the policy evaluations of a PR.
func (c *Client) Policies(ctx context.Context, pr PR) ([]Policy, error) {
	var raw list[struct {
		Status        string `json:"status"`
		EvaluationID  string `json:"evaluationId"`
		Configuration struct {
			IsBlocking bool `json:"isBlocking"`
			Type       struct {
				DisplayName string `json:"displayName"`
			} `json:"type"`
		} `json:"configuration"`
		Context *struct {
			BuildID int `json:"buildId"`
		} `json:"context"`
	}]
	id, projectID := strconv.Itoa(pr.ID), pr.Repository.Project.ID
	r := request{
		path:  []string{projectID, "_apis", "policy", "evaluations"},
		query: neturl.Values{"artifactId": {"vstfs:///CodeReview/CodeReviewId/" + projectID + "/" + id}, "api-version": {"7.1-preview.1"}},
		az:    c.azCommand(c.scope("repos", "pr", "policy", "list", "--id", id)...),
	}
	if err := c.read(ctx, &raw, r); err != nil {
		return nil, err
	}
	out := make([]Policy, 0, len(raw))
	for _, r := range raw {
		p := Policy{Status: r.Status, IsBlocking: r.Configuration.IsBlocking, Name: r.Configuration.Type.DisplayName, EvaluationID: r.EvaluationID}
		if r.Context != nil {
			p.BuildID = r.Context.BuildID
		}
		out = append(out, p)
	}
	return out, nil
}

type threadsResponse struct {
	Value []struct {
		ID            int    `json:"id"`
		Status        string `json:"status"`
		ThreadContext *struct {
			FilePath       string `json:"filePath"`
			RightFileStart *struct {
				Line int `json:"line"`
			} `json:"rightFileStart"`
		} `json:"threadContext"`
		Comments []struct {
			CommentType   string    `json:"commentType"`
			Content       string    `json:"content"`
			PublishedDate time.Time `json:"publishedDate"`
			IsDeleted     bool      `json:"isDeleted"`
			Author        Identity  `json:"author"`
		} `json:"comments"`
	} `json:"value"`
}

type conflictsResponse struct {
	Value []struct {
		ID               int    `json:"conflictId"`
		Path             string `json:"conflictPath"`
		Type             string `json:"conflictType"`
		ResolutionStatus string `json:"resolutionStatus"`
	} `json:"value"`
}

// Conflicts returns the unresolved merge conflicts of a PR.
func (c *Client) Conflicts(ctx context.Context, pr PR) ([]Conflict, error) {
	var resp conflictsResponse
	if err := c.read(ctx, &resp, c.pullRequestRead(pr, "pullRequestConflicts", "conflicts")); err != nil {
		return nil, err
	}
	var out []Conflict
	for _, rc := range resp.Value {
		if rc.ResolutionStatus == "resolved" {
			continue
		}
		path := rc.Path
		if path == "" {
			path = "(unknown file)"
		}
		out = append(out, Conflict{ID: rc.ID, Path: path, Type: rc.Type})
	}
	return out, nil
}

// Threads returns the human (non-system) comment threads of a PR.
func (c *Client) Threads(ctx context.Context, pr PR) ([]Thread, error) {
	var resp threadsResponse
	if err := c.read(ctx, &resp, c.pullRequestRead(pr, "pullRequestThreads", "threads")); err != nil {
		return nil, err
	}
	var out []Thread
	for _, rt := range resp.Value {
		t := Thread{ID: rt.ID, Status: rt.Status}
		if rt.ThreadContext != nil {
			t.FilePath = rt.ThreadContext.FilePath
			if rt.ThreadContext.RightFileStart != nil {
				t.Line = rt.ThreadContext.RightFileStart.Line
			}
		}
		for _, rc := range rt.Comments {
			if rc.CommentType == "system" || rc.IsDeleted {
				continue
			}
			t.Comments = append(t.Comments, Comment{Author: rc.Author.DisplayName, Content: rc.Content, Published: rc.PublishedDate})
		}
		if len(t.Comments) > 0 {
			out = append(out, t)
		}
	}
	return out, nil
}

// pullRequestRead describes reading a collection of a PR; invoke is the name `az devops invoke` knows it by.
func (c *Client) pullRequestRead(pr PR, invoke, collection string) request {
	project, id := c.projectFor(pr), strconv.Itoa(pr.ID)
	return request{
		path: pullRequestPath(project, pr, collection),
		az: c.azCommand(c.invokeArgs("git", invoke, "project="+project,
			"repositoryId="+pr.Repository.ID, "pullRequestId="+id)...),
	}
}

func pullRequestPath(project string, pr PR, collection string) []string {
	return []string{project, "_apis", "git", "repositories", pr.Repository.ID, "pullRequests", strconv.Itoa(pr.ID), collection}
}

func (c *Client) projectFor(pr PR) string {
	if c.Project != "" {
		return c.Project
	}
	return pr.Repository.Project.Name
}

// invokeArgs builds an `az devops invoke` command line (it takes --org but no --project).
func (c *Client) invokeArgs(area, resource string, route ...string) []string {
	args := []string{"devops", "invoke", "--area", area, "--resource", resource, "--route-parameters"}
	args = append(args, route...)
	args = append(args, "--api-version", "7.1")
	if c.Org != "" {
		args = append(args, "--org", c.Org)
	}
	return args
}

func (c *Client) timelineRead(project, buildID string) request {
	return request{
		path: []string{project, "_apis", "build", "builds", buildID, "timeline"},
		az:   c.azCommand(c.invokeArgs("build", "timeline", "project="+project, "buildId="+buildID)...),
	}
}

type failedRecord struct {
	Name   string
	Errors []string
	LogID  int // 0 when the step has no log
}

// FailedBuild returns the failed steps of a build (at most maxFailedSteps), each
// with its error messages and log tail, or nil if no step failed.
func (c *Client) FailedBuild(ctx context.Context, pr PR, buildID int) (*FailedBuild, error) {
	var tl struct {
		Records []struct {
			Name   string  `json:"name"`
			Type   string  `json:"type"`
			Result string  `json:"result"`
			Issues []Issue `json:"issues"`
			Log    *struct {
				ID int `json:"id"`
			} `json:"log"`
		} `json:"records"`
	}
	id := strconv.Itoa(buildID)
	project := c.projectFor(pr)
	if err := c.read(ctx, &tl, c.timelineRead(project, id)); err != nil {
		return nil, err
	}
	var failed []failedRecord
	for _, r := range tl.Records {
		if r.Type != "Task" || r.Result != "failed" || len(failed) == maxFailedSteps {
			continue
		}
		rec := failedRecord{Name: r.Name, Errors: errorMessages(r.Issues)}
		if r.Log != nil {
			rec.LogID = r.Log.ID
		}
		if rec.LogID != 0 || len(rec.Errors) > 0 { // nothing to tell about a step without a log or errors
			failed = append(failed, rec)
		}
	}
	if len(failed) == 0 {
		return nil, nil
	}
	steps, err := c.failedSteps(ctx, project, id, failed)
	if err != nil {
		return nil, err
	}
	return &FailedBuild{BuildID: buildID, Steps: steps}, nil
}

// failedSteps fetches the log tails of the failed steps concurrently (the network can be slow).
func (c *Client) failedSteps(ctx context.Context, project, buildID string, failed []failedRecord) ([]FailedStep, error) {
	steps := make([]FailedStep, len(failed))
	errs := make([]error, len(failed))
	var wg sync.WaitGroup
	for i, f := range failed {
		steps[i] = FailedStep{Name: f.Name, Errors: f.Errors}
		if f.LogID == 0 {
			continue
		}
		n := otherStepTailLines
		if i == 0 {
			n = logTailLines
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			steps[i].LogTail, errs[i] = c.logTail(ctx, project, buildID, f.LogID, n)
		}()
	}
	wg.Wait()
	return steps, errors.Join(errs...)
}

// errorMessages returns the first line of each error issue, capped at maxStepErrors.
func errorMessages(issues []Issue) []string {
	var out []string
	for _, is := range issues {
		if is.Type != "error" || len(out) == maxStepErrors {
			continue
		}
		for _, line := range strings.Split(is.Message, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				out = append(out, line)
				break
			}
		}
	}
	return out
}

func (c *Client) logTail(ctx context.Context, project, buildID string, logID, n int) (string, error) {
	lines, err := c.logLines(ctx, project, buildID, logID)
	if err != nil {
		return "", err
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n"), nil
}

func (c *Client) logLines(ctx context.Context, project, buildID string, logID int) ([]string, error) {
	id := strconv.Itoa(logID)
	r := request{
		path: []string{project, "_apis", "build", "builds", buildID, "logs", id},
		az:   c.azCommand(c.invokeArgs("build", "logs", "project="+project, "buildId="+buildID, "logId="+id)...),
	}
	var lines list[string]
	if err := c.read(ctx, &lines, r); err != nil {
		return nil, err
	}
	return lines, nil
}

// BuildLog returns the complete log of one build step.
func (c *Client) BuildLog(ctx context.Context, pr PR, buildID, logID int) (string, error) {
	lines, err := c.logLines(ctx, c.projectFor(pr), strconv.Itoa(buildID), logID)
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n"), nil
}

// Build loads a pipeline run and its timeline concurrently.
func (c *Client) Build(ctx context.Context, pr PR, buildID int) (Build, error) {
	var run struct {
		Number     string    `json:"buildNumber"`
		Status     string    `json:"status"`
		Result     string    `json:"result"`
		Branch     string    `json:"sourceBranch"`
		QueueTime  time.Time `json:"queueTime"`
		StartTime  time.Time `json:"startTime"`
		FinishTime time.Time `json:"finishTime"`
		Definition struct {
			Name string `json:"name"`
		} `json:"definition"`
		RequestedFor struct {
			DisplayName string `json:"displayName"`
		} `json:"requestedFor"`
	}
	var tl struct {
		Records []struct {
			ID         string    `json:"id"`
			ParentID   string    `json:"parentId"`
			Type       string    `json:"type"`
			Name       string    `json:"name"`
			State      string    `json:"state"`
			Result     string    `json:"result"`
			Order      int       `json:"order"`
			StartTime  time.Time `json:"startTime"`
			FinishTime time.Time `json:"finishTime"`
			ErrorCount int       `json:"errorCount"`
			WarnCount  int       `json:"warningCount"`
			Issues     []Issue   `json:"issues"`
			Log        *struct {
				ID int `json:"id"`
			} `json:"log"`
		} `json:"records"`
	}
	id, project := strconv.Itoa(buildID), c.projectFor(pr)
	runRead := request{
		path: []string{project, "_apis", "build", "builds", id},
		az:   c.azCommand(c.scope("pipelines", "runs", "show", "--id", id)...),
	}
	// Both calls are needed: when one fails the other is cancelled, and the first error is the one reported.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var first error
	var once sync.Once
	fail := func(err error) {
		if err != nil {
			once.Do(func() { first = err; cancel() })
		}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		fail(c.read(ctx, &run, runRead))
	}()
	go func() {
		defer wg.Done()
		fail(c.read(ctx, &tl, c.timelineRead(project, id)))
	}()
	wg.Wait()
	if first != nil {
		return Build{}, first
	}
	b := Build{ID: buildID, Number: run.Number, Status: run.Status, Result: run.Result, Definition: run.Definition.Name,
		Branch: run.Branch, RequestedBy: run.RequestedFor.DisplayName, Queued: run.QueueTime, Started: run.StartTime, Finished: run.FinishTime}
	for _, r := range tl.Records {
		rec := TimelineRecord{ID: r.ID, ParentID: r.ParentID, Type: r.Type, Name: r.Name, State: r.State, Result: r.Result,
			Order: r.Order, Start: r.StartTime, Finish: r.FinishTime, Errors: r.ErrorCount, Warnings: r.WarnCount, Issues: r.Issues}
		if r.Log != nil {
			rec.LogID = r.Log.ID
		}
		b.Records = append(b.Records, rec)
	}
	return b, nil
}

// CompletePR requests completion (merge) of a PR and returns the resulting PR status.
func (c *Client) CompletePR(ctx context.Context, pr PR, opts CompleteOptions) (string, error) {
	args := c.scope("repos", "pr", "update", "--id", strconv.Itoa(pr.ID), "--status", "completed")
	if opts.Squash {
		args = append(args, "--squash", "true")
	}
	if opts.DeleteBranch {
		args = append(args, "--delete-source-branch", "true")
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := c.getJSON(ctx, &out, args...); err != nil {
		return "", err
	}
	return out.Status, nil
}

// SetDraft converts an active PR to a draft (draft true) or publishes it (draft false).
func (c *Client) SetDraft(ctx context.Context, pr PR, draft bool) error {
	_, err := c.run.Run(ctx, c.scope("repos", "pr", "update", "--id", strconv.Itoa(pr.ID), "--draft", strconv.FormatBool(draft))...)
	return err
}

// SetAutoComplete turns auto-complete of an active PR on, with the given merge options, or off (opts are then ignored).
func (c *Client) SetAutoComplete(ctx context.Context, pr PR, on bool, opts CompleteOptions) error {
	args := c.scope("repos", "pr", "update", "--id", strconv.Itoa(pr.ID), "--auto-complete", strconv.FormatBool(on))
	if on { // always explicit: az keeps the options saved on the PR for the ones that are left out
		args = append(args, "--squash", strconv.FormatBool(opts.Squash), "--delete-source-branch", strconv.FormatBool(opts.DeleteBranch))
	}
	_, err := c.run.Run(ctx, args...)
	return err
}

// AbandonPR closes an active PR without merging it.
func (c *Client) AbandonPR(ctx context.Context, pr PR) error {
	_, err := c.run.Run(ctx, c.scope("repos", "pr", "update", "--id", strconv.Itoa(pr.ID), "--status", "abandoned")...)
	return err
}

// Requeue queues a new evaluation (build) of the given policy on a PR.
func (c *Client) Requeue(ctx context.Context, pr PR, evaluationID string) error {
	args := c.scope("repos", "pr", "policy", "queue", "--id", strconv.Itoa(pr.ID), "--evaluation-id", evaluationID)
	_, err := c.run.Run(ctx, args...)
	return err
}

// orgScope adds only --org: the `repos pr reviewer` commands take no --project.
func (c *Client) orgScope(args ...string) []string {
	if c.Org != "" {
		args = append(args, "--org", c.Org)
	}
	return args
}

// AddReviewer adds a reviewer (a person or group: id, mail or name) to a PR,
// as a required or an optional one. Adding someone who is already a reviewer
// updates the entry.
func (c *Client) AddReviewer(ctx context.Context, pr PR, who string, required bool) error {
	args := c.orgScope("repos", "pr", "reviewer", "add", "--id", strconv.Itoa(pr.ID),
		"--reviewers", who, "--required", strconv.FormatBool(required))
	_, err := c.run.Run(ctx, args...)
	return err
}

// RemoveReviewer removes a reviewer (id, mail or name) from a PR.
func (c *Client) RemoveReviewer(ctx context.Context, pr PR, who string) error {
	_, err := c.run.Run(ctx, c.orgScope("repos", "pr", "reviewer", "remove", "--id", strconv.Itoa(pr.ID), "--reviewers", who)...)
	return err
}

// Reviewers returns the current reviewers of a PR.
func (c *Client) Reviewers(ctx context.Context, pr PR) ([]Reviewer, error) {
	var out list[Reviewer]
	r := request{
		path: pullRequestPath(c.projectFor(pr), pr, "reviewers"),
		az:   c.azCommand(c.orgScope("repos", "pr", "reviewer", "list", "--id", strconv.Itoa(pr.ID))...),
	}
	if err := c.read(ctx, &out, r); err != nil {
		return nil, err
	}
	return out, nil
}

const (
	minSearchLen          = 2
	identityPickerVersion = "7.1-preview.1"
)

// SearchPeople looks up users and groups of the organization whose name or
// mail matches the query, with the identity picker the web UI uses.
func (c *Client) SearchPeople(ctx context.Context, pr PR, query string) ([]Person, error) {
	query = strings.TrimSpace(query)
	if utf8.RuneCountInString(query) < minSearchLen {
		return nil, fmt.Errorf("type at least %d characters to search", minSearchLen)
	}
	org := strings.TrimRight(c.Org, "/")
	if org == "" {
		org = pr.Repository.OrgURL()
	}
	if org == "" {
		return nil, errors.New("cannot determine the organization URL")
	}
	body, _ := json.Marshal(map[string]any{ // cannot fail: only strings and numbers
		"query":           query,
		"identityTypes":   []string{"user", "group"},
		"operationScopes": []string{"ims", "source"},
		"options":         map[string]int{"MinResults": 5, "MaxResults": 8},
		"properties":      []string{"DisplayName", "Mail", "SubjectDescriptor", "Active"},
	})
	var resp struct {
		Results []struct {
			Identities []struct {
				DisplayName string  `json:"displayName"`
				Mail        string  `json:"mail"`
				EntityType  string  `json:"entityType"`
				LocalID     *string `json:"localId"`
			} `json:"identities"`
		} `json:"results"`
	}
	r := request{
		org:   org,
		path:  []string{"_apis", "IdentityPicker", "Identities"},
		query: neturl.Values{"api-version": {identityPickerVersion}},
		body:  body,
		az: c.azCommand("rest", "--method", "post", "--resource", adoResourceID,
			"--url", org+"/_apis/IdentityPicker/Identities?api-version="+identityPickerVersion,
			"--headers", "Content-Type=application/json", "--body", string(body)),
	}
	if err := c.read(ctx, &resp, r); err != nil {
		return nil, err
	}
	var out []Person
	for _, r := range resp.Results {
		for _, id := range r.Identities {
			p := Person{Name: id.DisplayName, Mail: id.Mail, Group: id.EntityType == "Group"}
			if id.LocalID != nil {
				p.ID = *id.LocalID
			}
			out = append(out, p)
		}
	}
	return out, nil
}
