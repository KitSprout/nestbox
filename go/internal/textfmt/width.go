package textfmt

import (
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

// DisplayWidth is how many terminal cells s takes: East Asian Wide and
// Fullwidth runes count 2, combining marks and format characters 0, every
// other rune 1. Ambiguous runes (such as the ellipsis) count 1, as macOS
// Terminal draws them by default.
func DisplayWidth(s string) int {
	n := 0
	for _, r := range s {
		n += runeWidth(r)
	}
	return n
}

func runeWidth(r rune) int {
	switch {
	case r < 0x20 || r == 0x7f:
		return 0
	case r < 0x300:
		return 1
	case unicode.In(r, unicode.Mn, unicode.Me, unicode.Cf):
		return 0
	case wide(r):
		return 2
	}
	return 1
}

// wideRanges are the East Asian Wide (W) and Fullwidth (F) blocks, in
// order; close enough for folder names and text (emoji sequences may still
// overflow, which is accepted).
var wideRanges = [][2]rune{
	{0x1100, 0x115f}, {0x231a, 0x231b}, {0x2329, 0x232a}, {0x23e9, 0x23ec}, {0x23f0, 0x23f0}, {0x23f3, 0x23f3},
	{0x25fd, 0x25fe}, {0x2614, 0x2615}, {0x2648, 0x2653}, {0x267f, 0x267f}, {0x2693, 0x2693}, {0x26a1, 0x26a1},
	{0x26aa, 0x26ab}, {0x26bd, 0x26be}, {0x26c4, 0x26c5}, {0x26ce, 0x26ce}, {0x26d4, 0x26d4}, {0x26ea, 0x26ea},
	{0x26f2, 0x26f3}, {0x26f5, 0x26f5}, {0x26fa, 0x26fa}, {0x26fd, 0x26fd}, {0x2705, 0x2705}, {0x270a, 0x270b},
	{0x2728, 0x2728}, {0x274c, 0x274c}, {0x274e, 0x274e}, {0x2753, 0x2755}, {0x2757, 0x2757}, {0x2795, 0x2797},
	{0x27b0, 0x27b0}, {0x27bf, 0x27bf}, {0x2b1b, 0x2b1c}, {0x2b50, 0x2b50}, {0x2b55, 0x2b55},
	{0x2e80, 0x303e}, {0x3041, 0x33ff}, {0x3400, 0x4dbf}, {0x4e00, 0x9fff}, {0xa000, 0xa4cf}, {0xa960, 0xa97f},
	{0xac00, 0xd7a3}, {0xf900, 0xfaff}, {0xfe10, 0xfe19}, {0xfe30, 0xfe6f}, {0xff00, 0xff60}, {0xffe0, 0xffe6},
	{0x16fe0, 0x16fe4}, {0x17000, 0x18aff}, {0x1b000, 0x1b2ff}, {0x1f004, 0x1f004}, {0x1f0cf, 0x1f0cf},
	{0x1f18e, 0x1f18e}, {0x1f191, 0x1f19a}, {0x1f200, 0x1f202}, {0x1f210, 0x1f23b}, {0x1f240, 0x1f248},
	{0x1f250, 0x1f251}, {0x1f260, 0x1f265}, {0x1f300, 0x1f64f}, {0x1f680, 0x1f6ff}, {0x1f900, 0x1f9ff},
	{0x1fa70, 0x1faff}, {0x20000, 0x2fffd}, {0x30000, 0x3fffd},
}

func wide(r rune) bool {
	lo, hi := 0, len(wideRanges)
	for lo < hi {
		m := (lo + hi) / 2
		switch {
		case r < wideRanges[m][0]:
			hi = m
		case r > wideRanges[m][1]:
			lo = m + 1
		default:
			return true
		}
	}
	return false
}

// ellipsis marks a cut line: three ASCII dots, which every terminal draws
// three cells wide (the Unicode ellipsis is ambiguous-width).
const ellipsis = "..."

// cut fits s into avail cells, ending a shortened line with "...".
func cut(s string, avail int) string {
	if DisplayWidth(s) <= avail {
		return s
	}
	if avail <= len(ellipsis) {
		return ellipsis[:max(avail, 0)]
	}
	var b strings.Builder
	n := 0
	for _, r := range s {
		w := runeWidth(r)
		if n+w > avail-len(ellipsis) {
			break
		}
		b.WriteRune(r)
		n += w
	}
	return strings.TrimRight(b.String(), " ") + ellipsis
}

// wrap breaks text at spaces into lines for a column that starts at start
// cells (the first line's prefix is already written) and continues at
// hang cells, within width. A word longer than the line is never split: it
// overflows on a line of its own. The lines carry no indentation.
func wrap(text string, start, hang, width int) []string {
	words := pathWords(strings.Fields(text))
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur, col := "", start
	for _, w := range words {
		ww := DisplayWidth(w)
		switch {
		case cur == "":
			cur, col = w, col+ww
		case col+1+ww <= width:
			cur, col = cur+" "+w, col+1+ww
		default:
			lines = append(lines, cur)
			cur, col = w, hang+ww
		}
	}
	return append(lines, cur)
}

// pathWords joins the words of a path that holds a space
// ("<home>/Library/Application Support/nestbox") back into one, so a wrap
// never breaks a path where a reader copying it would lose the space: two
// words both holding a slash, the first not ending a clause.
func pathWords(words []string) []string {
	var out []string
	for _, w := range words {
		if n := len(out); n > 0 && strings.Contains(out[n-1], "/") && strings.Contains(w, "/") &&
			!strings.ContainsAny(out[n-1][len(out[n-1])-1:], ",;:.)") && !strings.HasPrefix(w, "(") {
			out[n-1] += " " + w
			continue
		}
		out = append(out, w)
	}
	return out
}

// clean makes s safe for one physical line: line breaks and tabs become
// spaces, other control characters (an ESC among them) become "?", so
// content never moves the cursor or styles the terminal.
func clean(s string) string {
	if !strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) }) {
		return s
	}
	s = strings.ReplaceAll(s, "\r\n", " ")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\r' || r == '\t':
			return ' '
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0):
			return '?'
		}
		return r
	}, s)
}

