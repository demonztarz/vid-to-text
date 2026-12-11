package track

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/video"
)

// Frame is one decoded video frame and where it sits on the long strip.
type Frame struct {
	Index   int     `json:"index"`             // frame number in the video
	X       float64 `json:"x"`                 // strip position of the frame's left edge
	Y       float64 `json:"y"`                 // strip position of the frame's top edge
	Sharp   float64 `json:"sharp"`             // Tenengrad sharpness
	Rel     float64 `json:"rel"`               // sharpness relative to neighbours
	Blended bool    `json:"blended,omitempty"` // ghosted / blended frame, not used
	Blank   bool    `json:"blank,omitempty"`   // too little texture to measure motion
	Kept    bool    `json:"kept"`              // saved to disk for later stages
	File    string  `json:"file,omitempty"`
}

// Page is a range of strip rows holding one page (plus a little margin).
type Page struct {
	N  int `json:"n"`
	Y0 int `json:"y0"`
	Y1 int `json:"y1"`
}

// Track is the result of the frames stage.
type Track struct {
	Video    string    `json:"video"`
	FPS      float64   `json:"fps"`
	ROI      [4]int    `json:"roi"` // x, y, w, h of the scrolling area in the video
	W        int       `json:"w"`   // ROI size
	H        int       `json:"h"`
	Color    bool      `json:"color"`
	StripY0  int       `json:"strip_y0"` // first strip row with content
	StripY1  int       `json:"strip_y1"`
	Frames   []Frame   `json:"frames"`
	Profile  []float32 `json:"-"` // row brightness of the strip (index = row - StripY0)
	Pages    []Page    `json:"pages"`
	GapLevel float64   `json:"gap_level"`
}

// Options controls the frames stage.
type Options struct {
	ROI        [4]int // zero = detect automatically
	Color      bool
	Step       int     // use every Step-th frame
	BlendRatio float64 // a frame below this fraction of its neighbours' sharpness is "blended"
	MinMove    float64 // frames that moved less than this (px) since the last kept frame are not saved
	MinGap     int     // minimum dark-gap height between pages (px)
	MinPage    int     // minimum page height (px)
	PageHeight int     // if >0 and no gaps are found, cut the strip at this height
	Log        func(format string, a ...any)
	Progress   func(done, total int) // frames read so far, of about total
}

func (o *Options) defaults() {
	if o.Step < 1 {
		o.Step = 1
	}
	if o.BlendRatio == 0 {
		o.BlendRatio = 0.8
	}
	if o.MinMove == 0 {
		o.MinMove = 0.2
	}
	if o.MinGap == 0 {
		o.MinGap = 6
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
}

// DetectROI finds the part of the frame that scrolls, trimming static
// toolbars, scrollbars and borders. It samples frames across the video.
func DetectROI(ctx context.Context, path string, inf video.Info) ([4]int, error) {
	full := [4]int{0, 0, inf.Width, inf.Height}
	samples := 48
	step := max(1, inf.Frames/samples)
	rd, err := video.Open(ctx, path, false, step)
	if err != nil {
		return full, err
	}
	defer rd.Close()
	var frames []*img.Img
	for len(frames) < samples+2 {
		m, err := rd.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return full, err
		}
		frames = append(frames, m.Scale(0.25))
	}
	if len(frames) < 4 {
		return full, nil
	}
	w, h := frames[0].W, frames[0].H
	std := make([]float64, w*h)
	for i := range std {
		var s, s2 float64
		for _, f := range frames {
			v := float64(f.Pix[i])
			s += v
			s2 += v * v
		}
		n := float64(len(frames))
		std[i] = math.Sqrt(math.Max(0, s2/n-(s/n)*(s/n)))
	}
	rowAct := make([]float64, h)
	colAct := make([]float64, w)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			rowAct[y] += std[y*w+x] / float64(w)
			colAct[x] += std[y*w+x] / float64(h)
		}
	}
	thrR := 0.25 * img.Percentile(rowAct, 0.5)
	thrC := 0.25 * img.Percentile(colAct, 0.5)
	y0, y1 := 0, h
	for y0 < h/3 && rowAct[y0] < thrR {
		y0++
	}
	for y1 > 2*h/3 && rowAct[y1-1] < thrR {
		y1--
	}
	x0, x1 := 0, w
	// columns: only trim narrow static bars (scrollbars, side panels), not
	// the dark background beside the page, which is needed for cropping.
	for x0 < w/4 && colAct[x0] < thrC && !darkCol(frames, x0) {
		x0++
	}
	for x1 > 3*w/4 && colAct[x1-1] < thrC && !darkCol(frames, x1-1) {
		x1--
	}
	roi := [4]int{x0 * 4, y0 * 4, (x1 - x0) * 4, (y1 - y0) * 4}
	roi[2] = min(roi[2], inf.Width-roi[0])
	roi[3] = min(roi[3], inf.Height-roi[1])
	// even sizes keep the pyramid simple
	roi[2] &^= 1
	roi[3] &^= 1
	return roi, nil
}

