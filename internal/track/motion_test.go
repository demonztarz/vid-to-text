package track

import (
	"math"
	"math/rand"
	"testing"

	"github.com/demonztarz/vid-to-text/internal/img"
)

// textured makes a random "text-like" image, then samples a shifted view.
func textured(w, h int) *img.Img {
	r := rand.New(rand.NewSource(1))
	m := img.NewFilled(w, h, 1, 240)
	for i := 0; i < w*h/60; i++ {
		x, y := r.Intn(w-6), r.Intn(h-3)
		for dy := 0; dy < 3; dy++ {
			for dx := 0; dx < 6; dx++ {
				m.Pix[(y+dy)*w+x+dx] = 30
			}
		}
	}
	return m.GaussBlur(1)
}

func view(src *img.Img, ox, oy float64, w, h int) *img.Img {
	v := img.New(w, h, 1)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v.Pix[y*w+x] = src.Bilinear(float64(x)+ox, float64(y)+oy, 0)
		}
	}
	return v
}

func TestMatchSubpixel(t *testing.T) {
	src := textured(700, 900)
	a := view(src, 20, 10, 640, 360)
	for _, d := range [][2]float64{{0, 7.3}, {1.4, 23.6}, {-0.7, 101.25}, {0, -12.8}} {
		b := view(src, 20+d[0], 10+d[1], 640, 360)
		e := DefaultMatcher().Match(buildPyramid(a, 60), buildPyramid(b, 60), 0, 0, 0)
		if math.Abs(e.DY-d[1]) > 0.35 || math.Abs(e.DX-d[0]) > 0.35 {
			t.Errorf("shift %v: got %.2f,%.2f", d, e.DX, e.DY)
		}
		// Lucas-Kanade refinement against the source
		ox, oy, ok := RefineLK(src, b, 20+d[0]+0.4, 10+d[1]-0.3, 5, 355)
		if !ok || math.Abs(ox-(20+d[0])) > 0.05 || math.Abs(oy-(10+d[1])) > 0.05 {
			t.Errorf("LK shift %v: got %.3f,%.3f ok=%v", d, ox-20, oy-10, ok)
		}
	}
}
