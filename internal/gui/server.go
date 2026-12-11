// Package gui is vid2text's graphical interface: a small web app built
// into the program, served on this computer only (127.0.0.1) and shown in
// an app window of the system's browser. Nothing is uploaded anywhere.
package gui

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"io/fs"
	"net"
	"net/http"
	neturl "net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/ocr"
	"github.com/demonztarz/vid-to-text/internal/pages"
	"github.com/demonztarz/vid-to-text/internal/pipeline"
	"github.com/demonztarz/vid-to-text/internal/rebuild"
	"github.com/demonztarz/vid-to-text/internal/tools"
)

//go:embed web
var webFS embed.FS

// Options for the app.
type Options struct {
	Version   string
	RunsDir   string // where projects are kept
	Port      int    // 0 = any free port
	NoBrowser bool
	// StartVideo, if set, opens the new-project form for this video.
	StartVideo string
	// IdleExit stops the app when no window has been open for this long
	// and no job is running (0 = never).
	IdleExit time.Duration
}

type job struct {
	run    string
	what   string
	cancel context.CancelFunc
	done   chan struct{}
	err    error
	start  time.Time
}

type server struct {
	opt      Options
	token    string
	mu       sync.Mutex
	jobs     map[string]*job // by run id
	lastPing time.Time
	byeAt    time.Time // when the window said it was closing
	cache    map[string]*modelCache
	syslog   []string // messages from setup and downloads
}

// logSys records a message from a setup or download job.
func (s *server) logSys(f string, a ...any) {
	msg := fmt.Sprintf(f, a...)
	fmt.Println(msg)
	s.mu.Lock()
	s.syslog = append(s.syslog, time.Now().Format("15:04:05 ")+msg)
	if len(s.syslog) > 500 {
		s.syslog = s.syslog[len(s.syslog)-500:]
	}
	s.mu.Unlock()
}

type modelCache struct {
	stamp  string
	models []*rebuild.Model // automatic results, no corrections
	notes  []string
}

// DefaultRunsDir is a "runs" folder next to the program if that is
// writable, otherwise ~/vid2text/runs.
func DefaultRunsDir() string {
	if d := os.Getenv("VID2TEXT_RUNS"); d != "" {
		return d
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Join(filepath.Dir(exe), "runs")
		if os.MkdirAll(d, 0o755) == nil {
			if f, err := os.CreateTemp(d, ".w"); err == nil {
				f.Close()
				os.Remove(f.Name())
				// macOS runs downloaded programs from a read-only copy
				if !strings.Contains(d, "AppTranslocation") {
					return d
				}
			}
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "vid2text", "runs")
}

// Serve starts the app and blocks until it is stopped.
func Serve(ctx context.Context, opt Options) error {
	if opt.RunsDir == "" {
		opt.RunsDir = DefaultRunsDir()
	}
	if err := os.MkdirAll(opt.RunsDir, 0o755); err != nil {
		return err
	}
	// already open? then just show its window
	lock := filepath.Join(opt.RunsDir, ".app.json")
	if !opt.NoBrowser {
		if url, ok := runningInstance(lock); ok {
			if opt.StartVideo != "" {
				url += "#/new/" + neturl.PathEscape(opt.StartVideo)
			}
			return OpenAppWindow(url)
		}
	}
	tb := make([]byte, 16)
	rand.Read(tb)
	s := &server{opt: opt, token: hex.EncodeToString(tb), jobs: map[string]*job{}, lastPing: time.Now(), cache: map[string]*modelCache{}}
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", opt.Port))
	if err != nil {
		return err
	}
	url := fmt.Sprintf("http://%s/?t=%s", ln.Addr().String(), s.token)
	if b, err := json.Marshal(map[string]string{"url": url, "token": s.token}); err == nil {
		os.WriteFile(lock, b, 0o600)
		defer os.Remove(lock)
	}
	if opt.StartVideo != "" {
		url += "#/new/" + neturl.PathEscape(opt.StartVideo)
	}
	mux := http.NewServeMux()
	sub, _ := fs.Sub(webFS, "web")
	static := http.FileServer(http.FS(sub))
	mux.Handle("/", noCache(static))
	mux.HandleFunc("/api/", s.api)
	srv := &http.Server{Handler: s.guard(mux), ReadHeaderTimeout: 10 * time.Second}
	fmt.Printf("vid2text %s is running at:\n  %s\nProjects are kept in %s\nIt stops when the app window is closed (or press Ctrl+C).\n", opt.Version, url, opt.RunsDir)
	if !opt.NoBrowser {
		go func() {
			time.Sleep(300 * time.Millisecond)
			if err := OpenAppWindow(url); err != nil {
				fmt.Println("Could not open a browser window; open the address above yourself.")
			}
		}()
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	if opt.IdleExit > 0 {
		go s.idleWatch(ctx, stop)
	}
	go func() {
		<-ctx.Done()
		sh, c := context.WithTimeout(context.Background(), 3*time.Second)
		defer c()
		srv.Shutdown(sh)
	}()
	err = srv.Serve(ln)
	s.cancelAll()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (s *server) idleWatch(ctx context.Context, stop func()) {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.mu.Lock()
			gone := time.Since(s.lastPing) > s.opt.IdleExit ||
				(s.byeAt.After(s.lastPing) && time.Since(s.byeAt) > 4*time.Second)
			idle := gone && len(s.running()) == 0
			s.mu.Unlock()
			if idle {
				fmt.Println("The app window was closed; stopping.")
				stop()
				return
			}
		}
	}
}

func noCache(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		h.ServeHTTP(w, r)
	})
}