func darkCol(frames []*img.Img, x int) bool {
	s := 0.0
	n := 0
	for _, f := range frames {
		for y := 0; y < f.H; y++ {
			s += float64(f.Pix[y*f.W+x])
			n++
		}
	}
	return s/float64(n) < 110
}

// Run executes the frames stage: it measures motion, rates sharpness,
// saves usable frames into dir and finds the pages.
func Run(ctx context.Context, path, dir string, o Options) (*Track, error) {
	o.defaults()
	inf, err := video.Probe(ctx, path)
	if err != nil {
		return nil, err
	}
	roi := o.ROI
	if roi[2] == 0 {
		roi, err = DetectROI(ctx, path, inf)
		if err != nil {
			return nil, err
		}
	}
	o.Log("video %dx%d, %.2f fps, ~%d frames; scrolling area x=%d y=%d w=%d h=%d",
		inf.Width, inf.Height, inf.FPS, inf.Frames, roi[0], roi[1], roi[2], roi[3])
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	rd, err := video.Open(ctx, path, o.Color, o.Step)
	if err != nil {
		return nil, err
	}
	defer rd.Close()

	tr := &Track{Video: path, FPS: inf.FPS, ROI: roi, W: roi[2], H: roi[3], Color: o.Color}
	mt := DefaultMatcher()
	type anchor struct {
		pyr  pyramid
		x, y float64
	}
	var prev *anchor // last sharp frame
	var vx, vy float64
	var sharpHist []float64
	anchorIdx := 0
	var errHist []float64
	lastKeptY := math.Inf(-1)
	profiles := map[int][]float32{} // frame slice index -> row brightness
	n := 0
	type pending struct {
		fi  int
		img *img.Img
	}
	// frames are saved with one frame of delay so that the blend decision
	// can use the following frame's sharpness too.
	var queue []pending
	flush := func(force bool) error {
		for len(queue) > 0 {
			p := queue[0]
			fi := p.fi
			f := &tr.Frames[fi]
			if !force && fi+7 >= len(tr.Frames) {
				return nil
			}
			queue = queue[1:]
			// relative sharpness against a centred window
			var win []float64
			for k := max(0, fi-7); k <= min(len(tr.Frames)-1, fi+7); k++ {
				if !tr.Frames[k].Blank {
					win = append(win, tr.Frames[k].Sharp)
				}
			}
			med := img.Median(win)
			if med > 0 {
				f.Rel = f.Sharp / med
			} else {
				f.Rel = 1
			}
			f.Blended = !f.Blank && f.Rel < o.BlendRatio
			if f.Blended {
				continue
			}
			if math.Abs(f.Y-lastKeptY) < o.MinMove {
				continue
			}
			lastKeptY = f.Y
			f.Kept = true
			f.File = fmt.Sprintf("f-%06d.png", f.Index)
			if err := p.img.Save(filepath.Join(dir, f.File)); err != nil {
				return err
			}
		}
		return nil
	}
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		fr, err := rd.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		fr = fr.Crop(roi[0], roi[1], roi[0]+roi[2], roi[1]+roi[3])
		g := fr
		if g.C != 1 {
			g = fr.Gray()
		}
		pyr := buildPyramid(g, 60)
		sh := g.Sharpness(0, 0, g.W, g.H)
		f := Frame{Index: rd.Index, Sharp: sh}
		if prev == nil {
			f.X, f.Y = 0, 0
		} else {
			k := float64(len(tr.Frames) - anchorIdx) // frames since the anchor
			e := mt.Match(prev.pyr, pyr, vy*k, vx*k, img.Median(errHist))
			if os.Getenv("VID2TEXT_DEBUG") != "" {
				o.Log("debug frame %d: dy=%.2f err=%.1f tex=%.2f pred=%.2f", rd.Index, e.DY, e.Err, e.Texture, vy*k)
			}
			if !e.OK || e.Texture < 4 {
				f.Blank = true
				f.X, f.Y = prev.x+vx*k, prev.y+vy*k
			} else {
				f.X, f.Y = prev.x+e.DX, prev.y+e.DY
				errHist = append(errHist, e.Err)
				if len(errHist) > 30 {
					errHist = errHist[1:]
				}
			}
		}
		// rolling sharpness median of recent frames decides whether this
		// frame is clean enough to be the next motion anchor.
		sharpHist = append(sharpHist, sh)
		if len(sharpHist) > 15 {
			sharpHist = sharpHist[1:]
		}
		isAnchor := prev == nil || sh >= 0.85*img.Median(sharpHist)
		if isAnchor && !f.Blank {
			if prev != nil {
				// velocity per (sampled) frame since the previous anchor
				gap := float64(len(tr.Frames) - anchorIdx)
				if gap < 1 {
					gap = 1
				}
				vx = 0.5*vx + 0.5*(f.X-prev.x)/gap
				vy = 0.5*vy + 0.5*(f.Y-prev.y)/gap
			}
			prev = &anchor{pyr: pyr, x: f.X, y: f.Y}
			anchorIdx = len(tr.Frames)
		}
		tr.Frames = append(tr.Frames, f)
		if o.Progress != nil && len(tr.Frames)%25 == 0 {
			o.Progress(len(tr.Frames), max(len(tr.Frames), inf.Frames/o.Step))
		}
		profiles[len(tr.Frames)-1] = rowProfile(g)
		queue = append(queue, pending{fi: len(tr.Frames) - 1, img: fr})
		if err := flush(false); err != nil {
			return nil, err
		}
		n++
		if n%200 == 0 {
			o.Log("  frame %d: strip position %.1f px", rd.Index, f.Y)
		}
	}
	// final relative sharpness and saving
	if err := flush(true); err != nil {
		return nil, err
	}
	if len(tr.Frames) == 0 {
		if msg := rd.Messages(); msg != "" {
			return nil, fmt.Errorf("no frames decoded from %s; ffmpeg said: %s", path, msg)
		}
		return nil, fmt.Errorf("no frames decoded from %s", path)
	}
	buildProfile(tr, profiles)
	findPages(tr, o)
	kept, blended := 0, 0
	for _, f := range tr.Frames {
		if f.Kept {
			kept++
		}
		if f.Blended {
			blended++
		}
	}
	o.Log("frames: %d read, %d blended (dropped), %d kept; strip %d px tall; %d pages",
		len(tr.Frames), blended, kept, tr.StripY1-tr.StripY0, len(tr.Pages))
	return tr, Save(tr, dir)
}

