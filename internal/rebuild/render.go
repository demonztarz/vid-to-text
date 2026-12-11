package rebuild

import (
	"math"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/pdf"
)

// Run is a piece of text placed on the page (pixel units).
type Run struct {
	Face string
	Size float64
	X, Y float64 // baseline start
	HS   float64 // horizontal scale
	Enc  []byte
}

func clampF(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }

// typicalHS is the median ratio of recognised word widths to font widths
// over the page's longer body lines.
func (m *Model) typicalHS() float64 {
	if m.bodyHS > 0 {
		return m.bodyHS
	}
	var rs []float64
	for _, l := range m.Lines {
		if l.Deleted || l.Style != Body || len(l.Words) < 5 || l.Size <= 0 {
			continue
		}
		ft := fonts.Get(m.Face(l))
		var sb, sn float64
		for _, w := range l.Words {
			sb += float64(w.Box[2] - w.Box[0])
			sn += ft.WidthStr(w.Text, l.Size)
		}
		if sn > 0 {
			rs = append(rs, sb/sn)
		}
	}
	m.bodyHS = 1
	if len(rs) > 0 {
		m.bodyHS = clampF(img.Median(rs), 0.75, 1.25)
	}
	return m.bodyHS
}

// isLeaderWord reports whether a word is (mostly) leader dots.
func isLeaderWord(t string) bool {
	if reDots.MatchString(t) {
		return true
	}
	dots := strings.Count(t, ".") + strings.Count(t, "·")
	return len(t) >= 4 && dots*10 >= len(t)*7
}

// Runs lays out one line.
func (m *Model) Runs(l *TLine) []Run {
	face := m.Face(l)
	ft := fonts.Get(face)
	size := l.Size
	if size <= 0 {
		size = m.BodySize
	}
	if l.Style == TOC {
		return m.tocRuns(l, ft, face, size)
	}
	boxW := float64(l.Box[2] - l.Box[0])
	if !l.Edited && len(l.Words) > 0 {
		var sumBox, sumNat float64
		encs := make([][]byte, len(l.Words))
		for i, w := range l.Words {
			encs[i] = fonts.Encode(w.Text)
			sumBox += float64(w.Box[2] - w.Box[0])
			sumNat += ft.Width(encs[i], size)
		}
		hs := 1.0
		if sumNat > 0 {
			hs = clampF(sumBox/sumNat, 0.7, 1.35)
		}
		// stay close to the page's typical width scale: blurred word
		// boxes of short or punctuated lines are unreliable
		med := m.typicalHS()
		tol := 0.08
		if l.Style != Body {
			tol = 0.15
		}
		hs = clampF(hs, med*(1-tol), med*(1+tol))
		var runs []Run
		space := ft.Widths[' '] * size
		for i, w := range l.Words {
			whs := hs
			nat := ft.Width(encs[i], size) * whs
			bx1 := w.Box[2]
			if i+1 < len(l.Words) && bx1 > l.Words[i+1].Box[0] {
				bx1 = l.Words[i+1].Box[0] // recognition boxes sometimes overrun
			}
			x := float64(w.Box[0]) + (float64(bx1-w.Box[0])-nat)/2
			x = math.Max(x, float64(w.Box[0])-0.15*size)
			// never run into the next word: squeeze this one if needed
			if i+1 < len(l.Words) {
				limit := float64(l.Words[i+1].Box[0]) - 0.5*space
				if x+nat > limit && nat > 0 {
					x = math.Min(x, float64(w.Box[0]))
					whs = math.Max(0.6, math.Min(whs, whs*(limit-x)/nat))
				}
			}
			runs = append(runs, Run{face, size, x, l.Baseline, whs, encs[i]})
		}
		return runs
	}
	// edited text: set as a line inside the original box
	words := strings.Fields(l.Text)
	if len(words) == 0 {
		return nil
	}
	enc := fonts.Encode(strings.Join(words, " "))
	nat := ft.Width(enc, size)
	colW := float64(m.Column[1] - m.Column[0])
	x := float64(l.Box[0])
	if nat > boxW {
		hs := math.Max(0.7, boxW/nat)
		return []Run{{face, size, x, l.Baseline, hs, enc}}
	}
	justify := l.Style == Body && len(words) >= 3 && colW > 0 && boxW >= 0.9*colW
	if justify {
		var encs [][]byte
		var wsum float64
		for _, w := range words {
			e := fonts.Encode(w)
			encs = append(encs, e)
			wsum += ft.Width(e, size)
		}
		gap := (boxW - wsum) / float64(len(words)-1)
		if gap < 1.2*size {
			var runs []Run
			for i, e := range encs {
				runs = append(runs, Run{face, size, x, l.Baseline, 1, e})
				x += ft.Width(e, size) + gap
				_ = i
			}
			return runs
		}
	}
	hs := clampF(boxW/nat, 0.85, 1.1)
	if l.Style == Heading || l.Style == PageNum || isCentered(l, m.Column) {
		x = float64(l.Box[0]+l.Box[2])/2 - nat*hs/2
	}
	return []Run{{face, size, x, l.Baseline, hs, enc}}
}

