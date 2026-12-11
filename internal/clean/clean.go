// Package clean crops each page to the paper, evens out the background,
// sizes it to 300 dpi Letter or A4 and evens out the text darkness.
package clean

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"

	"github.com/demonztarz/vid-to-text/internal/img"
)

// Options controls cleaning.
type Options struct {
	Paper   string // "auto", "letter", "a4"
	DPI     int
	Darken  bool // even out text darkness line by line
	NoCrop  bool
	KeepRGB bool // keep colour when the page has colour content
}

// Info is saved next to each cleaned page.
type Info struct {
	Paper    string   `json:"paper"`
	DPI      int      `json:"dpi"`
	W        int      `json:"w"`
	H        int      `json:"h"`
	Crop     [4]int   `json:"crop"`   // x0,y0,x1,y1 in the source page image
	Photos   [][4]int `json:"photos"` // picture regions in the cleaned page
	Darkened int      `json:"darkened_lines"`
	Color    bool     `json:"color"`
	// OCRScale is the size of the page-N-ocr.png image relative to the
	// cleaned page (0 = no separate image for text recognition).
	OCRScale float64 `json:"ocr_scale,omitempty"`
}

// OCRPath is the image used for text recognition, next to a cleaned page.
func OCRPath(png string) string {
	return png[:len(png)-len(filepath.Ext(png))] + "-ocr.png"
}

// PaperSize returns the pixel size of a paper at dpi.
func PaperSize(paper string, dpi int) (int, int) {
	switch paper {
	case "a4":
		return int(math.Round(8.2677 * float64(dpi))), int(math.Round(11.6929 * float64(dpi)))
	default:
		return int(8.5 * float64(dpi)), int(11 * float64(dpi))
	}
}

// FindPaper returns the paper rectangle (x0,y0,x1,y1) in m.
func FindPaper(m *img.Img) [4]int {
	g := m.Gray()
	f := 1.0
	if g.W > 600 {
		f = 600 / float64(g.W)
	}
	s := g.Scale(f).GaussBlur(1.5)
	thr := img.Otsu(s.Histogram())
	// paper must be bright; with no dark surround, keep everything
	if thr < 40 {
		return [4]int{0, 0, m.W, m.H}
	}
	mask := make([]bool, s.W*s.H)
	for i, v := range s.Pix {
		mask[i] = float64(v) > thr
	}
	// largest connected bright region
	lab := make([]int32, len(mask))
	best, bestN := int32(0), 0
	var bx [4]int
	next := int32(0)
	stack := make([]int, 0, 1024)
	for i := range mask {
		if !mask[i] || lab[i] != 0 {
			continue
		}
		next++
		lab[i] = next
		stack = append(stack[:0], i)
		n := 0
		b := [4]int{s.W, s.H, 0, 0}
		for len(stack) > 0 {
			p := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			n++
			x, y := p%s.W, p/s.W
			b[0], b[1] = min(b[0], x), min(b[1], y)
			b[2], b[3] = max(b[2], x+1), max(b[3], y+1)
			for _, q := range [4]int{p - 1, p + 1, p - s.W, p + s.W} {
				if q < 0 || q >= len(mask) || lab[q] != 0 || !mask[q] {
					continue
				}
				if (q == p-1 && x == 0) || (q == p+1 && x == s.W-1) {
					continue
				}
				lab[q] = next
				stack = append(stack, q)
			}
		}
		if n > bestN {
			best, bestN, bx = next, n, b
		}
	}
	_ = best
	if bestN == 0 {
		return [4]int{0, 0, m.W, m.H}
	}
	// shrink edges past shadows: an edge row/column must be mostly paper-bright
	paper := paperLevel(s, bx)
	ok := func(vals []float64) bool {
		bright := 0
		for _, v := range vals {
			if v > 0.88*paper {
				bright++
			}
		}
		return float64(bright) > 0.6*float64(len(vals))
	}
	col := func(x int) []float64 {
		var v []float64
		for y := bx[1]; y < bx[3]; y++ {
			v = append(v, float64(s.Pix[y*s.W+x]))
		}
		return v
	}
	row := func(y int) []float64 {
		var v []float64
		for x := bx[0]; x < bx[2]; x++ {
			v = append(v, float64(s.Pix[y*s.W+x]))
		}
		return v
	}
	lim := 0.08
	for i := 0; i < int(lim*float64(s.W)) && bx[2]-bx[0] > 10 && !ok(col(bx[0])); i++ {
		bx[0]++
	}
	for i := 0; i < int(lim*float64(s.W)) && bx[2]-bx[0] > 10 && !ok(col(bx[2]-1)); i++ {
		bx[2]--
	}
	for i := 0; i < int(lim*float64(s.H)) && bx[3]-bx[1] > 10 && !ok(row(bx[1])); i++ {
		bx[1]++
	}
	for i := 0; i < int(lim*float64(s.H)) && bx[3]-bx[1] > 10 && !ok(row(bx[3]-1)); i++ {
		bx[3]--
	}
	// one more sample of inset to clear the anti-aliased edge
	r := [4]int{
		int(float64(bx[0]+1) / f), int(float64(bx[1]+1) / f),
		int(float64(bx[2]-1) / f), int(float64(bx[3]-1) / f),
	}
	r[0], r[1] = max(0, r[0]), max(0, r[1])
	r[2], r[3] = min(m.W, r[2]), min(m.H, r[3])
	if r[2]-r[0] < m.W/5 || r[3]-r[1] < m.H/5 {
		return [4]int{0, 0, m.W, m.H}
	}
	return r
}

