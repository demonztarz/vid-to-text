// Package rebuild turns recognised pages back into typeset pages: every
// line is set in a real font at the place and size it has in the scan,
// pictures stay pictures and straight rules become vector lines.
package rebuild

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/ocr"
)

// Styles a line can have.
const (
	Body     = "body"
	Heading  = "heading"
	Sidenote = "sidenote"
	TOC      = "toc"
	PageNum  = "pagenum"
	Header   = "header"
	Footer   = "footer"
	Caption  = "caption"
)

// ValidStyle reports whether s names a style.
func ValidStyle(s string) bool {
	switch s {
	case Body, Heading, Sidenote, TOC, PageNum, Header, Footer, Caption:
		return true
	}
	return false
}

// TLine is a line to be typeset.
type TLine struct {
	ID       string
	Box      [4]int
	Baseline float64
	Words    []ocr.Word
	Text     string
	Style    string
	Bold     bool
	Italic   bool
	AsImage  bool // keep the scanned pixels instead of typesetting
	Deleted  bool
	DropCap  bool
	Edited   bool    // text replaced by a correction: set as a whole line
	Size     float64 // font size in pixels
	Conf     float64
	Note     string // why something was changed automatically
}

func (l *TLine) height() int { return l.Box[3] - l.Box[1] }

// Rule is a straight line found on the page.
type Rule struct {
	X0, Y0, X1, Y1 float64
	Width          float64
}

// Model is one page ready to be typeset.
type Model struct {
	N        int
	W, H     int
	DPI      int
	Image    string // cleaned page image
	Lines    []*TLine
	Figures  [][4]int // regions kept as pictures
	Photos   [][4]int // subset of figures that are photographs (JPEG)
	Rules    []Rule
	DropCaps [][4]int
	leaders  [][4]int // pictures that are mostly dot leaders (contents pages)
	Column   [2]int   // main text column x0, x1
	BodySize float64
	bodyHS   float64 // typical width scale of body lines (0 = not computed)
	// Sans sets the text in the Arial/Helvetica look-alike instead of the
	// Times look-alike (headings are always sans bold).
	Sans bool
}

// SetSans chooses the document's typeface family.
func (m *Model) SetSans(sans bool) {
	if m.Sans != sans {
		m.Sans = sans
		m.bodyHS = 0 // width scales depend on the face
	}
}

// Face returns the font for a line.
func (m *Model) Face(l *TLine) string {
	if m.Sans {
		switch {
		case l.Style == Heading && l.Italic:
			return fonts.SansItalic
		case l.Style == Heading, l.Bold:
			return fonts.SansBold
		case l.Italic, l.Style == Caption:
			return fonts.SansItalic
		}
		return fonts.Sans
	}
	return FaceFor(l)
}

// FaceFor returns the serif-family font for a line.
func FaceFor(l *TLine) string {
	switch l.Style {
	case Heading:
		if l.Italic {
			return fonts.SerifItalic
		}
		return fonts.SansBold
	case Caption:
		if l.Bold {
			return fonts.SerifBold
		}
		return fonts.SerifItalic
	}
	if l.Bold {
		return fonts.SerifBold
	}
	if l.Italic {
		return fonts.SerifItalic
	}
	return fonts.Serif
}

const ascLetters = "bdfhklt"

// ascentFrac is how much of the font size the tallest letters of text
// rise above the baseline.
func ascentFrac(text, face string) float64 {
	f := fonts.Get(face)
	tall := false
	for _, r := range text {
		if unicode.IsUpper(r) || unicode.IsDigit(r) || strings.ContainsRune(ascLetters, r) {
			tall = true
			break
		}
	}
	if tall {
		return math.Max(f.CapHeight, 0.68)
	}
	return f.XHeight
}

