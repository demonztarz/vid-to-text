package rebuild

import (
	"fmt"
	"math"
	"os"
	"strings"
	"unicode"

	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/ocr"
)

// inkMask returns true where the page is dark.
func inkMask(page *img.Img, thr float32) []bool {
	m := make([]bool, page.W*page.H)
	for y := 0; y < page.H; y++ {
		for x := 0; x < page.W; x++ {
			m[y*page.W+x] = page.Lum(x, y) < thr
		}
	}
	return m
}

func expand(b [4]int, d, w, h int) [4]int {
	return [4]int{max(0, b[0]-d), max(0, b[1]-d), min(w, b[2]+d), min(h, b[3]+d)}
}

// FindGraphics detects straight rules and drawings on the cleaned page.
// Text lines, known photos and existing figures are excluded.
func (m *Model) FindGraphics(page *img.Img) {
	W, H := page.W, page.H
	ink := inkMask(page, 140)
	excluded := make([]bool, W*H)
	mark := func(b [4]int) {
		for y := max(0, b[1]); y < min(H, b[3]); y++ {
			for x := max(0, b[0]); x < min(W, b[2]); x++ {
				excluded[y*W+x] = true
			}
		}
	}
	for _, p := range m.Photos {
		mark(p)
	}
	for _, l := range m.Lines {
		if l.Deleted {
			continue
		}
		d := max(2, l.height()/5)
		mark(expand(l.Box, d, W, H))
	}

	// Rules (lines of boxes and tables) are found on all the ink except
	// photos: text cannot make long unbroken strokes, and a table's text
	// lines run right across its column lines.
	inPhoto := make([]bool, W*H)
	for _, p := range m.Photos {
		for y := max(0, p[1]); y < min(H, p[3]); y++ {
			for x := max(0, p[0]); x < min(W, p[2]); x++ {
				inPhoto[y*W+x] = true
			}
		}
	}
	// a thin line blurred by the recording is grey, so lines are traced on
	// lighter ink than drawings, and runs may bridge gaps of a pixel or two
	light := inkMask(page, 175)
	ruleInk := func(i int) bool { return light[i] && !inPhoto[i] }
	const bridge = 2

	// horizontal rules: long thin runs
	minH := max(60, W/14)
	type seg struct{ x0, x1, y int }
	var hsegs []seg
	for y := 0; y < H; y++ {
		start, last := -1, -1
		for x := 0; x <= W; x++ {
			if x < W && ruleInk(y*W+x) {
				if start < 0 || x-last > bridge+1 {
					if start >= 0 && last+1-start >= minH {
						hsegs = append(hsegs, seg{start, last + 1, y})
					}
					start = x
				}
				last = x
			}
		}
		if start >= 0 && last+1-start >= minH {
			hsegs = append(hsegs, seg{start, last + 1, y})
		}
	}
	rules := groupRuns(hsegs, func(s seg) (int, int, int) { return s.x0, s.x1, s.y }, true)
	// vertical rules: long runs, or shorter ones that run from one
	// horizontal rule to another (the sides of a small box, the column
	// lines of a table row)
	minV := max(60, H/20)
	minShort := max(12, m.DPI/25)
	var vsegs []seg
	for x := 0; x < W; x++ {
		start, last := -1, -1
		for y := 0; y < H; y++ {
			if ruleInk(y*W + x) {
				if start < 0 || y-last > bridge+1 {
					if start >= 0 && last+1-start >= minShort {
						vsegs = append(vsegs, seg{start, last + 1, x})
					}
					start = y
				}
				last = y
			}
		}
		if start >= 0 && last+1-start >= minShort {
			vsegs = append(vsegs, seg{start, last + 1, x})
		}
	}
	hrules := rules
	tol := max(3, m.DPI/100)
	meets := func(x, y float64) bool {
		for _, h := range hrules {
			if math.Abs(y-h.Y0) <= h.Width/2+float64(tol) && x >= h.X0-float64(tol) && x <= h.X1+float64(tol) {
				return true
			}
		}
		return false
	}
	for _, v := range groupRuns(vsegs, func(s seg) (int, int, int) { return s.x0, s.x1, s.y }, false) {
		if v.Y1-v.Y0 >= float64(minV) || meets(v.X0, v.Y0) && meets(v.X0, v.Y1) {
			rules = append(rules, v)
		}
	}
	m.Rules = rules
	m.dropRuleMarks()
	// rule pixels are not drawings
	for _, r := range rules {
		d := int(r.Width/2) + 3
		mark([4]int{int(min(r.X0, r.X1)) - d, int(min(r.Y0, r.Y1)) - d, int(max(r.X0, r.X1)) + d, int(max(r.Y0, r.Y1)) + d})
	}

	// drawings: groups of blocks with leftover ink
	bs := max(12, W/100)
	nx, ny := (W+bs-1)/bs, (H+bs-1)/bs
	blk := make([]bool, nx*ny)
	for by := 0; by < ny; by++ {
		for bx := 0; bx < nx; bx++ {
			n, tot := 0, 0
			for y := by * bs; y < min(H, (by+1)*bs); y++ {
				for x := bx * bs; x < min(W, (bx+1)*bs); x++ {
					tot++
					if ink[y*W+x] && !excluded[y*W+x] {
						n++
					}
				}
			}
			blk[by*nx+bx] = n*50 > tot // >2% ink
		}
	}
	seen := make([]bool, len(blk))
	minSide := m.DPI / 4
	for i := range blk {
		if !blk[i] || seen[i] {
			continue
		}
		q := []int{i}
		seen[i] = true
		b := [4]int{nx, ny, 0, 0}
		for j := 0; j < len(q); j++ {
			p := q[j]
			x, y := p%nx, p/nx
			b[0], b[1], b[2], b[3] = min(b[0], x), min(b[1], y), max(b[2], x+1), max(b[3], y+1)
			for dy := -2; dy <= 2; dy++ { // bridge small gaps inside drawings
				for dx := -2; dx <= 2; dx++ {
					xx, yy := x+dx, y+dy
					if xx < 0 || yy < 0 || xx >= nx || yy >= ny {
						continue
					}
					k := yy*nx + xx
					if blk[k] && !seen[k] {
						seen[k] = true
						q = append(q, k)
					}
				}
			}
		}
		r := [4]int{b[0] * bs, b[1] * bs, min(W, b[2]*bs), min(H, b[3]*bs)}
		if r[2]-r[0] >= minSide && r[3]-r[1] >= minSide && len(q) >= 6 {
			m.Figures = append(m.Figures, r)
			if m.leaderDots(ink, excluded, r) {
				m.leaders = append(m.leaders, r)
			}
		}
	}
	for _, p := range m.Photos {
		m.Figures = append(m.Figures, p)
	}
	m.Figures = mergeRects(m.Figures)
	// text recognised inside pictures is part of the picture
	for _, l := range m.Lines {
		cx, cy := center(l.Box)
		for _, f := range m.Figures {
			if inRect(cx, cy, f) && !l.Edited {
				l.Deleted = true
				l.Note = "inside picture"
			}
		}
	}
	// a short line just below (or above) a picture is its caption
	for _, l := range m.Lines {
		if l.Deleted || l.Edited || l.Style != Body {
			continue
		}
		h := l.height()
		for _, f := range m.Figures {
			below := l.Box[1] >= f[3] && l.Box[1]-f[3] < 2*h
			above := l.Box[3] <= f[1] && f[1]-l.Box[3] < 2*h
			within := l.Box[0] >= f[0]-h && l.Box[2] <= f[2]+4*h
			if (below || above) && within {
				l.Style = Caption
			}
		}
	}
	// rules that lie inside pictures are drawn by the picture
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

// leaderDots reports whether much of the leftover ink in r is rows of
// small dots at one height: the dot leaders of a contents page, which are
// not a drawing. (A curve broken into bits drifts up or down instead.)
func (m *Model) leaderDots(ink, excluded []bool, r [4]int) bool {
	W := m.W
	dotMax := max(9, m.DPI*m.DPI/2500) // a dot is under about 1/50 inch square
	seen := make(map[int]bool)
	rows := map[int][]int{} // dot sizes by centre height (3-pixel bands)
	total := 0
	var stack []int
	for y := r[1]; y < r[3]; y++ {
		for x := r[0]; x < r[2]; x++ {
			i := y*W + x
			if !ink[i] || excluded[i] || seen[i] {
				continue
			}
			n, sy := 0, 0
			stack = append(stack[:0], i)
			seen[i] = true
			for len(stack) > 0 && n <= dotMax {
				p := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				n++
				sy += p / W
				px, py := p%W, p/W
				for _, d := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					xx, yy := px+d[0], py+d[1]
					if xx < r[0] || yy < r[1] || xx >= r[2] || yy >= r[3] {
						continue
					}
					k := yy*W + xx
					if ink[k] && !excluded[k] && !seen[k] {
						seen[k] = true
						stack = append(stack, k)
					}
				}
			}
			if n <= dotMax && len(stack) == 0 {
				band := sy / n / 3
				rows[band] = append(rows[band], n)
			}
		}
	}
	for y := r[1]; y < r[3]; y++ {
		for x := r[0]; x < r[2]; x++ {
			if ink[y*W+x] && !excluded[y*W+x] {
				total++
			}
		}
	}
	leaders := 0
	for band, ns := range rows {
		// a dot's centre may fall in the next band
		k := len(ns) + len(rows[band+1])
		if len(ns) >= 8 && k >= 8 {
			for _, n := range ns {
				leaders += n
			}
		}
	}
	if os.Getenv("VID2TEXT_DEBUG") != "" {
		fmt.Fprintf(os.Stderr, "leaders? p%d %v ink %d leader dots %d\n", m.N, r, total, leaders)
	}
	return total > 0 && leaders*10 >= total*3
}

