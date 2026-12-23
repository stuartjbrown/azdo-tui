// Package ado is a thin data layer over the Azure CLI (`az`) for Azure DevOps pull requests.
package ado

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// Runner executes an `az` command and returns its stdout.
type Runner interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// ExecRunner runs the real `az` binary.
type ExecRunner struct {
	// Binary is the executable to run; defaults to "az".
	Binary string
}

// Run executes `az <args> -o json`, adding `--detect false` for Azure DevOps command groups. Stdout and stderr are kept
// apart because az prints warnings to stderr that would corrupt the JSON.
func (r ExecRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	bin := r.Binary
	if bin == "" {
		bin = "az"
	}
	full := append([]string{}, args...)
	if usesDetect(args) {
		full = append(full, "--detect", "false")
	}
	full = append(full, "-o", "json")
	cmd := exec.CommandContext(ctx, bin, full...)
	killWithChildren(cmd)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, &CommandError{Args: args, Stderr: strings.TrimSpace(stderr.String()), Err: err}
	}
	return stdout.Bytes(), nil
}

// usesDetect reports whether the az command group accepts --detect (only the
// Azure DevOps extension groups do; e.g. `az ad` rejects it).
func usesDetect(args []string) bool {
	if len(args) == 0 {
		return false
	}
	if len(args) > 1 && args[0] == "devops" && args[1] == "configure" {
		return false // takes no --detect
	}
	switch args[0] {
	case "devops", "repos", "pipelines", "boards", "artifacts":
		return true
	}
	return false
}

// CommandError describes a failed az invocation.
type CommandError struct {
	Args   []string
	Stderr string
	Err    error
}

func (e *CommandError) Error() string {
	msg := e.Stderr
	if msg == "" {
		msg = e.Err.Error()
	}
	return fmt.Sprintf("az %s: %s", strings.Join(e.Args, " "), msg)
}

func (e *CommandError) Unwrap() error { return e.Err }