// dropJunk removes "words" that are marks on the page rather than text,
// such as a viewer's comment icon read as '>) .
func dropJunk(ws []ocr.Word) []ocr.Word {
	var out []ocr.Word
	for _, w := range ws {
		// a mark stuck to the end of a word: "Courses'>)"
		if i := strings.IndexAny(w.Text, "<>{}|\\~^"); i > 0 {
			w.Text = strings.TrimRight(w.Text[:i], "'\"’”")
		}
		// a stroke read as "|" in front of a word: "|P2" (a heavy stem or a
		// table line)
		if rs := []rune(w.Text); len(rs) > 1 && rs[0] == '|' && (unicode.IsLetter(rs[1]) || unicode.IsDigit(rs[1])) {
			cw := (w.Box[2] - w.Box[0]) / len(rs)
			w.Text = string(rs[1:])
			w.Box[0] += cw
		}
		alnum, odd := false, false
		for _, r := range w.Text {
			switch {
			case unicode.IsLetter(r) || unicode.IsDigit(r):
				alnum = true
			case strings.ContainsRune("<>{}[]|\\~^`", r):
				odd = true
			}
		}
		if !alnum && (odd || w.Conf < 50 && len([]rune(w.Text)) >= 2) {
			continue
		}
		// a list mark read as another sign: "*", "+", "«", "°", "·"
		if len(out) == 0 && len(ws) > 1 && len([]rune(w.Text)) == 1 && strings.Contains("*+«°·●▪■", w.Text) {
			w.Text = "•"
		}
		out = append(out, w)
	}
	return out
}

// estimateSize derives the font size (pixels) from the letters' height
// above the baseline (the tops of the words, so that a mark next to the
// line does not make it look bigger).
func estimateSize(l *TLine) float64 {
	top := float64(l.Box[1])
	var tops []float64
	for _, w := range l.Words {
		for _, r := range w.Text {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				tops = append(tops, float64(w.Box[1]))
				break
			}
		}
	}
	if len(tops) > 0 {
		sort.Float64s(tops)
		top = tops[len(tops)/4] // words with capitals or ascenders reach highest
	}
	asc := l.Baseline - top
	if asc < 3 {
		asc = float64(l.height()) * 0.75
	}
	return asc / ascentFrac(l.Text, FaceFor(l))
}

var (
	reLeader  = regexp.MustCompile(`(\.\s*){4,}|(·\s*){4,}|(…\s*){2,}|_{4,}`)
	reNumEnd  = regexp.MustCompile(`([0-9]+|[ivxlcdmIVXLCDM]+)\s*$`)
	rePageNum = regexp.MustCompile(`^[\s\-–—\[\(]*([0-9]{1,4}|[ivxlcdmIVXLCDM]{1,7})[\s\-–—\]\)]*$`)
	reDots    = regexp.MustCompile(`^[.·…_\s]+$`)
	reSection = regexp.MustCompile(`^[0-9]{1,2}(\.[0-9]{1,2}){0,3}\.?\s+[A-Z]`)
)

// FromLayout builds a page model from OCR output and classifies lines.
func FromLayout(n int, lay *ocr.Layout, photos [][4]int, dpi int) *Model {
	m := &Model{N: n, W: lay.W, H: lay.H, DPI: dpi, Image: lay.Image, Photos: photos}
	if m.DPI == 0 {
		m.DPI = 300
	}
	for _, l := range lay.Lines {
		words := dropJunk(l.Words)
		if len(words) == 0 {
			continue
		}
		text := l.Text
		ts := make([]string, len(words))
		for i, w := range words {
			ts[i] = w.Text
		}
		if j := strings.Join(ts, " "); strings.Join(strings.Fields(text), " ") != j {
			text = j // marks were removed
		}
		conf := 0.0
		for _, w := range words {
			conf += w.Conf
		}
		conf /= float64(len(words))
		m.Lines = append(m.Lines, &TLine{
			ID: fmt.Sprint(l.ID), Box: l.Box, Baseline: l.Baseline, Words: words,
			Text: text, Style: Body, Conf: conf,
		})
	}
	m.classify()
	return m
}

func inRect(x, y int, r [4]int) bool { return x >= r[0] && x < r[2] && y >= r[1] && y < r[3] }

func center(b [4]int) (int, int) { return (b[0] + b[2]) / 2, (b[1] + b[3]) / 2 }

