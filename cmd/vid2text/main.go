// Command vid2text turns a screen recording of someone scrolling through a
// document into clean page images, a searchable PDF and a rebuilt,
// typeset PDF.
package main

import (
	"context"
	"flag"
	"fmt"
	"github.com/demonztarz/vid-to-text/internal/gui"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/demonztarz/vid-to-text/internal/ocr"
	"github.com/demonztarz/vid-to-text/internal/pipeline"
	"github.com/demonztarz/vid-to-text/internal/tools"
)

var version = "dev"

const usage = `vid2text %s - pages, searchable PDF and typeset rebuild from a scrolling video

Usage:
  vid2text                               open the app window (same as double-clicking)
  vid2text <video>                       open the app with a new project for this video
  vid2text app [-port N] [-no-browser] [-runs folder] [-stay]
  vid2text run <video> [options]        run every stage (resumes where it stopped)
  vid2text <stage> -run <folder>        run one stage again in an existing run folder
  vid2text status -run <folder>         show progress of a (background) run
  vid2text models [-set best|fast|std] [-lang eng]   download Tesseract models
  vid2text doctor                        check that ffmpeg and tesseract are found
  vid2text version

Stages, in order:
  frames    measure scrolling, drop blended frames, find pages     -> 1-frames
  combine   stitch and super-resolve each page                      -> 2-pages
  clean     crop to the paper, whiten, 300 dpi Letter/A4, darken    -> 3-clean
  ocr       text recognition with line and word positions          -> 4-ocr
  pdf       searchable PDF (and -small.pdf with -small)            -> output
  proof     proofreading sheets (with corrections applied)          -> 5-corrections/proof
  rebuild   typeset pages from text + corrections, overlay check   -> 6-rebuilt, output
  qa        contact sheets, close-ups, sharpness, PDF spot checks   -> qa

Options for run (also accepted by the stage commands, and saved in run.json):
`

func main() {
	lowerPriority()
	attachConsole(len(os.Args) >= 2 && commands[os.Args[1]] && os.Args[1] != "app" && os.Args[1] != "gui")
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if len(os.Args) < 2 {
		// double-clicked: open the app window
		exitOn(cmdApp(ctx, nil, ""))
		return
	}
	cmd := os.Args[1]
	args := os.Args[2:]
	if _, known := commands[cmd]; !known && !strings.HasPrefix(cmd, "-") {
		if _, err := os.Stat(cmd); err == nil {
			// a video was dropped onto the program
			exitOn(cmdApp(ctx, nil, cmd))
			return
		}
	}
	var err error
	switch cmd {
	case "app", "gui":
		err = cmdApp(ctx, args, "")
	case "run":
		err = cmdRun(ctx, args)
	case "frames", "combine", "clean", "ocr", "pdf", "proof", "rebuild", "qa":
		err = cmdStage(ctx, cmd, args)
	case "status":
		err = cmdStatus(args)
	case "models":
		err = cmdModels(ctx, args)
	case "doctor":
		err = cmdDoctor()
	case "version", "-version", "--version":
		fmt.Println("vid2text", version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version)
		newFlags("run").PrintDefaults()
	default:
		err = fmt.Errorf("unknown command %q (try 'vid2text help')", cmd)
	}
	exitOn(err)
}

var commands = map[string]bool{"app": true, "gui": true, "run": true, "frames": true, "combine": true, "clean": true,
	"ocr": true, "pdf": true, "proof": true, "rebuild": true, "qa": true, "status": true, "models": true,
	"doctor": true, "version": true, "help": true}

func exitOn(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		showError("vid2text could not continue:\n\n" + err.Error())
		pauseIfOwnConsole()
		os.Exit(1)
	}
}

// cmdApp opens the graphical app. video, if set, starts a new project.
func cmdApp(ctx context.Context, args []string, video string) error {
	fs := flag.NewFlagSet("app", flag.ExitOnError)
	port := fs.Int("port", 0, "port to listen on (0 = any free port)")
	noBrowser := fs.Bool("no-browser", false, "do not open a window; print the address instead")
	runs := fs.String("runs", "", "folder for projects (default: runs next to the program, or ~/vid2text/runs)")
	stay := fs.Bool("stay", false, "keep running after the app window is closed")
	fs.Parse(args)
	if video == "" && fs.NArg() > 0 {
		video = fs.Arg(0)
	}
	if video != "" {
		if abs, err := filepath.Abs(video); err == nil {
			video = abs
		}
	}
	opt := gui.Options{Version: version, RunsDir: *runs, Port: *port, NoBrowser: *noBrowser, StartVideo: video}
	if !*stay && !*noBrowser {
		opt.IdleExit = 3 * time.Minute
	}
	return gui.Serve(ctx, opt)
}