func (m *Model) tocRuns(l *TLine, ft *fonts.Font, face string, size float64) []Run {
	type part struct {
		text   string
		x0, x1 float64
	}
	var title []part
	var num *part
	if !l.Edited && len(l.Words) > 0 {
		tw, nw := tocWords(l)
		if nw != nil {
			num = &part{nw.Text, float64(nw.Box[0]), float64(nw.Box[2])}
		}
		for _, w := range tw {
			if w.Text == "" {
				continue
			}
			title = append(title, part{w.Text, float64(w.Box[0]), float64(w.Box[0]) + math.Min(float64(w.Box[2]-w.Box[0]), ft.WidthStr(w.Text, size)*1.3)})
		}
	} else {
		t := strings.TrimSpace(l.Text)
		mnum := reNumEnd.FindStringIndex(t)
		var numText string
		if mnum != nil {
			numText = strings.TrimSpace(t[mnum[0]:])
			t = t[:mnum[0]]
		}
		t = strings.TrimSpace(reLeader.ReplaceAllString(t, " "))
		t = strings.TrimRight(t, ".· ")
		title = []part{{t, float64(l.Box[0]), float64(l.Box[0]) + ft.WidthStr(t, size)}}
		if numText != "" {
			w := ft.WidthStr(numText, size)
			num = &part{numText, float64(l.Box[2]) - w, float64(l.Box[2])}
		}
	}
	var runs []Run
	titleEnd := float64(l.Box[0])
	// one horizontal scale for the whole title
	hs := 1.0
	if !l.Edited {
		var sb, sn float64
		for _, p := range title {
			sb += p.x1 - p.x0
			sn += ft.WidthStr(p.text, size)
		}
		if sn > 0 {
			hs = clampF(sb/sn, 0.85, 1.15)
		}
	}
	for _, p := range title {
		enc := fonts.Encode(p.text)
		nat := ft.Width(enc, size)
		runs = append(runs, Run{face, size, p.x0, l.Baseline, hs, enc})
		titleEnd = math.Max(titleEnd, p.x0+nat*hs)
	}
	if num != nil {
		enc := fonts.Encode(num.text)
		nat := ft.Width(enc, size)
		// page numbers are right-aligned on their right edge
		runs = append(runs, Run{face, size, num.x1 - nat, l.Baseline, 1, enc})
		// leader dots on a fixed grid so they line up from line to line
		pitch := 0.5 * size
		start := titleEnd + 0.4*size
		end := num.x1 - nat - 0.4*size
		dotW := ft.Widths['.'] * size
		first := math.Ceil(start/pitch) * pitch
		var dots []byte
		for x := first; x+dotW <= end; x += pitch {
			dots = append(dots, '.')
		}
		if len(dots) > 0 {
			hs := pitch / (ft.Widths['.'] * size)
			runs = append(runs, Run{face, size, first, l.Baseline, hs, dots})
		}
	}
	return runs
}

// imageRegions lists the parts of the scan copied as pictures.
func (m *Model) imageRegions() [][4]int {
	var rs [][4]int
	rs = append(rs, m.Figures...)
	rs = append(rs, m.DropCaps...)
	for _, l := range m.Live() {
		if l.AsImage {
			rs = append(rs, expand(l.Box, 2, m.W, m.H))
		}
	}
	return rs
}

func (m *Model) isPhoto(r [4]int) bool {
	for _, p := range m.Photos {
		if overlaps(p, r) {
			return true
		}
	}
	return false
}

// Raster draws the rebuilt page as an image.
func (m *Model) Raster(page *img.Img) *img.Img {
	c := 1
	if page != nil && page.C == 3 {
		c = 3
	}
	out := img.NewFilled(m.W, m.H, c, 255)
	if page != nil {
		for _, r := range m.imageRegions() {
			out.Paste(page.Crop(r[0], r[1], r[2], r[3]), r[0], r[1])
		}
	}
	for _, r := range m.Rules {
		hw := math.Max(0.5, r.Width/2)
		x0, x1 := math.Min(r.X0, r.X1), math.Max(r.X0, r.X1)
		y0, y1 := math.Min(r.Y0, r.Y1), math.Max(r.Y0, r.Y1)
		if y0 == y1 {
			y0, y1 = y0-hw, y1+hw
		} else {
			x0, x1 = x0-hw, x1+hw
		}
		for y := int(math.Round(y0)); y < int(math.Round(y1)); y++ {
			for x := int(math.Round(x0)); x < int(math.Round(x1)); x++ {
				if x >= 0 && y >= 0 && x < out.W && y < out.H {
					for k := 0; k < c; k++ {
						out.Pix[(y*out.W+x)*c+k] = 0
					}
				}
			}
		}
	}
	for _, l := range m.Live() {
		if l.AsImage {
			continue
		}
		for _, r := range m.Runs(l) {
			fonts.Get(r.Face).Draw(out, r.Enc, r.X, r.Y, r.Size, r.HS, 0)
		}
	}
	return out
}

