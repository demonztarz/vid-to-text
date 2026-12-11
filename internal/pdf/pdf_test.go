package pdf

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
)

func TestWriter(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.pdf")
	w, err := Create(p)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		pg := w.NewPage(612, 792)
		im, _ := w.AddImage(img.NewFilled(100, 100, 1, 200), Lossless, 0)
		pg.DrawImage(im, 0, 0, 612, 792)
		pg.Text("helvetica", 12, 72, 700, 1, fonts.Encode("Hidden (searchable) text"), true, 0)
		pg.Text(fonts.Serif, 12, 72, 680, 1, fonts.Encode("Visible café text"), false, 0)
		pg.Line(72, 600, 500, 600, 1, 0)
		pg.Finish()
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	if !strings.HasPrefix(string(b), "%PDF-1.5") || !strings.Contains(string(b), "%%EOF") {
		t.Fatal("not a PDF")
	}
	if _, err := exec.LookPath("pdftotext"); err == nil {
		out, err := exec.Command("pdftotext", p, "-").Output()
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), "Hidden (searchable) text") || !strings.Contains(string(out), "Visible café text") {
			t.Errorf("text not extractable: %q", out)
		}
	}
}
