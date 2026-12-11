//go:build windows

package main

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const (
	detachedProcess       = 0x00000008
	createNewProcessGroup = 0x00000200
	processQueryLimited   = 0x1000
)

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: detachedProcess | createNewProcessGroup}
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := syscall.OpenProcess(processQueryLimited, false, uint32(pid))
	if err != nil {
		return false
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if err := syscall.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

// pauseIfOwnConsole keeps the window open after an error when the
// program was started by double-click (its console has no other process).
func pauseIfOwnConsole() {
	k := syscall.NewLazyDLL("kernel32.dll")
	p := k.NewProc("GetConsoleProcessList")
	if p.Find() != nil {
		return
	}
	var ids [4]uint32
	n, _, _ := p.Call(uintptr(unsafe.Pointer(&ids[0])), 4)
	if n == 1 {
		fmt.Fprint(os.Stderr, "\nPress Enter to close this window.")
		bufio.NewReader(os.Stdin).ReadString('\n')
	}
}

var (
	kernel32   = syscall.NewLazyDLL("kernel32.dll")
	hasConsole = true
)

// attachConsole is for the windowless build (vid2text.exe): when it is
// used as a command-line tool from a terminal, print to that terminal.
func attachConsole(cli bool) {
	if w, _, _ := kernel32.NewProc("GetConsoleWindow").Call(); w != 0 {
		return // console build, or already has one
	}
	hasConsole = false
	if !cli {
		return
	}
	const attachParent = ^uintptr(0) // ATTACH_PARENT_PROCESS
	if ok, _, _ := kernel32.NewProc("AttachConsole").Call(attachParent); ok == 0 {
		return
	}
	if f, err := os.OpenFile("CONOUT$", os.O_WRONLY, 0); err == nil {
		os.Stdout, os.Stderr = f, f
		hasConsole = true
	}
}

// showError reports an error where the person can see it.
func showError(msg string) {
	if hasConsole {
		return
	}
	user32 := syscall.NewLazyDLL("user32.dll")
	text, _ := syscall.UTF16PtrFromString(msg)
	title, _ := syscall.UTF16PtrFromString("vid2text")
	const mbIconError = 0x10
	user32.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(title)), mbIconError)
}

// lowerPriority makes vid2text (and the helpers it starts, which inherit
// it) give way to other programs.
func lowerPriority() {
	const belowNormal = 0x00004000 // BELOW_NORMAL_PRIORITY_CLASS
	h, _, _ := kernel32.NewProc("GetCurrentProcess").Call()
	kernel32.NewProc("SetPriorityClass").Call(h, belowNormal)
}