// guard admits only requests carrying the session token (cookie set from
// the address the program opened), so other web pages cannot use the API.
func (s *server) guard(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host != "127.0.0.1" && host != "localhost" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		if t := r.URL.Query().Get("t"); t == s.token {
			http.SetCookie(w, &http.Cookie{Name: "v2t", Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			if r.URL.Path == "/" {
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
		} else if c, err := r.Cookie("v2t"); err != nil || c.Value != s.token {
			http.Error(w, "Open vid2text from the address shown in its window.", http.StatusForbidden)
			return
		}
		// the closing window's beacon cannot set headers; it only asks to quit
		if r.Method != "GET" && r.Header.Get("X-V2T") != "1" && r.URL.Path != "/api/bye" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// runningInstance returns the address of an app that is already running
// for the same projects folder.
func runningInstance(lock string) (string, bool) {
	b, err := os.ReadFile(lock)
	if err != nil {
		return "", false
	}
	var li struct{ URL, Token string }
	if json.Unmarshal(b, &li) != nil || li.URL == "" {
		return "", false
	}
	base := strings.SplitN(li.URL, "/?", 2)[0]
	req, _ := http.NewRequest("GET", base+"/api/ping", nil)
	req.AddCookie(&http.Cookie{Name: "v2t", Value: li.Token})
	c := http.Client{Timeout: 2 * time.Second}
	resp, err := c.Do(req)
	if err != nil {
		return "", false
	}
	resp.Body.Close()
	return li.URL, resp.StatusCode == 200
}

// ---------- helpers ----------

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

var reSafe = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)

func safeName(s string) string {
	s = strings.TrimSpace(reSafe.ReplaceAllString(s, "_"))
	s = strings.Trim(s, ". ")
	if s == "" {
		s = "project"
	}
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}

func (s *server) runDir(id string) (string, error) {
	if id == "" || id != safeName(id) || strings.HasPrefix(id, "_") {
		return "", fmt.Errorf("bad project id")
	}
	d := filepath.Join(s.opt.RunsDir, id)
	if _, err := os.Stat(filepath.Join(d, "run.json")); err != nil {
		return "", fmt.Errorf("no project %q", id)
	}
	return d, nil
}

func (s *server) running() []string {
	var ids []string
	for id, j := range s.jobs {
		select {
		case <-j.done:
		default:
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *server) cancelAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.jobs {
		j.cancel()
	}
}

// ---------- API ----------

func (s *server) api(w http.ResponseWriter, r *http.Request) {
	p := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/"), "/"), "/")
	switch {
	case p[0] == "ping":
		s.mu.Lock()
		s.lastPing = time.Now()
		s.mu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	case p[0] == "bye":
		s.mu.Lock()
		s.byeAt = time.Now()
		s.mu.Unlock()
		w.WriteHeader(204)
	case p[0] == "info":
		s.info(w)
	case p[0] == "pick-video":
		path, err := PickFile()
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	case p[0] == "upload" && r.Method == "POST":
		s.upload(w, r)
	case p[0] == "models" && r.Method == "POST":
		s.downloadModel(w)
	case p[0] == "setup" && r.Method == "POST":
		s.startJob(w, "_setup", "set up helpers", func(ctx context.Context) error {
			err := SetupHelpers(ctx, s.logSys)
			if err != nil {
				s.logSys("Setup stopped: %v", err)
			}
			return err
		})
	case p[0] == "syslog":
		s.mu.Lock()
		lines := append([]string(nil), s.syslog...)
		s.mu.Unlock()
		writeJSON(w, lines)
	case p[0] == "runs" && len(p) == 1 && r.Method == "GET":
		s.listRuns(w)
	case p[0] == "runs" && len(p) == 1 && r.Method == "POST":
		s.createRun(w, r)
	case p[0] == "runs" && len(p) >= 2:
		dir, err := s.runDir(p[1])
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		s.runAPI(w, r, p[1], dir, p[2:])
	default:
		writeErr(w, 404, fmt.Errorf("unknown request"))
	}
}

func (s *server) info(w http.ResponseWriter) {
	type toolInfo struct {
		Name, Path, Why string
		Required, Found bool
	}
	var ts []toolInfo
	for _, t := range []struct {
		name, why string
		req       bool
	}{
		{"ffmpeg", "reads the video", true}, {"ffprobe", "reads video details", true},
		{"tesseract", "reads the text", true}, {"pdftoppm", "optional: PDF previews in the checks", false},
	} {
		p, err := tools.Find(t.name)
		ts = append(ts, toolInfo{Name: t.name, Path: p, Why: t.why, Required: t.req, Found: err == nil})
	}
	s.mu.Lock()
	jobs := s.running()
	s.mu.Unlock()
	writeJSON(w, map[string]any{
		"version": s.opt.Version, "runs_dir": s.opt.RunsDir, "tools": ts,
		"best_model": ocr.BestAvailable("eng"), "model_dir": ocr.ModelDir(),
		"os": runtime.GOOS, "running": jobs, "cpus": runtime.NumCPU(),
	})
}

func (s *server) upload(w http.ResponseWriter, r *http.Request) {
	name := safeName(r.URL.Query().Get("name"))
	dir := filepath.Join(s.opt.RunsDir, "_uploads")
	os.MkdirAll(dir, 0o755)
	dst := filepath.Join(dir, name)
	f, err := os.Create(dst)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	_, err = io.Copy(f, r.Body)
	f.Close()
	if err != nil {
		os.Remove(dst)
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]string{"path": dst})
}

func (s *server) downloadModel(w http.ResponseWriter) {
	s.startJob(w, "_models", "download model", func(ctx context.Context) error {
		s.logSys("Downloading the higher-accuracy English model...")
		_, err := ocr.Download(ctx, "best", "eng", s.logSys)
		if err != nil {
			s.logSys("Download failed: %v", err)
		} else {
			s.logSys("Model ready.")
		}
		return err
	})
}

type runSummary struct {
	ID       string          `json:"id"`
	Name     string          `json:"name"`
	Input    string          `json:"input"`
	Status   pipeline.Status `json:"status"`
	Running  bool            `json:"running"`
	Pages    int             `json:"pages"`
	Modified time.Time       `json:"modified"`
	Thumb    string          `json:"thumb,omitempty"`
	Outputs  []string        `json:"outputs"`
}

func (s *server) summary(id, dir string) runSummary {
	sum := runSummary{ID: id, Name: id}
	if r, err := pipeline.Open(dir, nil); err == nil {
		sum.Input = r.Cfg.Input
		sum.Name = r.Cfg.Name
		if files, err := r.PageFiles(pipeline.DirClean); err == nil {
			sum.Pages = len(files)
			if len(files) > 0 {
				sum.Thumb = filepath.ToSlash(filepath.Join(pipeline.DirClean, filepath.Base(files[0])))
			}
		}
		if ents, err := os.ReadDir(r.Path(pipeline.DirOutput)); err == nil {
			for _, e := range ents {
				sum.Outputs = append(sum.Outputs, e.Name())
			}
		}
	}
	sum.Status, _ = pipeline.ReadStatus(dir)
	if st, err := os.Stat(filepath.Join(dir, "log.txt")); err == nil {
		sum.Modified = st.ModTime()
	}
	s.mu.Lock()
	if j, ok := s.jobs[id]; ok {
		select {
		case <-j.done:
		default:
			sum.Running = true
		}
	}
	s.mu.Unlock()
	if !sum.Running && sum.Status.State == "running" {
		sum.Status.State = "stopped"
	}
	return sum
}

func (s *server) listRuns(w http.ResponseWriter) {
	ents, _ := os.ReadDir(s.opt.RunsDir)
	var out []runSummary
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), "_") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		dir := filepath.Join(s.opt.RunsDir, e.Name())
		if _, err := os.Stat(filepath.Join(dir, "run.json")); err != nil {
			continue
		}
		out = append(out, s.summary(e.Name(), dir))
	}
	sort.Slice(out, func(a, b int) bool { return out[a].Modified.After(out[b].Modified) })
	writeJSON(w, out)
}

