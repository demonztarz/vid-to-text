package ocr

import (
	"bufio"
	"compress/gzip"
	"embed"
	"strings"
	"sync"
	"unicode"
)

// English word list from SCOWL (American and British spellings), see
// dict/LICENSE-SCOWL.txt.
//
//go:embed dict/words.txt.gz
var dictFS embed.FS

var (
	dictOnce sync.Once
	dict     map[string]bool
)

func loadDict() map[string]bool {
	dictOnce.Do(func() {
		dict = map[string]bool{}
		f, err := dictFS.Open("dict/words.txt.gz")
		if err != nil {
			return
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			return
		}
		sc := bufio.NewScanner(z)
		for sc.Scan() {
			dict[sc.Text()] = true
		}
	})
	return dict
}

// confusions are the letter mix-ups Tesseract makes on small or blurry
// print: what it read -> what was probably printed.
var confusions = [][2]string{
	{"m", "rn"}, {"rn", "m"}, {"n", "ri"}, {"n", "ti"}, {"n", "ni"}, {"m", "ni"}, {"m", "nn"},
	{"i", "t"}, {"t", "i"}, {"l", "t"}, {"t", "l"}, {"l", "i"}, {"i", "l"}, {"f", "t"}, {"t", "f"},
	{"w", "v"}, {"v", "w"}, {"e", "c"}, {"c", "e"}, {"o", "a"}, {"a", "o"}, {"q", "o"}, {"u", "a"},
	{"h", "b"}, {"b", "h"}, {"li", "h"}, {"cl", "d"}, {"d", "cl"}, {"ii", "u"}, {"vv", "w"},
	{"1", "l"}, {"1", "i"}, {"0", "o"}, {"5", "s"}, {"rm", "m"}, {"in", "m"}, {"j", "i"},
}

// Corrector fixes words that are not English and become English (or a
// word used often in the same document) after undoing one or two typical
// recognition mix-ups.
type Corrector struct {
	dict map[string]bool
	freq map[string]int // how often each word occurs in the document
}

// NewCorrector learns the document's own vocabulary from its pages.
func NewCorrector(lays []*Layout) *Corrector {
	c := &Corrector{dict: loadDict(), freq: map[string]int{}}
	for _, l := range lays {
		for _, ln := range l.Lines {
			for _, w := range ln.Words {
				_, core, _ := splitWord(w.Text)
				if core != "" {
					c.freq[strings.ToLower(core)]++
				}
			}
		}
	}
	return c
}

// known: an English word, or one the document uses often (names, terms).
func (c *Corrector) known(w string) bool {
	return c.dict[w] || c.freq[w] >= 3
}

// splitWord separates leading and trailing punctuation from a word.
func splitWord(s string) (pre, core, post string) {
	r := []rune(s)
	i, j := 0, len(r)
	isW := func(x rune) bool { return unicode.IsLetter(x) || unicode.IsDigit(x) }
	for i < j && !isW(r[i]) {
		i++
	}
	for j > i && !isW(r[j-1]) {
		j--
	}
	return string(r[:i]), string(r[i:j]), string(r[j:])
}

// Fix returns the corrected word, or the word itself.
func (c *Corrector) Fix(word string) string {
	pre, core, post := splitWord(word)
	if len(core) < 2 || strings.ContainsAny(core, "-'’") {
		return word
	}
	low := strings.ToLower(core)
	if c.dict[low] || len(c.dict) == 0 {
		return word
	}
	hasLetter := false
	for _, r := range low {
		if unicode.IsLetter(r) {
			hasLetter = true
		}
		if r > unicode.MaxASCII {
			return word
		}
	}
	if !hasLetter {
		return word
	}
	best, bestScore, tie := "", -1, false
	consider := func(cand string) {
		if cand == low || !c.known(cand) {
			return
		}
		// a term the document uses often stays unless the fix is used more
		// a word the document keeps using may be a real term or name: only
		// change it to a spelling that the document itself also uses
		if c.freq[low] >= 3 && (c.freq[cand] == 0 || !c.dict[cand] && c.freq[cand] <= c.freq[low]/2) {
			return
		}
		score := c.freq[cand] * 4
		if c.dict[cand] {
			score += 2
		}
		switch {
		case score > bestScore:
			best, bestScore, tie = cand, score, false
		case score == bestScore && cand != best:
			tie = true
		}
	}
	one := variants(low)
	for _, v := range one {
		consider(v)
	}
	if best == "" { // two mix-ups in one word
		for _, v := range one {
			for _, v2 := range variants(v) {
				consider(v2)
			}
		}
	}
	if best == "" || tie {
		return word
	}
	return pre + matchCase(core, best) + post
}

// variants applies each confusion once at each place it fits.
func variants(w string) []string {
	var out []string
	for _, cf := range confusions {
		from, to := cf[0], cf[1]
		for i := 0; i+len(from) <= len(w); i++ {
			if w[i:i+len(from)] == from {
				out = append(out, w[:i]+to+w[i+len(from):])
			}
		}
	}
	return out
}

func matchCase(orig, fixed string) string {
	r := []rune(orig)
	upper, lower := 0, 0
	for _, x := range r {
		if unicode.IsUpper(x) {
			upper++
		} else if unicode.IsLower(x) {
			lower++
		}
	}
	switch {
	case upper > 1 && lower == 0:
		return strings.ToUpper(fixed)
	case len(r) > 0 && unicode.IsUpper(r[0]):
		f := []rune(fixed)
		f[0] = unicode.ToUpper(f[0])
		return string(f)
	}
	return fixed
}

// CorrectAll fixes the words of every page and returns how many changed.
func CorrectAll(lays []*Layout) int {
	c := NewCorrector(lays)
	n := 0
	for _, l := range lays {
		for i := range l.Lines {
			ln := &l.Lines[i]
			changed := false
			for j := range ln.Words {
				if f := c.Fix(ln.Words[j].Text); f != ln.Words[j].Text {
					ln.Words[j].Text = f
					changed = true
					n++
				}
			}
			if changed {
				ws := make([]string, len(ln.Words))
				for j, w := range ln.Words {
					ws[j] = w.Text
				}
				ln.Text = strings.Join(ws, " ")
			}
		}
	}
	return n
}