// dropRuleMarks removes the "|" (or "[", "]", "!") that recognition reads
// where a word touches a vertical rule, as in "|P2" next to a column line.
func (m *Model) dropRuleMarks() {
	var vx []float64
	for _, r := range m.Rules {
		if r.X0 == r.X1 {
			vx = append(vx, r.X0)
		}
	}
	if len(vx) == 0 {
		return
	}
	near := func(x float64, size float64) bool {
		for _, v := range vx {
			if math.Abs(v-x) <= 0.3*size+3 {
				return true
			}
		}
		return false
	}
	const marks = "|[]!"
	for _, l := range m.Lines {
		if l.Edited || len(l.Words) == 0 {
			continue
		}
		size := l.Size
		if size <= 0 {
			size = float64(l.height())
		}
		changed := false
		var keep []ocr.Word
		for _, w := range l.Words {
			rs := []rune(w.Text)
			cw := float64(w.Box[2]-w.Box[0]) / float64(max(1, len(rs)))
			for len(rs) > 0 && strings.ContainsRune(marks, rs[0]) && near(float64(w.Box[0]), size) {
				rs = rs[1:]
				w.Box[0] += int(cw)
				changed = true
			}
			for len(rs) > 0 && strings.ContainsRune(marks, rs[len(rs)-1]) && near(float64(w.Box[2]), size) {
				rs = rs[:len(rs)-1]
				w.Box[2] -= int(cw)
				changed = true
			}
			if len(rs) == 0 {
				continue
			}
			w.Text = string(rs)
			keep = append(keep, w)
		}
		if changed {
			l.Words = keep
			var ts []string
			for _, w := range keep {
				ts = append(ts, w.Text)
			}
			l.Text = strings.Join(ts, " ")
			if len(keep) == 0 {
				l.Deleted = true
				l.Note = "only a line of a box was read here"
			}
		}
	}
}

