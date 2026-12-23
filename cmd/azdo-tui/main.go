// Command azdo-tui is a terminal dashboard for your open Azure DevOps pull requests.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/stuartjbrown/azdo-tui/internal/ado"
	"github.com/stuartjbrown/azdo-tui/internal/agent"
	"github.com/stuartjbrown/azdo-tui/internal/ui"
)

type options struct {
	org, project string
	roots        []string
	cacheDir     string
	claude       string
	refresh      time.Duration
}

// parseFlags reads the command line; home supplies defaults for paths.
func parseFlags(args []string, home string, errOut io.Writer) (options, error) {
	var o options
	var roots string
	fs := flag.NewFlagSet("azdo-tui", flag.ContinueOnError)
	fs.SetOutput(errOut)
	fs.StringVar(&o.org, "org", "", "Azure DevOps organization URL (default: `az devops configure` value)")
	fs.StringVar(&o.project, "project", "", "Azure DevOps project (default: `az devops configure` value)")
	fs.StringVar(&roots, "repos-root", filepath.Join(home, "src"), "comma-separated directories searched for local clones")
	fs.StringVar(&o.cacheDir, "cache-dir", filepath.Join(home, ".cache", "azdo-tui"), "where clones and PR worktrees are created")
	fs.StringVar(&o.claude, "claude", "claude", "claude executable")
	fs.DurationVar(&o.refresh, "refresh", time.Minute, "auto-refresh interval (0 disables)")
	if err := fs.Parse(args); err != nil {
		return options{}, err
	}
	if fs.NArg() > 0 {
		return options{}, fmt.Errorf("unexpected argument %q", fs.Arg(0))
	}
	for _, r := range strings.Split(roots, ",") {
		if r = strings.TrimSpace(r); r != "" {
			o.roots = append(o.roots, r)
		}
	}
	return o, nil
}

func buildModel(o options) *ui.Model {
	client := ado.NewClient(ado.ExecRunner{}, o.org, o.project)
	client.EnableREST()
	return ui.New(ui.Config{
		Backend: client,
		Launcher: agent.Launcher{
			Builds:   client,
			Roots:    o.roots,
			CacheDir: o.cacheDir,
			Command:  o.claude,
		},
		Opener:  ui.OpenBrowser,
		Refresh: o.refresh,
	})
}

func main() {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	o, err := parseFlags(os.Args[1:], home, os.Stderr)
	if errors.Is(err, flag.ErrHelp) {
		return
	}
	if err != nil {
		os.Exit(2)
	}
	if _, err := tea.NewProgram(buildModel(o), tea.WithAltScreen()).Run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
