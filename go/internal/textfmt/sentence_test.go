package textfmt

import (
	"strings"
	"testing"
)

var (
	sentenceHead = []string{"ID", "CODE", "FOLDER", "STATE", "CREATED", "MESSAGE"}
	sentenceRows = [][]string{
		{"evt-3", "session_open_failed", "journal", "open", "2026-12-17 10:08",
			`New session not started: run 'tail -n 40 "/srv/data/Application Support/nestbox/logs/nests/journal/debug-cse_01ABCDEFGHJKMNPQRSTVWXYZ.log"' to see why.`},
		{"evt-2", "disk_low", "-", "open", "2026-12-17 10:07", "Free disk 9.4% (limit 10%): free some space."},
	}
)

// A sentence a reader needs is never cut: in a window too narrow for a row's
// sentence, the row keeps every other cell, its sentence cell is left empty,
// and the sentence follows whole on the lines under it, indented and wrapped
// at the window with a hanging indent. A row whose sentence fits stays one
// line, and the header keeps every column.
func TestARowWhoseSentenceDoesNotFitWritesItWholeUnderTheRow(t *testing.T) {
	for _, width := range []int{80, 100, 120} {
		got := stripStyle(render(Styled, width, func(o *Out) { o.GridSentence(sentenceHead, sentenceRows, 5, 0, 2, 4) }))
		t.Logf("at %d columns:\n%s", width, got)
		lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
		if strings.Join(strings.Fields(lines[0]), " ") != strings.Join(sentenceHead, " ") {
			t.Errorf("at %d the header is not every column: %q", width, lines[0])
		}
		if strings.Contains(got, "...") {
			t.Errorf("at %d a cell is cut:\n%s", width, got)
		}
		if !strings.HasPrefix(lines[1], "evt-3") || !strings.HasSuffix(lines[1], "2026-12-17 10:08") {
			t.Errorf("at %d the moved row keeps its cells and an empty sentence cell: %q", width, lines[1])
		}
		var under []string
		i := 2
		for ; i < len(lines) && strings.HasPrefix(lines[i], " "); i++ {
			under = append(under, lines[i])
		}
		if len(under) == 0 || !strings.HasPrefix(under[0], "  New") || strings.HasPrefix(under[0], "   ") {
			t.Fatalf("at %d the sentence is not under its row, indented:\n%s", width, got)
		}
		for _, l := range under[1:] {
			if !strings.HasPrefix(l, "    ") {
				t.Errorf("at %d a wrapped line has no hanging indent: %q", width, l)
			}
		}
		joined := strings.Join(strings.Fields(strings.Join(under, " ")), " ")
		if joined != strings.Join(strings.Fields(sentenceRows[0][5]), " ") {
			t.Errorf("at %d the sentence under the row is not whole: %q", width, joined)
		}
		for _, l := range under {
			// A word or a path is never split, so only a line of one runs past.
			if DisplayWidth(l) > width && !strings.Contains(l, "/") {
				t.Errorf("at %d a wrapped line runs past the window: %q", width, l)
			}
		}
		// The short sentence fits beside its row only in the widest window.
		if width == 120 && (i != len(lines)-1 || !strings.HasPrefix(lines[i], "evt-2") || !strings.HasSuffix(lines[i], "free some space.")) {
			t.Errorf("at %d the row that fits is not one line: %q", width, lines[i:])
		}
	}
}

// A table that fits, and plain output, keep one line per row, uncut.
func TestASentenceThatFitsAndPlainOutputStayInTheRow(t *testing.T) {
	short := [][]string{sentenceRows[1]}
	wide := stripStyle(render(Styled, 120, func(o *Out) { o.GridSentence(sentenceHead, short, 5, 0) }))
	plain := render(Plain, 80, func(o *Out) { o.GridSentence(sentenceHead, sentenceRows, 5, 0) })
	if strings.Count(wide, "\n") != 2 || !strings.Contains(wide, "free some space.") {
		t.Errorf("a table that fits:\n%s", wide)
	}
	if strings.Count(plain, "\n") != 3 || strings.Contains(plain, "...") || !strings.Contains(plain, "to see why.") {
		t.Errorf("plain:\n%s", plain)
	}
}

