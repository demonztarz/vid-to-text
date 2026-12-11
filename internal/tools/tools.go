// Package tools locates and runs the external programs the pipeline uses
// (ffmpeg, ffprobe, tesseract and, optionally, poppler's pdftoppm).
//
// A program is looked for, in order: in the directory named by the
// VID2TEXT_TOOLS environment variable, in a "tools" folder next to the
// vid2text executable, next to the executable itself, and then on PATH.
// This lets a release be shipped as one folder with everything inside.
package tools

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func exeName(name string) string {
	if runtime.GOOS == "windows" && !strings.HasSuffix(name, ".exe") {
		return name + ".exe"
	}
	return name
}

// SearchDirs lists the directories searched before PATH.
func SearchDirs() []string {
	var dirs []string
	if d := os.Getenv("VID2TEXT_TOOLS"); d != "" {
		dirs = append(dirs, d)
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Dir(exe)
		dirs = append(dirs, filepath.Join(d, "tools"), filepath.Join(d, "tools", "bin"), d)
		// Windows Tesseract installers put the program in its own folder.
		dirs = append(dirs, filepath.Join(d, "tools", "tesseract"), filepath.Join(d, "tools", "ffmpeg", "bin"))
	}
	u := UserToolsDir()
	dirs = append(dirs, u, filepath.Join(u, "tesseract"))
	if runtime.GOOS == "windows" {
		dirs = append(dirs, `C:\Program Files\Tesseract-OCR`)
	}
	if runtime.GOOS == "darwin" { // Homebrew, which GUI-launched programs may not have on PATH
		dirs = append(dirs, "/opt/homebrew/bin", "/usr/local/bin")
	}
	return dirs
}

// UserToolsDir is where the app installs helper programs: the "tools"
// folder next to vid2text when it can write there, else ~/vid2text/tools.
func UserToolsDir() string {
	if exe, err := os.Executable(); err == nil {
		d := filepath.Join(filepath.Dir(exe), "tools")
		if os.MkdirAll(d, 0o755) == nil {
			if f, err := os.CreateTemp(d, ".w"); err == nil {
				f.Close()
				os.Remove(f.Name())
				return d
			}
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "vid2text", "tools")
}

// Find returns the full path of a program, or an error explaining how to get it.
func Find(name string) (string, error) {
	n := exeName(name)
	for _, d := range SearchDirs() {
		p := filepath.Join(d, n)
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	if p, err := exec.LookPath(n); err == nil {
		return p, nil
	}
	return "", fmt.Errorf("%s not found: put it in a 'tools' folder next to vid2text, set VID2TEXT_TOOLS, or install it on PATH", name)
}

// Has reports whether a program is available.
func Has(name string) bool { _, err := Find(name); return err == nil }

// Run executes a program and returns stdout; stderr is included in errors.
func Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	p, err := Find(name)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p, args...)
	NoWindow(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(errb.String())
		if len(msg) > 2000 {
			msg = msg[len(msg)-2000:]
		}
		return out.Bytes(), fmt.Errorf("%s %s: %v\n%s", name, strings.Join(args, " "), err, msg)
	}
	return out.Bytes(), nil
}

// Command builds an exec.Cmd for a located program.
func Command(ctx context.Context, name string, args ...string) (*exec.Cmd, error) {
	p, err := Find(name)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, p, args...)
	NoWindow(cmd)
	return cmd, nil
}
