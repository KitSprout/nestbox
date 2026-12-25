package textfmt

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

func render(m Mode, width int, f func(o *Out)) string {
	var b strings.Builder
	o := New(&b, m, width)
	f(o)
	return b.String()
}

func TestPlainTextHasNoEscapeCodeNoPaddingAndNothingCutOrWrapped(t *testing.T) {
	got := render(Plain, 20, func(o *Out) {
		o.Heading("Folders")
		o.Grid([]string{"FOLDER", "STATE"}, [][]string{{"notes", "online"}, {"a-very-long-folder-name-indeed", ""}})
		o.Line(0, 2, "a long line of prose that would wrap in a narrow styled window\x1b[31m red")
		o.Detail(2, 2, "a detail line")
	})
	want := "Folders\nFOLDER  STATE\nnotes  online\na-very-long-folder-name-indeed  -\n" +
		"a long line of prose that would wrap in a narrow styled window?[31m red\n  a detail line\n"
	if got != want {
		t.Fatalf("plain output:\n%q\nwant\n%q", got, want)
	}
}

func TestStyledHeadingsAreBoldAndTableColumnsAreAligned(t *testing.T) {
	got := render(Styled, 80, func(o *Out) {
		o.Heading("Folders")
		o.Grid([]string{"FOLDER", "STATE"}, [][]string{{"notes", "online"}, {"web", "disabled"}})
	})
	want := "\x1b[1mFolders\x1b[22m\n\x1b[1mFOLDER  STATE\x1b[22m\nnotes   online\nweb     disabled\n"
	if got != want {
		t.Fatalf("styled output:\n%q\nwant\n%q", got, want)
	}
}

func TestStyledTableRowsAreCutAtTheWindowWithDots(t *testing.T) {
	got := render(Styled, 20, func(o *Out) {
		o.Grid([]string{"A", "B"}, [][]string{{"first", "a value much longer than the window"}})
	})
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 2 || lines[1] != "first  a value mu..." {
		t.Fatalf("rows:\n%q", got)
	}
	if DisplayWidth(lines[1]) > 20 {
		t.Fatalf("a cut row is %d cells wide", DisplayWidth(lines[1]))
	}
}

func TestAStyledTableTooWideCutsItsLastColumnFirstAndNeverTheKey(t *testing.T) {
	got := render(Styled, 50, func(o *Out) {
		o.Grid([]string{"ID", "WHAT", "TO DO"}, [][]string{
			{"1", "Folder web's hook program does not run and a long explanation follows it", "nestbox restart web"},
			{"2", "short", "Fix the file."}})
	})
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 3 || !strings.HasPrefix(lines[1], "1  ") || !strings.HasSuffix(lines[1], "...") ||
		!strings.HasSuffix(lines[2], "Fix the...") || !strings.HasPrefix(lines[2], "2  ") {
		t.Fatalf("rows:\n%s", got)
	}
	for _, l := range lines[1:] {
		if DisplayWidth(l) > 50 {
			t.Fatalf("a row is %d cells wide: %q", DisplayWidth(l), l)
		}
	}
	if !strings.Contains(lines[0], "WHAT") || !strings.Contains(lines[0], "TO DO") {
		t.Fatalf("header %q", lines[0])
	}
}

func TestStyledProseWrapsWithAHangingIndentAndNeverSplitsALongWord(t *testing.T) {
	got := render(Styled, 30, func(o *Out) {
		o.Line(0, 4, "#12 folder_down web has been down for twenty minutes: Run nestbox restart web.")
		o.Line(0, 0, "https://example.invalid/averyveryverylongaddressthatdoesnotfit ok")
	})
	want := "#12 folder_down web has been\n    down for twenty minutes:\n    Run nestbox restart web.\n" +
		"https://example.invalid/averyveryverylongaddressthatdoesnotfit\nok\n"
	if got != want {
		t.Fatalf("wrapped:\n%q\nwant\n%q", got, want)
	}
}

func TestProseWrapsAtTheWindowButNeverWiderThanTheWrapMaximum(t *testing.T) {
	long := strings.Repeat("word ", 40)
	got := render(Styled, 200, func(o *Out) { o.Line(0, 0, long) })
	for _, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if DisplayWidth(l) > WrapMax {
			t.Fatalf("a line of %d cells: %q", DisplayWidth(l), l)
		}
	}
}

