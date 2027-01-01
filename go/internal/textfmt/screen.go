package textfmt

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"nestbox/internal/pattern"
)

// LineKind is what one line of a menu is.
type LineKind int

const (
	// MenuBlank is an empty line.
	MenuBlank LineKind = iota
	// MenuTitle is the menu's question, in bold; its value is the text typed
	// to search the menu, with a cursor after it.
	MenuTitle
	// MenuHeading is the dim name of the rows below it.
	MenuHeading
	// MenuRow is a row that can be chosen: its label and, when given, its
	// value and its note, each in a column of its own.
	MenuRow
	// MenuUnder is a dim line about the row above it, never chosen.
	MenuUnder
	// MenuInput is the text being typed, with a cursor after it.
	MenuInput
	// MenuNote is a text that says something about the rows; it is wrapped.
	MenuNote
	// MenuAbout is a dim text about the chosen row; it is wrapped.
	MenuAbout
	// MenuHint is the dim line of keys at the end.
	MenuHint
)

// MenuLine is one line of a menu.
type MenuLine struct {
	Kind LineKind
	// On says the row is the one chosen, or the input the one typed in.
	On           bool
	Label, Value string
	// Note, dim after a row's value, says something of it, such as where it
	// comes from; Changed marks a value the user changed.
	Note    string
	Changed bool
	// Tail follows the label of a row without a value; where the line is too long the
	// label is cut and the tail stays.
	Tail string
	// Least is how many lines a wrapped text takes at least, so that the
	// lines around it stay in place.
	Least int
}

// Page is a menu's lines: Top and Foot stay in sight, List scrolls when
// the window is too low for all of it.
type Page struct {
	Top, List, Foot []MenuLine
	// At is the first line of List in sight, kept from one drawing of the
	// page to the next; nil: from the start each time.
	At *int
}

const (
	accent     = "\x1b[36m"
	changed    = "\x1b[33m"
	plainColor = "\x1b[39m"
	marker     = "❯ "
	inputEnd   = "▏"
)

// Screen draws a menu in place at the end of a terminal: each drawing
// replaces the lines drawn before. Lines are cut at the window and are never
// more than it has, so the count of lines to replace stays right.
type Screen struct {
	w      io.Writer
	width  int
	drawn  int
	styles bool
	// Size, when set, gives the window's columns and rows at each drawing;
	// 0 is not known.
	Size func() (columns, rows int)
}

// NewScreen returns the screen of a terminal of the given number of
// columns; 0 or less is the default width.
func NewScreen(w io.Writer, width int) *Screen {
	if width <= 0 {
		width = DefaultWidth
	}
	return &Screen{w: w, width: width, styles: true}
}

// NewScreenFor is NewScreen for text of the mode: Plain, as under NO_COLOR,
// draws the menu without colour or bold.
func NewScreenFor(w io.Writer, width int, mode Mode) *Screen {
	s := NewScreen(w, width)
	s.styles = mode == Styled
	return s
}

// sgr is an escape code that sets colour or weight.
var sgr = pattern.Late(`\x1b\[[0-9;]*m`)

// Draw replaces what was drawn with lines.
func (s *Screen) Draw(lines []MenuLine) { s.Show(Page{List: lines}) }

// Show replaces what was drawn with the page; the labels of rows with a
// value are padded to the widest such label, with two spaces after it.
func (s *Screen) Show(p Page) {
	rows := 0
	if s.Size != nil {
		var columns int
		if columns, rows = s.Size(); columns > 0 {
			s.width = columns
		}
	}
	c := s.columnsOf(p)
	at := 0
	if p.At != nil {
		at = *p.At
	}
	lines, at := fit(s.lay(p.Top, c), s.lay(p.List, c), s.lay(p.Foot, c), rows-1, at)
	if p.At != nil {
		*p.At = at
	}
	var b strings.Builder
	b.WriteString("\x1b[?25l")
	if s.drawn > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", s.drawn)
	}
	b.WriteString("\r\x1b[J")
	for _, l := range lines {
		text := l.text
		if !s.styles {
			text = sgr().ReplaceAllString(text, "")
		}
		b.WriteString(text + "\r\n")
	}
	s.drawn = len(lines)
	io.WriteString(s.w, b.String())
}

// laid is one line as it is drawn.
type laid struct {
	kind LineKind
	on   bool
	text string
}

// listLeast is how many lines of the list stay in sight while other lines can
// go, and listMarked how many it needs to say how many rows are out of sight.
const (
	listLeast  = 3
	listMarked = 5
)

// fit is the page in at most room lines (all of it when room is not above 0),
// and the first line of the list in sight. A list too long scrolls to the
// chosen row; in a window too low for that, the lines that say the least go
// first, and last the whole page scrolls.
func fit(top, list, foot []laid, room, at int) ([]laid, int) {
	whole := func() int { return len(top) + len(list) + len(foot) }
	if room <= 0 || whole() <= room {
		return slices.Concat(top, list, foot), 0
	}
	left := func() int { return room - len(top) - len(foot) }
	for _, k := range []LineKind{MenuBlank, MenuAbout, MenuHint, MenuNote} {
		if left() >= min(len(list), listMarked) {
			break
		}
		drop := func(l laid) bool { return l.kind == k }
		top, foot = slices.DeleteFunc(top, drop), slices.DeleteFunc(foot, drop)
	}
	if left() < min(len(list), listLeast) {
		lines, _ := scroll(slices.Concat(top, list, foot), room, 0)
		return lines, at
	}
	list, at = scroll(list, left(), at)
	return slices.Concat(top, list, foot), at
}