type newRun struct {
	Input  string `json:"input"`
	Name   string `json:"name"`
	Paper  string `json:"paper"`
	Color  bool   `json:"color"`
	Best   bool   `json:"best"`
	Small  bool   `json:"small"`
	Method string `json:"method"`
	Darken bool   `json:"darken"`
	Lang   string `json:"lang"`
	Step   int    `json:"step"`
}

func (s *server) createRun(w http.ResponseWriter, r *http.Request) {
	var nr newRun
	if err := json.NewDecoder(r.Body).Decode(&nr); err != nil {
		writeErr(w, 400, err)
		return
	}
	if st, err := os.Stat(nr.Input); err != nil {
		writeErr(w, 400, fmt.Errorf("cannot open the video: %v", err))
		return
	} else if st.IsDir() {
		// a folder of frame images is allowed
	}
	if nr.Name == "" {
		b := filepath.Base(nr.Input)
		nr.Name = strings.TrimSuffix(b, filepath.Ext(b))
	}
	id := safeName(nr.Name)
	base := id
	for i := 2; ; i++ {
		if _, err := os.Stat(filepath.Join(s.opt.RunsDir, id)); os.IsNotExist(err) {
			break
		}
		id = fmt.Sprintf("%s (%d)", base, i)
	}
	cfg := &pipeline.Config{
		Input: nr.Input, Name: id, Paper: nr.Paper, Color: nr.Color, Best: nr.Best, Small: nr.Small,
		Method: nr.Method, Darken: nr.Darken, Lang: nr.Lang, Step: nr.Step,
		Jobs: max(1, runtime.NumCPU()/2), Blend: 0.8,
	}
	if _, err := pipeline.Open(filepath.Join(s.opt.RunsDir, id), cfg); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.startStage(w, id, "all")
}

