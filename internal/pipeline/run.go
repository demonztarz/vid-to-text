// Package pipeline runs the stages in a run folder:
//
//	1-frames       usable video frames, track.json (motion, sharpness, pages)
//	2-pages        combined pages (stitched / super-resolved), pages.json
//	3-clean        cropped, whitened, 300 dpi pages
//	4-ocr          hOCR, text and layout JSON per page
//	5-corrections  correction files and proofreading sheets
//	6-rebuilt      typeset page renders, overlays, check.json
//	qa             contact sheets, close-up comparisons, sharpness scores, spot checks
//	output         final PDFs and text
package pipeline

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/video"
	"sync"
	"time"
)

// Stage folder names.
const (
	DirFrames      = "1-frames"
	DirPages       = "2-pages"
	DirClean       = "3-clean"
	DirOCR         = "4-ocr"
	DirCorrections = "5-corrections"
	DirRebuilt     = "6-rebuilt"
	DirQA          = "qa"
	DirOutput      = "output"
)

// Config holds every option of a run; it is saved as run.json.
type Config struct {
	Input  string  `json:"input"`
	Name   string  `json:"name"`
	Jobs   int     `json:"jobs"`
	CPU    string  `json:"cpu,omitempty"`  // light, balanced (default) or full
	Font   string  `json:"font,omitempty"` // rebuilt text: auto (default), serif or sans
	Color  bool    `json:"color"`
	ROI    [4]int  `json:"roi,omitempty"`
	Step   int     `json:"step,omitempty"`
	Blend  float64 `json:"blend_ratio,omitempty"`
	MinGap int     `json:"min_gap,omitempty"`
	PageH  int     `json:"page_height,omitempty"`
	Method string  `json:"method"` // auto, stitch, superres
	Scale  int     `json:"scale"`
	Paper  string  `json:"paper"` // auto, letter, a4
	DPI    int     `json:"dpi"`
	Darken bool    `json:"darken"`
	NoCrop bool    `json:"no_crop,omitempty"`
	Lang   string  `json:"lang"`
	Best   bool    `json:"best"` // use the higher-accuracy model
	PSM    int     `json:"psm,omitempty"`
	Small  bool    `json:"small"` // also write a smaller PDF
	Proof  int     `json:"proof_parts"`
}

// Defaults fills unset options.
func (c *Config) Defaults() {
	if c.Jobs == 0 {
		c.Jobs = 2
	}
	if c.Method == "" {
		c.Method = "auto"
	}
	if c.Scale == 0 {
		c.Scale = 2
	}
	if c.Paper == "" {
		c.Paper = "auto"
	}
	if c.DPI == 0 {
		c.DPI = 300
	}
	if c.Lang == "" {
		c.Lang = "eng"
	}
	if c.Proof == 0 {
		c.Proof = 2
	}
	if c.Name == "" {
		b := filepath.Base(c.Input)
		c.Name = strings.TrimSuffix(b, filepath.Ext(b))
	}
}

// Run is an open run folder.
type Run struct {
	Dir string
	Cfg Config
	log io.Writer
	mu  sync.Mutex
}

