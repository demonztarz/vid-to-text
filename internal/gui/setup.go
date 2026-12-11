package gui

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/demonztarz/vid-to-text/internal/tools"
)

// SetupHelpers installs whatever of ffmpeg, ffprobe and tesseract is
// missing. On Windows it downloads them from GitHub into the tools folder;
// on macOS it uses Homebrew; on Linux it explains the package command.
func SetupHelpers(ctx context.Context, log func(string, ...any)) error {
	needFF := !tools.Has("ffmpeg") || !tools.Has("ffprobe")
	needTess := !tools.Has("tesseract")
	if !needFF && !needTess {
		log("ffmpeg and Tesseract are already installed.")
		return nil
	}
	switch runtime.GOOS {
	case "windows":
		dir := tools.UserToolsDir()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		log("Installing into %s", dir)
		if needFF {
			if err := windowsFFmpeg(ctx, dir, log); err != nil {
				return fmt.Errorf("ffmpeg: %w", err)
			}
		}
		if needTess {
			if err := windowsTesseract(ctx, dir, log); err != nil {
				return fmt.Errorf("tesseract: %w", err)
			}
		}
	case "darwin":
		brew, err := exec.LookPath("brew")
		if err != nil {
			for _, p := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
				if _, e := os.Stat(p); e == nil {
					brew, err = p, nil
				}
			}
		}
		if err != nil {
			return fmt.Errorf("Homebrew is not installed. Install it from https://brew.sh, then press Set up again (or run: brew install ffmpeg tesseract)")
		}
		var pkgs []string
		if needFF {
			pkgs = append(pkgs, "ffmpeg")
		}
		if needTess {
			pkgs = append(pkgs, "tesseract")
		}
		log("Running: brew install %s (this can take several minutes)", strings.Join(pkgs, " "))
		cmd := exec.CommandContext(ctx, brew, append([]string{"install"}, pkgs...)...)
		hideWindow(cmd)
		cmd.Stdout = logWriter{log}
		cmd.Stderr = logWriter{log}
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("brew install failed: %w", err)
		}
	default:
		return fmt.Errorf("install them with your package manager, for example:  sudo apt install ffmpeg tesseract-ocr  (Fedora: sudo dnf install ffmpeg tesseract)")
	}
	for _, t := range []string{"ffmpeg", "ffprobe", "tesseract"} {
		if !tools.Has(t) {
			return fmt.Errorf("%s still not found after setup", t)
		}
	}
	log("Done: ffmpeg and Tesseract are ready.")
	return nil
}

type logWriter struct{ log func(string, ...any) }

func (l logWriter) Write(b []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(b), "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			l.log("  %s", line)
		}
	}
	return len(b), nil
}

func download(ctx context.Context, url, dst string, log func(string, ...any)) error {
	log("Downloading %s", url)
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", url, nil)
	req.Header.Set("User-Agent", "vid2text")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download failed: HTTP %s", resp.Status)
	}
	f, err := os.Create(dst + ".part")
	if err != nil {
		return err
	}
	var done int64
	last := time.Now()
	buf := make([]byte, 1<<20)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				f.Close()
				return err
			}
			done += int64(n)
			if time.Since(last) > 2*time.Second {
				if resp.ContentLength > 0 {
					log("  %d%% of %.0f MB", done*100/resp.ContentLength, float64(resp.ContentLength)/1e6)
				} else {
					log("  %.0f MB", float64(done)/1e6)
				}
				last = time.Now()
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return rerr
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(dst+".part", dst)
}

func windowsFFmpeg(ctx context.Context, dir string, log func(string, ...any)) error {
	arch := "win64"
	if runtime.GOARCH == "arm64" {
		arch = "winarm64"
	}
	// LGPL builds from the BtbN/FFmpeg-Builds project on GitHub
	url := fmt.Sprintf("https://github.com/BtbN/FFmpeg-Builds/releases/download/latest/ffmpeg-master-latest-%s-lgpl.zip", arch)
	tmp := filepath.Join(os.TempDir(), "vid2text-ffmpeg.zip")
	defer os.Remove(tmp)
	if err := download(ctx, url, tmp, log); err != nil {
		return err
	}
	zr, err := zip.OpenReader(tmp)
	if err != nil {
		return err
	}
	defer zr.Close()
	got := 0
	for _, f := range zr.File {
		base := strings.ToLower(filepath.Base(f.Name))
		if base != "ffmpeg.exe" && base != "ffprobe.exe" && !(strings.HasPrefix(f.Name, "ffmpeg-") && strings.HasSuffix(base, "license.txt")) {
			continue
		}
		name := base
		if strings.HasSuffix(base, "license.txt") {
			name = "ffmpeg-LICENSE.txt"
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			rc.Close()
			return err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".exe") {
			got++
			log("  installed %s", name)
		}
	}
	if got < 2 {
		return fmt.Errorf("the download did not contain ffmpeg.exe and ffprobe.exe")
	}
	return nil
}

func windowsTesseract(ctx context.Context, dir string, log func(string, ...any)) error {
	// find the newest 64-bit installer from the UB-Mannheim project
	req, _ := http.NewRequestWithContext(ctx, "GET", "https://api.github.com/repos/UB-Mannheim/tesseract/releases?per_page=10", nil)
	req.Header.Set("User-Agent", "vid2text")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var rels []struct {
		Prerelease bool `json:"prerelease"`
		Assets     []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&rels); err != nil {
		return fmt.Errorf("could not read the Tesseract release list: %w", err)
	}
	url := ""
	for _, r := range rels {
		if r.Prerelease {
			continue
		}
		for _, a := range r.Assets {
			n := strings.ToLower(a.Name)
			if strings.Contains(n, "w64-setup") && strings.HasSuffix(n, ".exe") {
				url = a.URL
				break
			}
		}
		if url != "" {
			break
		}
	}
	if url == "" {
		return fmt.Errorf("no Tesseract installer found; install it from https://github.com/UB-Mannheim/tesseract/wiki")
	}
	inst := filepath.Join(os.TempDir(), "vid2text-tesseract-setup.exe")
	defer os.Remove(inst)
	if err := download(ctx, url, inst, log); err != nil {
		return err
	}
	target := filepath.Join(dir, "tesseract")
	log("Running the Tesseract installer silently into %s", target)
	log("  (Windows may ask for permission; please allow it)")
	// Start-Process uses ShellExecute, so a permission prompt appears if needed.
	ps := fmt.Sprintf(`$p = Start-Process -FilePath '%s' -ArgumentList '/S','/D=%s' -Wait -PassThru; exit $p.ExitCode`,
		strings.ReplaceAll(inst, "'", "''"), strings.ReplaceAll(target, "'", "''"))
	cmd := exec.CommandContext(ctx, "powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	hideWindow(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("the installer did not finish (%v) %s", err, strings.TrimSpace(string(out)))
	}
	if _, err := os.Stat(filepath.Join(target, "tesseract.exe")); err != nil {
		return fmt.Errorf("Tesseract was not installed in %s", target)
	}
	log("  installed Tesseract")
	return nil
}
