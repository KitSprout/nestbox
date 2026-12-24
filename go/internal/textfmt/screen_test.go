package textfmt

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

// frame is what one Show leaves on the screen, without styles.
func frame(s *Screen, b *strings.Builder, p Page) []string {
	b.Reset()
	s.Show(p)
	_, out, _ := strings.Cut(b.String(), "\r\x1b[J")
	out = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]`).ReplaceAllString(out, "")
	return strings.Split(strings.TrimSuffix(out, "\r\n"), "\r\n")
}

// longPage is a page of n rows under two headings, the row on chosen, with
// Save and Cancel below.
func longPage(n, on int, at *int) Page {
	p := Page{Top: []MenuLine{{Kind: MenuTitle, Label: "Settings"}, {}}, At: at,
		Foot: []MenuLine{{}, {Kind: MenuRow, Label: "Save", On: on == n}, {Kind: MenuRow, Label: "Cancel"}, {},
			{Kind: MenuHint, Label: "Esc leaves"}}}
	for i := range n {
		if i%(n/2) == 0 {
			p.List = append(p.List, MenuLine{Kind: MenuHeading, Label: fmt.Sprintf("Part %d", i/(n/2)+1)})
		}
		p.List = append(p.List, MenuLine{Kind: MenuRow, Label: fmt.Sprintf("row%d", i), Value: "v", On: i == on})
	}
	return p
}

func TestAListLongerThanTheWindowScrollsToTheChosenRow(t *testing.T) {
	var b strings.Builder
	s := NewScreen(&b, 40)
	s.Size = func() (int, int) { return 40, 16 }
	at := 0
	got := strings.Join(frame(s, &b, longPage(10, 0, &at)), "\n")
	want := `Settings

  Part 1
❯ row0  v
  row1  v
  row2  v
  row3  v
  row4  v
  Part 2
  ↓ 5 more

  Save
  Cancel