type flags struct {
	*flag.FlagSet
	out, run, from, roi                      *string
	method, paper, lang, cpu, font           *string
	jobs, step, scale, dpi, psm, minGap, pgH *int
	proof                                    *int
	blend                                    *float64
	color, darken, noDarken, best, small     *bool
	noCrop, background                       *bool
}

func newFlags(name string) *flags {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	f := &flags{FlagSet: fs}
	f.out = fs.String("o", "", "run folder (default runs/<video name>)")
	f.run = fs.String("run", "", "existing run folder (stage commands)")
	f.from = fs.String("from", "", "redo this stage and everything after it (frames, combine, clean, ocr)")
	f.roi = fs.String("roi", "", "scrolling area in the video as x,y,w,h (default: detect)")
	f.method = fs.String("method", "auto", "page combining: auto, stitch or superres")
	f.paper = fs.String("paper", "auto", "output paper: auto, letter or a4")
	f.lang = fs.String("lang", "eng", "Tesseract language(s), e.g. eng or eng+fra")
	f.jobs = fs.Int("jobs", 0, "pages processed in parallel (default: set by -cpu)")
	f.font = fs.String("font", "auto", "typeface of the rebuilt pages: auto, serif (Times-like) or sans (Arial-like)")
	f.cpu = fs.String("cpu", "balanced", "processor use: light (a quarter), balanced (half) or full")
	f.step = fs.Int("step", 1, "use every Nth video frame (faster, less detail)")
	f.scale = fs.Int("scale", 2, "super-resolution factor")
	f.dpi = fs.Int("dpi", 300, "output resolution")
	f.psm = fs.Int("psm", 0, "Tesseract page segmentation mode (0 = Tesseract default)")
	f.minGap = fs.Int("min-gap", 0, "minimum dark gap between pages in video pixels (default 6)")
	f.pgH = fs.Int("page-height", 0, "cut the strip every N video pixels when pages have no gaps")
	f.proof = fs.Int("proof-parts", 2, "proofreading sheets per page")
	f.blend = fs.Float64("blend", 0.8, "frames sharper than this fraction of their neighbours are kept")
	f.color = fs.Bool("color", false, "keep colour (default: grayscale)")
	f.darken = fs.Bool("darken", true, "darken faint text lines to match the rest")
	f.best = fs.Bool("best", false, "use Tesseract's higher-accuracy English model (downloaded once)")
	f.small = fs.Bool("small", false, "also write a smaller PDF")
	f.noCrop = fs.Bool("no-crop", false, "do not crop to the paper edges")
	f.background = fs.Bool("background", false, "run in the background; follow with 'vid2text status'")
	return f
}

func parseROI(s string) ([4]int, error) {
	var r [4]int
	if s == "" {
		return r, nil
	}
	parts := strings.Split(s, ",")
	if len(parts) != 4 {
		return r, fmt.Errorf("-roi wants x,y,w,h")
	}
	for i, p := range parts {
		v, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return r, fmt.Errorf("-roi: %v", err)
		}
		r[i] = v
	}
	return r, nil
}

// splitArgs lets the video path come before or after the options.
func splitArgs(args []string) (pos []string, opts []string) {
	boolFlags := map[string]bool{"color": true, "darken": true, "best": true, "small": true, "no-crop": true, "background": true}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if strings.HasPrefix(a, "-") && a != "-" {
			opts = append(opts, a)
			name := strings.TrimLeft(a, "-")
			if !strings.Contains(name, "=") && !boolFlags[name] && i+1 < len(args) {
				opts = append(opts, args[i+1])
				i++
			}
			continue
		}
		pos = append(pos, a)
	}
	return
}

func (f *flags) config(input string) (*pipeline.Config, error) {
	roi, err := parseROI(*f.roi)
	if err != nil {
		return nil, err
	}
	return &pipeline.Config{
		Input: input, Jobs: *f.jobs, CPU: *f.cpu, Font: *f.font, Color: *f.color, ROI: roi, Step: *f.step, Blend: *f.blend,
		MinGap: *f.minGap, PageH: *f.pgH, Method: *f.method, Scale: *f.scale, Paper: *f.paper,
		DPI: *f.dpi, Darken: *f.darken, NoCrop: *f.noCrop, Lang: *f.lang, Best: *f.best,
		PSM: *f.psm, Small: *f.small, Proof: *f.proof,
	}, nil
}