// startStage runs a pipeline action in the background.
// what: all | from:<stage> | <stage>
func (s *server) startStage(w http.ResponseWriter, id, what string) {
	dir := filepath.Join(s.opt.RunsDir, id)
	s.startJob(w, id, what, func(ctx context.Context) error {
		r, err := pipeline.Open(dir, nil)
		if err != nil {
			return err
		}
		img.Workers = max(2, runtime.NumCPU()/max(1, r.Cfg.Jobs))
		var run func() error
		switch {
		case what == "all":
			run = func() error { return r.All(ctx, "") }
		case strings.HasPrefix(what, "from:"):
			run = func() error { return r.All(ctx, strings.TrimPrefix(what, "from:")) }
		default:
			steps := map[string]func(context.Context) error{
				"pdf": r.SearchablePDF, "proof": r.Proof, "rebuild": r.Rebuild, "qa": r.QA,
			}
			f, ok := steps[what]
			if !ok {
				return fmt.Errorf("unknown action %q", what)
			}
			run = func() error {
				if err := f(ctx); err != nil {
					return err
				}
				if what == "rebuild" {
					return r.QA(ctx)
				}
				return nil
			}
		}
		err = run()
		if err != nil {
			msg := err.Error()
			if ctx.Err() != nil {
				msg = "cancelled"
			}
			r.SetStatus(what, 0, 0, "failed", msg)
			r.Logf("stopped: %s", msg)
		} else {
			r.SetStatus(what, 1, 1, "finished", "")
		}
		s.mu.Lock()
		delete(s.cache, id)
		s.mu.Unlock()
		return err
	})
}