// WritePDF adds the rebuilt page to a PDF.
func (m *Model) WritePDF(w *pdf.Writer, page *img.Img) error {
	k := 72 / float64(m.DPI)
	pw, ph := float64(m.W)*k, float64(m.H)*k
	p := w.NewPage(pw, ph)
	if page != nil {
		for _, r := range m.imageRegions() {
			crop := page.Crop(r[0], r[1], r[2], r[3])
			mode := pdf.Lossless
			if m.isPhoto(r) {
				mode = pdf.JPEG
			}
			im, err := w.AddImage(crop, mode, 85)
			if err != nil {
				return err
			}
			p.DrawImage(im, float64(r[0])*k, ph-float64(r[1]+crop.H)*k, float64(crop.W)*k, float64(crop.H)*k)
		}
	}
	for _, r := range m.Rules {
		p.Line(r.X0*k, ph-r.Y0*k, r.X1*k, ph-r.Y1*k, math.Max(0.25, r.Width*k), 0)
	}
	// lines kept as pictures still carry their words, invisibly, so that
	// they can be searched and copied
	for _, l := range m.Live() {
		for _, r := range m.Runs(l) {
			p.Text(r.Face, r.Size*k, r.X*k, ph-r.Y*k, r.HS, r.Enc, l.AsImage, 0)
		}
	}
	p.Finish()
	return nil
}

// inkF1 scores how well two ink masks agree: the F1 of ink pixels that
// have ink in the other mask within tol pixels (1 = identical).
func inkF1(om, rm []bool, W, H, tol int) float64 {
	od := dilateMask(om, W, H, tol)
	rd := dilateMask(rm, W, H, tol)
	var oN, rN, oHit, rHit int
	for i := range om {
		if om[i] {
			oN++
			if rd[i] {
				oHit++
			}
		}
		if rm[i] {
			rN++
			if od[i] {
				rHit++
			}
		}
	}
	if oN+rN == 0 {
		return 1
	}
	rec := float64(oHit) / math.Max(1, float64(oN))
	prec := float64(rHit) / math.Max(1, float64(rN))
	if rec+prec == 0 {
		return 0
	}
	return 2 * rec * prec / (rec + prec)
}

// dilate a boolean mask by radius r (square), via an integral image.
func dilateMask(mask []bool, w, h, r int) []bool {
	ii := make([]int32, (w+1)*(h+1))
	for y := 0; y < h; y++ {
		var row int32
		for x := 0; x < w; x++ {
			if mask[y*w+x] {
				row++
			}
			ii[(y+1)*(w+1)+x+1] = ii[y*(w+1)+x+1] + row
		}
	}
	out := make([]bool, w*h)
	for y := 0; y < h; y++ {
		y0, y1 := max(0, y-r), min(h, y+r+1)
		for x := 0; x < w; x++ {
			x0, x1 := max(0, x-r), min(w, x+r+1)
			s := ii[y1*(w+1)+x1] - ii[y0*(w+1)+x1] - ii[y1*(w+1)+x0] + ii[y0*(w+1)+x0]
			out[y*w+x] = s > 0
		}
	}
	return out
}

// Check compares the rebuilt page with the original. It returns an overlay
// image (original-only ink red, rebuilt-only ink blue, shared ink black)
// and a match score from 0 to 1 (F1 of ink with a small position tolerance).
func Check(orig, rebuilt *img.Img) (*img.Img, float64) {
	W, H := orig.W, orig.H
	if rebuilt.W != W || rebuilt.H != H {
		rebuilt = rebuilt.Resize(W, H)
	}
	score := inkF1(inkMask(orig, 128), inkMask(rebuilt, 128), W, H, max(2, W/600))
	ov := img.New(W, H, 3)
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			o := orig.Lum(x, y)
			r := rebuilt.Lum(x, y)
			i := (y*W + x) * 3
			ov.Pix[i] = r
			ov.Pix[i+1] = min(o, r)
			ov.Pix[i+2] = o
		}
	}
	return ov, score
}
