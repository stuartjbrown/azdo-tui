package ado

import (
	neturl "net/url"
	"sort"
	"strings"
	"time"
)

// Vote values used by Azure DevOps reviewers.
const (
	VoteApproved            = 10
	VoteApprovedSuggestions = 5
	VoteNone                = 0
	VoteWaiting             = -5
	VoteRejected            = -10
)

// Identity is a user as returned by Azure DevOps.
type Identity struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	UniqueName  string `json:"uniqueName"`
}

// Reviewer is a PR reviewer and their vote.
type Reviewer struct {
	Identity
	Vote        int  `json:"vote"`
	IsRequired  bool `json:"isRequired"`
	IsContainer bool `json:"isContainer"` // a group rather than a person
}

// Person is someone (or a group) who can be added as a reviewer.
type Person struct {
	Name  string
	Mail  string
	ID    string // ADO identity id; empty for people ADO has not seen yet
	Group bool
}

// Ref is what `az repos pr reviewer add` should be given: the id when known
// (no lookup needed), else the mail address, else the name.
func (p Person) Ref() string {
	switch {
	case p.ID != "":
		return p.ID
	case p.Mail != "":
		return p.Mail
	}
	return p.Name
}

// Objects reports whether the reviewer rejected the PR or is waiting for the author.
func (r Reviewer) Objects() bool { return r.Vote <= VoteWaiting }

// Repository identifies the repo a PR belongs to.
type Repository struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	RemoteURL string `json:"remoteUrl"`
	WebURL    string `json:"webUrl"`
	URL       string `json:"url"` // REST URL: https://dev.azure.com/<org>/<projectId>/_apis/git/repositories/<id>
	Project   struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"project"`
}

// Web returns the repository's web URL. `az repos pr list` omits webUrl and
// remoteUrl, so it is derived from the always-present REST URL, project and
// name when missing. It returns "" if it cannot be determined.
func (r Repository) Web() string {
	if r.WebURL != "" {
		return r.WebURL
	}
	org := r.OrgURL()
	if org == "" || r.Name == "" || r.Project.Name == "" {
		return ""
	}
	return org + "/" + neturl.PathEscape(r.Project.Name) + "/_git/" + neturl.PathEscape(r.Name)
}

// OrgURL returns the organization URL (https://dev.azure.com/<org>), taken
// from the repository's REST URL, or "" if it cannot be determined.
func (r Repository) OrgURL() string {
	i := strings.Index(r.URL, "/_apis/")
	if i < 0 {
		return ""
	}
	prefix := r.URL[:i] // https://dev.azure.com/<org>/<projectId>
	j := strings.LastIndex(prefix, "/")
	if j < 0 || !strings.Contains(prefix[:j], "://") {
		return ""
	}
	return prefix[:j]
}

// Remote returns the git remote URL, derived like Web when the API omits it.
func (r Repository) Remote() string {
	if r.RemoteURL != "" {
		return r.RemoteURL
	}
	return r.Web()
}

// PR is an Azure DevOps pull request.
type PR struct {
	ID          int    `json:"pullRequestId"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Status      string `json:"status"`
	IsDraft     bool   `json:"isDraft"`
	MergeStatus string `json:"mergeStatus"`
	// MergeFailureMessage explains a failed merge attempt, when ADO gives one.
	MergeFailureMessage string     `json:"mergeFailureMessage"`
	SourceRef           string     `json:"sourceRefName"`
	TargetRef           string     `json:"targetRefName"`
	CreationDate        time.Time  `json:"creationDate"`
	ClosedDate          time.Time  `json:"closedDate"` // completed and abandoned PRs only
	CreatedBy           Identity   `json:"createdBy"`
	Repository          Repository `json:"repository"`
	Reviewers           []Reviewer `json:"reviewers"`
	// AutoCompleteSetBy is who turned auto-complete on; nil when it is off.
	AutoCompleteSetBy *Identity `json:"autoCompleteSetBy"`
}

// AutoComplete reports whether the PR merges by itself once all its policies pass.
func (p PR) AutoComplete() bool { return p.AutoCompleteSetBy != nil }

// ReviewCounts tallies reviewer votes.
type ReviewCounts struct {
	Approved, Suggestions, Waiting, Rejected, Pending int
}

// Counts aggregates the reviewer votes of the PR.
func (p PR) Counts() ReviewCounts {
	var c ReviewCounts
	for _, r := range p.Reviewers {
		switch {
		case r.Vote >= VoteApproved:
			c.Approved++
		case r.Vote >= VoteApprovedSuggestions:
			c.Suggestions++
		case r.Vote <= VoteRejected:
			c.Rejected++
		case r.Vote <= VoteWaiting:
			c.Waiting++
		default:
			c.Pending++
		}
	}
	return c
}

// Branch strips the refs/heads/ prefix from a ref name.
func Branch(ref string) string {
	const prefix = "refs/heads/"
	if len(ref) > len(prefix) && ref[:len(prefix)] == prefix {
		return ref[len(prefix):]
	}
	return ref
}

// CheckState is the aggregated state of the PR's policies.
type CheckState int

