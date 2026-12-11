// Package img provides a small float32 image type and the image-processing
// primitives used by every stage of the pipeline.
package img

import (
	"bufio"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Img is a W×H image with C channels (1 = gray, 3 = RGB); values are 0..255.
type Img struct {
	W, H, C int
	Pix     []float32
}

// New allocates a black image.
func New(w, h, c int) *Img {
	return &Img{W: w, H: h, C: c, Pix: make([]float32, w*h*c)}
}

// NewFilled allocates an image filled with v.
func NewFilled(w, h, c int, v float32) *Img {
	m := New(w, h, c)
	for i := range m.Pix {
		m.Pix[i] = v
	}
	return m
}

func (m *Img) Clone() *Img {
	n := &Img{W: m.W, H: m.H, C: m.C, Pix: make([]float32, len(m.Pix))}
	copy(n.Pix, m.Pix)
	return n
}

// At returns channel c of pixel (x,y) with edge clamping.
func (m *Img) At(x, y, c int) float32 {
	if x < 0 {
		x = 0
	} else if x >= m.W {
		x = m.W - 1
	}
	if y < 0 {
		y = 0
	} else if y >= m.H {
		y = m.H - 1
	}
	return m.Pix[(y*m.W+x)*m.C+c]
}

func (m *Img) Set(x, y, c int, v float32) { m.Pix[(y*m.W+x)*m.C+c] = v }

// Gray returns the luminance of the image (a copy if already gray).
func (m *Img) Gray() *Img {
	if m.C == 1 {
		return m.Clone()
	}
	g := New(m.W, m.H, 1)
	for i := 0; i < m.W*m.H; i++ {
		p := m.Pix[i*m.C:]
		g.Pix[i] = 0.299*p[0] + 0.587*p[1] + 0.114*p[2]
	}
	return g
}

// ToRGB returns a 3-channel copy.
func (m *Img) ToRGB() *Img {
	if m.C == 3 {
		return m.Clone()
	}
	o := New(m.W, m.H, 3)
	for i := 0; i < m.W*m.H; i++ {
		v := m.Pix[i]
		o.Pix[i*3], o.Pix[i*3+1], o.Pix[i*3+2] = v, v, v
	}
	return o
}

// Crop returns the sub-image [x0,x1)×[y0,y1), clamped to bounds.
func (m *Img) Crop(x0, y0, x1, y1 int) *Img {
	x0, y0 = max(0, x0), max(0, y0)
	x1, y1 = min(m.W, x1), min(m.H, y1)
	if x1 <= x0 || y1 <= y0 {
		return New(1, 1, m.C)
	}
	o := New(x1-x0, y1-y0, m.C)
	for y := y0; y < y1; y++ {
		copy(o.Pix[(y-y0)*o.W*m.C:(y-y0+1)*o.W*m.C], m.Pix[(y*m.W+x0)*m.C:(y*m.W+x1)*m.C])
	}
	return o
}

// Paste copies src into m with its top-left corner at (x,y).
func (m *Img) Paste(src *Img, x, y int) {
	for sy := 0; sy < src.H; sy++ {
		dy := y + sy
		if dy < 0 || dy >= m.H {
			continue
		}
		for sx := 0; sx < src.W; sx++ {
			dx := x + sx
			if dx < 0 || dx >= m.W {
				continue
			}
			for c := 0; c < m.C; c++ {
				sc := c
				if sc >= src.C {
					sc = src.C - 1
				}
				m.Pix[(dy*m.W+dx)*m.C+c] = src.Pix[(sy*src.W+sx)*src.C+sc]
			}
		}
	}
}

// Clamp limits all values to 0..255.
func (m *Img) Clamp() {
	for i, v := range m.Pix {
		if v < 0 {
			m.Pix[i] = 0
		} else if v > 255 {
			m.Pix[i] = 255
		}
	}
}

// ---------- I/O ----------

// FromImage converts a Go image; gray sources stay single-channel unless forceRGB.
func FromImage(src image.Image, forceRGB bool) *Img {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	switch s := src.(type) {
	case *image.Gray:
		if !forceRGB {
			o := New(w, h, 1)
			for y := 0; y < h; y++ {
				row := s.Pix[y*s.Stride : y*s.Stride+w]
				for x, v := range row {
					o.Pix[y*w+x] = float32(v)
				}
			}
			return o
		}
	}
	isGray := !forceRGB
	if isGray {
		switch src.ColorModel() {
		case color.GrayModel, color.Gray16Model:
		default:
			isGray = false
		}
	}
	c := 3
	if isGray {
		c = 1
	}
	o := New(w, h, c)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r, g, bb, _ := src.At(b.Min.X+x, b.Min.Y+y).RGBA()
			i := (y*w + x) * c
			if c == 1 {
				o.Pix[i] = float32(r) / 257
			} else {
				o.Pix[i], o.Pix[i+1], o.Pix[i+2] = float32(r)/257, float32(g)/257, float32(bb)/257
			}
		}
	}
	return o
}

