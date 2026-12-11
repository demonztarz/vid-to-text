// Package ocr runs Tesseract and records where each line and word sits.
package ocr

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/tools"
)

// Word is one recognised word.
type Word struct {
	Text string  `json:"text"`
	Box  [4]int  `json:"box"` // x0,y0,x1,y1 pixels
	Conf float64 `json:"conf"`
}

// Line is one recognised text line.
type Line struct {
	ID       int     `json:"id"`
	Box      [4]int  `json:"box"`
	Baseline float64 `json:"baseline"` // y of the baseline at the line's left edge
	Slope    float64 `json:"slope"`
	XSize    float64 `json:"x_size"` // Tesseract's row height
	Block    int     `json:"block"`
	Par      int     `json:"par"`
	Kind     string  `json:"kind,omitempty"` // tesseract class (ocr_line, ocr_header, ocr_caption...)
	Words    []Word  `json:"words"`
	Text     string  `json:"text"`
}

// Layout is the recognised structure of one page.
type Layout struct {
	Page  int      `json:"page"`
	Image string   `json:"image"`
	W     int      `json:"w"`
	H     int      `json:"h"`
	Lines []Line   `json:"lines"`
	Photo [][4]int `json:"photos,omitempty"`
}

// Options for recognition.
type Options struct {
	Lang       string
	TessData   string // directory with .traineddata (e.g. the "best" models)
	PSM        int
	DPI        int
	ExtraFlags []string
}

// Recognize runs tesseract on an image and returns its layout. It also
// writes base.hocr and base.txt.
func Recognize(ctx context.Context, image, base string, o Options) (*Layout, error) {
	if o.Lang == "" {
		o.Lang = "eng"
	}
	if o.DPI == 0 {
		o.DPI = 300
	}
	args := []string{image, base, "-l", o.Lang, "--dpi", strconv.Itoa(o.DPI)}
	if o.PSM > 0 {
		args = append(args, "--psm", strconv.Itoa(o.PSM))
	}
	if o.TessData != "" {
		args = append(args, "--tessdata-dir", o.TessData)
	}
	args = append(args, o.ExtraFlags...)
	// set the outputs with -c rather than the "hocr"/"txt" config files, which
	// are not found when --tessdata-dir points at a downloaded model folder
	args = append(args, "-c", "preserve_interword_spaces=0", "-c", "tessedit_create_hocr=1", "-c", "tessedit_create_txt=1")
	if _, err := tools.Run(ctx, "tesseract", args...); err != nil {
		return nil, err
	}
	f, err := os.Open(base + ".hocr")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	lay, err := ParseHOCR(f)
	if err != nil {
		return nil, fmt.Errorf("%s.hocr: %w", base, err)
	}
	lay.Image = image
	return lay, nil
}

var (
	reBBox  = regexp.MustCompile(`bbox (-?\d+) (-?\d+) (-?\d+) (-?\d+)`)
	reBase  = regexp.MustCompile(`baseline (-?[\d.]+) (-?[\d.]+)`)
	reXSize = regexp.MustCompile(`x_size (-?[\d.]+)`)
	reConf  = regexp.MustCompile(`x_wconf (-?[\d.]+)`)
)

func parseBox(title string) ([4]int, bool) {
	m := reBBox.FindStringSubmatch(title)
	if m == nil {
		return [4]int{}, false
	}
	var b [4]int
	for i := 0; i < 4; i++ {
		b[i], _ = strconv.Atoi(m[i+1])
	}
	return b, true
}