func paperLevel(s *img.Img, b [4]int) float64 {
	var vs []float64
	for y := b[1]; y < b[3]; y += 2 {
		for x := b[0]; x < b[2]; x += 2 {
			vs = append(vs, float64(s.Pix[y*s.W+x]))
		}
	}
	return img.Percentile(vs, 0.9)
}

type grid struct {
	nx, ny, bs int
	v          []float64
}

func (g grid) at(x, y int) float64 { return g.v[y*g.nx+x] }

// sample bilinearly at image position
func (g grid) sample(x, y float64) float64 {
	fx := x/float64(g.bs) - 0.5
	fy := y/float64(g.bs) - 0.5
	x0 := int(math.Floor(fx))
	y0 := int(math.Floor(fy))
	tx, ty := fx-float64(x0), fy-float64(y0)
	c := func(x, y int) float64 {
		return g.at(img.Clampi(x, 0, g.nx-1), img.Clampi(y, 0, g.ny-1))
	}
	return (c(x0, y0)*(1-tx)+c(x0+1, y0)*tx)*(1-ty) + (c(x0, y0+1)*(1-tx)+c(x0+1, y0+1)*tx)*ty
}

// Flatten makes the paper evenly white. It returns the flattened image and
// the picture mask grid (true = photo/drawing block, left un-whitened).
func Flatten(m *img.Img) (*img.Img, []bool, grid) {
	g := m.Gray()
	bs := max(16, m.W/48)
	nx, ny := (m.W+bs-1)/bs, (m.H+bs-1)/bs
	bg := grid{nx: nx, ny: ny, bs: bs, v: make([]float64, nx*ny)}
	trusted := make([]bool, nx*ny)
	mid := make([]float64, nx*ny)
	white := make([]float64, nx*ny)
	var all []float64
	for by := 0; by < ny; by++ {
		for bx := 0; bx < nx; bx++ {
			var h [256]int
			n := 0
			for y := by * bs; y < min(m.H, (by+1)*bs); y++ {
				for x := bx * bs; x < min(m.W, (bx+1)*bs); x++ {
					h[img.Clampi(int(g.Pix[y*m.W+x]), 0, 255)]++
					n++
				}
			}
			p95 := img.HistPercentile(h, 0.95)
			p50 := img.HistPercentile(h, 0.5)
			mids := 0
			for i := 50; i <= 200; i++ {
				mids += h[i]
			}
			whites := 0
			for i := int(p95 * 0.85); i < 256; i++ {
				whites += h[i]
			}
			k := by*nx + bx
			white[k] = float64(whites) / float64(max(1, n))
			bg.v[k] = p95
			mid[k] = float64(mids) / float64(max(1, n))
			// a block is a good background sample when most of it is near its bright level
			trusted[k] = p50 > p95-25
			all = append(all, p95)
		}
	}
	paper := img.Percentile(all, 0.8)
	for k := range trusted {
		if bg.v[k] < 0.55*paper {
			trusted[k] = false
		}
	}
	// fill untrusted blocks by repeated neighbour averaging
	filled := append([]bool(nil), trusted...)
	anyTrusted := false
	for _, t := range trusted {
		anyTrusted = anyTrusted || t
	}
	if !anyTrusted {
		for k := range bg.v {
			bg.v[k] = paper
			filled[k] = true
		}
	}
	for it := 0; it < nx+ny; it++ {
		changed := false
		nv := append([]float64(nil), bg.v...)
		nf := append([]bool(nil), filled...)
		for by := 0; by < ny; by++ {
			for bx := 0; bx < nx; bx++ {
				k := by*nx + bx
				if filled[k] {
					continue
				}
				s, c := 0.0, 0
				for dy := -1; dy <= 1; dy++ {
					for dx := -1; dx <= 1; dx++ {
						x, y := bx+dx, by+dy
						if x < 0 || y < 0 || x >= nx || y >= ny || !filled[y*nx+x] {
							continue
						}
						s += bg.v[y*nx+x]
						c++
					}
				}
				if c > 0 {
					nv[k] = s / float64(c)
					nf[k] = true
					changed = true
				}
			}
		}
		bg.v, filled = nv, nf
		if !changed {
			break
		}
	}
	// smooth the background grid
	sm := make([]float64, len(bg.v))
	for by := 0; by < ny; by++ {
		for bx := 0; bx < nx; bx++ {
			s, c := 0.0, 0.0
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					x, y := img.Clampi(bx+dx, 0, nx-1), img.Clampi(by+dy, 0, ny-1)
					w := 1.0
					if dx == 0 && dy == 0 {
						w = 2
					}
					s += w * bg.v[y*nx+x]
					c += w
				}
			}
			sm[by*nx+bx] = s / c
		}
	}
	bg.v = sm

	// picture blocks: lots of mid-tones, in groups
	photo := make([]bool, nx*ny)
	for k := range photo {
		// text, however blurred, always leaves plenty of bare paper in a block
		photo[k] = (mid[k] > 0.35 || (!trusted[k] && mid[k] > 0.2)) && white[k] < 0.3
	}
	photo = keepLarge(photo, nx, ny, 6)
	photo = dilate(photo, nx, ny)

	out := img.New(m.W, m.H, m.C)
	img.ParallelFor(m.H, func(y int) {
		for x := 0; x < m.W; x++ {
			b := bg.sample(float64(x), float64(y))
			gain := float32(255 / math.Max(40, b))
			if gain > 3 {
				gain = 3
			}
			i := (y*m.W + x) * m.C
			for c := 0; c < m.C; c++ {
				out.Pix[i+c] = m.Pix[i+c] * gain
			}
		}
	})
	// whiten paper texture outside pictures, with soft mask edges
	soft := softMask(photo, nx, ny, bs, m.W, m.H)
	// black point of the ink outside pictures: faint (blurred) text is
	// stretched so its darkest strokes become black
	var hist [256]int
	for y := 0; y < m.H; y += 2 {
		for x := 0; x < m.W; x += 2 {
			if soft[y*m.W+x] < 0.5 {
				hist[img.Clampi(int(out.Lum(x, y)), 0, 255)]++
			}
		}
	}
	inkN := 0
	for i := 0; i < 200; i++ {
		inkN += hist[i]
	}
	black := float32(12)
	if inkN > 100 {
		acc, target := 0, inkN/50 // darkest 2% of ink pixels
		for i := 0; i < 200; i++ {
			acc += hist[i]
			if acc >= target {
				black = float32(min(130, max(12, i)))
				break
			}
		}
	}
	levels := func(v float32) float32 { return levelsBW(v, black) }
	img.ParallelFor(m.H, func(y int) {
		for x := 0; x < m.W; x++ {
			a := soft[y*m.W+x] // 1 = picture
			i := (y*m.W + x) * m.C
			for c := 0; c < m.C; c++ {
				v := out.Pix[i+c]
				w := levels(v)
				out.Pix[i+c] = a*v + (1-a)*w
			}
		}
	})
	out.Clamp()
	return out, photo, bg
}

