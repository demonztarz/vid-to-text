package track

import (
	"math"
	"sort"

	"github.com/demonztarz/vid-to-text/internal/img"
)

// gap is a run of dark rows between pages (strip rows, before StripY0).
type gap struct{ y0, y1 int }

func (g gap) mid() float64 { return float64(g.y0+g.y1) / 2 }

// findPages splits the strip into pages at the dark gaps a viewer draws
// between pages. Viewers space pages evenly, so when enough gaps are seen
// their spacing (the page pitch) is used to ignore false gaps (dark lines
// of text, rules, pictures) and to split pages whose gap was missed.
// Content is never dropped: short pieces are joined to a neighbour.
func findPages(tr *Track, o Options) {
	n := len(tr.Profile)
	vs := make([]float64, n)
	for i, v := range tr.Profile {
		vs[i] = float64(v)
	}
	hi := img.Percentile(vs, 0.9) // paper
	lo := hi
	for _, v := range vs {
		lo = math.Min(lo, v)
	}
	var gaps []gap
	thr := -1.0
	if hi-lo >= 40 {
		thr = lo + 0.45*(hi-lo)
		for i := 0; i < n; {
			if vs[i] >= thr {
				i++
				continue
			}
			j := i
			for j < n && vs[j] < thr {
				j++
			}
			// runs touching the strip ends are kept: they are outside the document
			if j-i >= o.MinGap || i == 0 || j == n {
				gaps = append(gaps, gap{i, j})
			}
			i = j
		}
	}
	tr.GapLevel = thr

	pitch := float64(o.PageHeight)
	if pitch == 0 {
		pitch = gapPitch(gaps)
	}
	tr.Pitch = pitch
	if pitch > 0 {
		gaps = dropFalseGaps(gaps, pitch)
		gaps = addMissedGaps(gaps, vs, pitch, n)
	}

	// pieces between gaps
	var pages []Page
	prev := 0
	for _, g := range append(gaps, gap{n, n}) {
		if g.y0 > prev {
			pages = append(pages, Page{Y0: prev, Y1: g.y0})
		}
		prev = g.y1
	}
	// leave out pieces that are only background (e.g. above the first page)
	var kept []Page
	for _, p := range pages {
		bright := 0
		for y := p.Y0; y < p.Y1; y++ {
			if vs[y] >= thr {
				bright++
			}
		}
		if p.Y1-p.Y0 >= 24 && bright*2 >= p.Y1-p.Y0 {
			kept = append(kept, p)
		}
	}
	pages = mergeShort(kept, pitch, tr.H)
	if len(pages) == 0 {
		pages = []Page{{Y0: 0, Y1: n}}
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

// gapPitch finds the regular spacing of the gaps: the spacing that most
// pairs of gaps (not only neighbours) are a whole number of pitches
// apart. Returns 0 when there is no clear regular spacing.
func gapPitch(gaps []gap) float64 {
	if len(gaps) < 3 {
		return 0
	}
	var ds []float64
	for i := 1; i < len(gaps); i++ {
		d := gaps[i].mid() - gaps[i-1].mid()
		if d > 50 {
			ds = append(ds, d)
		}
	}
	best, bestScore := 0.0, 0
	for _, cand := range ds {
		score := 0
		var sum float64
		var cnt int
		for _, d := range ds {
			if math.Abs(d-cand) <= 0.03*cand {
				score++
				sum += d
				cnt++
			}
		}
		if score > bestScore {
			best, bestScore = sum/float64(cnt), score
		}
	}
	// at least three neighbouring gaps a pitch apart
	if bestScore < 2 {
		return 0
	}
	return best
}

// dropFalseGaps keeps, from each stretch of gaps, the ones that lie on
// the pitch grid; a gap that sits between two on-grid gaps is false.
func dropFalseGaps(gaps []gap, pitch float64) []gap {
	if len(gaps) < 2 {
		return gaps
	}
	tol := 0.04 * pitch
	onGrid := func(a, b gap) bool {
		d := math.Abs(b.mid() - a.mid())
		k := math.Round(d / pitch)
		return k >= 1 && math.Abs(d-k*pitch) <= tol*math.Max(1, k/2)
	}
	strength := func(g gap) int { return g.y1 - g.y0 }
	// mark gaps that line up with another gap on the grid
	good := make([]bool, len(gaps))
	for i := range gaps {
		for j := range gaps {
			if i != j && onGrid(gaps[i], gaps[j]) && math.Abs(gaps[i].mid()-gaps[j].mid()) < 3.5*pitch {
				good[i] = true
				break
			}
		}
	}
	var out []gap
	for i, g := range gaps {
		if good[i] || g.y0 == 0 {
			out = append(out, g)
		}
	}
	// two kept gaps much closer than a pitch: keep the stronger one
	for changed := true; changed; {
		changed = false
		for i := 1; i < len(out); i++ {
			if out[i].mid()-out[i-1].mid() < 0.6*pitch && out[i-1].y0 != 0 {
				drop := i
				if strength(out[i-1]) < strength(out[i]) {
					drop = i - 1
				}
				out = append(out[:drop], out[drop+1:]...)
				changed = true
				break
			}
		}
	}
	return out
}

// addMissedGaps cuts pieces that are clearly longer than a page at the
// pitch, at the darkest row near each expected position.
func addMissedGaps(gaps []gap, vs []float64, pitch float64, n int) []gap {
	var out []gap
	prev := -1.0
	add := func(limit float64) {
		if prev < 0 {
			return
		}
		for y := prev + pitch; y < limit-0.5*pitch; y += pitch {
			c := int(y)
			w := int(0.04 * pitch)
			bestY := c
			for k := max(0, c-w); k < min(n, c+w); k++ {
				if vs[k] < vs[bestY] {
					bestY = k
				}
			}
			out = append(out, gap{bestY, bestY + 1})
			y = float64(bestY)
		}
	}
	for _, g := range gaps {
		add(g.mid())
		out = append(out, g)
		prev = g.mid()
	}
	add(float64(n) + 0.3*pitch) // the last page may be cut short by the end of the video
	sort.Slice(out, func(a, b int) bool { return out[a].y0 < out[b].y0 })
	return out
}

// mergeShort joins pieces much shorter than a page to the neighbour they
// are closest to, so a false cut never loses or splits content.
func mergeShort(pages []Page, pitch float64, frameH int) []Page {
	minLen := float64(frameH) / 3
	if pitch > 0 {
		minLen = 0.35 * pitch
	}
	for changed := true; changed && len(pages) > 1; {
		changed = false
		for i, p := range pages {
			if float64(p.Y1-p.Y0) >= minLen {
				continue
			}
			// the first and last piece may be partial pages at the ends
			if i == 0 || i == len(pages)-1 {
				continue
			}
			left := p.Y0 - pages[i-1].Y1
			right := pages[i+1].Y0 - p.Y1
			j := i - 1
			if right < left {
				j = i + 1
			}
			a, b := min(i, j), max(i, j)
			pages[a] = Page{Y0: pages[a].Y0, Y1: pages[b].Y1}
			pages = append(pages[:b], pages[b+1:]...)
			changed = true
			break
		}
	}
	return pages
}