// Open opens (or creates) a run folder. When cfg is non-nil it is saved,
// otherwise run.json is read.
func Open(dir string, cfg *Config) (*Run, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	r := &Run{Dir: dir}
	path := filepath.Join(dir, "run.json")
	if cfg != nil {
		cfg.Defaults()
		r.Cfg = *cfg
		b, _ := json.MarshalIndent(cfg, "", " ")
		if err := os.WriteFile(path, b, 0o644); err != nil {
			return nil, err
		}
	} else {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("%s is not a run folder (no run.json): %w", dir, err)
		}
		if err := json.Unmarshal(b, &r.Cfg); err != nil {
			return nil, err
		}
		r.Cfg.Defaults()
	}
	f, err := os.OpenFile(filepath.Join(dir, "log.txt"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	r.log = io.MultiWriter(os.Stderr, f)
	return r, nil
}

// SaveConfig rewrites run.json.
func (r *Run) SaveConfig() error {
	b, _ := json.MarshalIndent(r.Cfg, "", " ")
	return os.WriteFile(filepath.Join(r.Dir, "run.json"), b, 0o644)
}

// Path joins elements under the run folder.
func (r *Run) Path(el ...string) string { return filepath.Join(append([]string{r.Dir}, el...)...) }

// Logf writes a timestamped log line.
func (r *Run) Logf(format string, a ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(r.log, "%s %s\n", time.Now().Format("15:04:05"), fmt.Sprintf(format, a...))
}

// Status is written to status.json so background runs can be followed.
type Status struct {
	Stage   string    `json:"stage"`
	Done    int       `json:"done"`
	Total   int       `json:"total"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	Updated time.Time `json:"updated"`
	State   string    `json:"state"` // running, finished, failed
	Error   string    `json:"error,omitempty"`
}

var started = time.Now()

// SetStatus records progress.
func (r *Run) SetStatus(stage string, done, total int, state, errMsg string) {
	s := Status{Stage: stage, Done: done, Total: total, PID: os.Getpid(), Started: started, Updated: time.Now(), State: state, Error: errMsg}
	b, _ := json.MarshalIndent(s, "", " ")
	os.WriteFile(r.Path("status.json"), b, 0o644)
}

// ReadStatus reads status.json.
func ReadStatus(dir string) (Status, error) {
	var s Status
	b, err := os.ReadFile(filepath.Join(dir, "status.json"))
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// Done reports whether a stage folder has finished (frames, combine,
// clean, ocr, rebuild or the folder names).
func (r *Run) Done(stage string) bool {
	if d, ok := stageAlias[stage]; ok {
		stage = d
	}
	return r.done(stage)
}

var stageAlias = map[string]string{"frames": DirFrames, "combine": DirPages, "pages": DirPages, "clean": DirClean, "ocr": DirOCR, "rebuild": DirRebuilt}

// marker files record finished stages so a run can resume.
func (r *Run) done(stage string) bool {
	_, err := os.Stat(r.Path(stage, ".done"))
	return err == nil
}

func (r *Run) markDone(stage string) error {
	return os.WriteFile(r.Path(stage, ".done"), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
}

// Invalidate removes the done-markers of a stage and all later stages.
func (r *Run) Invalidate(stage string) {
	if d, ok := stageAlias[stage]; ok {
		stage = d
	}
	order := []string{DirFrames, DirPages, DirClean, DirOCR, DirRebuilt}
	hit := false
	for _, s := range order {
		if s == stage {
			hit = true
		}
		if hit {
			os.Remove(r.Path(s, ".done"))
		}
	}
}

// PageFiles lists page-NNNN.png files in a stage folder.
func (r *Run) PageFiles(stage string) ([]string, error) {
	ents, err := os.ReadDir(r.Path(stage))
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range ents {
		n := e.Name()
		if strings.HasPrefix(n, "page-") && strings.HasSuffix(n, ".png") && len(n) == len("page-0000.png") {
			out = append(out, r.Path(stage, n))
		}
	}
	sort.Strings(out)
	return out, nil
}

// PageNumber extracts N from ".../page-NNNN.png".
func PageNumber(path string) int {
	var n int
	fmt.Sscanf(filepath.Base(path), "page-%04d", &n)
	return n
}

// Threads is how many processor threads a run may use: a quarter of the
// computer's for "light", all for "full", half otherwise.
func (c *Config) Threads() int {
	n := runtime.NumCPU()
	switch c.CPU {
	case "light", "low":
		return max(1, n/4)
	case "full", "max":
		return n
	}
	return max(1, n/2)
}

// UseCPU applies the run's processor limit to this program and to the
// helpers it starts (ffmpeg, Tesseract).
func (r *Run) UseCPU() {
	t := r.Cfg.Threads()
	runtime.GOMAXPROCS(t)
	img.Workers = t
	video.Threads = t
	os.Setenv("OMP_THREAD_LIMIT", "1") // Tesseract: one thread per page; pages run side by side
}

// jobs is how many pages are worked on at once.
func (r *Run) jobs() int {
	t := r.Cfg.Threads()
	if r.Cfg.Jobs > 0 {
		return max(1, min(r.Cfg.Jobs, t))
	}
	return t
}
