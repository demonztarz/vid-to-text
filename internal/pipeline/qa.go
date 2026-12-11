package pipeline

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/clean"
	"github.com/demonztarz/vid-to-text/internal/fonts"
	"github.com/demonztarz/vid-to-text/internal/img"
	"github.com/demonztarz/vid-to-text/internal/pages"
	"github.com/demonztarz/vid-to-text/internal/rebuild"
	"github.com/demonztarz/vid-to-text/internal/tools"
)

func label(m *img.Img, s string, x, y, size float64) {
	ft := fonts.Get(fonts.SansBold)
	w := ft.WidthStr(s, size)
	rebuild.FillRect(m, int(x)-4, int(y-size)-4, int(x+w)+4, int(y+size*0.3)+4, [3]float32{255, 255, 230})
	ft.Draw(m, fonts.Encode(s), x, y, size, 1, 0)
}

// ContactSheet lays out page thumbnails in a grid, labelled with page numbers.
func ContactSheet(files []string, cols, thumbW int) (*img.Img, error) {
	if len(files) == 0 {
		return nil, fmt.Errorf("no pages")
	}
	var thumbs []*img.Img
	maxH := 0
	for _, f := range files {
		m, err := img.Load(f)
		if err != nil {
			return nil, err
		}
		t := m.ToRGB().Resize(thumbW, max(1, m.H*thumbW/m.W))
		thumbs = append(thumbs, t)
		maxH = max(maxH, t.H)
	}
	pad := 16
	rows := (len(thumbs) + cols - 1) / cols
	sheet := img.NewFilled(cols*(thumbW+pad)+pad, rows*(maxH+pad+30)+pad, 3, 200)
	for i, t := range thumbs {
		x := pad + (i%cols)*(thumbW+pad)
		y := pad + (i/cols)*(maxH+pad+30)
		sheet.Paste(t, x, y+30)
		label(sheet, fmt.Sprintf("p%d", PageNumber(files[i])), float64(x+4), float64(y+24), 20)
	}
	return sheet, nil
}

// densest returns the w×h window of a page with the most ink, outside pictures.
func densest(m *img.Img, w, h int, photos [][4]int) (int, int) {
	g := m.Gray()
	step := max(8, min(w, h)/4)
	bestX, bestY, best := 0, 0, -1.0
	for y := 0; y+h <= g.H; y += step {
		for x := 0; x+w <= g.W; x += step {
			skip := false
			for _, p := range photos {
				if x < p[2] && p[0] < x+w && y < p[3] && p[1] < y+h {
					skip = true
				}
			}
			if skip {
				continue
			}
			s := 0.0
			for yy := y; yy < y+h; yy += 4 {
				for xx := x; xx < x+w; xx += 4 {
					if g.Pix[yy*g.W+xx] < 128 {
						s++
					}
				}
			}
			if s > best {
				best, bestX, bestY = s, x, y
			}
		}
	}
	return bestX, bestY
}