func cmdRun(ctx context.Context, args []string) error {
	pos, opts := splitArgs(args)
	f := newFlags("run")
	f.Parse(opts)
	if len(pos) != 1 {
		return fmt.Errorf("run needs exactly one video file (or folder of frame images)")
	}
	input, _ := filepath.Abs(pos[0])
	if _, err := os.Stat(input); err != nil {
		return err
	}
	dir := *f.out
	if dir == "" {
		b := filepath.Base(input)
		dir = filepath.Join("runs", strings.TrimSuffix(b, filepath.Ext(b)))
	}
	if *f.background {
		return background(dir, args)
	}
	if err := checkTools(true); err != nil {
		return err
	}
	cfg, err := f.config(input)
	if err != nil {
		return err
	}
	// keep options of an existing run unless new ones were given
	r, err := pipeline.Open(dir, cfg)
	if err != nil {
		return err
	}
	r.UseCPU()
	return r.All(ctx, *f.from)
}

func cmdStage(ctx context.Context, stage string, args []string) error {
	f := newFlags(stage)
	f.Parse(args)
	dir := *f.run
	if dir == "" && f.NArg() > 0 {
		dir = f.Arg(0)
	}
	if dir == "" {
		return fmt.Errorf("%s needs -run <folder>", stage)
	}
	r, err := pipeline.Open(dir, nil)
	if err != nil {
		return err
	}
	// options given on the command line override the saved ones
	set := map[string]bool{}
	f.Visit(func(fl *flag.Flag) { set[fl.Name] = true })
	c := &r.Cfg
	if set["jobs"] {
		c.Jobs = *f.jobs
	}
	if set["cpu"] {
		c.CPU = *f.cpu
	}
	if set["font"] {
		c.Font = *f.font
	}
	if set["method"] {
		c.Method = *f.method
	}
	if set["paper"] {
		c.Paper = *f.paper
	}
	if set["lang"] {
		c.Lang = *f.lang
	}
	if set["best"] {
		c.Best = *f.best
	}
	if set["small"] {
		c.Small = *f.small
	}
	if set["darken"] {
		c.Darken = *f.darken
	}
	if set["dpi"] {
		c.DPI = *f.dpi
	}
	if set["psm"] {
		c.PSM = *f.psm
	}
	if set["scale"] {
		c.Scale = *f.scale
	}
	if set["no-crop"] {
		c.NoCrop = *f.noCrop
	}
	if set["proof-parts"] {
		c.Proof = *f.proof
	}
	if set["min-gap"] {
		c.MinGap = *f.minGap
	}
	if set["page-height"] {
		c.PageH = *f.pgH
	}
	if set["blend"] {
		c.Blend = *f.blend
	}
	if set["roi"] {
		if c.ROI, err = parseROI(*f.roi); err != nil {
			return err
		}
	}
	r.SaveConfig()
	if *f.background {
		return background(dir, append([]string{stage}, args...))
	}
	r.UseCPU()
	steps := map[string]func(context.Context) error{
		"frames": r.Frames, "combine": r.Combine, "clean": r.Clean, "ocr": r.OCR,
		"pdf": r.SearchablePDF, "proof": r.Proof, "rebuild": r.Rebuild, "qa": r.QA,
	}
	switch stage {
	case "frames", "combine":
		if err := checkTools(stage == "frames"); err != nil {
			return err
		}
	case "ocr":
		if _, err := tools.Find("tesseract"); err != nil {
			return err
		}
	}
	// the later stages are now out of date: a following "run" redoes them
	r.Invalidate(stage)
	if err := steps[stage](ctx); err != nil {
		r.SetStatus(stage, 0, 0, "failed", err.Error())
		return err
	}
	r.SetStatus(stage, 1, 1, "finished", "")
	return nil
}

