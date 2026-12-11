package gui

import (
	"errors"
	"fmt"
	"github.com/demonztarz/vid-to-text/internal/tools"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// ErrNoDialog means the system has no file dialog we can use; the app
// then falls back to drag-and-drop.
var ErrNoDialog = errors.New("no file dialog available on this system; drag the video into the window instead")

// PickFile shows the system's "open file" dialog and returns the chosen
// path ("" if cancelled).
func PickFile() (string, error) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		ps := `Add-Type -AssemblyName System.Windows.Forms
$o = New-Object System.Windows.Forms.Form -Property @{TopMost=$true; ShowInTaskbar=$false; WindowState='Minimized'}
$f = New-Object System.Windows.Forms.OpenFileDialog
$f.Title = 'Choose a screen recording'
$f.Filter = 'Videos|*.mp4;*.mov;*.mkv;*.avi;*.webm;*.m4v;*.wmv|All files|*.*'
if ($f.ShowDialog($o) -eq 'OK') { [Console]::Out.Write($f.FileName) }`
		cmd = exec.Command("powershell", "-NoProfile", "-STA", "-NonInteractive", "-Command", ps)
		hideWindow(cmd)
	case "darwin":
		cmd = exec.Command("osascript", "-e", `POSIX path of (choose file with prompt "Choose a screen recording")`)
	default:
		if p, err := exec.LookPath("zenity"); err == nil {
			cmd = exec.Command(p, "--file-selection", "--title=Choose a screen recording")
		} else if p, err := exec.LookPath("kdialog"); err == nil {
			cmd = exec.Command(p, "--getopenfilename", ".", "video/*")
		} else {
			return "", ErrNoDialog
		}
	}
	out, err := cmd.Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return "", nil // the dialog ran and was cancelled
		}
		return "", ErrNoDialog // the dialog program is missing
	}
	return strings.TrimSpace(string(out)), nil
}

// OpenPath shows a folder or file in the system's file manager / viewer.
func OpenPath(p string) error {
	switch runtime.GOOS {
	case "windows":
		return exec.Command("explorer", filepath.FromSlash(p)).Start()
	case "darwin":
		return exec.Command("open", p).Start()
	default:
		return exec.Command("xdg-open", p).Start()
	}
}

// OpenAppWindow opens url in a browser "app" window (no address bar) when
// Edge or Chrome is available, otherwise in the default browser.
// hideWindow keeps helper consoles (PowerShell) out of sight.
var hideWindow = tools.NoWindow

func OpenAppWindow(url string) error {
	var cands []string
	switch runtime.GOOS {
	case "windows":
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles", "LocalAppData"} {
			base := os.Getenv(env)
			if base == "" {
				continue
			}
			cands = append(cands,
				filepath.Join(base, `Microsoft\Edge\Application\msedge.exe`),
				filepath.Join(base, `Google\Chrome\Application\chrome.exe`))
		}
	case "darwin":
		cands = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	default:
		for _, n := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(n); err == nil {
				cands = append(cands, p)
			}
		}
	}
	for _, c := range cands {
		if _, err := os.Stat(c); err == nil {
			// a separate profile keeps the app window independent of open browser windows
			prof := filepath.Join(os.TempDir(), "vid2text-window")
			if err := exec.Command(c, "--app="+url, "--user-data-dir="+prof, "--no-first-run",
				"--no-default-browser-check", "--window-size=1400,900").Start(); err == nil {
				return nil
			}
		}
	}
	switch runtime.GOOS {
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	case "darwin":
		return exec.Command("open", url).Start()
	default:
		if err := exec.Command("xdg-open", url).Start(); err != nil {
			return fmt.Errorf("no browser found: %w", err)
		}
		return nil
	}
}
