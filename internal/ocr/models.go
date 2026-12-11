package ocr

import (
	"context"
	"fmt"
	"github.com/demonztarz/vid-to-text/internal/tools"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

// Repos holding Tesseract models on GitHub.
var modelRepos = map[string]string{
	"best": "tesseract-ocr/tessdata_best",
	"fast": "tesseract-ocr/tessdata_fast",
	"std":  "tesseract-ocr/tessdata",
}

// Download fetches <lang>.traineddata from the chosen GitHub model set
// ("best" by default) into ModelDir()/<set>. It tries a direct download
// first and falls back to a shallow, sparse git clone when direct
// downloads are blocked.
func Download(ctx context.Context, set, lang string, log func(string, ...any)) (string, error) {
	if set == "" {
		set = "best"
	}
	repo, ok := modelRepos[set]
	if !ok {
		return "", fmt.Errorf("unknown model set %q (use best, fast or std)", set)
	}
	dir := filepath.Join(ModelDir(), set)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := filepath.Join(dir, lang+".traineddata")
	if st, err := os.Stat(dst); err == nil && st.Size() > 1000 {
		log("model already present: %s", dst)
		return dst, nil
	}
	urls := []string{
		fmt.Sprintf("https://raw.githubusercontent.com/%s/main/%s.traineddata", repo, lang),
		fmt.Sprintf("https://github.com/%s/raw/main/%s.traineddata", repo, lang),
	}
	var lastErr error
	for _, u := range urls {
		log("downloading %s", u)
		if err := httpGet(ctx, u, dst); err != nil {
			lastErr = err
			log("  failed: %v", err)
			continue
		}
		return dst, nil
	}
	log("direct download blocked; trying git clone")
	if err := gitFetch(ctx, repo, lang+".traineddata", dst); err != nil {
		return "", fmt.Errorf("download failed (%v); git fallback failed: %w", lastErr, err)
	}
	return dst, nil
}

func httpGet(ctx context.Context, url, dst string) error {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "vid2text")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("HTTP %s", resp.Status)
	}
	tmp := dst + ".part"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if n < 1000 {
		os.Remove(tmp)
		return fmt.Errorf("file too small (%d bytes)", n)
	}
	return os.Rename(tmp, dst)
}

func gitFetch(ctx context.Context, repo, file, dst string) error {
	git, err := exec.LookPath("git")
	if err != nil {
		return fmt.Errorf("git not installed")
	}
	tmp, err := os.MkdirTemp("", "vid2text-models-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	run := func(args ...string) error {
		cmd := exec.CommandContext(ctx, git, args...)
		cmd.Dir = tmp
		tools.NoWindow(cmd)
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("git %v: %v: %s", args, err, out)
		}
		return nil
	}
	url := "https://github.com/" + repo + ".git"
	if err := run("clone", "--depth", "1", "--filter=blob:none", "--no-checkout", url, "repo"); err != nil {
		return err
	}
	cmd := func(args ...string) error { return run(append([]string{"-C", "repo"}, args...)...) }
	if err := cmd("checkout", "HEAD", "--", file); err != nil {
		return err
	}
	return copyFile(filepath.Join(tmp, "repo", file), dst)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst + ".part")
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Rename(dst+".part", dst)
}
