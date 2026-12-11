// Package fonts embeds the typefaces used for rebuilt pages and proof
// sheets and draws text with exactly the metrics written into the PDF.
//
// Liberation Serif has the same letter widths as Times New Roman and
// Liberation Sans the same as Arial/Helvetica (SIL Open Font License,
// see files/LICENSE-OFL.txt).
package fonts

import (
	"embed"
	"image"
	"image/draw"
	"strings"
	"sync"

	"golang.org/x/image/font"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"

	"github.com/demonztarz/vid-to-text/internal/img"
)

//go:embed files/*.ttf
var files embed.FS

// Font is one embedded typeface.
type Font struct {
	Name       string // PDF base font name
	Data       []byte
	f          *sfnt.Font
	UnitsPerEm float64
	Ascent     float64 // in em units (fractions of the size)
	Descent    float64 // positive, fraction of size
	CapHeight  float64
	XHeight    float64
	Widths     [256]float64 // advance per WinAnsi code, fraction of size
	glyph      [256]sfnt.GlyphIndex
	mu         sync.Mutex
	buf        sfnt.Buffer
}

var (
	loadOnce sync.Once
	all      map[string]*Font
)

// Names of the available faces.
const (
	Serif       = "serif"
	SerifBold   = "serif-bold"
	SerifItalic = "serif-italic"
	Sans        = "sans"
	SansBold    = "sans-bold"
	SansItalic  = "sans-italic"
)

var fileOf = map[string][2]string{
	Serif:       {"LiberationSerif-Regular.ttf", "LiberationSerif"},
	SerifBold:   {"LiberationSerif-Bold.ttf", "LiberationSerif-Bold"},
	SerifItalic: {"LiberationSerif-Italic.ttf", "LiberationSerif-Italic"},
	Sans:        {"LiberationSans-Regular.ttf", "LiberationSans"},
	SansBold:    {"LiberationSans-Bold.ttf", "LiberationSans-Bold"},
	SansItalic:  {"LiberationSans-Italic.ttf", "LiberationSans-Italic"},
}

// Get returns a face by name (see the constants); unknown names give Serif.
func Get(name string) *Font {
	loadOnce.Do(func() {
		all = map[string]*Font{}
		for k, v := range fileOf {
			data, err := files.ReadFile("files/" + v[0])
			if err != nil {
				panic(err)
			}
			all[k] = parse(v[1], data)
		}
	})
	if f, ok := all[name]; ok {
		return f
	}
	return all[Serif]
}

func parse(name string, data []byte) *Font {
	f, err := sfnt.Parse(data)
	if err != nil {
		panic(err)
	}
	ft := &Font{Name: name, Data: data, f: f}
	upm := float64(f.UnitsPerEm())
	ft.UnitsPerEm = upm
	ppem := fixed.Int26_6(int(upm) << 6)
	m, err := f.Metrics(&ft.buf, ppem, font.HintingNone)
	if err == nil {
		ft.Ascent = float64(m.Ascent) / 64 / upm
		ft.Descent = float64(m.Descent) / 64 / upm
		ft.CapHeight = float64(m.CapHeight) / 64 / upm
		ft.XHeight = float64(m.XHeight) / 64 / upm
	}
	if ft.CapHeight == 0 {
		ft.CapHeight = 0.66
	}
	if ft.XHeight == 0 {
		ft.XHeight = 0.46
	}
	for code := 0; code < 256; code++ {
		r := winAnsiRune(byte(code))
		if r == 0 {
			continue
		}
		gi, err := f.GlyphIndex(&ft.buf, r)
		if err != nil || gi == 0 {
			continue
		}
		ft.glyph[code] = gi
		adv, err := f.GlyphAdvance(&ft.buf, gi, ppem, font.HintingNone)
		if err == nil {
			ft.Widths[code] = float64(adv) / 64 / upm
		}
	}
	return ft
}

// Width returns the width of encoded text at the given size.
func (ft *Font) Width(enc []byte, size float64) float64 {
	w := 0.0
	for _, c := range enc {
		w += ft.Widths[c]
	}
	return w * size
}

// WidthStr encodes and measures a string.
func (ft *Font) WidthStr(s string, size float64) float64 { return ft.Width(Encode(s), size) }

