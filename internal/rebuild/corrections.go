package rebuild

import (
	"bufio"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/demonztarz/vid-to-text/internal/ocr"
)

// CorrectionHelp is written at the top of every new correction file.
const CorrectionHelp = `# Corrections for page %d. Line numbers are the ones on the proof sheet.
# One command per line; lines starting with # are ignored. Commands:
#   12: The right text            replace the text of line 12
#   12 style heading              body heading sidenote toc pagenum header footer caption
#   12 bold | 12 italic | 12 regular
#   12 delete                     drop line 12
#   12 image                      keep line 12 as a picture from the scan
#   12 text                       typeset line 12 even if it looks like decorative lettering
#   12 split                      split line 12 at its widest word gap (two columns)
#   12 split 1240                 split line 12 at x = 1240 pixels; parts become 12a and 12b
#   12 dropcap                    the first letter of line 12 is a decorative initial
#   add 300 1450 2200 1500 body: Missing text      add a line (box x0 y0 x1 y1 in pixels)
#   picture 100 200 900 700       keep this region (x0 y0 x1 y1) as a picture
#   nopicture 100 200 900 700     do not treat this region as a picture
`

// Command is one parsed correction.
type Command struct {
	LineNo int
	ID     string
	Op     string // replace, style, delete, image, text, split, dropcap, bold, italic, regular, add, picture, nopicture
	Arg    string
	Box    [4]int
	X      int
}