func (s *server) startJob(w http.ResponseWriter, id, what string, f func(ctx context.Context) error) {
	s.mu.Lock()
	if run := s.running(); len(run) > 0 {
		s.mu.Unlock()
		writeErr(w, 409, fmt.Errorf("another job is running (%s); wait for it or cancel it first", strings.Join(run, ", ")))
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{run: id, what: what, cancel: cancel, done: make(chan struct{}), start: time.Now()}
	s.jobs[id] = j
	s.mu.Unlock()
	go func() {
		defer close(j.done)
		defer func() {
			if p := recover(); p != nil {
				j.err = fmt.Errorf("internal error: %v", p)
				fmt.Println(j.err)
			}
		}()
		j.err = f(ctx)
	}()
	writeJSON(w, map[string]string{"id": id, "started": what})
}

func (s *server) runAPI(w http.ResponseWriter, r *http.Request, id, dir string, rest []string) {
	action := ""
	if len(rest) > 0 {
		action = rest[0]
	}
	switch {
	case action == "" && r.Method == "GET":
		s.runDetail(w, id, dir)
	case action == "" && r.Method == "DELETE":
		s.mu.Lock()
		running := false
		if j, ok := s.jobs[id]; ok {
			select {
			case <-j.done:
			default:
				running = true
			}
		}
		s.mu.Unlock()
		if running {
			writeErr(w, 409, fmt.Errorf("stop the project's job first"))
			return
		}
		if err := os.RemoveAll(dir); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	case action == "start" && r.Method == "POST":
		var body struct{ What string }
		json.NewDecoder(r.Body).Decode(&body)
		if body.What == "" {
			body.What = "all"
		}
		s.startStage(w, id, body.What)
	case action == "cancel" && r.Method == "POST":
		s.mu.Lock()
		if j, ok := s.jobs[id]; ok {
			j.cancel()
		}
		s.mu.Unlock()
		writeJSON(w, map[string]bool{"ok": true})
	case action == "settings" && r.Method == "POST":
		s.saveSettings(w, r, dir)
	case action == "log":
		b, _ := os.ReadFile(filepath.Join(dir, "log.txt"))
		if len(b) > 200000 {
			b = b[len(b)-200000:]
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write(b)
	case action == "open" && r.Method == "POST":
		sub := r.URL.Query().Get("sub")
		target := dir
		if sub == "output" {
			target = filepath.Join(dir, pipeline.DirOutput)
		}
		if err := OpenPath(target); err != nil {
			writeErr(w, 500, err)
			return
		}
		writeJSON(w, map[string]bool{"ok": true})
	case action == "file" || action == "thumb":
		rel := filepath.FromSlash(strings.Join(rest[1:], "/"))
		full := filepath.Join(dir, rel)
		if !strings.HasPrefix(full, filepath.Clean(dir)+string(os.PathSeparator)) {
			writeErr(w, 403, fmt.Errorf("bad path"))
			return
		}
		if action == "thumb" {
			s.thumb(w, r, dir, full)
			return
		}
		if strings.HasSuffix(strings.ToLower(full), ".pdf") && r.URL.Query().Get("download") == "1" {
			w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(full)))
		}
		http.ServeFile(w, r, full)
	case action == "page" && len(rest) == 2:
		n, err := strconv.Atoi(rest[1])
		if err != nil {
			writeErr(w, 400, err)
			return
		}
		if r.Method == "POST" {
			s.savePage(w, r, id, dir, n)
		} else {
			s.pageModel(w, id, dir, n)
		}
	default:
		writeErr(w, 404, fmt.Errorf("unknown request"))
	}
}