// ToImage converts to a Go image (Gray or RGBA).
func (m *Img) ToImage() image.Image {
	if m.C == 1 {
		g := image.NewGray(image.Rect(0, 0, m.W, m.H))
		for i, v := range m.Pix {
			g.Pix[i] = to8(v)
		}
		return g
	}
	r := image.NewRGBA(image.Rect(0, 0, m.W, m.H))
	for i := 0; i < m.W*m.H; i++ {
		r.Pix[i*4] = to8(m.Pix[i*3])
		r.Pix[i*4+1] = to8(m.Pix[i*3+1])
		r.Pix[i*4+2] = to8(m.Pix[i*3+2])
		r.Pix[i*4+3] = 255
	}
	return r
}

func to8(v float32) uint8 {
	if v <= 0 {
		return 0
	}
	if v >= 255 {
		return 255
	}
	return uint8(v + 0.5)
}

// Bytes8 returns the raw 8-bit samples (gray or RGB, no alpha).
func (m *Img) Bytes8() []byte {
	b := make([]byte, len(m.Pix))
	for i, v := range m.Pix {
		b[i] = to8(v)
	}
	return b
}

// Load reads a PNG or JPEG file.
func Load(path string) (*Img, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	src, _, err := image.Decode(bufio.NewReader(f))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return FromImage(src, false), nil
}

// Save writes PNG or JPEG depending on extension.
func (m *Img) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".jpg" || ext == ".jpeg" {
		err = jpeg.Encode(w, m.ToImage(), &jpeg.Options{Quality: 90})
	} else {
		enc := png.Encoder{CompressionLevel: png.BestSpeed}
		err = enc.Encode(w, m.ToImage())
	}
	if err == nil {
		err = w.Flush()
	}
	f.Close()
	if err != nil {
		os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}

// ---------- resampling ----------

func cubic(x float64) float64 {
	const a = -0.5
	x = math.Abs(x)
	if x <= 1 {
		return (a+2)*x*x*x - (a+3)*x*x + 1
	}
	if x < 2 {
		return a*x*x*x - 5*a*x*x + 8*a*x - 4*a
	}
	return 0
}

type taps struct {
	start []int
	w     [][]float32
}

func makeTaps(src, dst int) taps {
	scale := float64(dst) / float64(src)
	support := 2.0
	fs := 1.0
	if scale < 1 { // downscale: widen the filter
		fs = scale
		support = 2 / scale
	}
	t := taps{start: make([]int, dst), w: make([][]float32, dst)}
	for i := 0; i < dst; i++ {
		c := (float64(i)+0.5)/scale - 0.5
		lo := int(math.Floor(c - support + 1))
		hi := int(math.Floor(c + support))
		ws := make([]float32, 0, hi-lo+1)
		sum := 0.0
		for j := lo; j <= hi; j++ {
			v := cubic((float64(j) - c) * fs)
			ws = append(ws, float32(v))
			sum += v
		}
		for k := range ws {
			ws[k] /= float32(sum)
		}
		t.start[i] = lo
		t.w[i] = ws
	}
	return t
}

