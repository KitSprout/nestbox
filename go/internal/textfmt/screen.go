package textfmt

import (
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// LineKind is what one line of a menu is.
type LineKind int

const (
	// MenuBlank is an empty line.
	MenuBlank LineKind = iota
	// MenuTitle is the menu's question, in bold.
	MenuTitle
	// MenuRow is a row that can be chosen: its label and, when given, its
	// value in a column of its own.
	MenuRow
	// MenuInput is the text being typed, with a cursor after it.
	MenuInput
	// MenuNote is a line that says something about the rows.
	MenuNote
	// MenuHint is the dim line of keys at the end.
	MenuHint
)

// MenuLine is one line of a menu.
type MenuLine struct {
	Kind LineKind
	// On says the row is the one chosen, or the input the one typed in.
	On           bool
	Label, Value string
}

const (
	accent     = "\x1b[36m"
	plainColor = "\x1b[39m"
	marker     = "❯ "
	inputEnd   = "▏"
)

// Screen draws a menu in place at the end of a terminal: each Draw
// replaces the lines drawn before. Lines are cut at the window, so the
// count of lines to replace stays right.
type Screen struct {
	w      io.Writer
	width  int
	drawn  int
	styles bool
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
var sgr = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// Draw replaces what was drawn with lines; the labels of rows with a value
// are padded to the widest such label, with two spaces after it.
func (s *Screen) Draw(lines []MenuLine) {
	lines = slices.Clone(lines)
	for i := range lines { // a value from an extension never moves the cursor
		lines[i].Label, lines[i].Value = clean(lines[i].Label), clean(lines[i].Value)
	}
	col := 0
	for _, l := range lines {
		if l.Kind == MenuRow && l.Value != "" {
			col = max(col, DisplayWidth(l.Label))
		}
	}
	var b strings.Builder
	b.WriteString("\x1b[?25l")
	if s.drawn > 0 {
		fmt.Fprintf(&b, "\x1b[%dA", s.drawn)
	}
	b.WriteString("\r\x1b[J")
	for _, l := range lines {
		b.WriteString(s.line(l, col) + "\r\n")
	}
	s.drawn = len(lines)
	io.WriteString(s.w, b.String())
}

// line is one line with its styles, cut at the window.
func (s *Screen) line(l MenuLine, col int) string {
	if !s.styles {
		return sgr.ReplaceAllString(s.styled(l, col), "")
	}
	return s.styled(l, col)
}

func (s *Screen) styled(l MenuLine, col int) string {
	avail := s.width - 1
	switch l.Kind {
	case MenuTitle:
		return bold + cut(l.Label, avail) + reset
	case MenuNote:
		return "  " + cut(l.Label, avail-2)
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
		if l.Value != "" {
			label += strings.Repeat(" ", col-DisplayWidth(l.Label)+2)
		}
		label = cut(label, avail-2)
		value := cut(l.Value, avail-2-DisplayWidth(label))
		if !l.On {
			return mark + label + value
		}
		out := mark + bold + label + reset
		if value != "" {
			out += accent + value + plainColor
		}
		return out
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