// Aggregated check states, ordered by display priority (worst first).
const (
	CheckNone CheckState = iota
	CheckPassing
	CheckRunning
	CheckFailing
)

// Policy is one policy evaluation on a PR.
type Policy struct {
	Status       string `json:"status"`
	IsBlocking   bool
	Name         string
	BuildID      int
	EvaluationID string
}

// Failed reports whether the policy evaluation is rejected or broken.
func (p Policy) Failed() bool { return p.Status == "rejected" || p.Status == "broken" }

// IsBuild reports whether the policy is a build validation.
func (p Policy) IsBuild() bool { return p.BuildID != 0 }

// Comment is a single comment in a thread.
type Comment struct {
	Author    string
	Content   string
	Published time.Time
}

// Thread is a review comment thread.
type Thread struct {
	ID       int
	Status   string
	FilePath string
	Line     int
	Comments []Comment
}

// Active reports whether the thread still needs attention.
func (t Thread) Active() bool { return t.Status == "active" || t.Status == "pending" }

// Details is everything fetched lazily for a PR.
type Details struct {
	Policies  []Policy
	Threads   []Thread
	Conflicts []Conflict // only fetched for PRs whose merge status is "conflicts"
	Err       error
}

// HasConflicts reports whether ADO found merge conflicts with the target branch.
func (p PR) HasConflicts() bool { return p.MergeStatus == "conflicts" }

// Conflict is a file that cannot be merged automatically.
type Conflict struct {
	ID   int
	Path string
	Type string // ADO conflict type, e.g. editEdit
}

// Describe words the conflict type for people.
func (c Conflict) Describe() string {
	switch c.Type {
	case "editEdit":
		return "edited in both"
	case "addAdd":
		return "added in both"
	case "editDelete", "deleteEdit":
		return "edited and deleted"
	case "renameRename":
		return "renamed in both"
	}
	return c.Type
}

// Checks aggregates policy states into one value.
func (d Details) Checks() CheckState {
	state := CheckNone
	for _, p := range d.Policies {
		switch {
		case p.Failed():
			return CheckFailing
		case p.Status == "running" || p.Status == "queued":
			if state < CheckRunning {
				state = CheckRunning
			}
		case p.Status == "approved" && state < CheckPassing:
			state = CheckPassing
		}
	}
	return state
}

// CommentCounts returns active and total non-system threads.
func (d Details) CommentCounts() (active, total int) {
	for _, t := range d.Threads {
		total++
		if t.Active() {
			active++
		}
	}
	return active, total
}

// FailedStep is a failed build step: its error messages and the tail of its log.
type FailedStep struct {
	Name    string
	Errors  []string // messages of the step's error issues
	LogTail string   // empty if the step has no log
}

// FailedBuild is a build with the steps that failed.
type FailedBuild struct {
	BuildID int
	Steps   []FailedStep
}

// Issue is an error or warning recorded on a build step.
type Issue struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// TimelineRecord is a stage, job or task of a build.
type TimelineRecord struct {
	ID       string
	ParentID string
	Type     string
	Name     string
	State    string
	Result   string
	Order    int
	Start    time.Time
	Finish   time.Time
	LogID    int // 0 when the record has no log
	Errors   int
	Warnings int
	Issues   []Issue
	Depth    int // nesting level in Build.Tree
}

// Duration is the elapsed time of the record (zero if it has not started).
func (r TimelineRecord) Duration(now time.Time) time.Duration {
	if r.Start.IsZero() {
		return 0
	}
	if r.Finish.IsZero() {
		return now.Sub(r.Start)
	}
	return r.Finish.Sub(r.Start)
}

// Build is a pipeline run with its timeline.
type Build struct {
	ID          int
	Number      string
	Status      string
	Result      string
	Definition  string
	Branch      string
	RequestedBy string
	Queued      time.Time
	Started     time.Time
	Finished    time.Time
	Records     []TimelineRecord
}

// Tree returns the records as a depth-first list (stages, jobs, tasks), each
// level ordered by its Order. Phase and approval-checkpoint records are hidden.
func (b Build) Tree() []TimelineRecord {
	known := make(map[string]bool, len(b.Records))
	children := make(map[string][]TimelineRecord)
	for _, r := range b.Records {
		known[r.ID] = true
	}
	for _, r := range b.Records {
		parent := r.ParentID
		if !known[parent] {
			parent = ""
		}
		children[parent] = append(children[parent], r)
	}
	var out []TimelineRecord
	var walk func(parent string, depth int)
	walk = func(parent string, depth int) {
		kids := children[parent]
		sort.SliceStable(kids, func(i, j int) bool { return kids[i].Order < kids[j].Order })
		for _, r := range kids {
			hidden := r.Type == "Phase" || strings.HasPrefix(r.Type, "Checkpoint")
			if !hidden {
				r.Depth = depth
				out = append(out, r)
			}
			next := depth + 1
			if hidden {
				next = depth
			}
			walk(r.ID, next)
		}
	}
	walk("", 0)
	return out
}

// CompleteOptions are the merge options when completing a PR.
type CompleteOptions struct {
	Squash       bool
	DeleteBranch bool
}