// QA writes contact sheets, before/after close-ups, sharpness scores and
// spot checks of the finished PDF into the qa folder.
func (r *Run) QA(ctx context.Context) error {
	r.Logf("== qa: contact sheets, close-ups, sharpness, spot checks")
	dir := r.Path(DirQA)
	os.RemoveAll(dir)
	os.MkdirAll(dir, 0o755)
	// 1. contact sheets per stage, 20 pages per sheet
	for _, st := range []string{DirPages, DirClean, DirRebuilt} {
		files, err := r.PageFiles(st)
		if err != nil || len(files) == 0 {
			continue
		}
		for s := 0; s < len(files); s += 20 {
			sheet, err := ContactSheet(files[s:min(len(files), s+20)], 5, 300)
			if err != nil {
				return err
			}
			name := fmt.Sprintf("thumbs-%s-%02d.jpg", st, s/20+1)
			if err := sheet.Save(filepath.Join(dir, name)); err != nil {
				return err
			}
		}
	}
	// 2. close-ups and 3. sharpness scores
	res, _ := pages.LoadResults(r.Path(DirPages))
	byN := map[int]pages.Result{}
	for _, p := range res {
		byN[p.N] = p
	}
	files, _ := r.PageFiles(DirClean)
	var csv strings.Builder
	csv.WriteString("page,method,frames,aligned,sharp_stitch,sharp_superres,gain_percent,sharp_clean,note\n")
	for _, f := range files {
		n := PageNumber(f)
		p := byN[n]
		cl, err := img.Load(f)
		if err != nil {
			return err
		}
		info, _ := clean.LoadInfo(f)
		cw, ch := 700, 260
		cx, cy := densest(cl, cw, ch, info.Photos)
		shClean := cl.Sharpness(cx, cy, cx+cw, cy+ch)
		gain := 0.0
		if p.SharpStitch > 0 && p.SharpSR > 0 {
			gain = (p.SharpSR/p.SharpStitch - 1) * 100
		}
		fmt.Fprintf(&csv, "%d,%s,%d,%d,%.1f,%.1f,%.1f,%.1f,%s\n", n, p.Method, p.Frames, p.Aligned, p.SharpStitch, p.SharpSR, gain, shClean, p.Note)
		// map the clean crop back to the combined page
		crops := []*img.Img{}
		names := []string{}
		if info.W > 0 {
			{
				sw := float64(info.Crop[2] - info.Crop[0])
				sh := float64(info.Crop[3] - info.Crop[1])
				s := math.Min(float64(info.W)/sw, float64(info.H)/sh)
				ox := (float64(info.W) - sw*s) / 2
				oy := (float64(info.H) - sh*s) / 2
				x2 := float64(info.Crop[0]) + (float64(cx)-ox)/s
				y2 := float64(info.Crop[1]) + (float64(cy)-oy)/s
				w2, h2 := float64(cw)/s, float64(ch)/s
				sc := float64(r.Cfg.Scale)
				for _, v := range []struct {
					file, name string
					f          float64
				}{
					{fmt.Sprintf("page-%04d-stitch.png", n), "stitched (1 frame per row)", 1 / sc},
					{fmt.Sprintf("page-%04d-superres.png", n), "super-resolution", 1},
					{fmt.Sprintf("page-%04d.png", n), "combined (" + p.Method + ")", 1},
				} {
					m, err := img.Load(r.Path(DirPages, v.file))
					if err != nil {
						continue
					}
					c := m.Crop(int(x2*v.f), int(y2*v.f), int((x2+w2)*v.f), int((y2+h2)*v.f))
					crops = append(crops, c.ToRGB().Resize(cw, ch))
					names = append(names, v.name)
				}
			}
		}
		crops = append(crops, cl.Crop(cx, cy, cx+cw, cy+ch).ToRGB())
		names = append(names, "cleaned 300 dpi")
		if rb, err := img.Load(r.Path(DirRebuilt, fmt.Sprintf("page-%04d.png", n))); err == nil {
			crops = append(crops, rb.Crop(cx, cy, cx+cw, cy+ch).ToRGB())
			names = append(names, "rebuilt")
		}
		sheet := img.NewFilled(cw+20, len(crops)*(ch+40)+10, 3, 255)
		for i, c := range crops {
			y := 10 + i*(ch+40)
			sheet.Paste(c, 10, y+30)
			label(sheet, names[i], 14, float64(y+24), 20)
		}
		if err := sheet.Save(filepath.Join(dir, fmt.Sprintf("closeup-%04d.png", n))); err != nil {
			return err
		}
	}
	os.WriteFile(filepath.Join(dir, "sharpness.csv"), []byte(csv.String()), 0o644)
	// 4. spot checks of the finished PDFs: first, middle and last page
	for _, name := range []string{r.Cfg.Name + ".pdf", r.Cfg.Name + "-rebuilt.pdf"} {
		path := r.Path(DirOutput, name)
		if _, err := os.Stat(path); err != nil || len(files) == 0 {
			continue
		}
		picks := uniq([]int{1, (len(files) + 1) / 2, len(files)})
		for _, pg := range picks {
			out := filepath.Join(dir, fmt.Sprintf("spot-%s-p%d", strings.TrimSuffix(name, ".pdf"), pg))
			if tools.Has("pdftoppm") {
				if _, err := tools.Run(ctx, "pdftoppm", "-r", "100", "-f", strconv.Itoa(pg), "-l", strconv.Itoa(pg), "-singlefile", "-png", path, out); err != nil {
					r.Logf("  spot check failed: %v", err)
				}
			} else {
				// without poppler, show the page images the PDF was made from
				src := files[pg-1]
				if strings.Contains(name, "rebuilt") {
					src = r.Path(DirRebuilt, filepath.Base(files[pg-1]))
				}
				if m, err := img.Load(src); err == nil {
					m.Scale(1.0 / 3).Save(out + ".png")
				}
			}
		}
		if tools.Has("pdfinfo") {
			if b, err := tools.Run(ctx, "pdfinfo", path); err == nil {
				os.WriteFile(filepath.Join(dir, "pdfinfo-"+strings.TrimSuffix(name, ".pdf")+".txt"), b, 0o644)
			}
		}
	}
	r.Logf("qa written to %s", dir)
	return nil
}

func uniq(v []int) []int {
	seen := map[int]bool{}
	var out []int
	for _, x := range v {
		if x > 0 && !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}