// ParseCorrections reads a correction file. A missing file is not an error.
func ParseCorrections(path string) ([]Command, error) {
	f, err := os.Open(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var cmds []Command
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	n := 0
	for sc.Scan() {
		n++
		raw := sc.Text()
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		c, err := parseCommand(line)
		if err != nil {
			return nil, fmt.Errorf("%s:%d: %v", path, n, err)
		}
		c.LineNo = n
		cmds = append(cmds, c)
	}
	return cmds, sc.Err()
}

func parseBox(fields []string) ([4]int, error) {
	var b [4]int
	if len(fields) < 4 {
		return b, fmt.Errorf("need four numbers x0 y0 x1 y1")
	}
	for i := 0; i < 4; i++ {
		v, err := strconv.Atoi(fields[i])
		if err != nil {
			return b, fmt.Errorf("bad number %q", fields[i])
		}
		b[i] = v
	}
	if b[2] <= b[0] || b[3] <= b[1] {
		return b, fmt.Errorf("box must have x1>x0 and y1>y0")
	}
	return b, nil
}

func parseCommand(line string) (Command, error) {
	low := strings.ToLower(line)
	switch {
	case strings.HasPrefix(low, "add "):
		head, text, ok := strings.Cut(line[4:], ":")
		if !ok {
			return Command{}, fmt.Errorf("add needs ': text'")
		}
		f := strings.Fields(head)
		b, err := parseBox(f)
		if err != nil {
			return Command{}, err
		}
		st := Body
		if len(f) > 4 {
			st = strings.ToLower(f[4])
			if !ValidStyle(st) {
				return Command{}, fmt.Errorf("unknown style %q", f[4])
			}
		}
		return Command{Op: "add", Box: b, Arg: st + "\x00" + strings.TrimSpace(text)}, nil
	case strings.HasPrefix(low, "picture ") || strings.HasPrefix(low, "nopicture "):
		f := strings.Fields(line)
		b, err := parseBox(f[1:])
		if err != nil {
			return Command{}, err
		}
		return Command{Op: strings.ToLower(f[0]), Box: b}, nil
	}
	// "<id>: text"
	idPart, rest, hasColon := strings.Cut(line, ":")
	if hasColon && !strings.Contains(strings.TrimSpace(idPart), " ") {
		return Command{Op: "replace", ID: strings.TrimSpace(idPart), Arg: strings.TrimSpace(rest)}, nil
	}
	f := strings.Fields(line)
	if len(f) < 2 {
		return Command{}, fmt.Errorf("cannot understand %q", line)
	}
	c := Command{ID: f[0], Op: strings.ToLower(f[1])}
	switch c.Op {
	case "style":
		if len(f) < 3 || !ValidStyle(strings.ToLower(f[2])) {
			return c, fmt.Errorf("style needs one of: body heading sidenote toc pagenum header footer caption")
		}
		c.Arg = strings.ToLower(f[2])
	case "delete", "image", "text", "dropcap", "bold", "italic", "regular":
	case "split":
		if len(f) > 2 {
			x, err := strconv.Atoi(f[2])
			if err != nil {
				return c, fmt.Errorf("split position must be a pixel number")
			}
			c.X = x
		}
	default:
		if ValidStyle(c.Op) { // shorthand "12 heading"
			c.Arg, c.Op = c.Op, "style"
			return c, nil
		}
		return c, fmt.Errorf("unknown command %q", f[1])
	}
	return c, nil
}

// Apply runs the commands on the model. Unknown line ids are reported.
func (m *Model) Apply(cmds []Command) []string {
	var problems []string
	adds := 0
	for _, c := range cmds {
		if c.Op == "add" {
			st, text, _ := strings.Cut(c.Arg, "\x00")
			adds++
			l := &TLine{ID: fmt.Sprintf("add%d", adds), Box: c.Box, Baseline: float64(c.Box[3]) - 0.2*float64(c.Box[3]-c.Box[1]),
				Text: text, Style: st, Edited: true, Conf: 100}
			// baseline sits a descender's depth above the bottom of the box
			l.Size = estimateSize(l)
			m.Lines = append(m.Lines, l)
			continue
		}
		if c.Op == "picture" {
			m.Figures = append(m.Figures, c.Box)
			for _, l := range m.Lines {
				cx, cy := center(l.Box)
				if inRect(cx, cy, c.Box) {
					l.Deleted = true
				}
			}
			continue
		}
		if c.Op == "nopicture" {
			var keep [][4]int
			for _, f := range m.Figures {
				if !overlaps(f, c.Box) {
					keep = append(keep, f)
				}
			}
			m.Figures = keep
			continue
		}
		l := m.Find(c.ID)
		if l == nil {
			problems = append(problems, fmt.Sprintf("line %d: no line %q on this page", c.LineNo, c.ID))
			continue
		}
		switch c.Op {
		case "replace":
			if c.Arg != l.Text {
				l.Text = c.Arg
				l.Edited = true
			}
			l.Deleted = false
		case "style":
			l.Style = c.Arg
			l.Size = estimateSize(l)
		case "delete":
			l.Deleted = true
		case "image":
			l.AsImage = true
		case "text":
			l.AsImage = false
		case "dropcap":
			l.DropCap = true
		case "bold":
			l.Bold, l.Italic = true, false
		case "italic":
			l.Italic, l.Bold = true, false
		case "regular":
			l.Bold, l.Italic = false, false
		case "split":
			if err := m.split(l, c.X); err != nil {
				problems = append(problems, fmt.Sprintf("line %d: %v", c.LineNo, err))
			}
		}
	}
	return problems
}

func overlaps(a, b [4]int) bool {
	return a[0] < b[2] && b[0] < a[2] && a[1] < b[3] && b[1] < a[3]
}

// split cuts a line into two at x (or at the widest gap when x == 0).
func (m *Model) split(l *TLine, x int) error {
	if len(l.Words) < 2 {
		return fmt.Errorf("line %s has fewer than two words", l.ID)
	}
	if x == 0 {
		best := -1
		for i := 1; i < len(l.Words); i++ {
			g := l.Words[i].Box[0] - l.Words[i-1].Box[2]
			if g > best {
				best = g
				x = (l.Words[i].Box[0] + l.Words[i-1].Box[2]) / 2
			}
		}
	}
	var left, right []ocr.Word
	for _, w := range l.Words {
		if (w.Box[0]+w.Box[2])/2 < x {
			left = append(left, w)
		} else {
			right = append(right, w)
		}
	}
	if len(left) == 0 || len(right) == 0 {
		return fmt.Errorf("split position %d leaves one side empty", x)
	}
	mk := func(ws []ocr.Word, suffix string) *TLine {
		n := *l
		n.ID = l.ID + suffix
		n.Words = ws
		n.Box = wordsBox(ws)
		var t []string
		for _, w := range ws {
			t = append(t, w.Text)
		}
		n.Text = strings.Join(t, " ")
		n.Edited = false
		return &n
	}
	a, b := mk(left, "a"), mk(right, "b")
	for i, x := range m.Lines {
		if x == l {
			m.Lines = append(m.Lines[:i], append([]*TLine{a, b}, m.Lines[i+1:]...)...)
			break
		}
	}
	return nil
}

func wordsBox(ws []ocr.Word) [4]int {
	b := ws[0].Box
	for _, w := range ws[1:] {
		b[0], b[1] = min(b[0], w.Box[0]), min(b[1], w.Box[1])
		b[2], b[3] = max(b[2], w.Box[2]), max(b[3], w.Box[3])
	}
	return b
}

// EnsureTemplate creates an empty correction file with instructions.
func EnsureTemplate(path string, page int) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	}
	return os.WriteFile(path, []byte(fmt.Sprintf(CorrectionHelp, page)), 0o644)
}

// ids sorted for stable output
func sortedIDs(m map[string]bool) []string {
	var s []string
	for k := range m {
		s = append(s, k)
	}
	sort.Strings(s)
	return s
}
