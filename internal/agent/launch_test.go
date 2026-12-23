package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func originWithBranch(t *testing.T) string {
	t.Helper()
	base := t.TempDir()
	bare, seed := filepath.Join(base, "origin.git"), filepath.Join(base, "seed")
	gitIn(t, base, "init", "-q", "--bare", "-b", "main", bare)
	gitIn(t, base, "init", "-q", "-b", "main", seed)
	gitIn(t, seed, "commit", "-q", "--allow-empty", "-m", "init")
	gitIn(t, seed, "checkout", "-qb", "feat/thing")
	gitIn(t, seed, "remote", "add", "origin", bare)
	gitIn(t, seed, "push", "-q", "origin", "main", "feat/thing")
	return bare
}

func launchPR(remote string) ado.PR {
	pr := samplePR()
	pr.Repository.RemoteURL = remote
	return pr
}

func TestLauncherStartsCommandInWorktreeWithPrompt(t *testing.T) {
	origin := originWithBranch(t)
	d := ado.Details{Policies: []ado.Policy{{Name: "Build", Status: "rejected", BuildID: 3}}}
	builds := &fakeBuilds{results: map[int]*ado.FailedBuild{3: {BuildID: 3, Steps: []ado.FailedStep{{Name: "Compile", LogTail: "boom"}}}}}
	l := Launcher{
		Builds:   builds,
		CacheDir: t.TempDir(),
		Command:  "/bin/sh",
		// $0 is the prompt (last argument); also print the working directory.
		Args: []string{"-c", `pwd; printf '%s' "$0"`},
	}
	s, dir, err := l.Launch(context.Background(), launchPR(origin), d, 120, 40)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	waitDone(t, s)

	if !strings.HasSuffix(dir, "sample-service-pr42") {
		t.Fatalf("unexpected worktree dir %q", dir)
	}
	screen := s.Render()
	for _, want := range []string{"sample-service-pr42", "pull request #42", "step \"Compile\""} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen missing %q:\n%s", want, screen)
		}
	}
	if len(builds.asked) != 1 || builds.asked[0] != 3 {
		t.Errorf("builds asked: %v", builds.asked)
	}
}

func TestLauncherDefaultsToClaudeCommand(t *testing.T) {
	origin := originWithBranch(t)
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not installed")
	}
	bin := t.TempDir() // a PATH with git but without claude
	if err := os.Symlink(gitPath, filepath.Join(bin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	l := Launcher{Builds: &fakeBuilds{}, CacheDir: t.TempDir()}
	if _, _, err := l.Launch(context.Background(), launchPR(origin), ado.Details{}, 80, 24); err == nil ||
		!strings.Contains(err.Error(), "claude") {
		t.Fatalf("want an error mentioning the claude binary, got %v", err)
	}
}

func TestLauncherReportsWorktreeErrors(t *testing.T) {
	l := Launcher{Builds: &fakeBuilds{}, CacheDir: t.TempDir(), Command: "/bin/true"}
	pr := launchPR(filepath.Join(t.TempDir(), "missing.git"))
	if _, _, err := l.Launch(context.Background(), pr, ado.Details{}, 80, 24); err == nil ||
		!strings.Contains(err.Error(), "git clone") {
		t.Fatalf("got %v", err)
	}
}

func TestLauncherFindsSSHCloneForPRWithOnlyRESTURL(t *testing.T) {
	origin := originWithBranch(t)
	roots := t.TempDir()
	clone := filepath.Join(roots, "sample-service")
	gitIn(t, roots, "clone", "-q", origin, clone)
	// The developer's clone uses the SSH remote. A fake ssh serves the local bare repo so fetching works offline
	// while `git remote get-url origin` still reports the genuine SSH URL.
	const ssh = "git@ssh.dev.azure.com:v3/contoso/Demo/sample-service"
	gitIn(t, clone, "remote", "set-url", "origin", ssh)
	fakeSSH := filepath.Join(t.TempDir(), "fake-ssh")
	script := "#!/bin/sh\nshift\ncase \"$1\" in git-upload-pack*) exec git upload-pack \"$BARE_REPO\";; esac\nexit 1\n"
	if err := os.WriteFile(fakeSSH, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_SSH_COMMAND", fakeSSH)
	t.Setenv("BARE_REPO", origin)

	pr := samplePR()
	pr.Repository.Name = "sample-service"
	pr.Repository.URL = "https://dev.azure.com/contoso/11111111/_apis/git/repositories/22222222"
	pr.Repository.Project.Name = "Demo"
	pr.SourceRef = "refs/heads/feat/thing"

	cache := t.TempDir()
	l := Launcher{Builds: &fakeBuilds{}, Roots: []string{roots}, CacheDir: cache, Command: "/bin/sh", Args: []string{"-c", "exit 0"}}
	s, dir, err := l.Launch(context.Background(), pr, ado.Details{}, 80, 24)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !strings.HasPrefix(dir, cache) {
		t.Fatalf("worktree %q should be created under the cache", dir)
	}
	if _, err := os.Stat(filepath.Join(cache, "repos")); !os.IsNotExist(err) {
		t.Fatal("an existing clone must be reused, not cloned again")
	}
	out, err := exec.Command("git", "-C", clone, "worktree", "list").CombinedOutput()
	if err != nil || !strings.Contains(string(out), dir) {
		t.Fatalf("worktree not registered in the existing clone: %s %v", out, err)
	}
}
