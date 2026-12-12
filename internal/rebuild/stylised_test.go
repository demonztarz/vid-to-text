package rebuild

import (
	"math"
	"strings"
	"testing"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/ocr"
)

// setLine draws text on page and returns it as a recognised line.
func setLine(page *img.Img, id, face, text string, x, base, size float64) *TLine {
	ft := fonts.Get(face)
	l := &TLine{ID: id, Style: Body, Text: text, Baseline: base, Size: size, Conf: 90}
	for _, w := range strings.Fields(text) {
		wd := ft.WidthStr(w, size)
		ft.DrawString(page, w, x, base, size, 0)
		l.Words = append(l.Words, ocr.Word{Text: w, Conf: 90, Box: [4]int{int(x), int(base - 0.72*size), int(x + wd), int(base + 0.21*size)}})
		x += wd + ft.WidthStr(" ", size)
	}
	l.Box = wordsBox(l.Words)
	return l
}

// outline turns the letters inside b into outlined letters: a stroke r
// pixels wide around each letter, with the letter itself left white.
func outline(page *img.Img, b [4]int, r int) {
	ink := inkMask(page, 128)
	ring := dilateMask(ink, page.W, page.H, r)
	for y := max(0, b[1]-r); y < min(page.H, b[3]+r); y++ {
		for x := max(0, b[0]-r); x < min(page.W, b[2]+r); x++ {
			v := float32(255)
			if ring[y*page.W+x] && !ink[y*page.W+x] {
				v = 0
			}
			page.Set(x, y, 0, v)
		}
	}
}

func TestDetectStylised(t *testing.T) {
	page := img.NewFilled(2480, 1400, 1, 255)
	m := &Model{N: 1, W: page.W, H: page.H, DPI: 300, BodySize: 42}
	for i := 0; i < 5; i++ {
		m.Lines = append(m.Lines, setLine(page, "b"+string(rune('1'+i)), fonts.Serif,
			"The students learn about the practice of artmaking and art criticism", 200, 300+float64(i)*60, 42))
	}
	plain := setLine(page, "h1", fonts.SansBold, "Plain Heading", 200, 700, 110)
	outlined := setLine(page, "h2", fonts.SansBold, "Outlined Title", 200, 950, 130)
	outline(page, outlined.Box, 5)
	narrow := setLine(page, "h3", fonts.SansBold, "Tall Narrow Title", 200, 1200, 110)
	for i := range narrow.Words { // the same words squeezed to 40% of their width
		b := &narrow.Words[i].Box
		b[2] = b[0] + (b[2]-b[0])*4/10
	}
	m.Lines = append(m.Lines, plain, outlined, narrow)
	m.DetectStylised(page)
	if plain.AsImage {
		t.Error("plain heading kept as a picture")
	}
	if !outlined.AsImage {
		t.Error("outlined title not kept as a picture")
	}
	if !narrow.AsImage {
		t.Error("condensed title not kept as a picture")
	}
	for _, l := range m.Lines[:5] {
		if l.AsImage {
			t.Errorf("body line %s kept as a picture", l.ID)
		}
	}
}

func TestJoinLettering(t *testing.T) {
	m := &Model{W: 2000, H: 2000, Figures: [][4]int{{800, 800, 1150, 1200}}}
	ring := &TLine{ID: "1", AsImage: true, Box: [4]int{1100, 900, 1200, 1300}}
	inside := &TLine{ID: "2", Box: [4]int{900, 1000, 1000, 1040}}
	far := &TLine{ID: "3", Box: [4]int{100, 100, 500, 140}}
	m.Lines = []*TLine{ring, inside, far}
	m.joinLettering()
	if len(m.Figures) != 1 || m.Figures[0] != [4]int{800, 800, 1200, 1300} {
		t.Errorf("figures %v", m.Figures)
	}
	if !inside.AsImage || far.AsImage {
		t.Errorf("inside %v far %v", inside.AsImage, far.AsImage)
	}
}

func TestTextCommand(t *testing.T) {
	l := &TLine{ID: "4", AsImage: true}
	m := &Model{Lines: []*TLine{l}}
	cmd, err := parseCommand("4 text")
	if err != nil {
		t.Fatal(err)
	}
	m.Apply([]Command{cmd})
	if l.AsImage {
		t.Error("text command did not undo the picture")
	}
	if got := DiffCommands(&Model{Lines: []*TLine{{ID: "4", AsImage: true}}}, []LineState{{ID: "4"}}); len(got) != 1 || got[0] != "4 text" {
		t.Errorf("diff %v", got)
	}
}

// A small box (shorter than any free-standing vertical rule) and a table
// whose text lines run across its column line keep all their sides; the
// box edge is grey, as a thin line in a recording is.
func TestBoxRules(t *testing.T) {
	page := img.NewFilled(2480, 1600, 1, 255)
	rect := func(x0, y0, x1, y1 int, v float32) {
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				page.Set(x, y, 0, v)
			}
		}
	}
	m := &Model{N: 1, W: page.W, H: page.H, DPI: 300, BodySize: 42}
	// box 1000 x 70 with grey 2-pixel edges
	rect(200, 200, 1200, 202, 120)
	rect(200, 270, 1200, 272, 120)
	rect(200, 200, 202, 272, 130)
	rect(1198, 200, 1200, 272, 130)
	m.Lines = append(m.Lines, setLine(page, "1", fonts.Sans, "Outcomes", 600, 250, 40))
	// a two-column table row 600 high, with a text line across the column line
	rect(200, 400, 2000, 403, 0)
	rect(200, 1000, 2000, 1003, 0)
	rect(900, 400, 903, 1003, 0)
	l := setLine(page, "2", fonts.Sans, "left words here", 220, 500, 40)
	l.Box[2] = 1500 // the recognised line spans both columns
	m.Lines = append(m.Lines, l, setLine(page, "3", fonts.Sans, "|P2 explores", 908, 600, 40))
	m.FindGraphics(page)
	var vs []float64
	for _, r := range m.Rules {
		if r.X0 == r.X1 {
			vs = append(vs, r.X0)
		}
	}
	want := []float64{201, 1199, 901.5}
	for _, w := range want {
		found := false
		for _, v := range vs {
			if math.Abs(v-w) < 3 {
				found = true
			}
		}
		if !found {
			t.Errorf("no vertical rule at x=%v (have %v)", w, vs)
		}
	}
	if len(vs) != len(want) {
		t.Errorf("vertical rules %v, want 3", vs)
	}
	if got := m.Find("3").Text; got != "P2 explores" {
		t.Errorf("line 3 %q", got)
	}
}

func TestDropJunkStroke(t *testing.T) {
	ws := dropJunk([]ocr.Word{{Text: "|P2", Box: [4]int{0, 0, 30, 10}, Conf: 90}, {Text: "|", Box: [4]int{40, 0, 42, 10}, Conf: 90}})
	if len(ws) == 0 || ws[0].Text != "P2" || ws[0].Box[0] != 10 {
		t.Errorf("got %+v", ws)
	}
}
