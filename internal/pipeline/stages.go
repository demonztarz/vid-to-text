package pipeline

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/demonztarz/vid-to-text/internal/clean"
	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/ocr"
	"github.com/demonztarz/vid-to-text/internal/pages"
	"github.com/demonztarz/vid-to-text/internal/pdf"
	"github.com/demonztarz/vid-to-text/internal/rebuild"
	"github.com/demonztarz/vid-to-text/internal/track"
)

// forEach runs f over items with r.Cfg.Jobs workers, reporting progress.
func (r *Run) forEach(ctx context.Context, stage string, items []string, f func(i int, item string) error) error {
	var wg sync.WaitGroup
	var mu sync.Mutex
	var firstErr error
	done := 0
	sem := make(chan struct{}, r.jobs())
	r.SetStatus(stage, 0, len(items), "running", "")
	for i, it := range items {
		if ctx.Err() != nil {
			break
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, it string) {
			defer wg.Done()
			defer func() { <-sem }()
			err := f(i, it)
			mu.Lock()
			defer mu.Unlock()
			done++
			if err != nil && firstErr == nil {
				firstErr = err
			}
			r.SetStatus(stage, done, len(items), "running", "")
		}(i, it)
	}
	wg.Wait()
	if firstErr == nil {
		firstErr = ctx.Err()
	}
	return firstErr
}

// Frames runs stage 1.
func (r *Run) Frames(ctx context.Context) error {
	r.Logf("== 1 frames: measuring motion in %s", r.Cfg.Input)
	r.SetStatus(DirFrames, 0, 1, "running", "")
	dir := r.Path(DirFrames)
	os.RemoveAll(dir)
	_, err := track.Run(ctx, r.Cfg.Input, dir, track.Options{
		ROI: r.Cfg.ROI, Color: r.Cfg.Color, Step: r.Cfg.Step, BlendRatio: r.Cfg.Blend,
		MinGap: r.Cfg.MinGap, PageHeight: r.Cfg.PageH, Log: r.Logf,
		Progress: func(done, total int) { r.SetStatus(DirFrames, done, total, "running", "") },
	})
	if err != nil {
		return err
	}
	return r.markDone(DirFrames)
}

// Combine runs stage 2.
func (r *Run) Combine(ctx context.Context) error {
	r.Logf("== 2 pages: combining frames (method %s, %dx)", r.Cfg.Method, r.Cfg.Scale)
	tr, err := track.Load(r.Path(DirFrames))
	if err != nil {
		return err
	}
	r.SetStatus(DirPages, 0, len(tr.Pages), "running", "")
	dir := r.Path(DirPages)
	os.RemoveAll(dir)
	res, err := pages.Run(tr, r.Path(DirFrames), dir, pages.Options{
		Scale: r.Cfg.Scale, Method: r.Cfg.Method, Jobs: r.jobs(), Log: r.Logf,
	})
	if err != nil {
		return err
	}
	sr := 0
	for _, p := range res {
		if p.Method == "superres" {
			sr++
		}
	}
	r.Logf("pages: %d built, %d super-resolved, %d stitched", len(res), sr, len(res)-sr)
	return r.markDone(DirPages)
}

// Clean runs stage 3.
func (r *Run) Clean(ctx context.Context) error {
	r.Logf("== 3 clean: crop, whiten, %d dpi %s", r.Cfg.DPI, r.Cfg.Paper)
	files, err := r.PageFiles(DirPages)
	if err != nil {
		return err
	}
	dir := r.Path(DirClean)
	os.RemoveAll(dir)
	os.MkdirAll(dir, 0o755)
	err = r.forEach(ctx, DirClean, files, func(_ int, f string) error {
		dst := filepath.Join(dir, filepath.Base(f))
		info, err := clean.Page(f, dst, clean.Options{Paper: r.Cfg.Paper, DPI: r.Cfg.DPI, Darken: r.Cfg.Darken, NoCrop: r.Cfg.NoCrop, KeepRGB: r.Cfg.Color})
		if err != nil {
			return err
		}
		r.Logf("  %s: %s", filepath.Base(f), info.Describe())
		return nil
	})
	if err != nil {
		return err
	}
	return r.markDone(DirClean)
}