// levelsBW pushes near-white to white and the ink black point to black.
func levelsBW(v, black float32) float32 {
	const white = 228
	t := (v - black) / (white - black)
	if t <= 0 {
		return 0
	}
	if t >= 1 {
		return 255
	}
	return 255 * float32(math.Pow(float64(t), 1.05))
}

func keepLarge(m []bool, nx, ny, minN int) []bool {
	out := make([]bool, len(m))
	seen := make([]bool, len(m))
	for i := range m {
		if !m[i] || seen[i] {
			continue
		}
		comp := []int{i}
		seen[i] = true
		for j := 0; j < len(comp); j++ {
			p := comp[j]
			x, y := p%nx, p/nx
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				xx, yy := x+d[0], y+d[1]
				if xx < 0 || yy < 0 || xx >= nx || yy >= ny {
					continue
				}
				q := yy*nx + xx
				if m[q] && !seen[q] {
					seen[q] = true
					comp = append(comp, q)
				}
			}
		}
		if len(comp) >= minN {
			for _, p := range comp {
				out[p] = true
			}
		}
	}
	return out
}

func dilate(m []bool, nx, ny int) []bool {
	out := append([]bool(nil), m...)
	for y := 0; y < ny; y++ {
		for x := 0; x < nx; x++ {
			if !m[y*nx+x] {
				continue
			}
			for dy := -1; dy <= 1; dy++ {
				for dx := -1; dx <= 1; dx++ {
					xx, yy := x+dx, y+dy
					if xx >= 0 && yy >= 0 && xx < nx && yy < ny {
						out[yy*nx+xx] = true
					}
				}
			}
		}
	}
	return out
}

