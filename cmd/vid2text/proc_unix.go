//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func pauseIfOwnConsole() {}

func attachConsole(cli bool) {}

func showError(msg string) {}

// lowerPriority makes vid2text (and its helpers) give way to other programs.
func lowerPriority() {
	syscall.Setpriority(syscall.PRIO_PROCESS, 0, 10)
}
