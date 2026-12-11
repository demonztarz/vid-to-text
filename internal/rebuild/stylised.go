package rebuild

import (
	"fmt"
	"math"
	"os"
	"unicode"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
)

// Stylised (decorative) lettering, such as script, outlined, shadowed,
// distorted or coloured titles, cannot be reproduced with the rebuild's
// fonts. Such lines are kept as pictures from the scan.
//
// Each line is set on its own, in serif and sans, regular and bold, at the
// recorded word positions, and the best match with the scan is measured
// word by word. Ordinary text matches closely in at least one of them, even
// in a different typeface; lettering whose shapes differ (outlined, pixel,
// script, warped) does not. Scores are compared with the page's ordinary
// lines, so a blurry scan does not turn everything into pictures.
const (
	styleTol      = 2    // pixels of position tolerance when comparing ink
	styleMatchMin = 0.60 // below this the line is lettering, not type
	styleMatchRel = 0.65 // ... and below this share of the page's typical line
	styleMaxWords = 8    // only titles and labels, never running text
	styleWidthMax = 1.6  // letters this much narrower or wider than any of
	// our faces at the same height are condensed or extended lettering
	colourFraction = 0.5 // share of a line's ink that is clearly coloured
)

// lineMatch sets l alone and compares it with the scan's ink inside b,
// word by word; it returns the median of the words' scores.
func (m *Model) lineMatch(scan []bool, l *TLine, b [4]int, tol int) float64 {
	w, h := b[2]-b[0], b[3]-b[1]
	out := img.NewFilled(w, h, 1, 255)
	for _, r := range m.Runs(l) {
		fonts.Get(r.Face).Draw(out, r.Enc, r.X-float64(b[0]), r.Y-float64(b[1]), r.Size, r.HS, 0)
	}
	rm := inkMask(out, 128)
	var ws []float64
	for _, wd := range l.Words {
		if letters(wd.Text) == 0 || isLeaderJunk(wd.Text) {
			continue
		}
		x0, x1 := max(0, wd.Box[0]-b[0]-tol), min(w, wd.Box[2]-b[0]+tol)
		if x1-x0 < 2 {
			continue
		}
		ww := x1 - x0
		so, ro := make([]bool, ww*h), make([]bool, ww*h)
		for y := 0; y < h; y++ {
			copy(so[y*ww:(y+1)*ww], scan[y*w+x0:y*w+x1])
			copy(ro[y*ww:(y+1)*ww], rm[y*w+x0:y*w+x1])
		}
		ws = append(ws, inkF1(so, ro, ww, h, tol))
	}
	if len(ws) == 0 {
		return inkF1(scan, rm, w, h, tol)
	}
	return img.Median(ws)
}

// bestLineMatch is lineMatch for the best of serif/sans and
// regular/bold/italic.
func (m *Model) bestLineMatch(page *img.Img, l *TLine, tol int) float64 {
	pad := max(2, l.height()/6)
	b := expand(l.Box, pad, m.W, m.H)
	crop := page.Crop(b[0], b[1], b[2], b[3])
	scan := inkMask(crop, inkLevel(crop))
	sans, bold, italic := m.Sans, l.Bold, l.Italic
	best := 0.0
	for _, sf := range []bool{false, true} {
		m.SetSans(sf)
		for _, v := range [][2]bool{{false, false}, {true, false}, {false, true}} {
			l.Bold, l.Italic = v[0], v[1]
			best = max(best, m.lineMatch(scan, l, b, tol))
		}
	}
	m.SetSans(sans)
	l.Bold, l.Italic = bold, italic
	return best
}

// widthRatio is how much wider (>1) or narrower (<1) the line's words are
// than the nearest of our faces at the line's size.
func (m *Model) widthRatio(l *TLine) float64 {
	if l.Size <= 0 {
		return 1
	}
	var box float64
	for _, w := range l.Words {
		box += float64(w.Box[2] - w.Box[0])
	}
	best := 0.0
	for _, face := range []string{fonts.Serif, fonts.SerifBold, fonts.Sans, fonts.SansBold} {
		var nat float64
		for _, w := range l.Words {
			nat += fonts.Get(face).WidthStr(w.Text, l.Size)
		}
		if nat <= 0 || box <= 0 {
			continue
		}
		r := box / nat
		if best == 0 || math.Abs(math.Log(r)) < math.Abs(math.Log(best)) {
			best = r
		}
	}
	if best == 0 {
		return 1
	}
	return best
}

// inkLevel is the brightness below which a pixel of crop counts as ink:
// halfway between its darkest ink and white, so that faint (grey) text
// is seen with whole strokes, as black text is.
func inkLevel(crop *img.Img) float32 {
	var lums []float64
	for y := 0; y < crop.H; y++ {
		for x := 0; x < crop.W; x++ {
			lums = append(lums, float64(crop.Lum(x, y)))
		}
	}
	dark := img.Percentile(lums, 0.01)
	return float32(min(200, max(128, (dark+255)/2)))
}

// colourShare is the share of the ink in b that is clearly coloured.
func colourShare(page *img.Img, b [4]int) float64 {
	if page.C < 3 {
		return 0
	}
	ink, col := 0, 0
	for y := b[1]; y < b[3]; y++ {
		for x := b[0]; x < b[2]; x++ {
			if page.Lum(x, y) >= 200 {
				continue
			}
			ink++
			r, g, bl := page.At(x, y, 0), page.At(x, y, 1), page.At(x, y, 2)
			if max(r, g, bl)-min(r, g, bl) > 70 {
				col++
			}
		}
	}
	if ink < 20 {
		return 0
	}
	return float64(col) / float64(ink)
}