func TestEmphasisIsOpenedAndClosedOnEachPhysicalLine(t *testing.T) {
	got := render(Styled, 20, func(o *Out) { o.Detail(0, 0, "dim text that has to wrap onto lines") })
	for _, l := range strings.Split(strings.TrimRight(got, "\n"), "\n") {
		if !strings.HasPrefix(l, "\x1b[2m") || !strings.HasSuffix(l, "\x1b[22m") {
			t.Fatalf("a line without its own emphasis: %q", l)
		}
	}
}

func TestVerbatimLinesAreNeverWrappedOrCut(t *testing.T) {
	text := "To confirm type the code 482915 and press enter, then wait for the change to be applied here"
	got := render(Styled, 20, func(o *Out) { o.Verbatim(text) })
	if got != text+"\n" {
		t.Fatalf("verbatim: %q", got)
	}
}

func TestCellWidthsOfWideAmbiguousAndCombiningCharacters(t *testing.T) {
	for _, c := range []struct {
		s string
		w int
	}{{"abc", 3}, {"\u7b46\u8a18", 4}, {"\u2026", 1}, {"é", 1}, {"\u00b1", 1}, {"\uff21", 2}} {
		if got := DisplayWidth(c.s); got != c.w {
			t.Errorf("DisplayWidth(%q) = %d, want %d", c.s, got, c.w)
		}
	}
	got := render(Styled, 12, func(o *Out) {
		o.Grid([]string{"NAME", "X"}, [][]string{{"\u7b46\u8a18", "x"}, {"ab", "y"}})
	})
	if !strings.Contains(got, "\u7b46\u8a18  x\n") || !strings.Contains(got, "ab    y\n") {
		t.Fatalf("columns of wide characters:\n%q", got)
	}
}

func TestADiagnosticIsOneLineWithTheSeverityWordBoldWhenStyled(t *testing.T) {
	if got := render(Plain, 80, func(o *Out) { o.Diagnostic("error", "Nothing is listed.\nRun x.") }); got != "error: nothing is listed; run x\n" {
		t.Fatalf("plain: %q", got)
	}
	got := render(Styled, 80, func(o *Out) { o.Diagnostic("warning", "Claude Code is older.") })
	if got != "\x1b[1mwarning\x1b[22m: Claude Code is older\n" {
		t.Fatalf("styled: %q", got)
	}
}

func TestEntriesAreTwoColumnsAndWrapUnderTheirOwnColumn(t *testing.T) {
	rows := [][2]string{{"status", "Show the host and all its folders."}, {"events ack <id>", "Mark an open event handled and closed so that it is no longer listed."}}
	if got := render(Plain, 30, func(o *Out) { o.Entries(2, rows) }); got != "  status  Show the host and all its folders.\n  events ack <id>  Mark an open event handled and closed so that it is no longer listed.\n" {
		t.Fatalf("plain entries: %q", got)
	}
	got := render(Styled, 50, func(o *Out) { o.Entries(2, rows) })
	want := "  status           Show the host and all its\n                   folders.\n" +
		"  events ack <id>  Mark an open event handled and\n" +
		"                   closed so that it is no longer\n                   listed.\n"
	if got != want {
		t.Fatalf("styled entries:\n%q\nwant\n%q", got, want)
	}
}

func TestStyleIsChosenOnlyForARealTerminalOutsideAnAssistant(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	for _, c := range []struct {
		name string
		term bool
		env  map[string]string
		anc  bool
		want Mode
	}{
		{"a terminal", true, map[string]string{"TERM": "xterm"}, false, Styled},
		{"a pipe", false, map[string]string{"TERM": "xterm"}, false, Plain},
		{"a dumb terminal", true, map[string]string{"TERM": "dumb"}, false, Plain},
		{"NO_COLOR set", true, map[string]string{"NO_COLOR": "1"}, false, Plain},
		{"CLAUDECODE", true, map[string]string{"CLAUDECODE": "1"}, false, Plain},
		{"CLAUDE_CODE_ENTRYPOINT", true, map[string]string{"CLAUDE_CODE_ENTRYPOINT": "cli"}, false, Plain},
		{"AI_AGENT", true, map[string]string{"AI_AGENT": "x"}, false, Plain},
		{"a Claude Code ancestor", true, map[string]string{}, true, Plain},
	} {
		if got := ModeFor(c.term, env(c.env), func() bool { return c.anc }); got != c.want {
			t.Errorf("%s: mode %v, want %v", c.name, got, c.want)
		}
	}
	if ModeFor(false, env(nil), func() bool { t.Error("ancestors asked for a pipe"); return false }) != Plain {
		t.Error("a pipe is plain")
	}
}