// classify assigns styles from position, size and content.
func (m *Model) classify() {
	if len(m.Lines) == 0 {
		return
	}
	// lines on photographs are recognition noise
	for _, l := range m.Lines {
		cx, cy := center(l.Box)
		for _, p := range m.Photos {
			if inRect(cx, cy, p) {
				l.Deleted = true
				l.Note = "inside picture"
			}
		}
	}
	// main text column from wide lines
	var x0s, x1s []float64
	for _, l := range m.Lines {
		if !l.Deleted && l.Box[2]-l.Box[0] > m.W/3 {
			x0s = append(x0s, float64(l.Box[0]))
			x1s = append(x1s, float64(l.Box[2]))
		}
	}
	if len(x0s) > 0 {
		m.Column = [2]int{int(img.Percentile(x0s, 0.2)), int(img.Percentile(x1s, 0.8))}
	} else {
		m.Column = [2]int{m.W / 10, m.W * 9 / 10}
	}
	for _, l := range m.Lines {
		l.Size = estimateSize(l)
	}
	var sizes []float64
	for _, l := range m.Lines {
		if !l.Deleted && l.Box[2]-l.Box[0] > m.W/4 {
			sizes = append(sizes, l.Size)
		}
	}
	if len(sizes) == 0 {
		for _, l := range m.Lines {
			sizes = append(sizes, l.Size)
		}
	}
	m.BodySize = img.Median(sizes)
	colW := m.Column[1] - m.Column[0]
	// first and last body-ish line positions for header/footer bands
	top, bot := m.H, 0
	for _, l := range m.Lines {
		if !l.Deleted && l.Box[2]-l.Box[0] > colW/2 {
			top = min(top, l.Box[1])
			bot = max(bot, l.Box[3])
		}
	}
	for _, l := range m.Lines {
		if l.Deleted {
			continue
		}
		t := strings.TrimSpace(l.Text)
		cy := (l.Box[1] + l.Box[3]) / 2
		w := l.Box[2] - l.Box[0]
		inTopBand := cy < m.H*9/100 || (cy < top && cy < m.H/6)
		inBotBand := cy > m.H*91/100 || (cy > bot && cy > m.H*5/6)
		switch {
		case rePageNum.MatchString(t) && (inTopBand || inBotBand) && len(t) <= 9:
			l.Style = PageNum
		case l.Size > 1.3*m.BodySize && len(t) < 90:
			l.Style = Heading
		case reSection.MatchString(t) && len(t) < 80 && !endsSentence(t) && l.Size >= 1.02*m.BodySize:
			l.Style = Heading // "9.2.1 Visual Arts Process Diary"
		case l.Size >= 1.15*m.BodySize && len(t) < 70 && !endsSentence(t) && w < colW*85/100 && !inBotBand &&
			startsUpper(t):
			l.Style = Heading
		case inTopBand && w < colW*9/10 && len(m.Lines) > 3:
			l.Style = Header
		case inBotBand && w < colW*9/10 && len(m.Lines) > 3:
			l.Style = Footer
		case reLeader.MatchString(t) && reNumEnd.MatchString(t):
			l.Style = TOC
		case tocByGap(l) && w > colW/2:
			l.Style = TOC
		case l.Box[2] < m.Column[0]+colW/20 || l.Box[0] > m.Column[1]-colW/20:
			l.Style = Sidenote
		case l.Size > 1.3*m.BodySize && len(t) < 90:
			l.Style = Heading
		case isAllCaps(t) && len(t) < 60 && isCentered(l, m.Column) && w < colW*3/4:
			l.Style = Heading
		}
	}
	// contents pages: several lines ending in a right-aligned page number
	var tocLike []*TLine
	for _, l := range m.Lines {
		if !l.Deleted && (l.Style == Body || l.Style == TOC) && m.isTOCLike(l) {
			tocLike = append(tocLike, l)
		}
	}
	if len(tocLike) >= 3 {
		for _, l := range tocLike {
			l.Style = TOC
		}
	}
	for _, l := range m.Lines {
		if l.Style == TOC && !l.Edited {
			if title, num, ok := tocParts(l); ok {
				l.Text = title + " .... " + num
			}
		}
	}
	// auto drop caps: a lone big letter
	for _, l := range m.Lines {
		t := strings.TrimSpace(l.Text)
		if !l.Deleted && len([]rune(t)) <= 2 && float64(l.height()) > 1.8*m.BodySize && unicode.IsLetter([]rune(t)[0]) {
			l.DropCap = true
			l.AsImage = true
			l.Note = "drop cap"
		}
	}
	// snap sizes of body lines to the page's body size (consistent type)
	for _, l := range m.Lines {
		// body type is one size per page; only a clear outlier keeps its own
		if l.Style == Body && math.Abs(l.Size-m.BodySize) < 0.3*m.BodySize {
			l.Size = m.BodySize
		}
	}
	m.snapStyleSizes()
}

// snapStyleSizes gives lines of the same style similar sizes.
func (m *Model) snapStyleSizes() {
	by := map[string][]float64{}
	for _, l := range m.Lines {
		if !l.Deleted && l.Style != Body {
			by[l.Style] = append(by[l.Style], l.Size)
		}
	}
	for st, ss := range by {
		med := img.Median(ss)
		for _, l := range m.Lines {
			if l.Style == st && math.Abs(l.Size-med) < 0.3*med {
				l.Size = med
			}
		}
	}
}