// Other columns still give way when the window cannot hold them, but the
// sentence is never cut; a free-text column that is not a sentence still is.
func TestAShortFreeTextColumnIsStillCutBesideASentence(t *testing.T) {
	head := []string{"ID", "TITLE", "STATE", "MESSAGE"}
	rows := [][]string{{"a-1", strings.Repeat("title ", 20), "open", strings.Repeat("word ", 30)}}
	got := stripStyle(render(Styled, 60, func(o *Out) {
		o.GridSentences(head, rows, []int{0}, []int{1}, nil, []int{3})
	}))
	t.Logf("\n%s", got)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) < 3 || !strings.Contains(lines[1], "...") || strings.Contains(strings.Join(lines[2:], "\n"), "...") {
		t.Errorf("the title is not cut, or the sentence is:\n%s", got)
	}
	if n := strings.Count(strings.Join(lines[2:], " "), "word"); n != 30 {
		t.Errorf("the sentence under the row has %d of its 30 words", n)
	}
}

// A quoted command, with the run before it, is broken across lines only
// when it alone is wider than a line, and the breaks leave no line short
// before a part that cannot be broken when another break fills it better.
func TestASentenceUnderItsRowKeepsACommandWholeAndItsLinesEvenlyFull(t *testing.T) {
	text := `Not online since 2026-12-17 12:42 (exit 1, last output "Error: Remote Control could not reach the service host"); ` +
		`nestbox keeps restarting it, or run 'nestbox restart docs --now' to try at once.`
	for width := 40; width <= 130; width++ {
		lines := wrapSentence(text, 2, 4, width)
		if got := strings.Join(lines, " "); got != text {
			t.Fatalf("at %d the words changed: %q", width, got)
		}
		for i, l := range lines {
			if strings.Count(l, "'")%2 != 0 {
				t.Errorf("at %d the command is broken: %q", width, lines)
			}
			if strings.HasSuffix(l, " run") || l == "run" {
				t.Errorf("at %d run is apart from its command: %q", width, lines)
			}
			if start := map[bool]int{true: 2, false: 4}[i == 0]; start+DisplayWidth(l) > width {
				t.Errorf("at %d a line runs past the window: %q", width, l)
			}
		}
	}
	// A command wider than a line is broken, every line still within the
	// window but the one long word.
	long := `Could not start: run 'tail -n 40 "/srv/data/Application Support/nestbox/logs/nests/journal/debug-cse_01ABCDEFGHJKMNPQRSTVWXYZ.log"' to see why.`
	lines := wrapSentence(long, 2, 4, 80)
	if strings.Join(lines, " ") != long || len(lines) < 2 {
		t.Fatalf("lines %q", lines)
	}
	// It fits a line of 120: it is one line, not split after its first words.
	lines = wrapSentence(long, 2, 4, 120)
	if len(lines) != 3 || lines[0] != "Could not start:" || !strings.HasPrefix(lines[1], "run 'tail") || lines[2] != "to see why." {
		t.Errorf("at 120: %q", lines)
	}
	// Lines are evenly full: no line holds a few words before a long part
	// when a break elsewhere fills it better.
	path := "~/Library/Application Support/nestbox/backups/2026-12-17-080000/manifest.json"
	text = "Backup run " + path + " has an unreadable manifest and cannot be restored: repair its manifest, and keep its folder."
	lines = wrapSentence(text, 2, 4, 100)
	for i, l := range lines[:len(lines)-1] {
		if DisplayWidth(l) < 30 {
			t.Errorf("line %d is short: %q", i, lines)
		}
	}
}