func TestTheWidthIsTheTerminalsElseColumnsElseTheDefault(t *testing.T) {
	env := func(c string) func(string) string {
		return func(k string) string { return map[string]string{"COLUMNS": c}[k] }
	}
	for _, c := range []struct {
		term int
		cols string
		want int
	}{{120, "70", 120}, {0, "70", 70}, {0, "", DefaultWidth}, {0, "x", DefaultWidth}, {0, "-3", DefaultWidth}} {
		if got := WidthFor(c.term, env(c.cols)); got != c.want {
			t.Errorf("terminal %d, COLUMNS %q: %d, want %d", c.term, c.cols, got, c.want)
		}
	}
	if DefaultWidth != 80 || WrapMax != 100 {
		t.Error("the fixed values are 80 and 100")
	}
}

// The table of nestbox events at 80 columns: the fixed columns alone are
// nearly as wide as the window, so the last column and then the other wide
// columns are narrowed, down to the floor, and the id is kept whole.
func TestTheEventsTableAt80ColumnsKeepsItsIDAndFits(t *testing.T) {
	got := render(Styled, 80, func(o *Out) {
		o.Grid([]string{"ID", "KIND", "STATE", "CODE", "FOLDER", "STARTED", "WHAT", "TO DO"}, [][]string{
			{"12", "action", "open", "claude_unavailable", "entry", "2026-12-16 09:00 +08:00",
				"Claude Code 2.1.320 is below the minimum 2.1.321; no service starts.", "Run nestbox install."}})
	})
	t.Logf("at 80 columns:\n%s", got)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "TO DO") || !strings.HasPrefix(lines[1], "12  ") {
		t.Fatalf("rows:\n%s", got)
	}
	for _, l := range lines[1:] {
		if DisplayWidth(l) > 80 {
			t.Fatalf("a row is %d cells wide: %q", DisplayWidth(l), l)
		}
	}
}

func TestAGridWithNoHeaderDoesNotPanic(t *testing.T) {
	for _, m := range []Mode{Styled, Plain} {
		got := render(m, 40, func(o *Out) { o.Grid(nil, [][]string{{"a", "b"}}) })
		if !strings.Contains(got, "a") || !strings.Contains(got, "b") {
			t.Fatalf("mode %v: %q", m, got)
		}
	}
}