func (r *Run) ocrOptions() ocr.Options {
	o := ocr.Options{Lang: r.Cfg.Lang, PSM: r.Cfg.PSM, DPI: r.Cfg.DPI}
	if r.Cfg.Best {
		o.TessData = ocr.BestDir()
	}
	return o
}

// OCR runs stage 4: text recognition with line and word positions.
func (r *Run) OCR(ctx context.Context) error {
	if r.Cfg.Best && !ocr.BestAvailable(r.Cfg.Lang) {
		r.Logf("higher-accuracy model not found; downloading it")
		if _, err := ocr.Download(ctx, "best", r.Cfg.Lang, r.Logf); err != nil {
			return fmt.Errorf("could not get the higher-accuracy model: %w (run 'vid2text models' or drop --best)", err)
		}
	}
	model := "standard"
	if r.Cfg.Best {
		model = "best"
	}
	r.Logf("== 4 ocr: tesseract (%s, %s model)", r.Cfg.Lang, model)
	files, err := r.PageFiles(DirClean)
	if err != nil {
		return err
	}
	dir := r.Path(DirOCR)
	os.MkdirAll(dir, 0o755)
	// line numbers come from recognition: warn when redoing it would
	// renumber lines that correction files already refer to
	for _, f := range files {
		n := PageNumber(f)
		cmds, _ := rebuild.ParseCorrections(r.Path(DirCorrections, fmt.Sprintf("page-%04d.txt", n)))
		old := filepath.Join(dir, fmt.Sprintf("page-%04d.json", n))
		if len(cmds) > 0 {
			if _, err := os.Stat(old); err == nil {
				os.Rename(old, filepath.Join(dir, fmt.Sprintf("page-%04d.prev.json", n)))
				r.Logf("  WARNING page %d has corrections; recognition is being redone, so check its line numbers on the new proof sheet (old result kept as page-%04d.prev.json)", n, n)
			}
		}
	}
	err = r.forEach(ctx, DirOCR, files, func(_ int, f string) error {
		n := PageNumber(f)
		base := filepath.Join(dir, fmt.Sprintf("page-%04d", n))
		opt := r.ocrOptions()
		src := f
		info, ierr := clean.LoadInfo(f)
		if ierr == nil && info.OCRScale > 0 {
			if _, err := os.Stat(clean.OCRPath(f)); err == nil {
				src = clean.OCRPath(f)
				opt.DPI = max(70, int(math.Round(float64(info.DPI)*info.OCRScale)))
			}
		}
		lay, err := ocr.Recognize(ctx, src, base, opt)
		if err != nil {
			return err
		}
		if src != f {
			lay.Scale(1 / info.OCRScale)
			lay.Image, lay.W, lay.H = f, info.W, info.H
		}
		lay.Page = n
		if info, err := clean.LoadInfo(f); err == nil {
			lay.Photo = info.Photos
		}
		r.Logf("  page %d: %d lines", n, len(lay.Lines))
		return lay.Save(base + ".json")
	})
	if err != nil {
		return err
	}
	if strings.Contains(r.Cfg.Lang, "eng") || r.Cfg.Lang == "" {
		if err := r.spellFix(); err != nil {
			return err
		}
	}
	return r.markDone(DirOCR)
}

// spellFix undoes typical recognition mix-ups ("leam" -> "learn") using an
// English word list and the document's own vocabulary.
func (r *Run) spellFix() error {
	lays, err := r.layouts()
	if err != nil {
		return err
	}
	n := ocr.CorrectAll(lays)
	for _, lay := range lays {
		base := r.Path(DirOCR, fmt.Sprintf("page-%04d", lay.Page))
		if err := lay.Save(base + ".json"); err != nil {
			return err
		}
		if err := os.WriteFile(base+".txt", []byte(lay.Text()), 0o644); err != nil {
			return err
		}
	}
	r.Logf("  spelling: corrected %d words with typical recognition mix-ups", n)
	return nil
}