Esc leaves`
	if got != want {
		t.Errorf("at the start:\n%s\nwant\n%s", got, want)
	}
	got = strings.Join(frame(s, &b, longPage(10, 5, &at)), "\n")
	if !strings.Contains(got, "↑ ") || !strings.Contains(got, "❯ row5  v") || !strings.Contains(got, "more\n\n  Save") {
		t.Errorf("further down:\n%s", got)
	}
	got = strings.Join(frame(s, &b, longPage(10, 9, &at)), "\n")
	if strings.Contains(got, "↓") || !strings.Contains(got, "❯ row9  v") {
		t.Errorf("at the end:\n%s", got)
	}
	// Back up by one: the list stays where it is while the row is in it.
	before := at
	frame(s, &b, longPage(10, 8, &at))
	if at != before {
		t.Errorf("the list moved from %d to %d", before, at)
	}
	// On Save, below the list, it stays as well.
	if got = strings.Join(frame(s, &b, longPage(10, 10, &at)), "\n"); at != before || !strings.Contains(got, "row9") {
		t.Errorf("on Save, from %d to %d:\n%s", before, at, got)
	}
}

func TestAMenuNeverDrawsMoreLinesThanTheWindowHas(t *testing.T) {
	for rows := 3; rows <= 30; rows++ {
		for _, width := range []int{12, 40, 200} {
			var b strings.Builder
			s := NewScreen(&b, 0)
			s.Size = func() (int, int) { return width, rows }
			at := 0
			for _, on := range []int{0, 1, 4, 5, 9, 10, 7, 0} {
				p := longPage(10, on, &at)
				p.Foot = append(p.Foot, MenuLine{Kind: MenuNote, Label: "a note of several words that a narrow window wraps"})
				got := frame(s, &b, p)
				if len(got) > rows-1 {
					t.Fatalf("%d rows, row %d: %d lines drawn\n%s", rows, on, len(got), strings.Join(got, "\n"))
				}
				if !strings.Contains(strings.Join(got, "\n"), "❯") {
					t.Fatalf("%d rows, row %d is not in sight\n%s", rows, on, strings.Join(got, "\n"))
				}
				for _, l := range got {
					if DisplayWidth(l) >= width {
						t.Fatalf("%d columns: %q", width, l)
					}
				}
			}
		}
	}
}

func TestAWindowOfUnknownHeightGetsTheWholeList(t *testing.T) {
	var b strings.Builder
	if got := frame(NewScreen(&b, 40), &b, longPage(60, 0, nil)); len(got) != 60+2+2+5 {
		t.Errorf("%d lines", len(got))
	}
}

func TestANoteIsWrappedAndCountedByLine(t *testing.T) {
	var b strings.Builder
	s := NewScreen(&b, 24)
	note := MenuLine{Kind: MenuNote, Label: "Files already there stay there."}
	if got := strings.Join(frame(s, &b, Page{Foot: []MenuLine{note, {Kind: MenuAbout, Label: "What it is."}}}), "\n"); got != "  Files already there\n  stay there.\n  What it is." {
		t.Errorf("%q", got)
	}
	b.Reset()
	s.Draw([]MenuLine{{Kind: MenuRow, Label: "a"}})
	if !strings.Contains(b.String(), "\x1b[3A") {
		t.Errorf("the three lines are not replaced: %q", b.String())
	}
}

func TestARowSaysWhereItsValueComesFromInAColumnOfItsOwn(t *testing.T) {
	var b strings.Builder
	s := NewScreen(&b, 50)
	got := strings.Join(frame(s, &b, Page{List: []MenuLine{
		{Kind: MenuRow, On: true, Label: "update.claude", Value: "auto", Note: "(default)"},
		{Kind: MenuRow, Label: "host_name", Value: "studio"},
		{Kind: MenuRow, Label: "backup.destination", Value: "~/a/very/long/path/that/goes/on", Note: "(default)"},
	}}), "\n")
	want := `❯ update.claude       auto              (default)
  host_name           studio
  backup.destination  ~/a/very/long...  (default)`
	if got != want {
		t.Errorf("\n%s\nwant\n%s", got, want)
	}
}

func TestTheColumnOfNotesStaysBesideShortValues(t *testing.T) {
	var b strings.Builder
	page := Page{List: []MenuLine{{Kind: MenuRow, On: true, Label: "update.claude", Value: "auto", Note: "(default)"}}}
	if got := frame(NewScreen(&b, 50), &b, page)[0]; got != "❯ update.claude  auto  (default)" {
		t.Errorf("%q", got)
	}
	b.Reset()
	if got := frame(NewScreen(&b, 30), &b, page)[0]; got != "❯ update.claude  auto" {
		t.Errorf("with no room for it: %q", got)
	}
}

// A label that fills the window is cut, so that every row still shows its
// value.
func TestALongLabelLeavesTheValuesTheirRoom(t *testing.T) {
	var b strings.Builder
	got := strings.Join(frame(NewScreen(&b, 60), &b, Page{List: []MenuLine{
		{Kind: MenuRow, On: true, Label: "Bring its messages into the conversations of this folder and of others", Value: "on"},
		{Kind: MenuRow, Label: "url", Value: "https://example.com/a/long/address"},
	}}), "\n")
	want := `❯ Bring its messages into the conversat...  on
  url                                       https://exam...`
	if got != want {
		t.Errorf("\n%s\nwant\n%s", got, want)
	}
}

func TestALongLabelBesideANoteAndOfWideCharacters(t *testing.T) {
	long := strings.Repeat("\u8a0a\u606f", 30)
	for _, width := range []int{20, 40, 80} {
		var b strings.Builder
		for _, l := range frame(NewScreen(&b, width), &b, Page{List: []MenuLine{
			{Kind: MenuRow, On: true, Label: long, Value: "off", Note: "(default)"},
			{Kind: MenuRow, Label: "port", Value: "8420"},
		}}) {
			if DisplayWidth(l) >= width || !strings.Contains(l, "off") && !strings.Contains(l, "8420") {
				t.Errorf("at %d columns: %q", width, l)
			}
		}
	}
}

// A window too low for the list scrolls the whole page; the list stands where
// it did once the window is higher again.
func TestTheListKeepsItsPlaceThroughAVeryLowWindow(t *testing.T) {
	var out strings.Builder
	rows := 12
	s := NewScreen(&out, 60)
	s.Size = func() (int, int) { return 60, rows }
	at := 4
	p := Page{Top: []MenuLine{{Kind: MenuTitle, Label: "Title"}}, Foot: []MenuLine{{Kind: MenuRow, Label: "Save", On: true}}, At: &at}
	for range 30 {
		p.List = append(p.List, MenuLine{Kind: MenuRow, Label: "row"})
	}
	s.Show(p)
	rows = 4
	s.Show(p)
	if at != 4 {
		t.Errorf("the list begins at %d after a window of 4 rows, want 4", at)
	}
}
