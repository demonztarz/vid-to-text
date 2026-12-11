// Package track measures how far the page moves between video frames,
// detects blended (ghosted) frames and finds the pages in the scroll.
package track

import (
	"math"

	"github.com/demonztarz/vid-to-text/internal/img"
)

// pyramid holds successively halved gray images; level 0 is full size.
type pyramid []*img.Img

func half(m *img.Img) *img.Img {
	w, h := m.W/2, m.H/2
	o := img.New(w, h, 1)
	for y := 0; y < h; y++ {
		r0 := m.Pix[(2*y)*m.W:]
		r1 := m.Pix[(2*y+1)*m.W:]
		for x := 0; x < w; x++ {
			o.Pix[y*w+x] = (r0[2*x] + r0[2*x+1] + r1[2*x] + r1[2*x+1]) / 4
		}
	}
	return o
}

func buildPyramid(g *img.Img, minH int) pyramid {
	p := pyramid{g}
	for p[len(p)-1].H/2 >= minH && p[len(p)-1].W/2 >= 32 {
		p = append(p, half(p[len(p)-1]))
	}
	return p
}

// ssd computes the mean squared difference between b(x,y) and a(x+dx,y+dy)
// over their overlap, sampling every `step` pixels. It also returns the
// overlap fraction (of b's height).
func ssd(a, b *img.Img, dx, dy, step int) (float64, float64) {
	y0 := max(0, -dy)
	y1 := min(b.H, a.H-dy)
	x0 := max(0, -dx)
	x1 := min(b.W, a.W-dx)
	if y1-y0 < 4 || x1-x0 < 4 {
		return math.Inf(1), 0
	}
	var s float64
	n := 0
	for y := y0; y < y1; y += step {
		br := b.Pix[y*b.W:]
		ar := a.Pix[(y+dy)*a.W:]
		for x := x0; x < x1; x += step {
			d := float64(br[x] - ar[x+dx])
			s += d * d
			n++
		}
	}
	return s / float64(n), float64(y1-y0) / float64(b.H)
}

// Estimate is a measured displacement: content at row y of frame b was at
// row y+DY (and column x+DX) of frame a.
type Estimate struct {
	DX, DY  float64
	Err     float64 // residual mean squared difference at the optimum
	Texture float64 // variance of the frame: low means a blank view
	OK      bool
}

// vTexture is the mean squared vertical gradient: only horizontal
// structure (text lines, edges across the scroll) tells vertical motion.
// Static side margins and blank paper score near zero.
func vTexture(m *img.Img) float64 {
	var s float64
	for y := 1; y < m.H; y++ {
		r0 := m.Pix[(y-1)*m.W:]
		r1 := m.Pix[y*m.W:]
		for x := 0; x < m.W; x++ {
			d := float64(r1[x] - r0[x])
			s += d * d
		}
	}
	return s / float64(m.W*(m.H-1))
}

// Matcher estimates displacement between pyramids.
type Matcher struct {
	MaxShiftFrac float64 // largest vertical move per frame, as a fraction of height
	MaxDX        int     // largest horizontal jitter (full-res pixels)
	MinOverlap   float64
}

// DefaultMatcher suits ordinary scroll recordings.
func DefaultMatcher() Matcher { return Matcher{MaxShiftFrac: 0.6, MaxDX: 8, MinOverlap: 0.3} }