// Draw renders encoded text onto dst with its baseline at (x, y), at pixel
// size `size`, horizontally scaled by hs, in gray level `ink` (0 = black).
func (ft *Font) Draw(dst *img.Img, enc []byte, x, y, size, hs float64, ink float32) {
	if len(enc) == 0 || size < 1 {
		return
	}
	w := ft.Width(enc, size) * hs
	x0 := int(x) - 2
	y0 := int(y-ft.Ascent*size*1.1) - 2
	x1 := int(x+w) + 3
	y1 := int(y+ft.Descent*size*1.2) + 3
	if x1 <= 0 || y1 <= 0 || x0 >= dst.W || y0 >= dst.H {
		return
	}
	bw, bh := x1-x0, y1-y0
	if bw <= 0 || bh <= 0 || bw > 20000 || bh > 5000 {
		return
	}
	r := vector.NewRasterizer(bw, bh)
	r.DrawOp = draw.Over
	ppem := fixed.Int26_6(int(ft.UnitsPerEm) << 6)
	sc := float32(size / ft.UnitsPerEm)
	pen := x - float64(x0)
	base := float32(y - float64(y0))
	ft.mu.Lock()
	for _, c := range enc {
		gi := ft.glyph[c]
		if gi != 0 {
			segs, err := ft.f.LoadGlyph(&ft.buf, gi, ppem, nil)
			if err == nil {
				px := float32(pen)
				hx := float32(hs) * sc
				for _, s := range segs {
					p := func(i int) (float32, float32) {
						return px + float32(s.Args[i].X)/64*hx, base + float32(s.Args[i].Y)/64*sc
					}
					switch s.Op {
					case sfnt.SegmentOpMoveTo:
						a, b := p(0)
						r.MoveTo(a, b)
					case sfnt.SegmentOpLineTo:
						a, b := p(0)
						r.LineTo(a, b)
					case sfnt.SegmentOpQuadTo:
						a, b := p(0)
						c2, d := p(1)
						r.QuadTo(a, b, c2, d)
					case sfnt.SegmentOpCubeTo:
						a, b := p(0)
						c2, d := p(1)
						e, f := p(2)
						r.CubeTo(a, b, c2, d, e, f)
					}
				}
				r.ClosePath()
			}
		}
		pen += ft.Widths[c] * size * hs
	}
	ft.mu.Unlock()
	mask := image.NewAlpha(image.Rect(0, 0, bw, bh))
	r.Draw(mask, mask.Bounds(), image.Opaque, image.Point{})
	for yy := 0; yy < bh; yy++ {
		dy := y0 + yy
		if dy < 0 || dy >= dst.H {
			continue
		}
		for xx := 0; xx < bw; xx++ {
			a := mask.Pix[yy*mask.Stride+xx]
			if a == 0 {
				continue
			}
			dx := x0 + xx
			if dx < 0 || dx >= dst.W {
				continue
			}
			af := float32(a) / 255
			i := (dy*dst.W + dx) * dst.C
			for c := 0; c < dst.C; c++ {
				dst.Pix[i+c] = dst.Pix[i+c]*(1-af) + ink*af
			}
		}
	}
}

// DrawString encodes and draws a string with no horizontal scaling.
func (ft *Font) DrawString(dst *img.Img, s string, x, y, size float64, ink float32) {
	ft.Draw(dst, Encode(s), x, y, size, 1, ink)
}

// ---------- WinAnsi encoding ----------

var specials = map[rune]byte{
	'€': 0x80, '‚': 0x82, 'ƒ': 0x83, '„': 0x84, '…': 0x85, '†': 0x86, '‡': 0x87,
	'ˆ': 0x88, '‰': 0x89, 'Š': 0x8A, '‹': 0x8B, 'Œ': 0x8C, 'Ž': 0x8E, '‘': 0x91,
	'’': 0x92, '“': 0x93, '”': 0x94, '•': 0x95, '–': 0x96, '—': 0x97, '˜': 0x98,
	'™': 0x99, 'š': 0x9A, '›': 0x9B, 'œ': 0x9C, 'ž': 0x9E, 'Ÿ': 0x9F,
}

var specialsRev = func() map[byte]rune {
	m := map[byte]rune{}
	for r, b := range specials {
		m[b] = r
	}
	return m
}()

func winAnsiRune(b byte) rune {
	switch {
	case b >= 32 && b < 127:
		return rune(b)
	case b >= 160:
		return rune(b)
	}
	return specialsRev[b]
}

var expand = strings.NewReplacer("ﬁ", "fi", "ﬂ", "fl", "ﬀ", "ff", "ﬃ", "ffi", "ﬄ", "ffl",
	"‐", "-", "‑", "-", "‒", "–", "−", "-", "­", "",
	"‛", "'", "′", "'", "″", "\"", "\t", " ")

// Encode converts text to WinAnsi bytes; characters outside it become '?'.
func Encode(s string) []byte {
	s = expand.Replace(s)
	out := make([]byte, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 32 && r < 127:
			out = append(out, byte(r))
		case r >= 160 && r <= 255:
			out = append(out, byte(r))
		default:
			if b, ok := specials[r]; ok {
				out = append(out, b)
			} else if r >= 32 {
				out = append(out, '?')
			}
		}
	}
	return out
}