func TestDurationsAreWrittenInTheFormTheSettingsUse(t *testing.T) {
	for d, want := range map[time.Duration]string{3 * time.Minute: "3m", 2160 * time.Hour: "2160h", 90 * time.Second: "90s",
		45 * time.Second: "45s", 1500 * time.Millisecond: "1.5s", 24 * time.Hour: "24h"} {
		if got := Duration(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}

func TestAKeyColumnIsNeverCutEvenWhenTheTableIsWide(t *testing.T) {
	id := "msg-01M9Z1A52PF9H15TA7P5X5DZ8M"
	got := render(Styled, 60, func(o *Out) {
		o.GridKeys([]string{"STATE", "ID", "TEXT"}, [][]string{{"unread", id, "please look at the logs of the web build"}}, 1)
	})
	if !strings.Contains(got, id) {
		t.Fatalf("the key was cut:\n%s", got)
	}
	got = render(Styled, 60, func(o *Out) {
		o.Grid([]string{"ID", "STATE", "FROM", "TEXT"}, [][]string{{id, "unread", "studio/web/1", "please look at the logs of the web build"}})
	})
	if !strings.Contains(got, id) {
		t.Fatalf("the first column was cut:\n%s", got)
	}
}

func TestANineColumnTableKeepsItsLastKeyColumnWholeInAWindowOf80(t *testing.T) {
	got := render(Styled, 80, func(o *Out) {
		o.GridKeys([]string{"ADDRESS", "TITLE", "FOLDER", "STATE", "ACTIVITY", "CONTEXT %", "TURNS", "LAST SIGNAL", "ID"},
			[][]string{{"studio/docs/1", "-", "docs", "active", "idle", "-", "0", "2026-12-16 18:08 +08:00", "pid:13183"}}, 0, 8)
	})
	for _, want := range []string{"ADDRESS", "studio/docs/1", "pid:13183", " ID"} {
		if !strings.Contains(got, want) {
			t.Errorf("%q is missing:\n%s", want, got)
		}
	}
}

func TestAStyledLineThatFitsKeepsItsInnerSpacesAsADiffNeedsThem(t *testing.T) {
	got := render(Styled, 80, func(o *Out) {
		o.Line(0, 2, "Change: --- a.json\n+++ a.json\n@@ -1,3 +1,1 @@\n   \"permissions\": {\n-    \"allow\": [\n+    \"allow\": []")
	})
	for _, want := range []string{"\n-    \"allow\": [\n", "\n+    \"allow\": []\n", "\n   \"permissions\": {\n"} {
		if !strings.Contains(got, want) {
			t.Errorf("lacks %q:\n%s", want, got)
		}
	}
}

// A table too wide for the window keeps every column in its header, in its
// place and never cut; its rows are cut, the last free-text column first and
// down to its heading's width, then the other free text, then the widest
// other column; a column taken back and a time stay whole. A table that
// fits, and the plain form, are not cut.
func TestATooWideTableKeepsEveryColumnInItsHeaderAndCutsItsLastFreeTextFirst(t *testing.T) {
	header := []string{"ID", "STATE", "CODE", "FOLDER", "CREATED", "MESSAGE", "TO DO"}
	rows := [][]string{{"evt-1", "open", "future_thing", "-", "2026-12-16 19:22",
		"Something new happened in a folder of this host.", "Look at it and answer the change it asks for."},
		{"evt-2", "", "rejected", "-", "2026-12-16 19:22", "A message was refused.", ""}}
	got := stripStyle(render(Styled, 80, func(o *Out) { o.GridWhole(header, rows, []int{0}, []int{5, 6}, []int{4}) }))
	t.Logf("at 80 columns:\n%s", got)
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 3 {
		t.Fatalf("a row moved or split:\n%s", got)
	}
	if strings.Join(strings.Fields(lines[0]), " ") != strings.Join(header, " ") {
		t.Errorf("the header is not every column in its place: %q", lines[0])
	}
	if !strings.HasPrefix(lines[1], "evt-1  open") || !strings.Contains(lines[1], "2026-12-16 19:22") ||
		!strings.Contains(lines[1], "Something") || !strings.HasSuffix(lines[1], "...") {
		t.Errorf("the first row: %q", lines[1])
	}
	if i := strings.Index(lines[0], "TO DO"); i < 0 || !strings.HasPrefix(lines[1][i:], "Look at...") {
		t.Errorf("the last free text is not cut first, down to its heading's floor: %q", lines[1])
	}
	for _, l := range lines {
		if DisplayWidth(l) > 80 {
			t.Errorf("a line of %d cells: %q", DisplayWidth(l), l)
		}
	}
	wide := render(Styled, 200, func(o *Out) { o.GridWhole(header, rows, []int{0}, []int{5, 6}, []int{4}) })
	plain := render(Plain, 80, func(o *Out) { o.GridWhole(header, rows, []int{0}, []int{5, 6}, []int{4}) })
	for _, s := range []string{wide, plain} {
		if strings.Contains(s, "...") || strings.Count(s, "\n") != 3 || !strings.Contains(s, "answer the change it asks for") {
			t.Errorf("a table that fits, or plain, is cut:\n%s", s)
		}
	}
}

// A heading is never cut, even where its values are narrower; a column a
// reader types back and a time are never cut, so a row that cannot fit runs
// past the window.
func TestAHeadingIsNeverCutNorAColumnTakenBackNorATime(t *testing.T) {
	id := "msg-01M9Z1A52PF9H15TA7P5X5DZ8M"
	got := stripStyle(render(Styled, 80, func(o *Out) {
		o.GridWhole([]string{"ID", "STATE", "FROM", "TO", "RECEIVED", "CLAIMED BY", "TEXT"},
			[][]string{{id, "unread", "studio/entry/1", "studio/web/1", "2026-12-16 21:31", "-", "please look at the logs of the web build"}},
			[]int{0, 2, 3, 5}, []int{6}, []int{4})
	}))
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	if len(lines) != 2 || strings.Join(strings.Fields(lines[0]), " ") != "ID STATE FROM TO RECEIVED CLAIMED BY TEXT" {
		t.Fatalf("header or rows:\n%s", got)
	}
	for _, want := range []string{id, "unread", "studio/entry/1", "studio/web/1", "2026-12-16 21:31", "plea"} {
		if !strings.Contains(lines[1], want) {
			t.Errorf("%q was cut:\n%s", want, got)
		}
	}
	path := "/home/someone/Library/Application Support/nestbox-entry"
	got = stripStyle(render(Styled, 80, func(o *Out) {
		o.GridWhole([]string{"FOLDER", "PATH", "STATE", "EXPIRES", "ON EXPIRY", "SUBSCRIBE"},
			[][]string{{"entry", path, "enabled", "", "", "messages"}}, []int{0}, nil, []int{3})
	}))
	lines = strings.Split(strings.TrimRight(got, "\n"), "\n")
	if strings.Join(strings.Fields(lines[0]), " ") != "FOLDER PATH STATE EXPIRES ON EXPIRY SUBSCRIBE" ||
		!strings.Contains(lines[1], "messages") {
		t.Errorf("a heading is cut, or the last column before the path:\n%s", got)
	}
	for _, l := range lines {
		if DisplayWidth(l) > 80 {
			t.Errorf("a line of %d cells: %q", DisplayWidth(l), l)
		}
	}
}

func stripStyle(s string) string {
	return strings.NewReplacer(bold, "", dim, "", reset, "").Replace(s)
}

func TestATimeColumnIsNeverCutNorLeftOutAndARowRunsPastANarrowWindow(t *testing.T) {
	head := []string{"ADDRESS", "FOLDER", "STATE", "ACTIVITY", "CONTEXT %", "TURNS", "LAST SIGNAL", "ID"}
	row := []string{"studio/entry/1", "entry", "active", "working", "-", "1", "2026-12-16 20:57", "pid:88175"}
	narrow := stripStyle(render(Styled, 60, func(o *Out) { o.GridWhole(head, [][]string{row}, []int{0, 7}, nil, []int{6}) }))
	if !strings.Contains(narrow, "LAST SIGNAL") || !strings.Contains(narrow, "studio/entry/1  entry   active  working   -          1      2026-12-16 20:57  pid:88175") {
		t.Errorf("at 60 columns a column is cut or left out:\n%s", narrow)
	}
	wide := render(Styled, 120, func(o *Out) { o.GridWhole(head, [][]string{row}, []int{0, 7}, nil, []int{6}) })
	if !strings.Contains(wide, "2026-12-16 20:57") || strings.Contains(wide, "...") {
		t.Errorf("at 120 columns the time is not whole:\n%s", wide)
	}
}

func TestAWrappedLineNeverBreaksAPathAtItsSpace(t *testing.T) {
	got := render(Styled, 60, func(o *Out) {
		o.Line(0, 2, "Set outputStyle in /home/u/Library/Application Support/nestbox-entry/.claude/settings.json (a new file).")
	})
	if !strings.Contains(got, "/home/u/Library/Application Support/nestbox-entry/.claude/settings.json") {
		t.Errorf("the path is broken at its space:\n%s", got)
	}
	if got := pathWords(strings.Fields("from a/b, c/d to x")); len(got) != 5 {
		t.Errorf("two paths in a list were joined: %q", got)
	}
}

func TestATimeInTextIsTheLocalTimeWithItsYearAndNoZone(t *testing.T) {
	taipei := time.FixedZone("CST", 8*3600)
	at := time.Date(2026, 12, 16, 12, 57, 31, 0, time.UTC)
	if got := Time(at, taipei); got != "2026-12-16 20:57" {
		t.Errorf("Time = %q, want 2026-12-16 20:57", got)
	}
	if got := Time(time.Time{}, taipei); got != "" {
		t.Errorf("the zero time = %q, want nothing", got)
	}
}

func TestTheZoneIsWrittenOnceAsItsOffsetFromUTC(t *testing.T) {
	for _, c := range []struct {
		zone *time.Location
		want string
	}{{time.FixedZone("CST", 8*3600), "+08:00"}, {time.UTC, "+00:00"},
		{time.FixedZone("X", -(5*3600 + 30*60)), "-05:30"}} {
		if got := Zone(time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC), c.zone); got != c.want {
			t.Errorf("Zone = %q, want %q", got, c.want)
		}
	}
}

func TestADurationInTextReadsInItsLargestWholeUnitUpToDays(t *testing.T) {
	for d, want := range map[time.Duration]string{3 * time.Minute: "3m", 2160 * time.Hour: "90d", 90 * time.Second: "90s",
		36 * time.Hour: "36h", 24 * time.Hour: "1d", 0: "0s", 1500 * time.Millisecond: "1.5s"} {
		if got := Span(d); got != want {
			t.Errorf("Span(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestHintsGoToTheirStreamAfterOneEmptyLineAndNoticesWithout(t *testing.T) {
	var out, hints strings.Builder
	o := New(&out, Plain, 80)
	o.SetHints(New(&hints, Plain, 80))
	o.Notice("No open events.")
	o.Grid([]string{"ID"}, [][]string{{"evt-1"}})
	o.Hint("When done: nestbox events ack evt-1")
	o.Hint("Next: x")
	if out.String() != "ID\nevt-1\n" || hints.String() != "No open events.\n\nWhen done: nestbox events ack evt-1\nNext: x\n" {
		t.Errorf("out %q, hints %q", out.String(), hints.String())
	}
	var one strings.Builder
	o = New(&one, Plain, 80)
	o.Hint("Next: x")
	if one.String() != "Next: x\n" {
		t.Errorf("a hint with nothing before it: %q", one.String())
	}
}

func TestAResultLineThatEndsInAHintStaysOnItsStream(t *testing.T) {
	var out, hints strings.Builder
	o := New(&out, Plain, 80)
	o.SetHints(New(&hints, Plain, 80))
	o.Line(0, 0, "journal was added, but its service is not online yet; run 'nestbox status' to check.")
	if out.String() != "journal was added, but its service is not online yet; run 'nestbox status' to check.\n" || hints.String() != "" {
		t.Errorf("out %q, hints %q", out.String(), hints.String())
	}
}

func TestAViewOfOneItemIsLabelValueLinesWithTheValuesAligned(t *testing.T) {
	for _, mode := range []Mode{Plain, Styled} {
		var b strings.Builder
		o := New(&b, mode, 80)
		o.Fields([][2]string{{"ID", "msg-1"}, {"State", "unread"}, {"Received", ""}, {"Other messages read", "no"}})
		want := "ID:                   msg-1\nState:                unread\nReceived:             -\nOther messages read:  no\n"
		if got := b.String(); got != want {
			t.Errorf("mode %d:\n%s\nwant\n%s", mode, got, want)
		}
	}
	var b strings.Builder
	o := New(&b, Styled, 40)
	o.Fields([][2]string{{"Description", "a long value that runs past the window of forty cells"}})
	for _, l := range strings.Split(strings.TrimRight(b.String(), "\n"), "\n")[1:] {
		if !strings.HasPrefix(l, strings.Repeat(" ", len("Description:  "))) {
			t.Errorf("a wrapped value does not continue under its column: %q", b.String())
		}
	}
}

func TestASizeReadsInItsLargestUnitWithItsUnit(t *testing.T) {
	for n, want := range map[int64]string{0: "0 B", 10: "10 B", 1023: "1023 B", 1536: "1.5 KB", 64 << 10: "64 KB",
		5 << 20: "5.0 MB", 120 << 20: "120 MB", 3 << 30: "3.0 GB"} {
		if got := Size(n); got != want {
			t.Errorf("Size(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestACountReadsInThousandsOrMillions(t *testing.T) {
	for n, want := range map[int64]string{0: "0", 850: "850", 999: "999", 1000: "1k", 1499: "1k", 1500: "2k",
		102345: "102k", 999499: "999k", 999500: "1.0M", 1000000: "1.0M", 1250000: "1.3M"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q, want %q", n, got, want)
		}
	}
}

func TestAPathUnderTheHomeFolderIsWrittenWithATilde(t *testing.T) {
	for p, want := range map[string]string{"/h/u": "~", "/h/u/backups": "~/backups", "/h/user": "/h/user", "/tmp/x": "/tmp/x"} {
		if got := HomePath(p, "/h/u"); got != want {
			t.Errorf("HomePath(%q) = %q, want %q", p, got, want)
		}
	}
	if HomePath("/x", "/") != "/x" || HomePath("/x", "") != "/x" {
		t.Error("no home")
	}
}

// A path written by its real place is under the home folder also when the
// home folder is named through a link (macOS /tmp is /private/tmp).
func TestAPathUnderTheHomeFolderNamedThroughALinkIsWrittenWithATilde(t *testing.T) {
	real, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "home")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	if got := HomePath(filepath.Join(real, "restored", "c1.jsonl"), link); got != "~/restored/c1.jsonl" {
		t.Errorf("HomePath = %q", got)
	}
}

// A Label: value line too long for the window keeps its value in the
// column the hang names and wraps under it, as its neighbours that fit read.
func TestAWrappedLabelValueLineKeepsItsValueInTheHangColumn(t *testing.T) {
	got := render(Styled, 40, func(o *Out) {
		o.Line(2, 18, "claude_update:  auto, channel latest; last check 2026-12-17 23:16")
	})
	want := "  claude_update:  auto, channel latest;\n                  last check 2026-12-17\n                  23:16\n"
	if got != want {
		t.Fatalf("wrapped:\n%q\nwant\n%q", got, want)
	}
}

func TestAPlainScreenDrawsTheMenuWithoutColourOrBold(t *testing.T) {
	var b strings.Builder
	NewScreenFor(&b, 40, Plain).Draw([]MenuLine{{Kind: MenuTitle, Label: "Add?"}, {Kind: MenuRow, On: true, Label: "Add"}, {Kind: MenuHint, Label: "Esc cancel"}})
	if out := b.String(); regexp.MustCompile(`\x1b\[[0-9;]*m`).MatchString(out) || !strings.Contains(out, "❯ Add") {
		t.Errorf("%q", out)
	}
}

func TestAMenuValueCannotMoveTheCursor(t *testing.T) {
	var b strings.Builder
	NewScreenFor(&b, 40, Styled).Draw([]MenuLine{{Kind: MenuRow, Label: "Mode\x1b[2J", Value: "a\x1b[1;1Hb\nc"}})
	if out := b.String(); strings.Contains(out, "\x1b[2J") || strings.Contains(out, "\x1b[1;1H") || !strings.Contains(out, "a?[1;1Hb c") {
		t.Errorf("%q", out)
	}
}

func TestAQuestionThatFitsIsAskedOnItsLineAndAWiderOneIsWrappedAndAskedBelow(t *testing.T) {
	ask := func(mode Mode, width int, text string) string {
		var b strings.Builder
		New(&b, mode, width).Question(text)
		return b.String()
	}
	if got := ask(Styled, 40, "Enable web and start it now?"); got != "Enable web and start it now? [y/N] " {
		t.Errorf("one that fits: %q", got)
	}
	if got := ask(Styled, 40, "Restore web from /backup to /elsewhere now?"); got != "Restore web from /backup to /elsewhere\n  now?\nContinue? [y/N] " {
		t.Errorf("a wider one: %q", got)
	}
	// [y/N] and the answer's one letter have to fit, too.
	if got := ask(Styled, 40, "Enable website and start it right now?"); !strings.HasSuffix(got, "now?\nContinue? [y/N] ") {
		t.Errorf("one whose [y/N] does not fit: %q", got)
	}
	if got := ask(Styled, 10, Continue); got != "Continue? [y/N] " {
		t.Errorf("the short question is asked once in any window: %q", got)
	}
	if got := ask(Plain, 40, "Restore web from /backup to /elsewhere now?"); got != "Restore web from /backup to /elsewhere now? [y/N] " {
		t.Errorf("plain text is not wrapped: %q", got)
	}
}
