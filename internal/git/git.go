// Package git locates local clones of PR repositories and prepares worktrees for the agent.
package git

import (
	"bytes"
	"context"
	"fmt"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// run executes git in dir and returns trimmed stdout.
func run(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), firstNonEmpty(strings.TrimSpace(stderr.String()), err.Error()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// NormalizeRemote reduces a remote URL to a comparable form: no scheme, no
// user info, no trailing ".git" or slash, lower-case. Azure DevOps HTTPS
// (https://org@dev.azure.com/org/project/_git/repo) and SSH
// (git@ssh.dev.azure.com:v3/org/project/repo) remotes of the same repository
// normalise to the same value.
func NormalizeRemote(url string) string {
	u := strings.TrimSpace(url)
	if i := strings.Index(u, "://"); i >= 0 {
		u = u[i+3:]
	}
	if i := strings.Index(u, "@"); i >= 0 && i < strings.Index(u+"/", "/") {
		u = u[i+1:]
	}
	u = strings.TrimRight(u, "/")
	u = strings.TrimSuffix(u, ".git")
	u = strings.ToLower(u)
	if key, ok := azureKey(u); ok {
		return key
	}
	return u
}

// azureKey maps an Azure DevOps remote to "dev.azure.com/org/project/repo".
func azureKey(u string) (string, bool) {
	var parts []string
	switch {
	case strings.HasPrefix(u, "ssh.dev.azure.com:v3/"):
		parts = strings.Split(strings.TrimPrefix(u, "ssh.dev.azure.com:v3/"), "/")
	case strings.HasPrefix(u, "dev.azure.com/"):
		segs := strings.Split(strings.TrimPrefix(u, "dev.azure.com/"), "/")
		if len(segs) == 4 && segs[2] == "_git" {
			parts = []string{segs[0], segs[1], segs[3]}
		}
	}
	if len(parts) != 3 {
		return "", false
	}
	for i, p := range parts {
		if dec, err := neturl.PathUnescape(p); err == nil {
			parts[i] = dec
		}
	}
	return "dev.azure.com/" + strings.Join(parts, "/"), true
}

// FindClone searches the given roots (up to two levels deep) for a git
// repository whose origin matches remoteURL. It returns "" when none is found.
func FindClone(ctx context.Context, roots []string, remoteURL string) string {
	want := NormalizeRemote(remoteURL)
	for _, root := range roots {
		for _, dir := range candidateDirs(root) {
			if ctx.Err() != nil {
				return ""
			}
			if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
				continue
			}
			origin, err := run(ctx, dir, "remote", "get-url", "origin")
			if err == nil && NormalizeRemote(origin) == want {
				return dir
			}
		}
	}
	return ""
}

// candidateDirs lists root itself plus its children and grandchildren.
func candidateDirs(root string) []string {
	dirs := []string{root}
	children, _ := os.ReadDir(root)
	for _, c := range children {
		if !c.IsDir() || strings.HasPrefix(c.Name(), ".") || c.Name() == "node_modules" {
			continue
		}
		child := filepath.Join(root, c.Name())
		dirs = append(dirs, child)
		grandchildren, _ := os.ReadDir(child)
		for _, g := range grandchildren {
			if g.IsDir() && !strings.HasPrefix(g.Name(), ".") && g.Name() != "node_modules" {
				dirs = append(dirs, filepath.Join(child, g.Name()))
			}
		}
	}
	return dirs
}

// Workspace is a prepared worktree for a PR.
type Workspace struct {
	Dir         string // worktree directory
	LocalBranch string // local branch checked out in the worktree
	Remote      string // remote branch it tracks (without refs/heads/)
	Reused      bool
}

// Prepare ensures a worktree for the PR source branch exists and is up to date
// with origin. The clone is found under roots, or cloned into cacheDir/repos.
func Prepare(ctx context.Context, roots []string, cacheDir, repoName, remoteURL string, prID int, sourceBranch string) (*Workspace, error) {
	if strings.TrimSpace(remoteURL) == "" {
		return nil, fmt.Errorf("repository %q has no remote URL", repoName)
	}
	repoDir := FindClone(ctx, roots, remoteURL)
	if repoDir == "" {
		var err error
		if repoDir, err = clone(ctx, cacheDir, repoName, remoteURL); err != nil {
			return nil, err
		}
	}
	if _, err := run(ctx, repoDir, "fetch", "origin", sourceBranch); err != nil {
		return nil, err
	}
	ws := &Workspace{
		Dir:         filepath.Join(cacheDir, "worktrees", repoName+"-pr"+strconv.Itoa(prID)),
		LocalBranch: "ado-pr/" + strconv.Itoa(prID),
		Remote:      sourceBranch,
	}
	if _, err := os.Stat(ws.Dir); err == nil {
		ws.Reused = true
		return ws, nil
	}
	if err := os.MkdirAll(filepath.Dir(ws.Dir), 0o755); err != nil {
		return nil, err
	}
	remoteRef := "origin/" + sourceBranch
	if _, err := run(ctx, repoDir, "worktree", "add", "--track", "-B", ws.LocalBranch, ws.Dir, remoteRef); err != nil {
		return nil, err
	}
	return ws, nil
}

func clone(ctx context.Context, cacheDir, repoName, remoteURL string) (string, error) {
	dir := filepath.Join(cacheDir, "repos", repoName)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		return dir, nil
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return "", err
	}
	if _, err := run(ctx, "", "clone", remoteURL, dir); err != nil {
		return "", err
	}
	return dir, nil
}
