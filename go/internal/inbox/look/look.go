// Package look makes what a person sees of a message: a few lines that say where it came
// by, from whom and when, what it is called and what it answers, and then its text. It
// knows a message's fields and nothing of who shows them: the width of a line is given, and
// whatever a tool needs around the text is put there by whoever speaks to that tool.
package look

import (
	"strings"
	"time"
	"unicode"

	"nestbox/internal/textfmt"
)

// Message is a message as a person is shown it. What is "" or empty has no line.
type Message struct {
	ID string
	// Device is where it was written, or the host for one of its own, and Extension what
	// brought it.
	Device, Extension string
	// Name is how its sender is called, Address by what it is written to.
	Name, Address string
	At            time.Time // when it came in, in the zone to show it in
	Group         string    // what it was sent to
	Title         string
	// Answers is the title of the message that it answers, or with AnswersWords the first
	// words of one without a title.
	Answers      string
	AnswersWords bool
	Labels       []string
	Text         string
}

// Limits are how much of a message is shown; 0 is without a limit.
type Limits struct {
	Width        int // columns of a line of the head
	Lines, Chars int // of the text
	// Bare leaves out everything but where it came by, its sender and when: of a message
	// whose content is not told.
	Bare bool
}

// sign stands before the first line.
const sign = "\U0001F4EC"

// more ends what was cut.
const more = "…"

// indent stands before what goes on with the line above.
const indent = "  "

// Head are the lines before the text.
func Head(m Message, l Limits) (lines []string) {
	parts := []func(Message, Limits) []string{by, sender}
	if !l.Bare {
		parts = append(parts, group, title, answers, labels)
	}
	for _, part := range parts { // in this order
		lines = append(lines, part(m, l)...)
	}
	return lines
}

func by(m Message, _ Limits) []string {
	at := strings.Trim(line(m.Device)+":"+line(m.Extension), ":")
	if at != "" {
		at = " (" + at + ")"
	}
	return []string{sign + " Inbox" + at}
}

// sender names who wrote it, and below that the address, which is never cut, with the time.
func sender(m Message, l Limits) []string {
	address, when := line(m.Address), m.At.Format(textfmt.TimeLayout)
	name := line(m.Name)
	if rest, is := strings.CutPrefix(name, address); is && address != "" && (rest == "" || strings.ContainsAny(rest[:1], " :-")) {
		name = strings.TrimLeft(rest, " :-")
	}
	if name == "" {
		return []string{"From: " + address, indent + when}
	}
	from := Cut("From: "+name, l.Width)
	if both := indent + address + " · " + when; l.Width <= 0 || textfmt.DisplayWidth(both) <= l.Width {
		return []string{from, both}
	}
	return []string{from, indent + address, indent + when}
}

func group(m Message, l Limits) []string {
	if g := line(m.Group); g != "" {
		return []string{Cut("Group: "+g, l.Width)}
	}
	return nil
}

func title(m Message, l Limits) []string {
	if t := line(m.Title); t != "" {
		return []string{Cut("Title: "+t, l.Width)}
	}
	return nil
}

func answers(m Message, l Limits) []string {
	of := line(m.Answers)
	if of == "" {
		return nil
	}
	of = "Reply: " + of
	if !m.AnswersWords || l.Width <= 0 || textfmt.DisplayWidth(of) <= l.Width {
		return []string{Cut(of, l.Width)}
	}
	first, rest := split(of, l.Width)
	return []string{first, Cut(indent+rest, l.Width)}
}

func labels(m Message, l Limits) []string {
	var out []string
	for _, x := range m.Labels {
		if x = strings.Join(strings.Fields(plain(x)), "-"); x != "" {
			out = append(out, "#"+x)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return []string{Cut(strings.Join(out, " "), l.Width)}
}

// Whole is the message as text: its head, an empty line and what it says, cut to the
// limits, with rest(id) after a cut.
func Whole(m Message, l Limits, rest func(id string) string) string {
	lines := Head(m, l)
	if !l.Bare {
		text, whole := body(m.Text, l)
		lines = append(lines, "", text)
		if !whole {
			lines = append(lines, more+" "+rest(m.ID))
		}
	}
	return strings.Join(lines, "\n")
}

func body(s string, l Limits) (text string, whole bool) {
	text, whole = strings.TrimRight(plain(s), "\n "), true
	if lines := strings.Split(text, "\n"); l.Lines > 0 && len(lines) > l.Lines {
		text, whole = strings.Join(lines[:l.Lines], "\n"), false
	}
	if r := []rune(text); l.Chars > 0 && len(r) > l.Chars {
		text, whole = string(r[:l.Chars]), false
	}
	return strings.TrimRight(text, "\n "), whole
}

// plain is a text without what moves the reader's lines about: every kind of line break is
// one, a tab a few spaces, and control characters, those that turn the direction of the
// writing among them, are gone.
func plain(s string) string {
	s = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n", "\v", "\n", "\f", "\n", "\t", "    ").Replace(s)
	return strings.Map(func(r rune) rune {
		if r != '\n' && unicode.IsControl(r) || r >= '\u202a' && r <= '\u202e' || r >= '\u2066' && r <= '\u2069' {
			return -1
		}
		return r
	}, s)
}

// line is a text on one line.
func line(s string) string { return strings.Join(strings.Fields(plain(s)), " ") }

// Cut is s in width columns, 0 for any, a wide character counting two.
func Cut(s string, width int) string {
	if width <= 0 || textfmt.DisplayWidth(s) <= width {
		return s
	}
	first, _ := fill(s, width-textfmt.DisplayWidth(more))
	return strings.TrimRight(first, " ") + more
}

// split breaks s after a word within width columns, or within one that is longer.
func split(s string, width int) (first, rest string) {
	first, rest = fill(s, width)
	if i := strings.LastIndexByte(first, ' '); i > len(indent) && !strings.HasPrefix(rest, " ") && textfmt.DisplayWidth(first[i:]) < width/2 {
		first, rest = first[:i], first[i:]+rest
	}
	return strings.TrimRight(first, " "), strings.TrimLeft(rest, " ")
}

// fill is as much of s as goes into width columns, and the rest.
func fill(s string, width int) (first, rest string) {
	for i, r := range s {
		if width -= textfmt.DisplayWidth(string(r)); width < 0 {
			return s[:i], s[i:]
		}
	}
	return s, ""
}
