// Package pages builds each page image from the tracked frames, by plain
// stitching (method 1) and by multi-frame super-resolution (method 2),
// choosing per page whichever is better.
package pages

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/track"
)

// Options controls the combine stage.
type Options struct {
	Scale     int     // super-resolution factor (2)
	StripRows int     // rows per selection strip (page pixels)
	KeepFrac  float64 // fraction of sharpest frames kept per strip (0.5)
	Method    string  // "auto", "stitch" or "superres"
	Margin    float64 // fraction of frame height ignored at top/bottom
	Jobs      int
	Log       func(string, ...any)
}

func (o *Options) defaults() {
	if o.Scale == 0 {
		o.Scale = 2
	}
	if o.StripRows == 0 {
		o.StripRows = 24
	}
	if o.KeepFrac == 0 {
		o.KeepFrac = 0.5
	}
	if o.Method == "" {
		o.Method = "auto"
	}
	if o.Margin == 0 {
		o.Margin = 0.06
	}
	if o.Jobs == 0 {
		o.Jobs = 2
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
}

// Result records what was done for one page.
type Result struct {
	N           int     `json:"n"`
	File        string  `json:"file"`
	Method      string  `json:"method"` // method used for the final image
	Frames      int     `json:"frames"` // frames covering the page
	Aligned     int     `json:"aligned"`
	SharpStitch float64 `json:"sharp_stitch"`
	SharpSR     float64 `json:"sharp_superres"`
	Diff        float64 `json:"diff"` // mean difference between the two (ghosting check)
	Note        string  `json:"note,omitempty"`
}

type cover struct {
	f      *track.Frame
	ox, oy float64 // frame top-left in page coordinates
}

func covering(tr *track.Track, p track.Page, o Options) []cover {
	var cs []cover
	for i := range tr.Frames {
		f := &tr.Frames[i]
		if !f.Kept {
			continue
		}
		top := f.Y
		bot := f.Y + float64(tr.H)
		if bot <= float64(p.Y0) || top >= float64(p.Y1) {
			continue
		}
		cs = append(cs, cover{f: f, ox: f.X, oy: f.Y - float64(p.Y0)})
	}
	return cs
}

func loadFrame(dir string, f *track.Frame) (*img.Img, error) {
	return img.Load(filepath.Join(dir, f.File))
}

// Stitch builds a page at 1x: every row comes from the sharp frame in
// which that row is closest to the frame's centre.
func Stitch(tr *track.Track, framesDir string, p track.Page, cs []cover, o Options) (*img.Img, error) {
	H := p.Y1 - p.Y0
	ch := 1
	if tr.Color {
		ch = 3
	}
	out := img.NewFilled(tr.W, H, ch, 0)
	owner := make([]int, H) // index into cs
	best := make([]float64, H)
	for y := range owner {
		owner[y] = -1
		best[y] = math.Inf(1)
	}
	margin := o.Margin * float64(tr.H)
	for ci, c := range cs {
		for y := 0; y < H; y++ {
			r := float64(y) - c.oy
			if r < 0 || r > float64(tr.H-1) {
				continue
			}
			d := math.Abs(r - float64(tr.H)/2)
			if r < margin || r > float64(tr.H)-margin {
				d += float64(tr.H) // edges only if nothing else covers the row
			}
			if c.f.Blank {
				d += 0.5 * float64(tr.H)
			}
			if d < best[y] {
				best[y], owner[y] = d, ci
			}
		}
	}
	for ci, c := range cs {
		used := false
		for _, ow := range owner {
			if ow == ci {
				used = true
				break
			}
		}
		if !used {
			continue
		}
		fr, err := loadFrame(framesDir, c.f)
		if err != nil {
			return nil, err
		}
		for y := 0; y < H; y++ {
			if owner[y] != ci {
				continue
			}
			ry := float64(y) - c.oy
			for x := 0; x < tr.W; x++ {
				rx := float64(x) - c.ox
				for k := 0; k < ch; k++ {
					out.Pix[(y*tr.W+x)*ch+k] = fr.Bilinear(rx, ry, min(k, fr.C-1))
				}
			}
		}
	}
	return out, nil
}

// SuperRes combines all frames covering the page at o.Scale× resolution.
// Each frame is first registered to the stitched reference with sub-pixel
// accuracy; then, for every horizontal strip of the page, only the
// sharpest KeepFrac of the frames covering it are averaged.
func SuperRes(tr *track.Track, framesDir string, p track.Page, cs []cover, ref *img.Img, o Options) (*img.Img, int, error) {
	H := p.Y1 - p.Y0
	S := o.Scale
	ch := ref.C
	nStrips := (H + o.StripRows - 1) / o.StripRows
	margin := int(o.Margin * float64(tr.H))
	type reg struct {
		ox, oy float64
		ok     bool
		sharp  []float64 // per strip, NaN when the strip is not fully visible
	}
	regs := make([]reg, len(cs))
	gref := ref.Gray()
	aligned := 0
	for ci, c := range cs {
		if c.f.Blank {
			continue
		}
		fr, err := loadFrame(framesDir, c.f)
		if err != nil {
			return nil, 0, err
		}
		// register using the visible part of the frame inside the page
		fy0 := max(margin, int(-c.oy))
		fy1 := min(tr.H-margin, int(float64(H)-c.oy))
		if fy1-fy0 < 32 {
			continue
		}
		ox, oy, ok := track.RefineLK(gref, fr, c.ox, c.oy, fy0, fy1)
		if !ok || math.Abs(ox-c.ox) > 2.5 || math.Abs(oy-c.oy) > 2.5 {
			continue
		}
		g := fr.Gray()
		sh := make([]float64, nStrips)
		for s := 0; s < nStrips; s++ {
			y0 := s * o.StripRows
			y1 := min(H, y0+o.StripRows)
			r0 := float64(y0) - oy
			r1 := float64(y1) - oy
			if r0 < float64(margin) || r1 > float64(tr.H-margin) {
				sh[s] = math.NaN()
				continue
			}
			sh[s] = g.Sharpness(0, int(r0), g.W, int(math.Ceil(r1)))
		}
		regs[ci] = reg{ox: ox, oy: oy, ok: true, sharp: sh}
		aligned++
	}
	// choose frames per strip
	use := make([][]bool, len(cs))
	for ci := range use {
		use[ci] = make([]bool, nStrips)
	}
	for s := 0; s < nStrips; s++ {
		type cand struct {
			ci int
			v  float64
		}
		var cands []cand
		for ci, r := range regs {
			if r.ok && !math.IsNaN(r.sharp[s]) {
				cands = append(cands, cand{ci, r.sharp[s]})
			}
		}
		sort.Slice(cands, func(a, b int) bool { return cands[a].v > cands[b].v })
		k := int(math.Ceil(float64(len(cands)) * o.KeepFrac))
		if k < 1 {
			k = min(1, len(cands))
		}
		for _, c := range cands[:k] {
			use[c.ci][s] = true
		}
	}
	// splat
	Wo, Ho := tr.W*S, H*S
	num := make([]float32, Wo*Ho*ch)
	den := make([]float32, Wo*Ho)
	fs := float64(S)
	for ci, c := range cs {
		r := regs[ci]
		if !r.ok {
			continue
		}
		any := false
		for _, u := range use[ci] {
			any = any || u
		}
		if !any {
			continue
		}
		fr, err := loadFrame(framesDir, c.f)
		if err != nil {
			return nil, 0, err
		}
		for s := 0; s < nStrips; s++ {
			if !use[ci][s] {
				continue
			}
			y0 := s * o.StripRows
			y1 := min(H, y0+o.StripRows)
			// output rows of this strip
			v0, v1 := y0*S, y1*S
			rr0 := int(math.Floor(float64(y0)-r.oy)) - 1
			rr1 := int(math.Ceil(float64(y1)-r.oy)) + 1
			for ry := max(0, rr0); ry < min(fr.H, rr1); ry++ {
				py := (float64(ry)+r.oy)*fs + (fs-1)/2
				vi := int(math.Floor(py))
				fy := float32(py - float64(vi))
				for rx := 0; rx < fr.W; rx++ {
					px := (float64(rx)+r.ox)*fs + (fs-1)/2
					ui := int(math.Floor(px))
					fx := float32(px - float64(ui))
					src := fr.Pix[(ry*fr.W+rx)*fr.C:]
					for dv := 0; dv < 2; dv++ {
						v := vi + dv
						if v < v0 || v >= v1 || v >= Ho {
							continue
						}
						wy := fy
						if dv == 0 {
							wy = 1 - fy
						}
						for du := 0; du < 2; du++ {
							u := ui + du
							if u < 0 || u >= Wo {
								continue
							}
							wx := fx
							if du == 0 {
								wx = 1 - fx
							}
							w := wx * wy
							if w <= 0 {
								continue
							}
							idx := v*Wo + u
							den[idx] += w
							for k := 0; k < ch; k++ {
								num[idx*ch+k] += w * src[min(k, fr.C-1)]
							}
						}
					}
				}
			}
		}
	}
	// normalise; fill gaps from the upscaled reference
	up := ref.Resize(Wo, Ho)
	out := img.New(Wo, Ho, ch)
	for i := 0; i < Wo*Ho; i++ {
		if den[i] > 0.15 {
			for k := 0; k < ch; k++ {
				out.Pix[i*ch+k] = num[i*ch+k] / den[i]
			}
		} else {
			for k := 0; k < ch; k++ {
				out.Pix[i*ch+k] = up.Pix[i*ch+k]
			}
		}
	}
	// averaging aligned frames reduces noise but keeps the optical blur;
	// a moderate unsharp mask restores the edge contrast.
	out = out.Unsharp(1.0*fs/2, 0.9)
	return out, aligned, nil
}

// detailScore measures sharpness of an image at 1x scale on its text-like
// content, so stitch and super-resolution results can be compared fairly.
func detailScore(m *img.Img) float64 { return m.SharpnessAll() }

// Run builds every page.
func Run(tr *track.Track, framesDir, outDir string, o Options) ([]Result, error) {
	o.defaults()
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return nil, err
	}
	results := make([]Result, len(tr.Pages))
	var firstErr error
	var mu sync.Mutex
	sem := make(chan struct{}, o.Jobs)
	var wg sync.WaitGroup
	for pi := range tr.Pages {
		wg.Add(1)
		sem <- struct{}{}
		go func(pi int) {
			defer wg.Done()
			defer func() { <-sem }()
			r, err := onePage(tr, framesDir, outDir, tr.Pages[pi], o)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && firstErr == nil {
				firstErr = err
			}
			results[pi] = r
			o.Log("  page %d: %s (frames %d, aligned %d, sharpness stitch %.0f / super-res %.0f)",
				r.N, r.Method, r.Frames, r.Aligned, r.SharpStitch, r.SharpSR)
		}(pi)
	}
	wg.Wait()
	if firstErr != nil {
		return results, firstErr
	}
	b, _ := json.MarshalIndent(results, "", " ")
	return results, os.WriteFile(filepath.Join(outDir, "pages.json"), b, 0o644)
}