// groupRuns merges runs on adjacent rows/columns into rules.
func groupRuns[T any](segs []T, get func(T) (int, int, int), horizontal bool) []Rule {
	type acc struct {
		a0, a1, p0, p1 int
		last           int
		done           bool
	}
	var open []*acc
	var out []Rule
	finish := func(a *acc) {
		thick := a.p1 - a.p0 + 1
		if thick > 12 {
			return // a filled block, not a rule
		}
		mid := float64(a.p0+a.p1) / 2
		if horizontal {
			out = append(out, Rule{X0: float64(a.a0), Y0: mid + 0.5, X1: float64(a.a1), Y1: mid + 0.5, Width: float64(thick)})
		} else {
			out = append(out, Rule{X0: mid + 0.5, Y0: float64(a.a0), X1: mid + 0.5, Y1: float64(a.a1), Width: float64(thick)})
		}
	}
	for _, s := range segs {
		a0, a1, p := get(s)
		var hit *acc
		for _, o := range open {
			if o.last >= p-1 && a0 < o.a1 && o.a0 < a1 {
				hit = o
				break
			}
		}
		if hit != nil {
			hit.a0, hit.a1 = min(hit.a0, a0), max(hit.a1, a1)
			hit.p1, hit.last = p, p
		} else {
			open = append(open, &acc{a0: a0, a1: a1, p0: p, p1: p, last: p})
		}
		// close runs that ended
		var still []*acc
		for _, o := range open {
			if o.last < p-1 {
				finish(o)
			} else {
				still = append(still, o)
			}
		}
		open = still
	}
	for _, o := range open {
		finish(o)
	}
	return out
}

func mergeRects(rs [][4]int) [][4]int {
	for changed := true; changed; {
		changed = false
		for i := 0; i < len(rs) && !changed; i++ {
			for j := i + 1; j < len(rs); j++ {
				if overlaps(expand(rs[i], 8, 1<<30, 1<<30), rs[j]) {
					a, b := rs[i], rs[j]
					rs[i] = [4]int{min(a[0], b[0]), min(a[1], b[1]), max(a[2], b[2]), max(a[3], b[3])}
					rs = append(rs[:j], rs[j+1:]...)
					changed = true
					break
				}
			}
		}
	}
	return rs
}

