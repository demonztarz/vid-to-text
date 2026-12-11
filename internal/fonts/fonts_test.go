package fonts

import (
	"os"
	"testing"

	"github.com/demonztarz/vid-to-text/internal/img"
)

func TestDraw(t *testing.T) {
	m := img.NewFilled(600, 120, 1, 255)
	f := Get(Serif)
	f.DrawString(m, "Hello, Typeset World — ‘quotes’", 10, 60, 40, 0)
	Get(SansBold).Draw(m, Encode("Heading"), 10, 110, 30, 1.3, 0)
	if f.Widths['a'] <= 0 || f.Widths['W'] <= f.Widths['i'] {
		t.Fatalf("widths %v %v", f.Widths['a'], f.Widths['W'])
	}
	if d := os.Getenv("FONT_OUT"); d != "" {
		m.Save(d)
	}
	ink := 0
	for _, v := range m.Pix {
		if v < 128 {
			ink++
		}
	}
	if ink < 500 {
		t.Fatalf("too little ink %d", ink)
	}
}