func onePage(tr *track.Track, framesDir, outDir string, p track.Page, o Options) (Result, error) {
	r := Result{N: p.N, File: fmt.Sprintf("page-%04d.png", p.N)}
	cs := covering(tr, p, o)
	r.Frames = len(cs)
	if len(cs) == 0 {
		return r, fmt.Errorf("page %d: no frames cover it", p.N)
	}
	st, err := Stitch(tr, framesDir, p, cs, o)
	if err != nil {
		return r, err
	}
	if err := st.Save(filepath.Join(outDir, fmt.Sprintf("page-%04d-stitch.png", p.N))); err != nil {
		return r, err
	}
	r.SharpStitch = detailScore(st)
	S := o.Scale
	fallback := func(note string) (Result, error) {
		r.Method = "stitch"
		r.Note = note
		up := st.Resize(st.W*S, st.H*S).Unsharp(float64(S)/2, 0.5)
		return r, up.Save(filepath.Join(outDir, r.File))
	}
	if o.Method == "stitch" {
		return fallback("stitch requested")
	}
	sr, aligned, err := SuperRes(tr, framesDir, p, cs, st, o)
	if err != nil {
		return r, err
	}
	r.Aligned = aligned
	if aligned < 2 && o.Method != "superres" {
		return fallback("too few aligned frames")
	}
	small := sr.Resize(st.W, st.H)
	r.SharpSR = detailScore(small)
	r.Diff = img.MeanAbsDiff(small, st)
	sr.Save(filepath.Join(outDir, fmt.Sprintf("page-%04d-superres.png", p.N)))
	if o.Method == "auto" {
		// Super-resolution must not lose detail compared with the best
		// single frames, and must not ghost (large disagreement).
		if r.SharpSR < 0.97*r.SharpStitch {
			return fallback("super-res was softer")
		}
		if r.Diff > 12 {
			return fallback("super-res disagreed with the frames (moving content?)")
		}
	}
	r.Method = "superres"
	return r, sr.Save(filepath.Join(outDir, r.File))
}

// LoadResults reads pages.json.
func LoadResults(dir string) ([]Result, error) {
	b, err := os.ReadFile(filepath.Join(dir, "pages.json"))
	if err != nil {
		return nil, err
	}
	var rs []Result
	return rs, json.Unmarshal(b, &rs)
}
