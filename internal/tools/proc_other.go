//go:build !windows

package tools

import "os/exec"

// NoWindow does nothing outside Windows.
func NoWindow(cmd *exec.Cmd) {}
