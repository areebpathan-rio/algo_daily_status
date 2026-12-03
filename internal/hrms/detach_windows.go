//go:build windows

package hrms

import (
	"os/exec"
	"syscall"
)

// detach starts Chrome in its own process group so it is not tied to the agent's console.
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x00000200} // CREATE_NEW_PROCESS_GROUP
}
