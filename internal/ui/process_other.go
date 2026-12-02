//go:build !windows

package ui

import (
	"fmt"
	"os/exec"
	"syscall"
)

func spawnDetachedWorker(exePath, configPath string) (int, error) {
	cmd := exec.Command(exePath, "--worker", "--config", configPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("start detached worker: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func isProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func killProcess(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(pid, syscall.SIGTERM)
}

func openBrowser(url string) {
	_ = exec.Command("xdg-open", url).Start()
}