var stageList = []struct{ Key, Label, Dir string }{
	{"frames", "Read video", pipeline.DirFrames},
	{"combine", "Build pages", pipeline.DirPages},
	{"clean", "Clean up", pipeline.DirClean},
	{"ocr", "Read text", pipeline.DirOCR},
	{"pdf", "Searchable PDF", ""},
	{"proof", "Proof sheets", ""},
	{"rebuild", "Rebuild pages", pipeline.DirRebuilt},
	{"qa", "Quality checks", ""},
}

func (s *server) runDetail(w http.ResponseWriter, id, dir string) {
	r, err := pipeline.Open(dir, nil)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	sum := s.summary(id, dir)
	type stage struct {
		Key, Label string
		Done       bool
	}
	var st []stage
	for _, x := range stageList {
		done := false
		switch x.Key {
		case "pdf":
			_, err := os.Stat(r.Path(pipeline.DirOutput, r.Cfg.Name+".pdf"))
			done = err == nil
		case "proof":
			_, err := os.Stat(r.Path(pipeline.DirCorrections, "proof"))
			done = err == nil
		case "qa":
			_, err := os.Stat(r.Path(pipeline.DirQA, "sharpness.csv"))
			done = err == nil
		default:
			done = r.Done(x.Key)
		}
		st = append(st, stage{x.Key, x.Label, done})
	}
	type pageInfo struct {
		N         int      `json:"n"`
		Clean     string   `json:"clean,omitempty"`
		Combined  string   `json:"combined,omitempty"`
		Rebuilt   string   `json:"rebuilt,omitempty"`
		Overlay   string   `json:"overlay,omitempty"`
		Closeup   string   `json:"closeup,omitempty"`
		Score     *float64 `json:"score,omitempty"`
		Method    string   `json:"method,omitempty"`
		Corrected bool     `json:"corrected"`
	}
	var pagesOut []pageInfo
	scores := map[int]float64{}
	if b, err := os.ReadFile(r.Path(pipeline.DirRebuilt, "check.json")); err == nil {
		var cs []pipeline.CheckResult
		json.Unmarshal(b, &cs)
		for _, c := range cs {
			scores[c.Page] = c.Score
		}
	}
	methods := map[int]string{}
	if rs, err := pages.LoadResults(r.Path(pipeline.DirPages)); err == nil {
		for _, p := range rs {
			methods[p.N] = p.Method
		}
	}
	rel := func(parts ...string) string {
		p := filepath.Join(parts...)
		if _, err := os.Stat(r.Path(p)); err != nil {
			return ""
		}
		return filepath.ToSlash(p)
	}
	files, _ := r.PageFiles(pipeline.DirClean)
	if len(files) == 0 {
		files, _ = r.PageFiles(pipeline.DirPages)
	}
	for _, f := range files {
		n := pipeline.PageNumber(f)
		name := fmt.Sprintf("page-%04d", n)
		pi := pageInfo{N: n,
			Clean: rel(pipeline.DirClean, name+".png"), Combined: rel(pipeline.DirPages, name+".png"),
			Rebuilt: rel(pipeline.DirRebuilt, name+".png"), Overlay: rel(pipeline.DirRebuilt, name+"-overlay.png"),
			Closeup: rel(pipeline.DirQA, fmt.Sprintf("closeup-%04d.png", n)), Method: methods[n]}
		if sc, ok := scores[n]; ok {
			pi.Score = &sc
		}
		if cf, err := rebuild.ReadCorrectionFile(r.CorrectionPath(n)); err == nil {
			cmds, _ := rebuild.ParseCorrections(r.CorrectionPath(n))
			pi.Corrected = len(cmds) > 0 || len(cf.App) > 0
		}
		pagesOut = append(pagesOut, pi)
	}
	var qa []string
	if ents, err := os.ReadDir(r.Path(pipeline.DirQA)); err == nil {
		for _, e := range ents {
			qa = append(qa, e.Name())
		}
	}
	sharp, _ := os.ReadFile(r.Path(pipeline.DirQA, "sharpness.csv"))
	writeJSON(w, map[string]any{
		"summary": sum, "config": r.Cfg, "stages": st, "pages": pagesOut, "qa": qa,
		"sharpness": string(sharp), "dir": dir,
	})
}

