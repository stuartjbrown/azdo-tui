package agent

import (
	"context"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
	"github.com/stuartjbrown/azdo-tui/internal/git"
)

// Launcher prepares a worktree for a PR and starts Claude in it.
type Launcher struct {
	Builds   BuildSource
	Roots    []string // directories searched for an existing clone
	CacheDir string   // where clones and worktrees are created
	Command  string   // program to run, default "claude"
	Args     []string // arguments placed before the prompt
}

// Launch returns the running session and the worktree directory it runs in.
func (l Launcher) Launch(ctx context.Context, pr ado.PR, d ado.Details, w, h int) (*Session, string, error) {
	ws, err := git.Prepare(ctx, l.Roots, l.CacheDir, pr.Repository.Name, pr.Repository.Remote(), pr.ID, ado.Branch(pr.SourceRef))
	if err != nil {
		return nil, "", err
	}
	prompt := BuildPrompt(pr, d, Gather(ctx, l.Builds, pr, d), ws.LocalBranch)
	command := l.Command
	if command == "" {
		command = "claude"
	}
	args := append(append([]string{}, l.Args...), prompt)
	s, err := Start(ws.Dir, w, h, command, args...)
	if err != nil {
		return nil, "", err
	}
	return s, ws.Dir, nil
}
