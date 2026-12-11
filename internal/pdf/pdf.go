// Package pdf is a small streaming PDF writer: page images (JPEG or
// Flate, 8-bit or 1-bit), embedded TrueType fonts, invisible OCR text and
// vector lines. Objects are written to disk as they are added, so large
// books do not have to fit in memory.
package pdf

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"fmt"
	"image/jpeg"
	"os"
	"sort"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
)

// Writer writes a PDF file.
type Writer struct {
	f       *os.File
	w       *bufio.Writer
	off     int64
	offsets map[int]int64
	next    int
	pages   []int
	fonts   map[string]int // font key -> object number (written at Close)
	Title   string
}

const (
	objCatalog = 1
	objPages   = 2
)

// Create starts a new PDF file.
func Create(path string) (*Writer, error) {
	f, err := os.Create(path)
	if err != nil {
		return nil, err
	}
	w := &Writer{f: f, w: bufio.NewWriterSize(f, 1<<20), offsets: map[int]int64{}, next: 3, fonts: map[string]int{}}
	w.raw("%PDF-1.5\n%\xe2\xe3\xcf\xd3\n")
	return w, nil
}

func (w *Writer) raw(s string) {
	n, _ := w.w.WriteString(s)
	w.off += int64(n)
}

func (w *Writer) rawb(b []byte) {
	n, _ := w.w.Write(b)
	w.off += int64(n)
}

func (w *Writer) alloc() int { n := w.next; w.next++; return n }

func (w *Writer) obj(n int, body string) {
	w.offsets[n] = w.off
	w.raw(fmt.Sprintf("%d 0 obj\n%s\nendobj\n", n, body))
}

func (w *Writer) stream(n int, dict string, data []byte) {
	w.offsets[n] = w.off
	w.raw(fmt.Sprintf("%d 0 obj\n<<%s /Length %d>>\nstream\n", n, dict, len(data)))
	w.rawb(data)
	w.raw("\nendstream\nendobj\n")
}

func deflate(b []byte) []byte {
	var buf bytes.Buffer
	z, _ := zlib.NewWriterLevel(&buf, zlib.BestCompression)
	z.Write(b)
	z.Close()
	return buf.Bytes()
}

// Image is a placed image resource.
type Image struct {
	Name string
	obj  int
	W, H int
}

// ImageMode selects how a page image is stored.
type ImageMode int

const (
	Lossless ImageMode = iota // Flate, 8-bit
	JPEG                      // DCT
	Bilevel                   // 1-bit Flate (smallest for pure text)
	Gray4                     // 4-bit (16 grey levels) Flate, for text pages
)

