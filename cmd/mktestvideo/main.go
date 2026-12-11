// Command mktestvideo makes a synthetic screen recording of a book being
// scrolled, for testing vid2text: typeset pages (headings, side notes, a
// contents page with dot leaders, page numbers, running heads, a picture
// and rules) scrolled at a sub-pixel speed under a static toolbar, with
// optical blur, noise and some blended frames, encoded with ffmpeg.
package main

import (
	"flag"
	"fmt"
	"math"
	"math/rand"
	"os"
	"os/exec"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
)

var words = strings.Fields(`the of and a to in is was that for it with as his on be at by this had not are but from or have an they which one you were her all she there would their we him been has when who will more no if out so said what up its about into than them can only other new some could time these two may then do first any my now such like our over man me even most made after also did many before must through back years where much your way well down should because each just those people how too little state good very make world still own see men work long get here between both life being under never day same another know while last might us great old year off come since against go came right used take three`)

const pageW, pageH = 2550, 3300 // letter at 300 dpi

func para(r *rand.Rand, n int) string {
	var ws []string
	for i := 0; i < n; i++ {
		w := words[r.Intn(len(words))]
		if i == 0 || (len(ws) > 0 && strings.HasSuffix(ws[len(ws)-1], ".")) {
			w = strings.ToUpper(w[:1]) + w[1:]
		}
		if r.Intn(11) == 0 {
			w += ","
		}
		if r.Intn(13) == 0 || i == n-1 {
			w += "."
		}
		ws = append(ws, w)
	}
	return strings.Join(ws, " ")
}

// setPara typesets justified text into lines; returns next y.
func setPara(m *img.Img, text string, x0, x1 int, y float64, size float64, face string) float64 {
	ft := fonts.Get(face)
	ws := strings.Fields(text)
	lead := size * 1.25
	var line []string
	flush := func(last bool) {
		if len(line) == 0 {
			return
		}
		total := 0.0
		for _, w := range line {
			total += ft.WidthStr(w, size)
		}
		gap := ft.WidthStr(" ", size)
		if !last && len(line) > 1 {
			gap = (float64(x1-x0) - total) / float64(len(line)-1)
		}
		x := float64(x0)
		for _, w := range line {
			ft.DrawString(m, w, x, y, size, 15)
			x += ft.WidthStr(w, size) + gap
		}
		y += lead
		line = nil
	}
	for _, w := range ws {
		test := strings.Join(append(append([]string{}, line...), w), " ")
		if ft.WidthStr(test, size) > float64(x1-x0) {
			flush(false)
		}
		line = append(line, w)
	}
	flush(true)
	return y + lead*0.4
}

func makePage(n int, r *rand.Rand) *img.Img {
	m := img.NewFilled(pageW, pageH, 1, 250)
	body := 46.0 // ~11 pt at 300 dpi
	serif := fonts.Get(fonts.Serif)
	// running head and page number
	head := "A HISTORY OF TESTING"
	if n%2 == 1 {
		head = "Chapter One: Beginnings"
	}
	fonts.Get(fonts.SerifItalic).DrawString(m, head, 1275-fonts.Get(fonts.SerifItalic).WidthStr(head, 38)/2, 200, 38, 30)
	pn := fmt.Sprint(n + 10)
	serif.DrawString(m, pn, 1275-serif.WidthStr(pn, 40)/2, 3130, 40, 30)
	x0, x1 := 400, 2150
	y := 380.0
	if n == 1 { // contents page
		fonts.Get(fonts.SansBold).DrawString(m, "CONTENTS", 1275-fonts.Get(fonts.SansBold).WidthStr("CONTENTS", 70)/2, 520, 70, 10)
		y = 700
		items := []string{"Preface", "Beginnings", "The First Machines", "Measuring Motion", "Sharper Pictures", "Cleaning the Page", "Reading the Text", "Setting Type Again", "Checking the Work", "Index"}
		for i, it := range items {
			p := fmt.Sprint(3 + i*17)
			serif.DrawString(m, it, float64(x0), y, body, 15)
			wp := serif.WidthStr(p, body)
			serif.DrawString(m, p, float64(x1)-wp, y, body, 15)
			for x := float64(x0) + serif.WidthStr(it, body) + 30; x < float64(x1)-wp-30; x += 24 {
				serif.DrawString(m, ".", x, y, body, 15)
			}
			y += 110
		}
		return m
	}
	if n == 2 {
		fonts.Get(fonts.SansBold).DrawString(m, "Beginnings", float64(x0), 520, 84, 10)
		y = 680
	}
	for p := 0; y < 2900; p++ {
		if n == 3 && p == 1 { // a picture with a caption and a rule
			ph := img.New(1200, 700, 1)
			for yy := 0; yy < ph.H; yy++ {
				for xx := 0; xx < ph.W; xx++ {
					v := 120 + 80*math.Sin(float64(xx)/90)*math.Cos(float64(yy)/70) + 20*r.Float64()
					ph.Pix[yy*ph.W+xx] = float32(v)
				}
			}
			m.Paste(ph, 675, int(y))
			y += 760
			fonts.Get(fonts.SerifItalic).DrawString(m, "Figure 1. A picture that must stay a picture.", 675, y, 40, 15)
			y += 80
			for yy := int(y); yy < int(y)+5; yy++ {
				for xx := x0; xx < x1; xx++ {
					m.Pix[yy*pageW+xx] = 20
				}
			}
			y += 90
			continue
		}
		if p == 1 { // side note in the margin
			fonts.Get(fonts.Serif).DrawString(m, "Side note", 120, y, 32, 15)
			fonts.Get(fonts.Serif).DrawString(m, "in margin", 120, y+42, 32, 15)
		}
		y = setPara(m, para(r, 40+r.Intn(50)), x0, x1, y, body, fonts.Serif)
	}
	return m
}