// Resize resamples with a bicubic (Catmull-Rom style) filter, antialiased when shrinking.
func (m *Img) Resize(w, h int) *Img {
	if w == m.W && h == m.H {
		return m.Clone()
	}
	tx := makeTaps(m.W, w)
	ty := makeTaps(m.H, h)
	tmp := New(w, m.H, m.C)
	parallelRows(m.H, func(y int) {
		for x := 0; x < w; x++ {
			for c := 0; c < m.C; c++ {
				var s float32
				for k, wt := range tx.w[x] {
					sx := clampi(tx.start[x]+k, 0, m.W-1)
					s += wt * m.Pix[(y*m.W+sx)*m.C+c]
				}
				tmp.Pix[(y*w+x)*m.C+c] = s
			}
		}
	})
	o := New(w, h, m.C)
	parallelRows(h, func(y int) {
		for x := 0; x < w; x++ {
			for c := 0; c < m.C; c++ {
				var s float32
				for k, wt := range ty.w[y] {
					sy := clampi(ty.start[y]+k, 0, m.H-1)
					s += wt * tmp.Pix[(sy*w+x)*m.C+c]
				}
				o.Pix[(y*w+x)*m.C+c] = s
			}
		}
	})
	o.Clamp()
	return o
}

// Scale resizes by a factor.
func (m *Img) Scale(f float64) *Img {
	return m.Resize(max(1, int(math.Round(float64(m.W)*f))), max(1, int(math.Round(float64(m.H)*f))))
}

// Bilinear samples channel c at a fractional position.
func (m *Img) Bilinear(x, y float64, c int) float32 {
	x0 := int(math.Floor(x))
	y0 := int(math.Floor(y))
	fx := float32(x - float64(x0))
	fy := float32(y - float64(y0))
	a := m.At(x0, y0, c)
	b := m.At(x0+1, y0, c)
	cc := m.At(x0, y0+1, c)
	d := m.At(x0+1, y0+1, c)
	return (a*(1-fx)+b*fx)*(1-fy) + (cc*(1-fx)+d*fx)*fy
}

// ---------- filters ----------

// BoxBlur applies a separable box blur of radius r (repeat for ~Gaussian).
func (m *Img) BoxBlur(r int) *Img {
	if r <= 0 {
		return m.Clone()
	}
	tmp := New(m.W, m.H, m.C)
	parallelRows(m.H, func(y int) {
		for c := 0; c < m.C; c++ {
			var s float32
			for k := -r; k <= r; k++ {
				s += m.At(k, y, c)
			}
			n := float32(2*r + 1)
			for x := 0; x < m.W; x++ {
				tmp.Pix[(y*m.W+x)*m.C+c] = s / n
				s += m.At(x+r+1, y, c) - m.At(x-r, y, c)
			}
		}
	})
	o := New(m.W, m.H, m.C)
	parallelCols(m.W, func(x int) {
		for c := 0; c < m.C; c++ {
			var s float32
			for k := -r; k <= r; k++ {
				s += tmp.At(x, k, c)
			}
			n := float32(2*r + 1)
			for y := 0; y < m.H; y++ {
				o.Pix[(y*m.W+x)*m.C+c] = s / n
				s += tmp.At(x, y+r+1, c) - tmp.At(x, y-r, c)
			}
		}
	})
	return o
}

// GaussBlur approximates a Gaussian with three box passes.
func (m *Img) GaussBlur(sigma float64) *Img {
	r := int(math.Round(sigma * 0.9))
	if r < 1 {
		r = 1
	}
	return m.BoxBlur(r).BoxBlur(r).BoxBlur(r)
}

// Unsharp sharpens: out = in + amount*(in - blur(in)).
func (m *Img) Unsharp(sigma, amount float64) *Img {
	b := m.GaussBlur(sigma)
	o := New(m.W, m.H, m.C)
	a := float32(amount)
	for i := range m.Pix {
		o.Pix[i] = m.Pix[i] + a*(m.Pix[i]-b.Pix[i])
	}
	o.Clamp()
	return o
}

// ---------- measurements ----------

// Sharpness returns the Tenengrad score (mean squared luminance gradient)
// of the rectangle. Comparing the same content across frames, blurred or
// blended frames score clearly lower.
func (m *Img) Sharpness(x0, y0, x1, y1 int) float64 {
	x0, y0 = max(1, x0), max(1, y0)
	x1, y1 = min(m.W-1, x1), min(m.H-1, y1)
	if x1-x0 < 3 || y1-y0 < 3 {
		return 0
	}
	var g float64
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			gx := float64(m.lum(x+1, y) - m.lum(x-1, y))
			gy := float64(m.lum(x, y+1) - m.lum(x, y-1))
			g += gx*gx + gy*gy
		}
	}
	return g / float64((x1-x0)*(y1-y0))
}

