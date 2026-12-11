package ocr

import "testing"

func TestCorrector(t *testing.T) {
	mk := func(words ...string) *Layout {
		var ws []Word
		for _, w := range words {
			ws = append(ws, Word{Text: w})
		}
		return &Layout{Lines: []Line{{Words: ws}}}
	}
	doc := mk("artmaking", "artmaking", "artmaking", "learn", "learn", "TAFE", "TAFE", "TAFE")
	c := NewCorrector([]*Layout{doc})
	for in, want := range map[string]string{
		"leam":       "learn",
		"Leam,":      "Learn,",
		"matenals":   "materials",
		"histoncal.": "historical.",
		"wisual":     "visual",
		"arimaking":  "artmaking",
		"the":        "the",
		"TAFE":       "TAFE",
		"an":         "an",
		"1998":       "1998",
	} {
		if got := c.Fix(in); got != want {
			t.Errorf("Fix(%q) = %q, want %q", in, got, want)
		}
	}
}
