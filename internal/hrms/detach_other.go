//go:build !windows

package hrms

import (
	"os/exec"
	"syscall"
)

// detach starts Chrome in its own session so it outlives the agent.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}