func softMask(photo []bool, nx, ny, bs, w, h int) []float32 {
	g := grid{nx: nx, ny: ny, bs: bs, v: make([]float64, nx*ny)}
	for i, p := range photo {
		if p {
			g.v[i] = 1
		}
	}
	out := make([]float32, w*h)
	img.ParallelFor(h, func(y int) {
		for x := 0; x < w; x++ {
			v := g.sample(float64(x), float64(y))
			out[y*w+x] = float32(math.Min(1, v*1.5))
		}
	})
	return out
}

// photoRects converts picture blocks into rectangles (connected groups).
func photoRects(photo []bool, nx, ny, bs int, sx, sy, ox, oy float64) [][4]int {
	seen := make([]bool, len(photo))
	var rects [][4]int
	for i := range photo {
		if !photo[i] || seen[i] {
			continue
		}
		b := [4]int{nx, ny, 0, 0}
		q := []int{i}
		seen[i] = true
		for j := 0; j < len(q); j++ {
			p := q[j]
			x, y := p%nx, p/nx
			b[0], b[1], b[2], b[3] = min(b[0], x), min(b[1], y), max(b[2], x+1), max(b[3], y+1)
			for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				xx, yy := x+d[0], y+d[1]
				if xx < 0 || yy < 0 || xx >= nx || yy >= ny {
					continue
				}
				k := yy*nx + xx
				if photo[k] && !seen[k] {
					seen[k] = true
					q = append(q, k)
				}
			}
		}
		rects = append(rects, [4]int{
			int(float64(b[0]*bs)*sx + ox), int(float64(b[1]*bs)*sy + oy),
			int(float64(b[2]*bs)*sx + ox), int(float64(b[3]*bs)*sy + oy),
		})
	}
	return rects
}