var reLeaderJunk = regexp.MustCompile(`^[.·…,:;'"` + "`" + `~_\-–—eoc0]+$`)

// isLeaderJunk reports whether a recognised word is really part of a dot leader.
func isLeaderJunk(t string) bool { return isLeaderWord(t) || reLeaderJunk.MatchString(t) }

// isTOCLike: the last word is a page number at the right of the column and
// the line spans most of the column.
func (m *Model) isTOCLike(l *TLine) bool {
	if len(l.Words) < 2 {
		return false
	}
	last := l.Words[len(l.Words)-1]
	if !rePageNum.MatchString(last.Text) {
		return false
	}
	colW := m.Column[1] - m.Column[0]
	return abs(last.Box[2]-m.Column[1]) < colW/25 && l.Box[2]-l.Box[0] > colW*6/10
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// tocWords splits a contents line into title words, leader and page number.
func tocWords(l *TLine) (title []ocr.Word, num *ocr.Word) {
	ws := l.Words
	if len(ws) > 1 && rePageNum.MatchString(ws[len(ws)-1].Text) {
		num = &ws[len(ws)-1]
		ws = ws[:len(ws)-1]
	}
	gapLimit := 0.6 * l.Size
	if gapLimit <= 0 {
		gapLimit = 0.6 * float64(l.height())
	}
	for i, w := range ws {
		if isLeaderJunk(w.Text) {
			title = ws[:i]
			break
		}
		// leader dots begin after a wider gap than between words
		if i > 0 && float64(w.Box[0]-ws[i-1].Box[2]) > gapLimit {
			title = ws[:i]
			break
		}
		title = ws[:i+1]
	}
	// a stray short token just before the leader ("2.", "0") is junk too
	if n := len(title); n > 1 {
		if t := title[n-1].Text; len([]rune(t)) <= 2 && !strings.ContainsFunc(t, unicode.IsLetter) {
			title = title[:n-1]
		}
	}
	for i := range title {
		title[i].Text = strings.TrimRight(title[i].Text, ".·")
	}
	return title, num
}

func tocParts(l *TLine) (string, string, bool) {
	title, num := tocWords(l)
	if num == nil || len(title) == 0 {
		return "", "", false
	}
	var t []string
	for _, w := range title {
		t = append(t, w.Text)
	}
	return strings.Join(t, " "), num.Text, true
}

func tocByGap(l *TLine) bool {
	if len(l.Words) < 2 {
		return false
	}
	last := l.Words[len(l.Words)-1]
	if !reNumEnd.MatchString(last.Text) || !rePageNum.MatchString(last.Text) {
		return false
	}
	prev := l.Words[len(l.Words)-2]
	h := float64(l.height())
	return float64(last.Box[0]-prev.Box[2]) > 4*h
}

func isAllCaps(s string) bool {
	letters := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			letters++
			if unicode.IsLower(r) {
				return false
			}
		}
	}
	return letters >= 3
}

func isCentered(l *TLine, col [2]int) bool {
	lc := float64(l.Box[0]+l.Box[2]) / 2
	cc := float64(col[0]+col[1]) / 2
	return math.Abs(lc-cc) < 0.06*float64(col[1]-col[0])
}

// Live returns the lines that will be typeset, sorted top to bottom.
func (m *Model) Live() []*TLine {
	var out []*TLine
	for _, l := range m.Lines {
		if !l.Deleted {
			out = append(out, l)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].Box[1] < out[b].Box[1] })
	return out
}

// Find returns the line with the given id.
func (m *Model) Find(id string) *TLine {
	for _, l := range m.Lines {
		if l.ID == id {
			return l
		}
	}
	return nil
}

// Text returns the page text in reading order.
func (m *Model) Text() string {
	var sb strings.Builder
	for _, l := range m.Live() {
		if l.AsImage && l.DropCap {
			continue
		}
		sb.WriteString(l.Text)
		sb.WriteString("\n")
	}
	return sb.String()
}

func endsSentence(t string) bool {
	return strings.HasSuffix(t, ".") || strings.HasSuffix(t, ",") || strings.HasSuffix(t, ";")
}

func startsUpper(t string) bool {
	for _, r := range t {
		return unicode.IsUpper(r) || unicode.IsDigit(r)
	}
	return false
}