// ParseHOCR reads Tesseract hOCR output.
func ParseHOCR(r io.Reader) (*Layout, error) {
	dec := xml.NewDecoder(r)
	dec.Strict = false
	dec.AutoClose = xml.HTMLAutoClose
	dec.Entity = xml.HTMLEntity
	lay := &Layout{}
	var cur *Line
	var curWord *Word
	depthWord := -1
	depth := 0
	block, par := 0, 0
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			depth++
			var class, title string
			for _, a := range t.Attr {
				switch a.Name.Local {
				case "class":
					class = a.Value
				case "title":
					title = a.Value
				}
			}
			switch class {
			case "ocr_page":
				if b, ok := parseBox(title); ok {
					lay.W, lay.H = b[2], b[3]
				}
			case "ocr_carea":
				block++
			case "ocr_par":
				par++
			case "ocr_line", "ocr_header", "ocr_caption", "ocr_textfloat":
				if cur != nil {
					lay.Lines = append(lay.Lines, *cur)
				}
				b, _ := parseBox(title)
				cur = &Line{Box: b, Block: block, Par: par, Kind: class}
				if m := reBase.FindStringSubmatch(title); m != nil {
					cur.Slope, _ = strconv.ParseFloat(m[1], 64)
					off, _ := strconv.ParseFloat(m[2], 64)
					cur.Baseline = float64(b[3]) + off
				} else {
					cur.Baseline = float64(b[3])
				}
				if m := reXSize.FindStringSubmatch(title); m != nil {
					cur.XSize, _ = strconv.ParseFloat(m[1], 64)
				}
			case "ocrx_word":
				b, _ := parseBox(title)
				w := Word{Box: b}
				if m := reConf.FindStringSubmatch(title); m != nil {
					w.Conf, _ = strconv.ParseFloat(m[1], 64)
				}
				curWord = &w
				depthWord = depth
			}
		case xml.CharData:
			if curWord != nil {
				curWord.Text += string(t)
			}
		case xml.EndElement:
			if curWord != nil && depth == depthWord {
				curWord.Text = strings.TrimSpace(curWord.Text)
				if curWord.Text != "" && cur != nil {
					cur.Words = append(cur.Words, *curWord)
				}
				curWord = nil
				depthWord = -1
			}
			depth--
		}
	}
	if cur != nil {
		lay.Lines = append(lay.Lines, *cur)
	}
	// drop empty lines, number the rest, build text
	var out []Line
	for _, l := range lay.Lines {
		if len(l.Words) == 0 {
			continue
		}
		var ws []string
		for _, w := range l.Words {
			ws = append(ws, w.Text)
		}
		l.Text = strings.Join(ws, " ")
		l.ID = len(out) + 1
		out = append(out, l)
	}
	lay.Lines = out
	return lay, nil
}

// Save writes the layout as JSON.
func (l *Layout) Save(path string) error {
	b, err := json.MarshalIndent(l, "", " ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o644)
}

// LoadLayout reads a layout JSON file.
func LoadLayout(path string) (*Layout, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var l Layout
	return &l, json.Unmarshal(b, &l)
}

// Text returns the page's text, one recognised line per line, with blank
// lines between paragraphs.
func (l *Layout) Text() string {
	var sb strings.Builder
	lastPar := -1
	for _, ln := range l.Lines {
		if lastPar >= 0 && ln.Par != lastPar {
			sb.WriteString("\n")
		}
		sb.WriteString(ln.Text)
		sb.WriteString("\n")
		lastPar = ln.Par
	}
	return sb.String()
}

// ModelDir is where downloaded models are kept: VID2TEXT_MODELS, or a
// "models" folder next to the executable, or ~/.vid2text/models.
func ModelDir() string {
	if d := os.Getenv("VID2TEXT_MODELS"); d != "" {
		return d
	}
	if exe, err := os.Executable(); err == nil {
		d := filepath.Join(filepath.Dir(exe), "models")
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			return d
		}
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".vid2text", "models")
}

// BestAvailable reports whether the higher-accuracy model for lang is downloaded.
func BestAvailable(lang string) bool {
	_, err := os.Stat(filepath.Join(ModelDir(), "best", lang+".traineddata"))
	return err == nil
}

// BestDir returns the directory holding the higher-accuracy models.
func BestDir() string { return filepath.Join(ModelDir(), "best") }

// Scale multiplies every position in the layout by k (used when the text
// was read from a smaller copy of the page).
func (l *Layout) Scale(k float64) {
	sc := func(b *[4]int) {
		for i := range b {
			b[i] = int(math.Round(float64(b[i]) * k))
		}
	}
	for i := range l.Lines {
		ln := &l.Lines[i]
		sc(&ln.Box)
		ln.Baseline *= k
		ln.XSize *= k
		for j := range ln.Words {
			sc(&ln.Words[j].Box)
		}
	}
	l.W = int(math.Round(float64(l.W) * k))
	l.H = int(math.Round(float64(l.H) * k))
}