func (s *server) saveSettings(w http.ResponseWriter, req *http.Request, dir string) {
	r, err := pipeline.Open(dir, nil)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var c pipeline.Config
	if err := json.NewDecoder(req.Body).Decode(&c); err != nil {
		writeErr(w, 400, err)
		return
	}
	// only user-facing options may change; input and name stay
	r.Cfg.Paper, r.Cfg.Color, r.Cfg.Best, r.Cfg.Small = c.Paper, c.Color, c.Best, c.Small
	r.Cfg.Method, r.Cfg.Darken, r.Cfg.Lang, r.Cfg.Step = c.Method, c.Darken, c.Lang, c.Step
	r.Cfg.MinGap, r.Cfg.PageH, r.Cfg.NoCrop, r.Cfg.ROI = c.MinGap, c.PageH, c.NoCrop, c.ROI
	if err := r.SaveConfig(); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, r.Cfg)
}

// thumb serves a cached JPEG preview of an image at width w.
func (s *server) thumb(w http.ResponseWriter, r *http.Request, dir, full string) {
	width, _ := strconv.Atoi(r.URL.Query().Get("w"))
	if width <= 0 || width > 3000 {
		width = 400
	}
	st, err := os.Stat(full)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	relp, _ := filepath.Rel(dir, full)
	key := fmt.Sprintf("%s-%d-%d.jpg", strings.NewReplacer(string(os.PathSeparator), "_", "/", "_").Replace(relp), width, st.ModTime().Unix())
	cache := filepath.Join(dir, ".thumbs", key)
	if _, err := os.Stat(cache); err != nil {
		m, err := img.Load(full)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		if m.W > width {
			m = m.Resize(width, max(1, m.H*width/m.W))
		}
		os.MkdirAll(filepath.Dir(cache), 0o755)
		f, err := os.Create(cache + ".tmp")
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		jpeg.Encode(f, m.ToImage(), &jpeg.Options{Quality: 85})
		f.Close()
		os.Rename(cache+".tmp", cache)
	}
	w.Header().Set("Cache-Control", "max-age=3600")
	http.ServeFile(w, r, cache)
}

// models returns the cached automatic models of a run, rebuilding them
// when the recognition results change.
func (s *server) models(id, dir string) ([]*rebuild.Model, error) {
	r, err := pipeline.Open(dir, nil)
	if err != nil {
		return nil, err
	}
	stamp := ""
	if st, err := os.Stat(r.Path(pipeline.DirOCR, ".done")); err == nil {
		stamp = st.ModTime().String()
	}
	s.mu.Lock()
	c := s.cache[id]
	s.mu.Unlock()
	if c != nil && c.stamp == stamp {
		return c.models, nil
	}
	ms, notes, err := r.AutoModels()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.cache[id] = &modelCache{stamp: stamp, models: ms, notes: notes}
	s.mu.Unlock()
	return ms, nil
}