func (r *Run) layouts() ([]*ocr.Layout, error) {
	files, err := r.PageFiles(DirClean)
	if err != nil {
		return nil, err
	}
	var out []*ocr.Layout
	for _, f := range files {
		n := PageNumber(f)
		lay, err := ocr.LoadLayout(r.Path(DirOCR, fmt.Sprintf("page-%04d.json", n)))
		if err != nil {
			return nil, fmt.Errorf("page %d has no OCR result (run the ocr stage): %w", n, err)
		}
		lay.Image = f
		lay.Page = n
		out = append(out, lay)
	}
	return out, nil
}

// SearchablePDF writes output/<name>.pdf (and -small.pdf when asked):
// page images with an invisible, searchable text layer.
func (r *Run) SearchablePDF(ctx context.Context) error {
	lays, err := r.layouts()
	if err != nil {
		return err
	}
	os.MkdirAll(r.Path(DirOutput), 0o755)
	variants := []bool{false}
	if r.Cfg.Small {
		variants = append(variants, true)
	}
	var allText strings.Builder
	for _, small := range variants {
		name := r.Cfg.Name + ".pdf"
		if small {
			name = r.Cfg.Name + "-small.pdf"
		}
		path := r.Path(DirOutput, name)
		w, err := pdf.Create(path)
		if err != nil {
			return err
		}
		w.Title = r.Cfg.Name
		for i, lay := range lays {
			r.SetStatus("pdf", i, len(lays), "running", "")
			page, err := img.Load(lay.Image)
			if err != nil {
				w.Close()
				return err
			}
			info, _ := clean.LoadInfo(lay.Image)
			dpi := float64(r.Cfg.DPI)
			if info.DPI > 0 {
				dpi = float64(info.DPI)
			}
			k := 72 / dpi
			pw, ph := float64(page.W)*k, float64(page.H)*k
			pg := w.NewPage(pw, ph)
			var im *pdf.Image
			switch {
			case !small && len(info.Photos) == 0 && !info.Color:
				// text-only page: 16 grey levels and a clean white look the
				// same but compress about ten times better
				im, err = w.AddImage(posterize(page), pdf.Gray4, 0)
			case !small:
				im, err = w.AddImage(page, pdf.Lossless, 0)
			case len(info.Photos) == 0 && !info.Color:
				im, err = w.AddImage(page, pdf.Bilevel, 0)
			default:
				im, err = w.AddImage(page.Scale(200/dpi), pdf.JPEG, 55)
			}
			if err != nil {
				w.Close()
				return err
			}
			pg.DrawImage(im, 0, 0, pw, ph)
			addTextLayer(pg, lay, k, ph)
			pg.Finish()
			if !small {
				allText.WriteString(fmt.Sprintf("\f--- page %d ---\n", lay.Page))
				allText.WriteString(lay.Text())
			}
		}
		if err := w.Close(); err != nil {
			return err
		}
		st, _ := os.Stat(path)
		r.Logf("wrote %s (%d pages, %.1f MB)", path, len(lays), float64(st.Size())/1e6)
	}
	return os.WriteFile(r.Path(DirOutput, r.Cfg.Name+".txt"), []byte(allText.String()), 0o644)
}