func main() {
	out := flag.String("o", "test.mp4", "output video")
	npages := flag.Int("pages", 4, "pages")
	w := flag.Int("w", 1280, "video width")
	h := flag.Int("h", 720, "video height")
	disp := flag.Int("display", 760, "page width on screen (px)")
	speed := flag.Float64("speed", 6.37, "scroll speed in screen px per frame")
	blur := flag.Float64("blur", 0.9, "optical blur sigma (screen px)")
	blendEvery := flag.Int("blend", 9, "make every Nth frame a blend of its neighbours (0 = none)")
	flag.Parse()
	r := rand.New(rand.NewSource(7))
	// render the page strip at 2x screen scale
	ss := 2.0
	pw := int(float64(*disp) * ss)
	sc := float64(pw) / pageW
	ph := int(pageH * sc)
	gap := int(28 * ss)
	toolbar := 48
	viewH := *h - toolbar
	lead := int(float64(viewH) * ss * 0.6)
	stripW := int(float64(*w) * ss)
	stripH := lead*2 + *npages*(ph+gap)
	strip := img.NewFilled(stripW, stripH, 1, 64)
	for i := 0; i < *npages; i++ {
		fmt.Fprintf(os.Stderr, "rendering page %d\n", i+1)
		pg := makePage(i+1, r).Resize(pw, ph)
		strip.Paste(pg, (stripW-pw)/2, lead+i*(ph+gap))
	}
	strip.Save(*out + ".strip.png")
	cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "rawvideo", "-pix_fmt", "gray", "-s", fmt.Sprintf("%dx%d", *w, *h),
		"-r", "30", "-i", "-", "-c:v", "libx264", "-crf", "16", "-pix_fmt", "yuv420p", *out)
	in, _ := cmd.StdinPipe()
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		panic(err)
	}
	maxY := float64(stripH)/ss - float64(viewH)
	var frames []*img.Img
	render := func(pos float64) *img.Img {
		f := img.NewFilled(*w, *h, 1, 230)
		v := img.New(*w, viewH, 1)
		for y := 0; y < viewH; y++ {
			for x := 0; x < *w; x++ {
				// box-average 2x2 samples of the strip at fractional offset
				sy := (float64(y)+pos)*ss + 0.5
				sx := float64(x)*ss + 0.5
				v.Pix[y*(*w)+x] = strip.Bilinear(sx, sy, 0)
			}
		}
		v = v.GaussBlur(*blur)
		f.Paste(v, 0, toolbar)
		// toolbar with "buttons"
		for x := 20; x < 300; x += 60 {
			for y := 12; y < 36; y++ {
				for xx := x; xx < x+40; xx++ {
					f.Pix[y*(*w)+xx] = 120
				}
			}
		}
		for i := range f.Pix {
			f.Pix[i] += float32(r.NormFloat64() * 2.5)
		}
		f.Clamp()
		return f
	}
	n := 0
	for pos := 0.0; pos <= maxY; pos += *speed {
		frames = append(frames, render(pos))
		n++
	}
	// hold at the end
	for i := 0; i < 10; i++ {
		frames = append(frames, render(maxY))
	}
	for i, f := range frames {
		if *blendEvery > 0 && i%*blendEvery == *blendEvery-1 && i+1 < len(frames) {
			b := f.Clone()
			for k := range b.Pix {
				b.Pix[k] = 0.5*frames[i-1].Pix[k] + 0.5*frames[i+1].Pix[k]
			}
			f = b
		}
		in.Write(f.Bytes8())
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		panic(err)
	}
	fmt.Fprintf(os.Stderr, "wrote %s: %d frames\n", *out, len(frames))
}