// rowProfile returns the brightness of each row over the central 40% of columns.
func rowProfile(g *img.Img) []float32 {
	x0, x1 := g.W*3/10, g.W*7/10
	p := make([]float32, g.H)
	for y := 0; y < g.H; y++ {
		var s float32
		row := g.Pix[y*g.W:]
		for x := x0; x < x1; x++ {
			s += row[x]
		}
		p[y] = s / float32(x1-x0)
	}
	return p
}

func buildProfile(tr *Track, profiles map[int][]float32) {
	ymin, ymax := math.Inf(1), math.Inf(-1)
	for _, f := range tr.Frames {
		ymin = math.Min(ymin, f.Y)
		ymax = math.Max(ymax, f.Y+float64(tr.H))
	}
	tr.StripY0 = int(math.Floor(ymin))
	tr.StripY1 = int(math.Ceil(ymax))
	n := tr.StripY1 - tr.StripY0
	vals := make([][]float32, n)
	for fi, f := range tr.Frames {
		if f.Blended {
			continue
		}
		p := profiles[fi]
		if p == nil {
			continue
		}
		// use the middle 80% of the frame (edges can carry overlays)
		for r := tr.H / 10; r < tr.H*9/10; r++ {
			g := int(math.Round(f.Y)) + r - tr.StripY0
			if g >= 0 && g < n && len(vals[g]) < 9 {
				vals[g] = append(vals[g], p[r])
			}
		}
	}
	tr.Profile = make([]float32, n)
	last := float32(0)
	for i, v := range vals {
		if len(v) == 0 {
			tr.Profile[i] = last
			continue
		}
		sort.Slice(v, func(a, b int) bool { return v[a] < v[b] })
		tr.Profile[i] = v[len(v)/2]
		last = tr.Profile[i]
	}
}