// addTextLayer places each recognised word invisibly over its image.
func addTextLayer(pg *pdf.Page, lay *ocr.Layout, k, ph float64) {
	ft := fonts.Get(fonts.Sans) // same widths as Helvetica
	for _, l := range lay.Lines {
		asc := l.Baseline - float64(l.Box[1])
		size := math.Max(4, asc/0.72)
		for _, wd := range l.Words {
			enc := fonts.Encode(wd.Text + " ")
			nat := ft.Width(enc, size)
			if nat <= 0 {
				continue
			}
			hs := float64(wd.Box[2]-wd.Box[0]) / ft.Width(enc[:len(enc)-1], size)
			hs = math.Max(0.2, math.Min(5, hs))
			pg.Text("helvetica", size*k, float64(wd.Box[0])*k, ph-l.Baseline*k, hs, enc, true, 0)
		}
	}
}

// AutoModels builds typeset page models from OCR results without any
// corrections: styles, pictures, rules, and repeated headers, footers and
// page numbers made consistent across pages. It also makes sure every page
// has a correction file.
func (r *Run) AutoModels() ([]*rebuild.Model, []string, error) {
	lays, err := r.layouts()
	if err != nil {
		return nil, nil, err
	}
	models := make([]*rebuild.Model, len(lays))
	errs := make([]error, len(lays))
	pageNotes := make([][]string, len(lays))
	img.ParallelFor(len(lays), func(i int) {
		lay := lays[i]
		m := rebuild.FromLayout(lay.Page, lay, lay.Photo, r.Cfg.DPI)
		page, err := img.Load(lay.Image)
		if err != nil {
			errs[i] = err
			return
		}
		m.FindGraphics(page)
		m.DetectBold(page)
		pageNotes[i] = m.DetectStylised(page)
		models[i] = m
	})
	for _, e := range errs {
		if e != nil {
			return nil, nil, e
		}
	}
	var notes []string
	for _, n := range pageNotes {
		notes = append(notes, n...)
	}
	notes = append(notes, rebuild.FixRunningHeads(models)...)
	os.MkdirAll(r.Path(DirCorrections), 0o755)
	for _, m := range models {
		if err := rebuild.EnsureTemplate(r.CorrectionPath(m.N), m.N); err != nil {
			return nil, nil, err
		}
	}
	return models, notes, nil
}

// CorrectionPath is the correction file of page n.
func (r *Run) CorrectionPath(n int) string {
	return r.Path(DirCorrections, fmt.Sprintf("page-%04d.txt", n))
}

// ApplyCorrections applies page m's correction file to m (in place).
func (r *Run) ApplyCorrections(m *rebuild.Model) ([]string, error) {
	cmds, err := rebuild.ParseCorrections(r.CorrectionPath(m.N))
	if err != nil {
		return nil, err
	}
	var notes []string
	for _, p := range m.Apply(cmds) {
		notes = append(notes, fmt.Sprintf("page %d: %s", m.N, p))
	}
	return notes, nil
}

// Models builds the page models, optionally with corrections applied.
func (r *Run) Models(applyCorrections bool) ([]*rebuild.Model, []string, error) {
	models, notes, err := r.AutoModels()
	if err != nil || !applyCorrections {
		return models, notes, err
	}
	for _, m := range models {
		n, err := r.ApplyCorrections(m)
		if err != nil {
			return nil, nil, err
		}
		notes = append(notes, n...)
	}
	return models, notes, nil
}

// Proof writes proofreading sheets into 5-corrections/proof.
func (r *Run) Proof(ctx context.Context) error {
	r.Logf("== proofreading sheets")
	models, notes, err := r.Models(true)
	if err != nil {
		return err
	}
	for _, n := range notes {
		r.Logf("  %s", n)
	}
	dir := r.Path(DirCorrections, "proof")
	os.RemoveAll(dir) // sheets are regenerated; correction files are kept
	os.MkdirAll(dir, 0o755)
	items := make([]string, len(models))
	return r.forEach(ctx, "proof", items, func(i int, _ string) error {
		m := models[i]
		page, err := img.Load(m.Image)
		if err != nil {
			return err
		}
		for k, s := range m.ProofSheets(page, r.Cfg.Proof) {
			if err := s.Save(filepath.Join(dir, fmt.Sprintf("page-%04d-%d.png", m.N, k+1))); err != nil {
				return err
			}
		}
		return os.WriteFile(filepath.Join(dir, fmt.Sprintf("page-%04d.txt", m.N)), []byte(proofText(m)), 0o644)
	})
}