// scroll is the room lines of list from at on, moved so that the chosen
// row is among them, and where they start; the first and the last say how many
// rows are above and below.
func scroll(list []laid, room, at int) ([]laid, int) {
	if len(list) <= room {
		return list, 0
	}
	near := 0 // the lines kept in sight on each side of the chosen row
	if room >= listMarked {
		near = 2
	}
	if on := slices.IndexFunc(list, func(l laid) bool { return l.on }); on >= 0 {
		at = max(min(at, on-near), on+near-room+1)
	}
	at = max(min(at, len(list)-room), 0)
	out := slices.Clone(list[at : at+room])
	if near == 0 {
		return out, at
	}
	more := func(i int, sign string, hidden []laid) {
		n := 0
		for _, l := range hidden {
			if l.kind == MenuRow {
				n++
			}
		}
		if n > 0 {
			out[i] = laid{kind: MenuNote, text: fmt.Sprintf("  %s%s %d more%s", dim, sign, n, reset)}
		}
	}
	if at > 0 {
		more(0, "↑", list[:at+1])
	}
	if at+room < len(list) {
		more(room-1, "↓", list[at+room-1:])
	}
	return out, at
}

// columns are the widths of a page's labels and values.
type columns struct{ label, value, note int }

// valueLeast is the narrowest column of values beside a column of notes; in a
// window too narrow for it the notes are left out.
const valueLeast = 8

// tailLeaves is how much of a row's label stays beside its tail.
const tailLeaves = 20

func (s *Screen) columnsOf(p Page) columns {
	var c columns
	widest := 0 // of the values
	for _, l := range slices.Concat(p.Top, p.List, p.Foot) {
		if l.Kind != MenuRow || l.Value == "" {
			continue
		}
		c.label = max(c.label, DisplayWidth(clean(l.Label)))
		widest = max(widest, DisplayWidth(clean(l.Value)))
		if l.Note != "" {
			c.value = max(c.value, DisplayWidth(clean(l.Value)))
			c.note = max(c.note, DisplayWidth(clean(l.Note)))
		}
	}
	// A long label is cut rather than the values gone: they keep a quarter of
	// the window, or what the widest needs.
	least := min(widest, max(valueLeast, s.width/4))
	c.label = max(min(c.label, s.width-1-len("  ")-2-least), 0)
	if c.note > 0 {
		room := s.width - 1 - len("  ") - c.label - 2 - 2 - c.note
		if room < min(c.value, valueLeast) {
			c.value, c.note = 0, 0
		}
		c.value = min(c.value, room)
	}
	return c
}

// lay gives the lines as they are drawn, each cut at the window.
func (s *Screen) lay(lines []MenuLine, c columns) []laid {
	var out []laid
	for _, l := range lines { // a value from an extension never moves the cursor
		l.Label, l.Value, l.Note, l.Tail = clean(l.Label), clean(l.Value), clean(l.Note), clean(l.Tail)
		if l.Kind != MenuNote && l.Kind != MenuAbout {
			out = append(out, laid{kind: l.Kind, on: l.On, text: s.styled(l, c)})
			continue
		}
		wrapped := wrap(l.Label, 2, 2, min(s.width-1, WrapMax))
		for _, t := range wrapped {
			t = "  " + cut(t, s.width-3)
			if l.Kind == MenuAbout {
				t = dim + t + reset
			}
			out = append(out, laid{kind: l.Kind, text: t})
		}
		for n := len(wrapped); n < l.Least; n++ {
			out = append(out, laid{kind: l.Kind})
		}
	}
	return out
}

func (s *Screen) styled(l MenuLine, c columns) string {
	avail := s.width - 1
	switch l.Kind {
	case MenuTitle:
		title := cut(l.Label, avail)
		out := bold + title + reset
		if left := avail - DisplayWidth(title) - 4; l.Value != "" && left > 0 {
			out += "   " + accent + cut(l.Value, left) + inputEnd + plainColor
		}
		return out
	case MenuHeading:
		return "  " + dim + cut(l.Label, avail-2) + reset
	case MenuUnder:
		return "     " + dim + cut(l.Label, avail-5) + reset
	case MenuHint:
		return dim + cut(l.Label, avail) + reset
	case MenuInput:
		return accent + marker + plainColor + cut(l.Label, avail-3) + accent + inputEnd + plainColor
	case MenuRow:
		mark := "  "
		if l.On {
			mark = accent + marker + plainColor
		}
		label := l.Label
		if l.Tail != "" {
			tail := cut(l.Tail, max(avail-2-min(DisplayWidth(label), tailLeaves), 0))
			label = cut(label, avail-2-DisplayWidth(tail)) + tail
		}
		if l.Value != "" {
			label = cut(label, c.label)
			label += strings.Repeat(" ", c.label-DisplayWidth(label)+2)
		}
		label = cut(label, avail-2)
		left, note := avail-2-DisplayWidth(label), ""
		if l.Note != "" && c.note > 0 {
			left = c.value
			note = strings.Repeat(" ", max(c.value-DisplayWidth(l.Value), 0)+2) + dim + l.Note + reset
		}
		value := cut(l.Value, left)
		switch {
		case value == "":
		case l.Changed:
			value = changed + value + plainColor
		case l.On:
			value = accent + value + plainColor
		}
		if l.On {
			label = bold + label + reset
		}
		return mark + label + value + note
	}
	return ""
}

// Close takes the menu away and shows the cursor again.
func (s *Screen) Close() {
	out := ""
	if s.drawn > 0 {
		out = fmt.Sprintf("\x1b[%dA", s.drawn)
	}
	s.drawn = 0
	io.WriteString(s.w, out+"\r\x1b[J\x1b[?25h")
}