// Match estimates the displacement of b relative to a. predDY/predDX is
// the expected move (from previous frames); errFloor is the typical
// full-resolution residual of good matches so far (0 if unknown).
//
// The search near the prediction runs at half resolution, fine enough to
// tell apart repeating text lines (contents pages, tables). Only when that
// fails (window edge, or residual well above the noise floor) is a full
// coarse-to-fine search made, and it must be clearly better to win.
func (mt Matcher) Match(pa, pb pyramid, predDY, predDX, errFloor float64) Estimate {
	top := min(len(pa), len(pb)) - 1
	tex := vTexture(pb[min(top, 2)])

	// search a window at one level; returns best integer shift at that level
	search := func(lvl, cy0, cy1, cx0, cx1, step int) (int, int, float64) {
		a, b := pa[lvl], pb[lvl]
		best := math.Inf(1)
		bx, by := 0, 0
		for dy := cy0; dy <= cy1; dy++ {
			for dx := cx0; dx <= cx1; dx++ {
				e, ov := ssd(a, b, dx, dy, step)
				if ov < mt.MinOverlap {
					continue
				}
				e *= 1 + 1e-4*math.Abs(float64(dy))
				if e < best {
					best, bx, by = e, dx, dy
				}
			}
		}
		return bx, by, best
	}
	// refine from level lvl down to full resolution, then sub-pixel
	refine := func(lvl, bx, by int) (Estimate, bool) {
		for l := lvl - 1; l >= 0; l-- {
			step := 1
			if l == 0 {
				step = 2
			}
			nx, ny, e := search(l, by*2-2, by*2+2, bx*2-2, bx*2+2, step)
			if math.IsInf(e, 1) {
				return Estimate{}, false
			}
			bx, by = nx, ny
		}
		a, b := pa[0], pb[0]
		fit := func(em, e0, ep float64) float64 {
			den := em - 2*e0 + ep
			if den <= 1e-9 {
				return 0
			}
			return math.Max(-0.5, math.Min(0.5, 0.5*(em-ep)/den))
		}
		e0, _ := ssd(a, b, bx, by, 2)
		eym, _ := ssd(a, b, bx, by-1, 2)
		eyp, _ := ssd(a, b, bx, by+1, 2)
		exm, _ := ssd(a, b, bx-1, by, 2)
		exp, _ := ssd(a, b, bx+1, by, 2)
		if math.IsInf(e0, 1) {
			return Estimate{}, false
		}
		return Estimate{DX: float64(bx) + fit(exm, e0, exp), DY: float64(by) + fit(eym, e0, eyp),
			Err: e0, Texture: tex, OK: true}, true
	}

	var est Estimate
	ok := false
	poor := true
	if errFloor > 0 || predDY != 0 {
		// narrow search at half resolution: ±8 levels-1 px around the prediction
		l := min(1, top)
		f := float64(int(1) << l)
		py := int(math.Round(predDY / f))
		px := int(math.Round(predDX / f))
		const win = 8
		bx, by, e := search(l, py-win, py+win, px-2, px+2, 2)
		if !math.IsInf(e, 1) {
			est, ok = refine(l, bx, by)
			poor = !ok || by == py-win || by == py+win || (errFloor > 0 && est.Err > 3*errFloor+10)
		}
	}
	if poor {
		scale := 1 << top
		maxDY := int(mt.MaxShiftFrac * float64(pb[top].H))
		maxDX := max(1, mt.MaxDX/scale+1)
		bx, by, e := search(top, -maxDY, maxDY, -maxDX, maxDX, 1)
		if !math.IsInf(e, 1) {
			if wide, wok := refine(top, bx, by); wok && (!ok || wide.Err < 0.7*est.Err) {
				est, ok = wide, true
			}
		}
	}
	est.Texture = tex
	est.OK = ok
	return est
}

// RefineLK improves a translation estimate between a reference image ref
// (in page coordinates) and a frame by Lucas–Kanade iterations. (ox, oy)
// is the position of the frame's top-left corner in ref coordinates. Only
// rows [fy0,fy1) of the frame are used. Returns the refined offset.
func RefineLK(ref, frame *img.Img, ox, oy float64, fy0, fy1 int) (float64, float64, bool) {
	gref := ref
	if gref.C != 1 {
		gref = ref.Gray()
	}
	gf := frame
	if gf.C != 1 {
		gf = frame.Gray()
	}
	fy0 = max(2, fy0)
	fy1 = min(gf.H-2, fy1)
	for it := 0; it < 6; it++ {
		var a11, a12, a22, b1, b2 float64
		n := 0
		for y := fy0; y < fy1; y += 2 {
			ry := float64(y) + oy
			if ry < 2 || ry > float64(gref.H-3) {
				continue
			}
			for x := 2; x < gf.W-2; x += 2 {
				rx := float64(x) + ox
				if rx < 2 || rx > float64(gref.W-3) {
					continue
				}
				gx := float64(gf.Pix[y*gf.W+x+1]-gf.Pix[y*gf.W+x-1]) / 2
				gy := float64(gf.Pix[(y+1)*gf.W+x]-gf.Pix[(y-1)*gf.W+x]) / 2
				if gx == 0 && gy == 0 {
					continue
				}
				e := float64(gref.Bilinear(rx, ry, 0)) - float64(gf.Pix[y*gf.W+x])
				a11 += gx * gx
				a12 += gx * gy
				a22 += gy * gy
				b1 += gx * e
				b2 += gy * e
				n++
			}
		}
		det := a11*a22 - a12*a12
		if n < 100 || det <= 1e-6 {
			return ox, oy, false
		}
		// ref(x+o) - f(x) ≈ ∇f·δ, where δ is the error in o
		ddx := (a22*b1 - a12*b2) / det
		ddy := (a11*b2 - a12*b1) / det
		ox -= ddx
		oy -= ddy
		if math.Abs(ddx) > 3 || math.Abs(ddy) > 3 {
			return ox, oy, false
		}
		if math.Abs(ddx) < 0.005 && math.Abs(ddy) < 0.005 {
			break
		}
	}
	return ox, oy, true
}
