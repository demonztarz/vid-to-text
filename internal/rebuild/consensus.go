package rebuild

import (
	"fmt"
	"strconv"
	"strings"
)

// levenshtein distance between two strings (runes).
func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func similar(a, b string) bool {
	a, b = strings.ToLower(a), strings.ToLower(b)
	n := max(len([]rune(a)), len([]rune(b)))
	if n == 0 {
		return true
	}
	return float64(levenshtein(a, b))/float64(n) <= 0.34
}

// FixRunningHeads makes repeated headers and footers consistent across
// pages and repairs page numbers that break the page sequence. Lines
// whose text is changed get a Note. Returns a log of the changes.
func FixRunningHeads(models []*Model) []string {
	var log []string
	for _, st := range []string{Header, Footer} {
		// odd and even pages often carry different running heads
		for parity := 0; parity < 2; parity++ {
			type ref struct {
				m *Model
				l *TLine
			}
			var refs []ref
			for _, m := range models {
				if m.N%2 != parity {
					continue
				}
				for _, l := range m.Lines {
					if l.Style == st && !l.Deleted && !l.Edited {
						refs = append(refs, ref{m, l})
					}
				}
			}
			// cluster by similarity; within a cluster use the most common text
			used := make([]bool, len(refs))
			for i := range refs {
				if used[i] {
					continue
				}
				group := []int{i}
				used[i] = true
				for j := i + 1; j < len(refs); j++ {
					if !used[j] && similar(refs[i].l.Text, refs[j].l.Text) {
						group = append(group, j)
						used[j] = true
					}
				}
				if len(group) < 3 {
					continue
				}
				count := map[string]int{}
				for _, k := range group {
					count[refs[k].l.Text]++
				}
				best, bestN := "", 0
				for t, c := range count {
					if c > bestN || (c == bestN && t < best) {
						best, bestN = t, c
					}
				}
				if bestN*2 < len(group) && bestN < 2 {
					continue // no clear winner
				}
				for _, k := range group {
					l := refs[k].l
					if l.Text != best {
						log = append(log, fmt.Sprintf("page %d line %s: %s %q -> %q", refs[k].m.N, l.ID, st, l.Text, best))
						l.Text = best
						l.Note = "running head made consistent"
						l.Edited = true
					}
				}
			}
		}
	}
	log = append(log, fixPageNumbers(models)...)
	return log
}

func parseRoman(s string) int {
	vals := map[rune]int{'i': 1, 'v': 5, 'x': 10, 'l': 50, 'c': 100, 'd': 500, 'm': 1000}
	s = strings.ToLower(s)
	total, prev := 0, 0
	for i := len(s) - 1; i >= 0; i-- {
		v, ok := vals[rune(s[i])]
		if !ok {
			return 0
		}
		if v < prev {
			total -= v
		} else {
			total += v
			prev = v
		}
	}
	return total
}

func toRoman(n int) string {
	vals := []int{1000, 900, 500, 400, 100, 90, 50, 40, 10, 9, 5, 4, 1}
	syms := []string{"m", "cm", "d", "cd", "c", "xc", "l", "xl", "x", "ix", "v", "iv", "i"}
	var sb strings.Builder
	for i, v := range vals {
		for n >= v {
			sb.WriteString(syms[i])
			n -= v
		}
	}
	return sb.String()
}

// fixPageNumbers fits "printed number = page index + offset" separately
// for arabic and roman numbering and repairs outliers that look like
// recognition errors (O for 0, l for 1 and similar).
func fixPageNumbers(models []*Model) []string {
	var log []string
	type pn struct {
		m     *Model
		l     *TLine
		val   int
		roman bool
	}
	var nums []pn
	for _, m := range models {
		for _, l := range m.Lines {
			if l.Style != PageNum || l.Deleted || l.Edited {
				continue
			}
			t := strings.Trim(strings.TrimSpace(l.Text), "-–—[]() ")
			if v, err := strconv.Atoi(t); err == nil {
				nums = append(nums, pn{m, l, v, false})
			} else if r := parseRoman(t); r > 0 && toRoman(r) == strings.ToLower(t) {
				nums = append(nums, pn{m, l, r, true})
			} else {
				nums = append(nums, pn{m, l, -1, false})
			}
		}
	}
	for _, roman := range []bool{false, true} {
		off := map[int]int{}
		for _, p := range nums {
			if p.val >= 0 && p.roman == roman {
				off[p.val-p.m.N]++
			}
		}
		best, bestN := 0, 0
		for o, c := range off {
			if c > bestN {
				best, bestN = o, c
			}
		}
		if bestN < 3 {
			continue
		}
		for _, p := range nums {
			if p.roman != roman && p.val >= 0 {
				continue
			}
			want := p.m.N + best
			if want <= 0 || p.val == want {
				continue
			}
			// only repair when the recognised text is close to the expected one
			exp := strconv.Itoa(want)
			if roman {
				exp = toRoman(want)
				if isUpperRoman(p.l.Text) {
					exp = strings.ToUpper(exp)
				}
			}
			got := strings.TrimSpace(p.l.Text)
			if p.val >= 0 && levenshtein(got, exp) > 1 {
				continue
			}
			if p.val < 0 && levenshtein(got, exp) > max(1, len(exp)/2) {
				continue
			}
			log = append(log, fmt.Sprintf("page %d line %s: page number %q -> %q", p.m.N, p.l.ID, got, exp))
			p.l.Text = exp
			p.l.Edited = true
			p.l.Note = "page number fitted to sequence"
		}
	}
	return log
}

func isUpperRoman(s string) bool {
	return strings.ToUpper(s) == s && strings.ToLower(s) != s
}