// PrepareDropCaps finds the decorative initial for each line marked
// DropCap, keeps it as a picture and moves the text start past it.
func (m *Model) PrepareDropCaps(page *img.Img) {
	ink := inkMask(page, 150)
	W, H := page.W, page.H
	for _, l := range m.Lines {
		if !l.DropCap || l.Deleted {
			continue
		}
		if l.AsImage { // a lone letter recognised as its own line
			m.DropCaps = append(m.DropCaps, expand(l.Box, 3, W, H))
			l.Deleted = true
			continue
		}
		h := l.height()
		// search the start of the line for the tallest ink blob
		sx0, sx1 := max(0, l.Box[0]-h), min(W, l.Box[0]+2*h)
		sy0, sy1 := max(0, l.Box[1]-3*h), min(H, l.Box[3]+4*h)
		best := [4]int{}
		bestH := 0
		seen := map[int]bool{}
		for y := sy0; y < sy1; y++ {
			for x := sx0; x < sx1; x++ {
				i := y*W + x
				if !ink[i] || seen[i] {
					continue
				}
				b := [4]int{x, y, x + 1, y + 1}
				q := []int{i}
				seen[i] = true
				for j := 0; j < len(q) && len(q) < 400000; j++ {
					p := q[j]
					px, py := p%W, p/W
					b[0], b[1], b[2], b[3] = min(b[0], px), min(b[1], py), max(b[2], px+1), max(b[3], py+1)
					for _, d := range [4]int{-1, 1, -W, W} {
						k := p + d
						if k < 0 || k >= len(ink) || seen[k] || !ink[k] {
							continue
						}
						seen[k] = true
						q = append(q, k)
					}
				}
				if bh := b[3] - b[1]; bh > bestH && bh > h*3/2 {
					best, bestH = b, bh
				}
			}
		}
		if bestH == 0 {
			continue
		}
		m.DropCaps = append(m.DropCaps, expand(best, 3, W, H))
		// remove the initial from the text if recognition included it
		if len(l.Words) > 0 && l.Words[0].Box[0] < best[2] {
			w := &l.Words[0]
			r := []rune(w.Text)
			if len(r) > 1 {
				w.Text = string(r[1:])
			}
			w.Box[0] = best[2] + h/4
			if w.Box[2] <= w.Box[0] {
				w.Box[2] = w.Box[0] + h
			}
			rt := []rune(l.Text)
			if len(rt) > 1 && !l.Edited {
				l.Text = string(rt[1:])
			}
		}
		l.Box[0] = max(l.Box[0], best[2]+h/4)
	}
}

// inkDensity is the share of dark pixels inside a line's word boxes,
// which is higher for bold type.
func inkDensity(page *img.Img, l *TLine) float64 {
	var ink, area int
	for _, w := range l.Words {
		b := w.Box
		for y := max(0, b[1]); y < min(page.H, b[3]); y++ {
			for x := max(0, b[0]); x < min(page.W, b[2]); x++ {
				area++
				if page.Lum(x, y) < 140 {
					ink++
				}
			}
		}
	}
	if area == 0 {
		return 0
	}
	return float64(ink) / float64(area)
}

// DetectBold marks lines set in bold type (much more ink than the page's
// ordinary lines) and makes short, standalone bold lines headings, such
// as numbered section titles set at almost the body size.
func (m *Model) DetectBold(page *img.Img) {
	dens := map[*TLine]float64{}
	var body []float64
	for _, l := range m.Lines {
		if l.Deleted || len(l.Words) == 0 {
			continue
		}
		d := inkDensity(page, l)
		dens[l] = d
		if l.Style == Body && len(l.Words) >= 5 {
			body = append(body, d)
		}
	}
	if len(body) < 3 {
		return
	}
	ref := img.Median(body)
	if os.Getenv("VID2TEXT_DEBUG") != "" {
		for _, l := range m.Lines {
			if d, ok := dens[l]; ok {
				fmt.Fprintf(os.Stderr, "bold? p%d %s ink %.2f size %.2f %s %q\n", m.N, l.ID, d/ref, l.Size/m.BodySize, l.Style, l.Text)
			}
		}
	}
	// a short bold line that starts a block is a sub-heading
	for i, l := range m.Lines {
		d, ok := dens[l]
		if !ok || l.Edited || l.Style != Body || d < 1.22*ref {
			continue
		}
		t := strings.TrimSpace(l.Text)
		r := []rune(t)
		gapAbove := i == 0 || l.Box[1]-m.Lines[i-1].Box[3] > l.height()*6/10
		if len(r) > 0 && unicode.IsUpper(r[0]) && len(l.Words) <= 8 && !endsSentence(t) && gapAbove {
			l.Style = Heading
		}
	}
}