func proofText(m *rebuild.Model) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "# page %d: line [style] text\n", m.N)
	for _, l := range m.Lines {
		flag := ""
		if l.Deleted {
			flag = " (deleted)"
		}
		if l.Note != "" {
			flag += " (" + l.Note + ")"
		}
		fmt.Fprintf(&sb, "%s [%s]%s %s\n", l.ID, l.Style, flag, l.Text)
	}
	return sb.String()
}

// CheckResult is one page's comparison of rebuilt and original.
type CheckResult struct {
	Page  int     `json:"page"`
	Score float64 `json:"score"`
	Lines int     `json:"lines"`
	Note  string  `json:"note,omitempty"`
}

// Rebuild typesets every page, checks it against the original and writes
// output/<name>-rebuilt.pdf.
func (r *Run) Rebuild(ctx context.Context) error {
	r.Logf("== 6 rebuild: typesetting pages")
	models, notes, err := r.Models(true)
	if err != nil {
		return err
	}
	for _, n := range notes {
		r.Logf("  %s", n)
	}
	if err := r.chooseFont(ctx, models); err != nil {
		return err
	}
	dir := r.Path(DirRebuilt)
	os.RemoveAll(dir) // only generated files live here
	os.MkdirAll(dir, 0o755)
	os.MkdirAll(r.Path(DirOutput), 0o755)
	results := make([]CheckResult, len(models))
	items := make([]string, len(models))
	// render and check in parallel
	err = r.forEach(ctx, DirRebuilt, items, func(i int, _ string) error {
		m := models[i]
		page, err := img.Load(m.Image)
		if err != nil {
			return err
		}
		m.PrepareDropCaps(page)
		ras := m.Raster(page)
		if err := ras.Save(filepath.Join(dir, fmt.Sprintf("page-%04d.png", m.N))); err != nil {
			return err
		}
		ov, score := rebuild.Check(page, ras)
		if err := ov.Scale(0.5).Save(filepath.Join(dir, fmt.Sprintf("page-%04d-overlay.png", m.N))); err != nil {
			return err
		}
		res := CheckResult{Page: m.N, Score: math.Round(score*1000) / 1000, Lines: len(m.Live())}
		if score < 0.6 {
			res.Note = "check this page: rebuilt text does not line up well with the scan"
		}
		results[i] = res
		return os.WriteFile(filepath.Join(dir, fmt.Sprintf("page-%04d.txt", m.N)), []byte(m.Text()), 0o644)
	})
	if err != nil {
		return err
	}
	// PDF in page order
	path := r.Path(DirOutput, r.Cfg.Name+"-rebuilt.pdf")
	w, err := pdf.Create(path)
	if err != nil {
		return err
	}
	w.Title = r.Cfg.Name
	var text strings.Builder
	for _, m := range models {
		page, err := img.Load(m.Image)
		if err != nil {
			w.Close()
			return err
		}
		if err := m.WritePDF(w, page); err != nil {
			w.Close()
			return err
		}
		fmt.Fprintf(&text, "\f--- page %d ---\n%s", m.N, m.Text())
	}
	if err := w.Close(); err != nil {
		return err
	}
	os.WriteFile(r.Path(DirOutput, r.Cfg.Name+"-rebuilt.txt"), []byte(text.String()), 0o644)
	b, _ := json.MarshalIndent(results, "", " ")
	os.WriteFile(filepath.Join(dir, "check.json"), b, 0o644)
	var sum float64
	for _, c := range results {
		sum += c.Score
		if c.Note != "" {
			r.Logf("  page %d: match %.2f - %s", c.Page, c.Score, c.Note)
		}
	}
	if len(results) > 0 {
		r.Logf("rebuilt %d pages, average match with the scan %.2f; wrote %s", len(results), sum/float64(len(results)), path)
	}
	return r.markDone(DirRebuilt)
}