// findPages splits the strip at dark gaps.
func findPages(tr *Track, o Options) {
	n := len(tr.Profile)
	vs := make([]float64, n)
	for i, v := range tr.Profile {
		vs[i] = float64(v)
	}
	thr := img.OtsuSlice(vs)
	lo := img.Percentile(vs, 0.02)
	hi := img.Percentile(vs, 0.9)
	// gaps must be clearly darker than paper
	if hi-lo < 40 {
		thr = -1 // no contrast: no gaps
	} else {
		thr = math.Min(thr, lo+0.45*(hi-lo))
	}
	tr.GapLevel = thr
	minPage := o.MinPage
	if minPage == 0 {
		minPage = tr.H / 3
	}
	var pages []Page
	inGap := true
	start := 0
	gapStart := 0
	for i := 0; i <= n; i++ {
		dark := i == n || vs[i] < thr
		if dark && !inGap {
			gapStart = i
			// check gap length
			j := i
			for j < n && vs[j] < thr {
				j++
			}
			if j-i >= o.MinGap || i == n {
				if gapStart-start >= minPage {
					pages = append(pages, Page{Y0: start, Y1: gapStart})
				}
				inGap = true
			}
		} else if !dark && inGap {
			start = i
			inGap = false
		}
	}
	if len(pages) == 0 {
		pages = []Page{{Y0: 0, Y1: n}}
	}
	// split over-tall pages when a page height is given
	if o.PageHeight > 0 {
		var out []Page
		for _, p := range pages {
			for y := p.Y0; y < p.Y1; y += o.PageHeight {
				out = append(out, Page{Y0: y, Y1: min(p.Y1, y+o.PageHeight)})
			}
		}
		pages = out
	}
	// add a margin of the surrounding gap so cropping can see the edges
	for i := range pages {
		m := 24
		pages[i].Y0 = max(0, pages[i].Y0-m) + tr.StripY0
		pages[i].Y1 = min(n, pages[i].Y1+m) + tr.StripY0
		pages[i].N = i + 1
	}
	tr.Pages = pages
}

// Save writes track.json and profile.bin into dir.
func Save(tr *Track, dir string) error {
	b, err := json.MarshalIndent(tr, "", " ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "track.json"), b, 0o644); err != nil {
		return err
	}
	pb, _ := json.Marshal(tr.Profile)
	return os.WriteFile(filepath.Join(dir, "profile.json"), pb, 0o644)
}

// Load reads a saved track.
func Load(dir string) (*Track, error) {
	b, err := os.ReadFile(filepath.Join(dir, "track.json"))
	if err != nil {
		return nil, err
	}
	var tr Track
	if err := json.Unmarshal(b, &tr); err != nil {
		return nil, err
	}
	if pb, err := os.ReadFile(filepath.Join(dir, "profile.json")); err == nil {
		json.Unmarshal(pb, &tr.Profile)
	}
	return &tr, nil
}