// colorful reports whether an RGB image has real colour content.
func colorful(m *img.Img) bool {
	if m.C != 3 {
		return false
	}
	var s float64
	n := 0
	for i := 0; i < m.W*m.H; i += 7 {
		p := m.Pix[i*3:]
		mx := math.Max(float64(p[0]), math.Max(float64(p[1]), float64(p[2])))
		mn := math.Min(float64(p[0]), math.Min(float64(p[1]), float64(p[2])))
		s += mx - mn
		n++
	}
	return s/float64(n) > 8
}

// DarkenLines evens out the darkness of text lines outside pictures.
// It returns the number of lines that were darkened.
func DarkenLines(m *img.Img, isPhoto func(x, y int) bool) int {
	g := m.Gray()
	// ink per row
	rowInk := make([]int, m.H)
	for y := 0; y < m.H; y++ {
		for x := 0; x < m.W; x++ {
			if g.Pix[y*m.W+x] < 170 && !isPhoto(x, y) {
				rowInk[y]++
			}
		}
	}
	minInk := max(3, m.W/400)
	type band struct {
		y0, y1 int
		dark   float64
	}
	var bands []band
	for y := 0; y < m.H; {
		if rowInk[y] < minInk {
			y++
			continue
		}
		y0 := y
		for y < m.H && rowInk[y] >= minInk {
			y++
		}
		if y-y0 >= 6 {
			bands = append(bands, band{y0: y0, y1: y})
		}
	}
	if len(bands) < 3 {
		return 0
	}
	for i := range bands {
		var vs []float64
		b := &bands[i]
		for y := b.y0; y < b.y1; y++ {
			for x := 0; x < m.W; x++ {
				v := g.Pix[y*m.W+x]
				if v < 170 && !isPhoto(x, y) {
					vs = append(vs, float64(v))
				}
			}
		}
		b.dark = img.Percentile(vs, 0.1)
	}
	ds := make([]float64, len(bands))
	for i, b := range bands {
		ds[i] = b.dark
	}
	sort.Float64s(ds)
	target := ds[len(ds)/3] // the darker third sets the standard
	count := 0
	for _, b := range bands {
		if b.dark <= target+12 {
			continue
		}
		k := float32((255 - target) / math.Max(1, 255-b.dark))
		if k > 3 {
			k = 3
		}
		count++
		pad := 3
		for y := max(0, b.y0-pad); y < min(m.H, b.y1+pad); y++ {
			// feather the band edges
			f := float32(1)
			if y < b.y0 {
				f = float32(y-(b.y0-pad)) / float32(pad)
			} else if y >= b.y1 {
				f = float32(b.y1+pad-y) / float32(pad)
			}
			kk := 1 + (k-1)*f
			for x := 0; x < m.W; x++ {
				if isPhoto(x, y) {
					continue
				}
				i := (y*m.W + x) * m.C
				for c := 0; c < m.C; c++ {
					v := 255 - (255-m.Pix[i+c])*kk
					if v < 0 {
						v = 0
					}
					m.Pix[i+c] = v
				}
			}
		}
	}
	return count
}