// All runs every stage that is not already done, then QA.
func (r *Run) All(ctx context.Context, from string) error {
	if from != "" {
		r.Invalidate(from)
	}
	steps := []struct {
		dir string
		f   func(context.Context) error
	}{
		{DirFrames, r.Frames},
		{DirPages, r.Combine},
		{DirClean, r.Clean},
		{DirOCR, r.OCR},
	}
	for _, s := range steps {
		if r.done(s.dir) {
			r.Logf("== %s already done (use --from to redo it)", s.dir)
			continue
		}
		if err := s.f(ctx); err != nil {
			r.SetStatus(s.dir, 0, 0, "failed", err.Error())
			return err
		}
	}
	for _, s := range []struct {
		name string
		f    func(context.Context) error
	}{{"pdf", r.SearchablePDF}, {"proof", r.Proof}, {DirRebuilt, r.Rebuild}, {"qa", r.QA}} {
		if err := s.f(ctx); err != nil {
			r.SetStatus(s.name, 0, 0, "failed", err.Error())
			return err
		}
	}
	r.SetStatus("all", 1, 1, "finished", "")
	r.Logf("== finished. Results are in %s", r.Path(DirOutput))
	return nil
}

// posterize reduces a grey text page to 16 levels with near-white made
// pure white, which keeps the look of the text and compresses well.
func posterize(m *img.Img) *img.Img {
	out := m.Clone()
	for i, v := range out.Pix {
		switch {
		case v >= 236:
			out.Pix[i] = 255
		default:
			out.Pix[i] = float32(int(v+8)/17) * 17
		}
	}
	return out
}

// chooseFont sets the typeface family of the rebuilt pages: the one set
// in the run's options, or else the one whose typeset lines match the
// scan better on the pages with the most body text.
func (r *Run) chooseFont(ctx context.Context, models []*rebuild.Model) error {
	sans := false
	switch r.Cfg.Font {
	case "sans":
		sans = true
	case "serif":
	default:
		// sample the pages with the most body text
		type cand struct {
			m     *rebuild.Model
			lines int
		}
		var cs []cand
		for _, m := range models {
			n := 0
			for _, l := range m.Live() {
				if l.Style == rebuild.Body && len(l.Words) >= 5 {
					n++
				}
			}
			if n >= 3 {
				cs = append(cs, cand{m, n})
			}
		}
		sort.Slice(cs, func(a, b int) bool { return cs[a].lines > cs[b].lines })
		if len(cs) > 4 {
			cs = cs[:4]
		}
		if len(cs) == 0 {
			break
		}
		score := [2]float64{}
		items := make([]string, len(cs))
		var mu sync.Mutex
		err := r.forEach(ctx, DirRebuilt, items, func(i int, _ string) error {
			page, err := img.Load(cs[i].m.Image)
			if err != nil {
				return err
			}
			for k, s := range []bool{false, true} {
				m := cs[i].m.Clone()
				m.SetSans(s)
				m.PrepareDropCaps(page)
				_, sc := rebuild.Check(page, m.Raster(page))
				mu.Lock()
				score[k] += sc
				mu.Unlock()
			}
			return nil
		})
		if err != nil {
			return err
		}
		sans = score[1] > score[0]
		r.Logf("  typeface: %s (matched the scan %.2f vs %.2f for %s)",
			map[bool]string{true: "sans-serif (Arial look-alike)", false: "serif (Times look-alike)"}[sans],
			math.Max(score[0], score[1])/float64(len(cs)), math.Min(score[0], score[1])/float64(len(cs)),
			map[bool]string{true: "serif", false: "sans-serif"}[sans])
	}
	for _, m := range models {
		m.SetSans(sans)
	}
	return nil
}
