package rebuild

import (
	"fmt"
	"math"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
)

var styleColor = map[string][3]float32{
	Body:     {40, 90, 220},
	Heading:  {220, 30, 30},
	Sidenote: {20, 150, 40},
	TOC:      {150, 40, 190},
	PageNum:  {240, 130, 0},
	Header:   {150, 90, 30},
	Footer:   {150, 90, 30},
	Caption:  {0, 150, 150},
}

// FillRect paints a rectangle on an RGB image.
func FillRect(m *img.Img, x0, y0, x1, y1 int, c [3]float32) {
	for y := max(0, y0); y < min(m.H, y1); y++ {
		for x := max(0, x0); x < min(m.W, x1); x++ {
			i := (y*m.W + x) * m.C
			for k := 0; k < m.C; k++ {
				m.Pix[i+k] = c[min(k, 2)]
			}
		}
	}
}

// StrokeRect outlines a rectangle.
func StrokeRect(m *img.Img, x0, y0, x1, y1, t int, c [3]float32) {
	FillRect(m, x0, y0, x1, y0+t, c)
	FillRect(m, x0, y1-t, x1, y1, c)
	FillRect(m, x0, y0, x0+t, y1, c)
	FillRect(m, x1-t, y0, x1, y1, c)
}

// drawText draws coloured text on an RGB image.
func drawText(m *img.Img, face, s string, x, y, size float64, c [3]float32) {
	// draw in gray on a mask, then colour it
	ft := fonts.Get(face)
	enc := fonts.Encode(s)
	w := int(ft.Width(enc, size)) + 4
	h := int(size*1.4) + 4
	mask := img.NewFilled(w, h, 1, 255)
	ft.Draw(mask, enc, 2, size*1.05, size, 1, 0)
	ox, oy := int(x)-2, int(y-size*1.05)
	for yy := 0; yy < h; yy++ {
		for xx := 0; xx < w; xx++ {
			a := (255 - mask.Pix[yy*w+xx]) / 255
			if a <= 0 {
				continue
			}
			X, Y := ox+xx, oy+yy
			if X < 0 || Y < 0 || X >= m.W || Y >= m.H {
				continue
			}
			i := (Y*m.W + X) * 3
			for k := 0; k < 3; k++ {
				m.Pix[i+k] = m.Pix[i+k]*(1-a) + c[k]*a
			}
		}
	}
}

// wrap splits text into lines that fit width at size.
func wrap(face, s string, size, width float64) []string {
	ft := fonts.Get(face)
	var out []string
	cur := ""
	for _, w := range strings.Fields(s) {
		t := w
		if cur != "" {
			t = cur + " " + w
		}
		if ft.WidthStr(t, size) > width && cur != "" {
			out = append(out, cur)
			cur = w
		} else {
			cur = t
		}
	}
	if cur != "" || len(out) == 0 {
		out = append(out, cur)
	}
	return out
}