// AddImage writes an image object.
func (w *Writer) AddImage(m *img.Img, mode ImageMode, quality int) (*Image, error) {
	n := w.alloc()
	cs := "/DeviceGray"
	if m.C == 3 {
		cs = "/DeviceRGB"
	}
	switch mode {
	case JPEG:
		var buf bytes.Buffer
		if quality == 0 {
			quality = 85
		}
		if err := jpeg.Encode(&buf, m.ToImage(), &jpeg.Options{Quality: quality}); err != nil {
			return nil, err
		}
		w.stream(n, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /DCTDecode", m.W, m.H, cs), buf.Bytes())
	case Bilevel:
		g := m
		if m.C != 1 {
			g = m.Gray()
		}
		rowBytes := (g.W + 7) / 8
		bits := make([]byte, rowBytes*g.H)
		for y := 0; y < g.H; y++ {
			for x := 0; x < g.W; x++ {
				if g.Pix[y*g.W+x] >= 128 { // 1 = white
					bits[y*rowBytes+x/8] |= 0x80 >> (x % 8)
				}
			}
		}
		w.stream(n, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 1 /Filter /FlateDecode", g.W, g.H), deflate(bits))
	case Gray4:
		g := m
		if m.C != 1 {
			g = m.Gray()
		}
		rowBytes := (g.W + 1) / 2
		nib := make([]byte, rowBytes*g.H)
		for y := 0; y < g.H; y++ {
			for x := 0; x < g.W; x++ {
				v := int(g.Pix[y*g.W+x]+8.5) / 17
				v = max(0, min(15, v))
				if x%2 == 0 {
					nib[y*rowBytes+x/2] |= byte(v << 4)
				} else {
					nib[y*rowBytes+x/2] |= byte(v)
				}
			}
		}
		w.stream(n, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace /DeviceGray /BitsPerComponent 4 /Filter /FlateDecode", g.W, g.H), deflate(nib))
	default:
		w.stream(n, fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /ColorSpace %s /BitsPerComponent 8 /Filter /FlateDecode", m.W, m.H, cs), deflate(m.Bytes8()))
	}
	return &Image{Name: fmt.Sprintf("Im%d", n), obj: n, W: m.W, H: m.H}, nil
}

// Font returns the resource name for a font, reserving its object.
// key is a fonts package face name, or "helvetica" for the standard
// (non-embedded) Helvetica used for invisible OCR text.
func (w *Writer) Font(key string) string {
	n, ok := w.fonts[key]
	if !ok {
		n = w.alloc()
		w.fonts[key] = n
	}
	return fmt.Sprintf("F%d", n)
}

// Page is a page being composed.
type Page struct {
	W, H   float64 // points
	buf    strings.Builder
	images map[string]int
	fonts  map[string]int
	w      *Writer
}

// NewPage starts a page of the given size in points.
func (w *Writer) NewPage(wPt, hPt float64) *Page {
	return &Page{W: wPt, H: hPt, images: map[string]int{}, fonts: map[string]int{}, w: w}
}

func f2(v float64) string {
	s := fmt.Sprintf("%.3f", v)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

// DrawImage places an image in the rectangle (x,y bottom-left, w,h) in points.
func (p *Page) DrawImage(im *Image, x, y, w, h float64) {
	p.images[im.Name] = im.obj
	fmt.Fprintf(&p.buf, "q %s 0 0 %s %s %s cm /%s Do Q\n", f2(w), f2(h), f2(x), f2(y), im.Name)
}

// Text draws encoded text with its baseline starting at (x,y) points.
// hs is horizontal scaling (1 = 100%). invisible text is searchable but
// not drawn (OCR layer).
func (p *Page) Text(fontKey string, size, x, y, hs float64, enc []byte, invisible bool, gray float64) {
	name := p.w.Font(fontKey)
	p.fonts[name] = p.w.fonts[fontKey]
	mode := 0
	if invisible {
		mode = 3
	}
	fmt.Fprintf(&p.buf, "BT %d Tr %s g /%s %s Tf %s Tz %s %s Td (%s) Tj ET\n",
		mode, f2(gray), name, f2(size), f2(hs*100), f2(x), f2(y), escape(enc))
}

// Line draws a straight line in points.
func (p *Page) Line(x1, y1, x2, y2, width, gray float64) {
	fmt.Fprintf(&p.buf, "q %s G %s w 0 J %s %s m %s %s l S Q\n", f2(gray), f2(width), f2(x1), f2(y1), f2(x2), f2(y2))
}

// Rect fills a rectangle.
func (p *Page) Rect(x, y, w, h, gray float64) {
	fmt.Fprintf(&p.buf, "q %s g %s %s %s %s re f Q\n", f2(gray), f2(x), f2(y), f2(w), f2(h))
}

func escape(b []byte) string {
	var s strings.Builder
	for _, c := range b {
		switch {
		case c == '\\' || c == '(' || c == ')':
			s.WriteByte('\\')
			s.WriteByte(c)
		case c < 32 || c > 126:
			fmt.Fprintf(&s, "\\%03o", c)
		default:
			s.WriteByte(c)
		}
	}
	return s.String()
}

// Finish writes the page.
func (p *Page) Finish() {
	w := p.w
	content := w.alloc()
	w.stream(content, " /Filter /FlateDecode", deflate([]byte(p.buf.String())))
	var res strings.Builder
	res.WriteString("<<")
	if len(p.images) > 0 {
		res.WriteString(" /XObject <<")
		for _, k := range sortedKeys(p.images) {
			fmt.Fprintf(&res, " /%s %d 0 R", k, p.images[k])
		}
		res.WriteString(" >>")
	}
	if len(p.fonts) > 0 {
		res.WriteString(" /Font <<")
		for _, k := range sortedKeys(p.fonts) {
			fmt.Fprintf(&res, " /%s %d 0 R", k, p.fonts[k])
		}
		res.WriteString(" >>")
	}
	res.WriteString(" >>")
	n := w.alloc()
	w.obj(n, fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %s %s] /Resources %s /Contents %d 0 R >>",
		objPages, f2(p.W), f2(p.H), res.String(), content))
	w.pages = append(w.pages, n)
}

func sortedKeys(m map[string]int) []string {
	var ks []string
	for k := range m {
		ks = append(ks, k)
	}
	sort.Strings(ks)
	return ks
}

func (w *Writer) writeFont(key string, n int) {
	if key == "helvetica" {
		w.obj(n, "<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>")
		return
	}
	ft := fonts.Get(key)
	file := w.alloc()
	w.stream(file, fmt.Sprintf(" /Filter /FlateDecode /Length1 %d", len(ft.Data)), deflate(ft.Data))
	desc := w.alloc()
	flags := 32
	if strings.Contains(ft.Name, "Serif") {
		flags |= 2
	}
	italic := 0
	if strings.Contains(ft.Name, "Italic") {
		flags |= 64
		italic = -12
	}
	w.obj(desc, fmt.Sprintf("<< /Type /FontDescriptor /FontName /%s /Flags %d /FontBBox [-600 -300 2000 1000] /ItalicAngle %d /Ascent %d /Descent %d /CapHeight %d /XHeight %d /StemV 80 /FontFile2 %d 0 R >>",
		ft.Name, flags, italic, int(ft.Ascent*1000), -int(ft.Descent*1000), int(ft.CapHeight*1000), int(ft.XHeight*1000), file))
	var ws strings.Builder
	for c := 32; c <= 255; c++ {
		fmt.Fprintf(&ws, "%d ", int(ft.Widths[c]*1000+0.5))
	}
	w.obj(n, fmt.Sprintf("<< /Type /Font /Subtype /TrueType /BaseFont /%s /FirstChar 32 /LastChar 255 /Widths [%s] /Encoding /WinAnsiEncoding /FontDescriptor %d 0 R >>",
		ft.Name, strings.TrimSpace(ws.String()), desc))
}

// Close writes fonts, the page tree, the catalogue and the cross-reference table.
func (w *Writer) Close() error {
	for _, k := range sortedKeys(w.fonts) {
		w.writeFont(k, w.fonts[k])
	}
	var kids strings.Builder
	for _, p := range w.pages {
		fmt.Fprintf(&kids, "%d 0 R ", p)
	}
	w.obj(objPages, fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.TrimSpace(kids.String()), len(w.pages)))
	w.obj(objCatalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", objPages))
	info := w.alloc()
	title := w.Title
	if title == "" {
		title = "vid2text"
	}
	w.obj(info, fmt.Sprintf("<< /Title (%s) /Producer (vid2text) >>", escape(fonts.Encode(title))))
	xref := w.off
	w.raw(fmt.Sprintf("xref\n0 %d\n0000000000 65535 f \n", w.next))
	for i := 1; i < w.next; i++ {
		w.raw(fmt.Sprintf("%010d 00000 n \n", w.offsets[i]))
	}
	w.raw(fmt.Sprintf("trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", w.next, objCatalog, info, xref))
	if err := w.w.Flush(); err != nil {
		w.f.Close()
		return err
	}
	return w.f.Close()
}

// PageCount returns the number of finished pages.
func (w *Writer) PageCount() int { return len(w.pages) }
