package rebuild

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/demonztarz/vid-to-text/internal/ocr"
)

func TestParseCorrections(t *testing.T) {
	p := filepath.Join(t.TempDir(), "c.txt")
	os.WriteFile(p, []byte("# comment\n12: New text: with colon\n3 style heading\n4 heading\n5 delete\n6 split 900\nadd 1 2 30 40 caption: hi\npicture 0 0 10 10\n"), 0o644)
	cmds, err := ParseCorrections(p)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"replace", "style", "style", "delete", "split", "add", "picture"}
	if len(cmds) != len(want) {
		t.Fatalf("got %d commands", len(cmds))
	}
	for i, c := range cmds {
		if c.Op != want[i] {
			t.Errorf("cmd %d: %s want %s", i, c.Op, want[i])
		}
	}
	if cmds[0].Arg != "New text: with colon" || cmds[4].X != 900 {
		t.Errorf("bad args %+v", cmds)
	}
	os.WriteFile(p, []byte("12 frobnicate\n"), 0o644)
	if _, err := ParseCorrections(p); err == nil {
		t.Error("expected error for unknown command")
	}
}

func line(id string, style, text string, y int) *TLine {
	return &TLine{ID: id, Style: style, Text: text, Box: [4]int{100, y, 400, y + 40}, Baseline: float64(y + 32), Size: 45,
		Words: []ocr.Word{{Text: text, Box: [4]int{100, y, 400, y + 40}}}}
}

func TestRunningHeads(t *testing.T) {
	var ms []*Model
	heads := []string{"A HISTORY OF TESTING", "A HIST0RY OF TESTING", "A HISTORY OF TESTING", "A HISTORY OF TESTlNG", "A HISTORY OF TESTING"}
	nums := []string{"11", "12", "l3", "14", "15"}
	for i := range heads {
		m := &Model{N: i + 1, W: 2550, H: 3300}
		m.Lines = []*TLine{line("1", Header, heads[i], 100), line("2", PageNum, nums[i], 3100)}
		ms = append(ms, m)
	}
	FixRunningHeads(ms)
	for _, m := range ms {
		if m.N%2 == 1 && m.Lines[0].Text != "A HISTORY OF TESTING" {
			t.Errorf("page %d head %q", m.N, m.Lines[0].Text)
		}
	}
	if ms[2].Lines[1].Text != "13" {
		t.Errorf("page number not repaired: %q", ms[2].Lines[1].Text)
	}
}

func TestSplit(t *testing.T) {
	l := &TLine{ID: "7", Style: Body, Text: "left col right col", Box: [4]int{0, 0, 1000, 40},
		Words: []ocr.Word{{Text: "left", Box: [4]int{0, 0, 80, 40}, Conf: 90}, {Text: "col", Box: [4]int{90, 0, 150, 40}, Conf: 90}, {Text: "right", Box: [4]int{600, 0, 700, 40}, Conf: 90}, {Text: "col", Box: [4]int{710, 0, 770, 40}, Conf: 90}}}
	m := &Model{Lines: []*TLine{l}}
	if p := m.Apply([]Command{{ID: "7", Op: "split"}}); len(p) > 0 {
		t.Fatal(p)
	}
	if m.Find("7a").Text != "left col" || m.Find("7b").Text != "right col" {
		t.Errorf("split wrong: %q %q", m.Find("7a").Text, m.Find("7b").Text)
	}
}
