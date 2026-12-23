//go:build !windows

package ado

import (
	"os/exec"
	"syscall"
	"time"
)

// killWithChildren makes cancelling the context kill az together with every process it started (it runs in its own
// process group), and stops Wait from blocking on pipes that such a child still holds open.
func killWithChildren(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
}