// ProofSheets draws proofreading sheets for a page: the scan with every
// line boxed and numbered, beside the recognised text. The page is split
// into `parts` horizontal sections, one sheet each.
func (m *Model) ProofSheets(page *img.Img, parts int) []*img.Img {
	if parts < 1 {
		parts = 1
	}
	const leftW, rightW, pad = 1500, 1150, 20
	sc := float64(leftW) / float64(page.W)
	rgb := page.ToRGB()
	var sheets []*img.Img
	live := m.Lines
	secH := (page.H + parts - 1) / parts
	for p := 0; p < parts; p++ {
		y0, y1 := p*secH, min(page.H, (p+1)*secH)
		// sections overlap slightly so no line is cut in half without being listed
		var lines []*TLine
		for _, l := range live {
			cy := (l.Box[1] + l.Box[3]) / 2
			if cy >= y0 && cy < y1 {
				lines = append(lines, l)
			}
		}
		cy0 := y0
		cy1 := y1
		for _, l := range lines {
			cy0 = min(cy0, l.Box[1]-4)
			cy1 = max(cy1, l.Box[3]+4)
		}
		cy0, cy1 = max(0, cy0), min(page.H, cy1)
		section := rgb.Crop(0, cy0, page.W, cy1)
		small := section.Resize(leftW, int(math.Round(float64(section.H)*sc)))
		// text panel height
		const ts = 21.0
		var rows [][2]string
		for _, l := range lines {
			tag := l.Style
			flags := []string{}
			if l.Deleted {
				flags = append(flags, "DELETED")
			}
			if l.AsImage {
				flags = append(flags, "image")
			}
			if l.DropCap {
				flags = append(flags, "dropcap")
			}
			if l.Bold {
				flags = append(flags, "bold")
			}
			if l.Italic {
				flags = append(flags, "italic")
			}
			if l.Conf > 0 && l.Conf < 60 {
				flags = append(flags, fmt.Sprintf("low conf %.0f", l.Conf))
			}
			if len(flags) > 0 {
				tag += ", " + strings.Join(flags, ", ")
			}
			rows = append(rows, [2]string{fmt.Sprintf("%s [%s]", l.ID, tag), l.Text})
		}
		textH := 80
		for _, r := range rows {
			textH += 29 * (1 + len(wrap(fonts.Serif, r[1], ts, rightW-60)))
			textH += 6
		}
		H := max(small.H+2*pad+50, textH+2*pad)
		sheet := img.NewFilled(leftW+rightW+3*pad, H, 3, 255)
		sheet.Paste(small, pad, pad+50)
		drawText(sheet, fonts.SansBold, fmt.Sprintf("Page %d  (part %d of %d, rows %d-%d)", m.N, p+1, parts, cy0, cy1), pad, pad+30, 26, [3]float32{0, 0, 0})
		ox, oy := float64(pad), float64(pad+50)-float64(cy0)*sc
		box := func(b [4]int) (int, int, int, int) {
			return int(ox + float64(b[0])*sc), int(oy + float64(b[1])*sc), int(ox + float64(b[2])*sc), int(oy + float64(b[3])*sc)
		}
		for _, f := range m.Figures {
			x0, y0, x1, y1 := box(f)
			StrokeRect(sheet, x0, y0, x1, y1, 3, [3]float32{0, 180, 0})
			drawText(sheet, fonts.SansBold, "picture", float64(x0+4), float64(y0+22), 18, [3]float32{0, 140, 0})
		}
		for _, r := range m.Rules {
			x0, y0, x1, y1 := box([4]int{int(r.X0), int(r.Y0), int(r.X1), int(r.Y1)})
			FillRect(sheet, x0, y0-1, max(x1, x0+3), max(y1, y0+3), [3]float32{0, 200, 220})
		}
		for _, l := range lines {
			c := styleColor[l.Style]
			if l.Deleted {
				c = [3]float32{160, 160, 160}
			}
			x0, y0, x1, y1 := box(l.Box)
			StrokeRect(sheet, x0-2, y0-2, x1+2, y1+2, 2, c)
			lab := l.ID
			lw := int(fonts.Get(fonts.SansBold).WidthStr(lab, 16)) + 6
			lx := max(0, x0-lw-4)
			FillRect(sheet, lx, y0-2, lx+lw, y0+18, c)
			drawText(sheet, fonts.SansBold, lab, float64(lx+3), float64(y0+13), 16, [3]float32{255, 255, 255})
			if l.Deleted {
				FillRect(sheet, x0, (y0+y1)/2, x1, (y0+y1)/2+2, [3]float32{200, 0, 0})
			}
		}
		// text panel
		tx := float64(leftW + 2*pad)
		ty := float64(pad + 30)
		drawText(sheet, fonts.SansBold, "Recognised text (number [style]):", tx, ty, 22, [3]float32{0, 0, 0})
		ty += 40
		for i, r := range rows {
			c := styleColor[lines[i].Style]
			drawText(sheet, fonts.SansBold, r[0], tx, ty, 17, c)
			ty += ts * 1.35
			for _, wl := range wrap(fonts.Serif, r[1], ts, rightW-60) {
				drawText(sheet, fonts.Serif, wl, tx+30, ty, ts, [3]float32{0, 0, 0})
				ty += ts * 1.35
			}
			ty += 6
		}
		sheets = append(sheets, sheet)
	}
	return sheets
}