func letters(t string) int {
	n := 0
	for _, r := range t {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			n++
		}
	}
	return n
}

// DetectStylised marks lines of decorative lettering to be kept as
// pictures, and returns a note for each.
func (m *Model) DetectStylised(page *img.Img) []string {
	type cand struct {
		l     *TLine
		score float64
		wr    float64
	}
	var cs []cand
	var ref []float64
	for _, l := range m.Live() {
		if l.AsImage || l.Edited || l.DropCap || l.Style == TOC || l.Style == PageNum || len(l.Words) == 0 || letters(l.Text) < 2 {
			continue
		}
		s := m.bestLineMatch(page, l, styleTol)
		cs = append(cs, cand{l, s, m.widthRatio(l)})
		if l.Style == Body && len(l.Words) >= 4 {
			ref = append(ref, s)
		}
	}
	typical := 0.9
	if len(ref) >= 3 {
		typical = img.Median(ref)
	}
	debug := os.Getenv("VID2TEXT_DEBUG") != ""
	var notes []string
	for _, c := range cs {
		l := c.l
		why := ""
		switch {
		case len(l.Words) <= styleMaxWords && c.score < styleMatchMin && c.score < styleMatchRel*typical:
			why = "decorative lettering"
		case len(l.Words) <= styleMaxWords && letters(l.Text) >= 4 && (c.wr > styleWidthMax || c.wr < 1/styleWidthMax):
			if c.wr < 1 {
				why = "condensed lettering"
			} else {
				why = "extended lettering"
			}
		case len(l.Words) <= 12 && colourShare(page, l.Box) > colourFraction:
			why = "coloured lettering"
		}
		if debug {
			fmt.Fprintf(os.Stderr, "lettering? p%d %s match %.2f (page %.2f) width %.2f %s %q\n", m.N, l.ID, c.score, typical, c.wr, why, l.Text)
		}
		if why != "" {
			l.AsImage = true
			l.Note = why + ": kept as a picture"
			notes = append(notes, fmt.Sprintf("page %d line %s: %s kept as a picture (%q)", m.N, l.ID, why, l.Text))
		}
	}
	m.joinLettering()
	return notes
}

// labelWords is the most words a label of a drawing has ("Audience",
// "Artist", "World"): such short lines touching a picture belong to it.
const labelWords = 3

// joinLettering makes the words that belong to a picture part of it:
// lettering kept as a picture and short labels that touch a picture
// (words around a drawing or a globe). The picture grows to take them in,
// so that the drawing is not cut where a text line was set aside when
// pictures were found, and every line inside it is kept from the scan.
func (m *Model) joinLettering() {
	if len(m.Figures) == 0 {
		return
	}
	isLabel := func(l *TLine) bool {
		return len(l.Words) <= labelWords && !l.Edited && l.Style != Header && l.Style != Footer && l.Style != PageNum
	}
	notLeaders := func(f [4]int) bool {
		for _, d := range m.leaders {
			if overlaps(d, f) {
				return false
			}
		}
		return true
	}
	// a label belongs to a drawing that is clearly bigger than it, and
	// not to the dot leaders of a contents page
	labelOf := func(l *TLine, f [4]int) bool {
		h := l.height()
		fw, fh := f[2]-f[0], f[3]-f[1]
		return isLabel(l) && fw >= 4*h && fh >= 4*h && notLeaders(f)
	}
	lettering := func(l *TLine, f [4]int) bool { return l.AsImage && notLeaders(f) }
	grow := func(joins func(*TLine, [4]int) bool) bool {
		grew := false
		figs := append([][4]int(nil), m.Figures...) // grow from these only, no chains
		for _, l := range m.Live() {
			gap := l.height()
			if m.BodySize > 0 {
				gap = min(gap, int(1.5*m.BodySize)) // a misread block can be very tall
			}
			near := expand(l.Box, gap, m.W, m.H)
			for i, f := range figs {
				if !overlaps(near, f) || contains(m.Figures[i], l.Box) || !joins(l, f) {
					continue
				}
				g := m.Figures[i]
				m.Figures[i] = [4]int{min(g[0], l.Box[0]), min(g[1], l.Box[1]), max(g[2], l.Box[2]), max(g[3], l.Box[3])}
				grew = true
			}
		}
		m.Figures = mergeRects(m.Figures)
		return grew
	}
	grow(labelOf)
	for grow(lettering) {
	}
	for _, l := range m.Live() {
		if l.Edited || l.AsImage {
			continue
		}
		cx, cy := center(l.Box)
		for _, f := range m.Figures {
			if inRect(cx, cy, f) || labelOf(l, f) && contains(f, l.Box) {
				l.AsImage = true
				l.Note = "part of a picture"
				if os.Getenv("VID2TEXT_DEBUG") != "" {
					fmt.Fprintf(os.Stderr, "part of picture: p%d %s %q\n", m.N, l.ID, l.Text)
				}
			}
		}
	}
	// rules inside pictures are drawn by the picture
	var keep []Rule
	for _, r := range m.Rules {
		in := false
		for _, f := range m.Figures {
			if inRect(int(r.X0), int(r.Y0), f) && inRect(int(r.X1), int(r.Y1), f) {
				in = true
			}
		}
		if !in {
			keep = append(keep, r)
		}
	}
	m.Rules = keep
}

func contains(f, b [4]int) bool {
	return b[0] >= f[0] && b[1] >= f[1] && b[2] <= f[2] && b[3] <= f[3]
}