func cmdStatus(args []string) error {
	fs := flag.NewFlagSet("status", flag.ExitOnError)
	run := fs.String("run", "", "run folder")
	fs.Parse(args)
	dir := *run
	if dir == "" && fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	if dir == "" {
		return fmt.Errorf("status needs -run <folder>")
	}
	s, err := pipeline.ReadStatus(dir)
	if err != nil {
		return fmt.Errorf("no status yet in %s: %w", dir, err)
	}
	alive := processAlive(s.PID)
	state := s.State
	if state == "running" && !alive {
		state = "stopped (process is gone)"
	}
	fmt.Printf("state: %s\nstage: %s", state, s.Stage)
	if s.Total > 0 {
		fmt.Printf(" (%d/%d)", s.Done, s.Total)
	}
	fmt.Printf("\nstarted: %s, last update %s ago\n", s.Started.Format(time.Stamp), time.Since(s.Updated).Round(time.Second))
	if s.Error != "" {
		fmt.Println("error:", s.Error)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "log.txt")); err == nil {
		lines := strings.Split(strings.TrimRight(string(b), "\n"), "\n")
		fmt.Println("--- last log lines ---")
		for _, l := range lines[max(0, len(lines)-12):] {
			fmt.Println(l)
		}
	}
	return nil
}

func background(dir string, args []string) error {
	os.MkdirAll(dir, 0o755)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	var clean []string
	for _, a := range args {
		if a != "-background" && a != "--background" && a != "-background=true" {
			clean = append(clean, a)
		}
	}
	if len(clean) == 0 || clean[0] != "run" && !isStage(clean[0]) {
		clean = append([]string{"run"}, clean...)
	}
	out, err := os.OpenFile(filepath.Join(dir, "background.txt"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, clean...)
	cmd.Stdout, cmd.Stderr = out, out
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	fmt.Printf("started in the background (pid %d).\nFollow it with:  vid2text status -run %s\n", cmd.Process.Pid, dir)
	return nil
}

func isStage(s string) bool {
	switch s {
	case "frames", "combine", "clean", "ocr", "pdf", "proof", "rebuild", "qa":
		return true
	}
	return false
}

func cmdModels(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("models", flag.ExitOnError)
	set := fs.String("set", "best", "model set: best (most accurate), fast or std")
	lang := fs.String("lang", "eng", "language")
	fs.Parse(args)
	p, err := ocr.Download(ctx, *set, *lang, func(f string, a ...any) { fmt.Printf(f+"\n", a...) })
	if err != nil {
		return err
	}
	fmt.Println("model ready:", p)
	return nil
}

func checkTools(needFFmpeg bool) error {
	var missing []string
	if needFFmpeg {
		for _, t := range []string{"ffmpeg", "ffprobe"} {
			if !tools.Has(t) {
				missing = append(missing, t)
			}
		}
	}
	if !tools.Has("tesseract") {
		missing = append(missing, "tesseract")
	}
	if len(missing) > 0 {
		return fmt.Errorf("missing programs: %s. Put them in a 'tools' folder next to vid2text or on PATH; 'vid2text doctor' shows where they are looked for", strings.Join(missing, ", "))
	}
	return nil
}

func cmdDoctor() error {
	fmt.Println("vid2text", version, runtime.GOOS+"/"+runtime.GOARCH)
	fmt.Println("looking for programs in:", strings.Join(tools.SearchDirs(), ", "), "and PATH")
	ok := true
	for _, t := range []struct {
		name, why string
		required  bool
	}{
		{"ffmpeg", "reads video frames", true},
		{"ffprobe", "reads video information", true},
		{"tesseract", "text recognition", true},
		{"pdftoppm", "optional: renders PDF pages for spot checks", false},
		{"pdfinfo", "optional: PDF details in QA", false},
	} {
		p, err := tools.Find(t.name)
		if err != nil {
			mark := "optional, not found"
			if t.required {
				mark = "MISSING"
				ok = false
			}
			fmt.Printf("  %-10s %-20s (%s)\n", t.name, mark, t.why)
			continue
		}
		ver := ""
		if out, err := tools.Run(context.Background(), t.name, "-version"); err == nil {
			ver = firstLine(string(out))
		} else if out, err := tools.Run(context.Background(), t.name, "--version"); err == nil {
			ver = firstLine(string(out))
		}
		fmt.Printf("  %-10s %s  %s\n", t.name, p, ver)
	}
	fmt.Println("models folder:", ocr.ModelDir())
	if ocr.BestAvailable("eng") {
		fmt.Println("  higher-accuracy English model: installed")
	} else {
		fmt.Println("  higher-accuracy English model: not installed (vid2text models)")
	}
	if !ok {
		return fmt.Errorf("some required programs are missing")
	}
	return nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return s
}
