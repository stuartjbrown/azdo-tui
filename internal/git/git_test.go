package git

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// newOrigin creates a bare repo with a main branch and a feat/x branch.
func newOrigin(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	bare := filepath.Join(base, "origin.git")
	seed := filepath.Join(base, "seed")
	mustGit(t, base, "init", "-q", "--bare", "-b", "main", bare)
	mustGit(t, base, "init", "-q", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustGit(t, seed, "add", ".")
	mustGit(t, seed, "commit", "-qm", "init")
	mustGit(t, seed, "checkout", "-qb", "feat/x")
	mustGit(t, seed, "commit", "-q", "--allow-empty", "-m", "feature")
	mustGit(t, seed, "remote", "add", "origin", bare)
	mustGit(t, seed, "push", "-q", "origin", "main", "feat/x")
	return bare
}

func TestNormalizeRemote(t *testing.T) {
	want := "dev.azure.com/org/demo/repo"
	for _, in := range []string{
		"https://org@dev.azure.com/org/Demo/_git/repo",
		"https://dev.azure.com/org/Demo/_git/repo/",
		"https://dev.azure.com/org/Demo/_git/Repo.git",
		"  https://dev.azure.com/org/Demo/_git/repo  ",
	} {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}
	if got := NormalizeRemote("/tmp/x/origin.git"); got != "/tmp/x/origin" {
		t.Errorf("local path: %q", got)
	}
	if got := NormalizeRemote("host/path@v2"); got != "host/path@v2" {
		t.Errorf("@ after first slash must be kept: %q", got)
	}
}

func TestNormalizeRemoteAzureHTTPSAndSSHMatch(t *testing.T) {
	https := "https://contoso@dev.azure.com/contoso/Demo/_git/sample-service"
	ssh := "git@ssh.dev.azure.com:v3/contoso/Demo/sample-service"
	want := "dev.azure.com/contoso/demo/sample-service"
	if a, b := NormalizeRemote(https), NormalizeRemote(ssh); a != want || b != want {
		t.Fatalf("https=%q ssh=%q, want both %q", a, b, want)
	}
	if got := NormalizeRemote("https://dev.azure.com/o/My%20Project/_git/r"); got != "dev.azure.com/o/my project/r" {
		t.Fatalf("encoded project: %q", got)
	}
	if got := NormalizeRemote("https://dev.azure.com/o/p/_git/r"); got == NormalizeRemote("https://dev.azure.com/o/p/_git/other") {
		t.Fatal("different repos must not match")
	}
	for _, in := range []string{
		"https://dev.azure.com/o/p",          // not a repo URL
		"https://dev.azure.com/o/p/notgit/r", // wrong shape
		"ssh.dev.azure.com:v3/o/p",           // too few parts
		"https://github.com/o/p/_git/r",      // other host
	} {
		if strings.HasPrefix(NormalizeRemote(in), "dev.azure.com/o/p/r") {
			t.Errorf("%q must not be treated as an Azure repo key", in)
		}
	}
	if got := NormalizeRemote("https://dev.azure.com/o/%zz/_git/r"); got != "dev.azure.com/o/%zz/r" {
		t.Fatalf("undecodable segment is kept as is: %q", got)
	}
}

func TestFindClone(t *testing.T) {
	origin := newOrigin(t)
	root := t.TempDir()
	clone := func(rel string) string {
		dir := filepath.Join(root, rel)
		mustGit(t, root, "clone", "-q", origin, dir)
		return dir
	}
	nested := clone("group/nested")
	if err := os.MkdirAll(filepath.Join(root, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".hidden", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "group", ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "afile"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "empty"), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	if got := FindClone(ctx, []string{root}, origin); got != nested {
		t.Fatalf("got %q, want %q", got, nested)
	}
	if got := FindClone(ctx, []string{root}, "https://example.com/other"); got != "" {
		t.Fatalf("want no match, got %q", got)
	}
	if got := FindClone(ctx, []string{filepath.Join(root, "missing")}, origin); got != "" {
		t.Fatalf("missing root: got %q", got)
	}
	// The root itself can be the clone.
	if got := FindClone(ctx, []string{nested}, origin); got != nested {
		t.Fatalf("root as clone: got %q", got)
	}
	// A repo without an origin remote is skipped.
	noOrigin := filepath.Join(root, "noorigin")
	mustGit(t, root, "init", "-q", noOrigin)
	if got := FindClone(ctx, []string{noOrigin}, origin); got != "" {
		t.Fatalf("no origin: got %q", got)
	}
}

func TestPrepareCreatesAndReusesWorktree(t *testing.T) {
	origin := newOrigin(t)
	roots := t.TempDir()
	main := filepath.Join(roots, "repo")
	mustGit(t, roots, "clone", "-q", origin, main)
	// The PR branch is checked out in the main clone, which plain `worktree add <branch>` cannot handle.
	mustGit(t, main, "checkout", "-q", "feat/x")
	cache := t.TempDir()
	ctx := context.Background()

	ws, err := Prepare(ctx, []string{roots}, cache, "repo", origin, 7, "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	if ws.Reused || ws.LocalBranch != "ado-pr/7" || ws.Remote != "feat/x" {
		t.Fatalf("unexpected workspace: %+v", ws)
	}
	if got := mustGit(t, ws.Dir, "rev-parse", "--abbrev-ref", "HEAD"); got != "ado-pr/7" {
		t.Fatalf("branch = %q", got)
	}
	if got := mustGit(t, ws.Dir, "rev-parse", "--abbrev-ref", "@{upstream}"); got != "origin/feat/x" {
		t.Fatalf("upstream = %q", got)
	}

	again, err := Prepare(ctx, []string{roots}, cache, "repo", origin, 7, "feat/x")
	if err != nil || !again.Reused || again.Dir != ws.Dir {
		t.Fatalf("second call: %+v, %v", again, err)
	}
}

func TestPrepareClonesWhenNoLocalCloneAndReusesCache(t *testing.T) {
	origin := newOrigin(t)
	cache := t.TempDir()
	ctx := context.Background()

	ws, err := Prepare(ctx, nil, cache, "repo", origin, 1, "feat/x")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(ws.Dir, cache) {
		t.Fatalf("worktree outside cache: %s", ws.Dir)
	}
	if _, err := os.Stat(filepath.Join(cache, "repos", "repo", ".git")); err != nil {
		t.Fatalf("clone missing: %v", err)
	}
	// A second PR for the same repo reuses the cached clone.
	if _, err := Prepare(ctx, nil, cache, "repo", origin, 2, "feat/x"); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareErrors(t *testing.T) {
	origin := newOrigin(t)
	ctx := context.Background()

	t.Run("clone fails", func(t *testing.T) {
		_, err := Prepare(ctx, nil, t.TempDir(), "repo", filepath.Join(t.TempDir(), "nope.git"), 1, "feat/x")
		if err == nil || !strings.Contains(err.Error(), "git clone") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("cache dir not creatable for clone", func(t *testing.T) {
		cache := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(cache, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Prepare(ctx, nil, cache, "repo", origin, 1, "feat/x"); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("branch does not exist", func(t *testing.T) {
		_, err := Prepare(ctx, nil, t.TempDir(), "repo", origin, 1, "no/such")
		if err == nil || !strings.Contains(err.Error(), "git fetch") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("worktrees dir not creatable", func(t *testing.T) {
		cache := t.TempDir()
		if err := os.WriteFile(filepath.Join(cache, "worktrees"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Prepare(ctx, nil, cache, "repo", origin, 1, "feat/x"); err == nil {
			t.Fatal("want error")
		}
	})
	t.Run("local branch busy in another worktree", func(t *testing.T) {
		cache := t.TempDir()
		if _, err := Prepare(ctx, nil, cache, "repo", origin, 5, "feat/x"); err != nil {
			t.Fatal(err)
		}
		// Remove the directory but keep git's worktree registration, so ado-pr/5 stays checked out "elsewhere".
		if err := os.Rename(filepath.Join(cache, "worktrees", "repo-pr5"), filepath.Join(cache, "moved")); err != nil {
			t.Fatal(err)
		}
		if _, err := Prepare(ctx, nil, cache, "repo", origin, 5, "feat/x"); err == nil || !strings.Contains(err.Error(), "worktree add") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestRunFallsBackToExitErrorText(t *testing.T) {
	_, err := run(context.Background(), t.TempDir(), "definitely-not-a-git-command")
	if err == nil || !strings.Contains(err.Error(), "git definitely-not-a-git-command") {
		t.Fatalf("got %v", err)
	}
	if got := firstNonEmpty("", "fallback"); got != "fallback" {
		t.Fatalf("got %q", got)
	}
}

func TestPrepareRejectsEmptyRemoteWithoutTouchingTheCache(t *testing.T) {
	cache := filepath.Join(t.TempDir(), "cache")
	for _, remote := range []string{"", "   "} {
		_, err := Prepare(context.Background(), nil, cache, "sample-service", remote, 1, "feat/x")
		if err == nil || !strings.Contains(err.Error(), "no remote URL") {
			t.Fatalf("remote %q: got %v", remote, err)
		}
	}
	if _, err := os.Stat(cache); !os.IsNotExist(err) {
		t.Fatal("nothing may be created in the cache for an unusable repository")
	}
}

func TestFindCloneStopsWhenCancelled(t *testing.T) {
	origin := newOrigin(t)
	root := t.TempDir()
	mustGit(t, root, "clone", "-q", origin, filepath.Join(root, "repo"))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := FindClone(ctx, []string{root}, origin); got != "" {
		t.Fatalf("a cancelled search must not probe on: %q", got)
	}
	if got := FindClone(context.Background(), []string{root}, origin); got == "" {
		t.Fatal("control: the clone is found without cancellation")
	}
}