type lineOut struct {
	rebuild.LineState
	Box  [4]int  `json:"box"`
	Conf float64 `json:"conf"`
	Note string  `json:"note,omitempty"`
	Auto string  `json:"auto_text"` // text before corrections
}

func (s *server) pageModel(w http.ResponseWriter, id, dir string, n int) {
	ms, err := s.models(id, dir)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var auto *rebuild.Model
	for _, m := range ms {
		if m.N == n {
			auto = m
		}
	}
	if auto == nil {
		writeErr(w, 404, fmt.Errorf("page %d has no recognised text yet", n))
		return
	}
	r, _ := pipeline.Open(dir, nil)
	m := auto.Clone()
	problems, err := r.ApplyCorrections(m)
	if err != nil {
		problems = append(problems, err.Error())
	}
	cf, _ := rebuild.ReadCorrectionFile(r.CorrectionPath(n))
	var lines []lineOut
	for _, l := range m.Lines {
		at := ""
		if a := auto.Find(l.ID); a != nil {
			at = a.Text
		}
		lines = append(lines, lineOut{
			LineState: rebuild.LineState{ID: l.ID, Text: l.Text, Style: l.Style, Deleted: l.Deleted, Image: l.AsImage,
				Bold: l.Bold, Italic: l.Italic, DropCap: l.DropCap},
			Box: l.Box, Conf: l.Conf, Note: l.Note, Auto: at,
		})
	}
	sort.SliceStable(lines, func(a, b int) bool {
		if lines[a].Box[1]/20 != lines[b].Box[1]/20 {
			return lines[a].Box[1] < lines[b].Box[1]
		}
		return lines[a].Box[0] < lines[b].Box[0]
	})
	var structural []string
	for _, l := range cf.App {
		if rebuild.IsStructural(l) {
			structural = append(structural, l)
		}
	}
	manual := 0
	if cmds, err := rebuild.ParseLines(nonEmptyCommands(cf.Manual)); err == nil {
		manual = len(cmds)
	}
	writeJSON(w, map[string]any{
		"n": n, "w": m.W, "h": m.H, "image": filepath.ToSlash(filepath.Join(pipeline.DirClean, fmt.Sprintf("page-%04d.png", n))),
		"lines": lines, "figures": m.Figures, "structural": structural, "manual_commands": manual,
		"problems": problems,
	})
}

func nonEmptyCommands(text string) []string {
	var out []string
	for _, l := range strings.Split(text, "\n") {
		t := strings.TrimSpace(l)
		if t != "" && !strings.HasPrefix(t, "#") {
			out = append(out, t)
		}
	}
	return out
}

// savePage turns the editor's state into the app block of the page's
// correction file.
func (s *server) savePage(w http.ResponseWriter, req *http.Request, id, dir string, n int) {
	var body struct {
		Structural []string            `json:"structural"`
		Lines      []rebuild.LineState `json:"lines"`
	}
	if err := json.NewDecoder(req.Body).Decode(&body); err != nil {
		writeErr(w, 400, err)
		return
	}
	ms, err := s.models(id, dir)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var auto *rebuild.Model
	for _, m := range ms {
		if m.N == n {
			auto = m
		}
	}
	if auto == nil {
		writeErr(w, 404, fmt.Errorf("no page %d", n))
		return
	}
	r, _ := pipeline.Open(dir, nil)
	path := r.CorrectionPath(n)
	cf, err := rebuild.ReadCorrectionFile(path)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	base := auto.Clone()
	manual, err := rebuild.ParseLines(nonEmptyCommands(cf.Manual))
	if err != nil {
		writeErr(w, 400, fmt.Errorf("the correction file has an error: %v", err))
		return
	}
	base.Apply(manual)
	structCmds, err := rebuild.ParseLines(body.Structural)
	if err != nil {
		writeErr(w, 400, err)
		return
	}
	base.Apply(structCmds)
	cf.App = append(append([]string(nil), body.Structural...), rebuild.DiffCommands(base, body.Lines)...)
	if err := cf.Write(path); err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, map[string]any{"ok": true, "commands": cf.App})
}
