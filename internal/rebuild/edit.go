package rebuild

import (
	"fmt"
	"os"
	"strings"
)

// Clone returns a deep copy of the model, so corrections can be applied
// to a copy of the automatic result.
func (m *Model) Clone() *Model {
	n := *m
	n.Lines = make([]*TLine, len(m.Lines))
	for i, l := range m.Lines {
		c := *l
		c.Words = append(c.Words[:0:0], l.Words...)
		n.Lines[i] = &c
	}
	n.Figures = append([][4]int(nil), m.Figures...)
	n.Photos = append([][4]int(nil), m.Photos...)
	n.Rules = append([]Rule(nil), m.Rules...)
	n.DropCaps = append([][4]int(nil), m.DropCaps...)
	n.leaders = append([][4]int(nil), m.leaders...)
	return &n
}

// The app keeps its own edits in a marked block at the end of a page's
// correction file, so commands written by hand above it are left alone.
const (
	appBlockStart = "# ---- edits made in the vid2text app (rewritten by the app) ----"
	appBlockEnd   = "# ---- end of app edits ----"
)

// CorrectionFile is a correction file split into the part written by hand
// and the block managed by the app.
type CorrectionFile struct {
	Manual string   // text outside the app block, kept verbatim
	App    []string // command lines inside the app block
}

// ReadCorrectionFile loads a correction file (missing = empty).
func ReadCorrectionFile(path string) (CorrectionFile, error) {
	var cf CorrectionFile
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return cf, nil
	}
	if err != nil {
		return cf, err
	}
	var manual []string
	in := false
	for _, line := range strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n") {
		switch strings.TrimSpace(line) {
		case appBlockStart:
			in = true
			continue
		case appBlockEnd:
			in = false
			continue
		}
		if in {
			if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
				cf.App = append(cf.App, t)
			}
		} else {
			manual = append(manual, line)
		}
	}
	cf.Manual = strings.TrimRight(strings.Join(manual, "\n"), "\n") + "\n"
	return cf, nil
}

// Write saves the file with the app block at the end.
func (cf CorrectionFile) Write(path string) error {
	var sb strings.Builder
	sb.WriteString(cf.Manual)
	if len(cf.App) > 0 {
		sb.WriteString("\n" + appBlockStart + "\n")
		for _, l := range cf.App {
			sb.WriteString(l + "\n")
		}
		sb.WriteString(appBlockEnd + "\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ParseLines parses command lines (as in a correction file).
func ParseLines(lines []string) ([]Command, error) {
	var cmds []Command
	for i, l := range lines {
		c, err := parseCommand(l)
		if err != nil {
			return nil, fmt.Errorf("app edit %d (%q): %v", i+1, l, err)
		}
		c.LineNo = i + 1
		cmds = append(cmds, c)
	}
	return cmds, nil
}

// LineState is how the app wants a line to be.
type LineState struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Style   string `json:"style"`
	Deleted bool   `json:"deleted"`
	Image   bool   `json:"image"`
	Bold    bool   `json:"bold"`
	Italic  bool   `json:"italic"`
	DropCap bool   `json:"dropcap"`
}

// IsStructural reports whether a command changes which lines exist (these
// are kept as-is and applied before per-line edits).
func IsStructural(line string) bool {
	c, err := parseCommand(line)
	if err != nil {
		return false
	}
	switch c.Op {
	case "split", "add", "picture", "nopicture":
		return true
	}
	return false
}

// DiffCommands returns the commands that turn base into the wanted states.
func DiffCommands(base *Model, want []LineState) []string {
	var out []string
	for _, w := range want {
		l := base.Find(w.ID)
		if l == nil {
			continue
		}
		if w.Deleted {
			if !l.Deleted {
				out = append(out, w.ID+" delete")
			}
			continue
		}
		t := strings.Join(strings.Fields(w.Text), " ")
		if t != l.Text || l.Deleted {
			out = append(out, fmt.Sprintf("%s: %s", w.ID, t))
		}
		if w.Style != "" && w.Style != l.Style && ValidStyle(w.Style) {
			out = append(out, fmt.Sprintf("%s style %s", w.ID, w.Style))
		}
		if w.Image && !l.AsImage {
			out = append(out, w.ID+" image")
		}
		if !w.Image && l.AsImage {
			out = append(out, w.ID+" text")
		}
		if w.DropCap && !l.DropCap {
			out = append(out, w.ID+" dropcap")
		}
		switch {
		case w.Bold && !l.Bold:
			out = append(out, w.ID+" bold")
		case w.Italic && !l.Italic:
			out = append(out, w.ID+" italic")
		case !w.Bold && !w.Italic && (l.Bold || l.Italic):
			out = append(out, w.ID+" regular")
		}
	}
	return out
}