// Duration writes a duration the way the settings do, in its largest whole
// unit: "2160h", "3m", "45s"; anything finer as Go writes it. Text and JSON
// both use it, so a duration reads the same wherever it is printed.
func Duration(d time.Duration) string {
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	case d%time.Second == 0:
		return fmt.Sprintf("%ds", d/time.Second)
	}
	return d.String()
}

// wrapSentence breaks a sentence written under its table row, as wrap does,
// with two more rules. A quoted command, with the run before it, is one
// unit: it is broken across lines only when it alone is wider than a line.
// And the breaks are chosen so the lines are evenly full, not each filled in
// turn, so no line is left with a few words before a part that cannot be
// broken when another break would fill it better; the last line may be
// short.
func wrapSentence(text string, start, hang, width int) []string {
	words := pathWords(strings.Fields(text))
	if len(words) == 0 {
		return []string{""}
	}
	n := len(words)
	ww := make([]int, n)
	for i, w := range words {
		ww[i] = DisplayWidth(w)
	}
	// glued[i]: a break after word i falls inside a command that fits a line.
	glued := make([]bool, n)
	for _, u := range commandSpans(words) {
		span := 0
		for i := u[0]; i <= u[1]; i++ {
			span += ww[i] + 1
		}
		if span-1 <= width-hang {
			for i := u[0]; i < u[1]; i++ {
				glued[i] = true
			}
		}
	}
	// cost[j] is the least cost of setting words[:j]; a line's cost is the
	// square of its empty cells, nothing for the last line or for a word
	// alone that is wider than its line.
	const inf = int(^uint(0) >> 2)
	cost := make([]int, n+1)
	from := make([]int, n+1)
	for j := 1; j <= n; j++ {
		cost[j] = inf
		for i := j - 1; i >= 0; i-- {
			avail := width - hang
			if i == 0 {
				avail = width - start
			}
			used := -1
			for k := i; k < j; k++ {
				used += ww[k] + 1
			}
			if used > avail && j-i > 1 {
				break
			}
			if cost[i] == inf || (i > 0 && glued[i-1]) {
				continue
			}
			c := cost[i]
			if j < n && used <= avail {
				c += (avail - used) * (avail - used)
			}
			if c < cost[j] {
				cost[j], from[j] = c, i
			}
		}
	}
	if cost[n] == inf { // no setting keeps every command whole: wrap in turn
		return wrap(text, start, hang, width)
	}
	var lines []string
	for j := n; j > 0; j = from[j] {
		lines = append(lines, strings.Join(words[from[j]:j], " "))
	}
	slices.Reverse(lines)
	return lines
}

// commandSpans are the first and last word of each quoted command, a run
// before it included: run 'nestbox restart docs'.
func commandSpans(words []string) [][2]int {
	var out [][2]int
	for i := 0; i < len(words); i++ {
		if !strings.HasPrefix(words[i], "'") {
			continue
		}
		first := i
		if i > 0 && (words[i-1] == "run" || words[i-1] == "Run") {
			first = i - 1
		}
		last := i
		for ; last < len(words); last++ {
			if t := strings.TrimRight(words[last], ".,;:)"); strings.HasSuffix(t, "'") && (last > i || len(t) > 1) {
				break
			}
		}
		if last == len(words) {
			break
		}
		out = append(out, [2]int{first, last})
		i = last
	}
	return out
}