// SharpnessAll is Sharpness over the whole image.
func (m *Img) SharpnessAll() float64 { return m.Sharpness(0, 0, m.W, m.H) }

// Histogram of the luminance (256 bins).
func (m *Img) Histogram() [256]int {
	var h [256]int
	for i := 0; i < m.W*m.H; i++ {
		var v float32
		if m.C == 1 {
			v = m.Pix[i]
		} else {
			p := m.Pix[i*3:]
			v = 0.299*p[0] + 0.587*p[1] + 0.114*p[2]
		}
		h[to8(v)]++
	}
	return h
}

// Otsu returns the Otsu threshold of a histogram.
func Otsu(h [256]int) float64 {
	total := 0
	sum := 0.0
	for i, c := range h {
		total += c
		sum += float64(i * c)
	}
	sumB, wB := 0.0, 0
	best, thr := -1.0, 128.0
	for i := 0; i < 256; i++ {
		wB += h[i]
		if wB == 0 {
			continue
		}
		wF := total - wB
		if wF == 0 {
			break
		}
		sumB += float64(i * h[i])
		mB := sumB / float64(wB)
		mF := (sum - sumB) / float64(wF)
		v := float64(wB) * float64(wF) * (mB - mF) * (mB - mF)
		if v > best {
			best, thr = v, float64(i)
		}
	}
	return thr
}

// OtsuSlice computes the Otsu threshold of arbitrary 0..255 values.
func OtsuSlice(vs []float64) float64 {
	var h [256]int
	for _, v := range vs {
		h[clampi(int(v), 0, 255)]++
	}
	return Otsu(h)
}

// Percentile of a histogram (p in 0..1).
func HistPercentile(h [256]int, p float64) float64 {
	total := 0
	for _, c := range h {
		total += c
	}
	target := int(p * float64(total))
	acc := 0
	for i, c := range h {
		acc += c
		if acc > target {
			return float64(i)
		}
	}
	return 255
}

// Median of a float slice (copy-sorted).
func Median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	n := len(s)
	if n%2 == 1 {
		return s[n/2]
	}
	return (s[n/2-1] + s[n/2]) / 2
}

// Percentile of a float slice (p in 0..1).
func Percentile(v []float64, p float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	i := int(p * float64(len(s)-1))
	return s[clampi(i, 0, len(s)-1)]
}

// RowMeans returns the mean luminance of each row over columns [x0,x1).
func (m *Img) RowMeans(x0, x1 int) []float64 {
	x0, x1 = max(0, x0), min(m.W, x1)
	out := make([]float64, m.H)
	for y := 0; y < m.H; y++ {
		s := 0.0
		for x := x0; x < x1; x++ {
			s += float64(m.lum(x, y))
		}
		out[y] = s / float64(max(1, x1-x0))
	}
	return out
}

// ColMeans returns the mean luminance of each column over rows [y0,y1).
func (m *Img) ColMeans(y0, y1 int) []float64 {
	y0, y1 = max(0, y0), min(m.H, y1)
	out := make([]float64, m.W)
	for y := y0; y < y1; y++ {
		for x := 0; x < m.W; x++ {
			out[x] += float64(m.lum(x, y))
		}
	}
	for x := range out {
		out[x] /= float64(max(1, y1-y0))
	}
	return out
}

func (m *Img) lum(x, y int) float32 {
	p := m.Pix[(y*m.W+x)*m.C:]
	if m.C == 1 {
		return p[0]
	}
	return 0.299*p[0] + 0.587*p[1] + 0.114*p[2]
}

// Lum returns the luminance at (x,y) (no clamping).
func (m *Img) Lum(x, y int) float32 { return m.lum(x, y) }

// MeanAbsDiff compares two same-size images by luminance.
func MeanAbsDiff(a, b *Img) float64 {
	if a.W != b.W || a.H != b.H {
		b = b.Resize(a.W, a.H)
	}
	s := 0.0
	for y := 0; y < a.H; y++ {
		for x := 0; x < a.W; x++ {
			s += math.Abs(float64(a.lum(x, y) - b.lum(x, y)))
		}
	}
	return s / float64(a.W*a.H)
}

func clampi(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// Clampi is exported for other packages.
func Clampi(v, lo, hi int) int { return clampi(v, lo, hi) }