// Page cleans one page image and writes the cleaned PNG plus its .json.
func Page(src, dst string, o Options) (Info, error) {
	m, err := img.Load(src)
	if err != nil {
		return Info{}, err
	}
	if o.DPI == 0 {
		o.DPI = 300
	}
	var info Info
	crop := [4]int{0, 0, m.W, m.H}
	if !o.NoCrop {
		crop = FindPaper(m)
	}
	info.Crop = crop
	m = m.Crop(crop[0], crop[1], crop[2], crop[3])
	if m.C == 3 && !(o.KeepRGB && colorful(m)) {
		m = m.Gray()
	}
	info.Color = m.C == 3
	flat, photo, bg := Flatten(m)

	paper := o.Paper
	aspect := float64(m.H) / float64(m.W)
	if paper == "" || paper == "auto" {
		if math.Abs(aspect-1.414) < math.Abs(aspect-1.294) {
			paper = "a4"
		} else {
			paper = "letter"
		}
	}
	pw, ph := PaperSize(paper, o.DPI)
	s := math.Min(float64(pw)/float64(m.W), float64(ph)/float64(m.H))
	w, h := int(math.Round(float64(m.W)*s)), int(math.Round(float64(m.H)*s))
	scaled := flat.Resize(w, h)
	if s > 1.2 {
		scaled = scaled.Unsharp(s*0.7, 0.8)
		scaled.Clamp()
	}
	out := img.NewFilled(pw, ph, m.C, 255)
	ox, oy := (pw-w)/2, (ph-h)/2
	out.Paste(scaled, ox, oy)

	info.Photos = photoRects(photo, bg.nx, bg.ny, bg.bs, s, s, float64(ox), float64(oy))
	isPhoto := func(x, y int) bool {
		for _, r := range info.Photos {
			if x >= r[0] && x < r[2] && y >= r[1] && y < r[3] {
				return true
			}
		}
		return false
	}
	if o.Darken {
		info.Darkened = DarkenLines(out, isPhoto)
	}
	info.Paper, info.DPI, info.W, info.H = paper, o.DPI, pw, ph

	if s > 1.3 {
		q, err := writeOCRImage(m, OCRPath(dst), s, w, h, pw, ph, ox, oy)
		if err != nil {
			return info, err
		}
		info.OCRScale = q
	} else {
		os.Remove(OCRPath(dst))
	}
	if err := out.Save(dst); err != nil {
		return info, err
	}
	b, _ := json.MarshalIndent(info, "", " ")
	return info, os.WriteFile(jsonPath(dst), b, 0o644)
}

func jsonPath(png string) string {
	return png[:len(png)-len(filepath.Ext(png))] + ".json"
}

// LoadInfo reads the .json written next to a cleaned page.
func LoadInfo(png string) (Info, error) {
	var in Info
	b, err := os.ReadFile(jsonPath(png))
	if err != nil {
		return in, err
	}
	return in, json.Unmarshal(b, &in)
}

// Describe formats an Info for logs.
func (in Info) Describe() string {
	return fmt.Sprintf("%s %dx%d, %d picture regions, %d lines darkened", in.Paper, in.W, in.H, len(in.Photos), in.Darkened)
}

// sample returns up to n evenly spaced values of p, as float64.
func sample(p []float32, n int) []float64 {
	step := max(1, len(p)/n)
	out := make([]float64, 0, len(p)/step+1)
	for i := 0; i < len(p); i += step {
		out = append(out, float64(p[i]))
	}
	return out
}

// writeOCRImage writes the copy of a page used for text recognition when
// the page was enlarged a lot (low-resolution video). Recognition does
// better on an image that is not sharpened, levelled or enlarged beyond
// the source, so this has the same crop and place on the page as the
// cleaned page but the source's own resolution. It returns its scale
// relative to the cleaned page.
func writeOCRImage(m *img.Img, path string, s float64, w, h, pw, ph, ox, oy int) (float64, error) {
	q := math.Min(1, 1/s)
	g := m
	if g.C == 3 {
		g = g.Gray()
	}
	sz := func(v int) int { return max(1, int(math.Round(float64(v)*q))) }
	paper := float32(img.Percentile(sample(g.Pix, 20000), 0.9))
	out := img.NewFilled(sz(pw), sz(ph), 1, paper)
	out.Paste(g.Resize(sz(w), sz(h)), int(math.Round(float64(ox)*q)), int(math.Round(float64(oy)*q)))
	return q, out.Save(path)
}
