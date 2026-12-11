//go:build windows

package tools

import (
	"os/exec"
	"syscall"
)

// NoWindow stops a console program from opening its own window when it
// is started by the app (which has no console of its own).
func NoWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}
