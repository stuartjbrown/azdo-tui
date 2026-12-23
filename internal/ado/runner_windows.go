//go:build windows

package ado

import (
	"os/exec"
	"time"
)

// killWithChildren only bounds the wait for the pipes on Windows, where the process group is not available.
func killWithChildren(cmd *exec.Cmd) { cmd.WaitDelay = 2 * time.Second }
