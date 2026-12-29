// Package menu has a person at a terminal choose and type in a menu drawn in
// place: it reads the keys pressed and shows the screens every menu of the
// command line is made of.
package menu

import (
	"bufio"
	"io"
	"slices"
	"strings"

	"nestbox/internal/textfmt"
)

// The keys with a name; every other key is the character typed.
const (
	Up       = "up"
	Down     = "down"
	PageUp   = "page up"
	PageDown = "page down"
	Home     = "home"
	End      = "end"
	Enter    = "enter"
	Esc      = "esc"
	Back     = "back"
	Space    = " "
)

const (
	pickHint = "↑↓ move · Enter choose · Esc back"
	tickHint = "↑↓ move · Space tick · Enter done · Esc back"
)

// page is how many rows PageUp and PageDown move.
const page = 10

// Menu is a menu being shown.
type Menu struct {
	screen  *textfmt.Screen
	keys    *bufio.Reader
	stopped bool // Ctrl-C or the end of the keys
}

// New is a menu that reads the keys pressed, one at a time, and draws on
// screen.
func New(keys io.Reader, screen *textfmt.Screen) *Menu {
	return &Menu{screen: screen, keys: bufio.NewReader(keys)}
}

// Show draws a page in place of the one before; Close takes the menu away.
func (m *Menu) Show(p textfmt.Page) { m.screen.Show(p) }
func (m *Menu) Close()              { m.screen.Close() }

// Stopped says the user pressed Ctrl-C or the keys ended.
func (m *Menu) Stopped() bool { return m.stopped }

// Key is the next key pressed: a name above or the character typed; ""
// for a key that does nothing. At Ctrl-C or the end of the keys the menu
// stops, and every key after is Esc.
func (m *Menu) Key() string {
	if m.stopped {
		return Esc
	}
	r, _, err := m.keys.ReadRune()
	if err != nil || r == 0x03 || r == 0x04 {
		m.stopped = true
		return Esc
	}
	switch r {
	case '\r', '\n':
		return Enter
	case '\t':
		return Down
	case 0x7f, 0x08:
		return Back
	case 0x1b:
		if m.keys.Buffered() == 0 {
			return Esc
		}
		return m.sequence()
	}
	if r < 0x20 {
		return ""
	}
	return string(r)
}

// sequence reads the rest of a key sent as an escape sequence.
func (m *Menu) sequence() string {
	b, err := m.keys.ReadByte()
	if err != nil || b != '[' && b != 'O' {
		return ""
	}
	digits := ""
	for {
		c, err := m.keys.ReadByte()
		switch {
		case err != nil:
			return ""
		case c == '~':
			return map[string]string{"1": Home, "4": End, "5": PageUp, "6": PageDown, "7": Home, "8": End}[digits]
		case c >= 0x40 && c <= 0x7e:
			return map[byte]string{'A': Up, 'B': Down, 'H': Home, 'F': End}[c]
		}
		digits += string(rune(c))
	}
}

// Move is where a key takes the cursor among n rows; false for a key that
// does not move it. One row further than an end is the other end.
func Move(key string, cur, n int) (int, bool) {
	switch key {
	case Up:
		return (cur + n - 1) % n, true
	case Down:
		return (cur + 1) % n, true
	case PageUp:
		return max(cur-page, 0), true
	case PageDown:
		return min(cur+page, n-1), true
	case Home:
		return 0, true
	case End:
		return n - 1, true
	}
	return cur, false
}

// Row is a row that can be chosen, with its value.
func Row(on bool, label, value string) textfmt.MenuLine {
	return textfmt.MenuLine{Kind: textfmt.MenuRow, On: on, Label: label, Value: value}
}

// Line is a line of another kind.
func Line(kind textfmt.LineKind, text string) textfmt.MenuLine {
	return textfmt.MenuLine{Kind: kind, Label: text}
}

// Foot is the end of a page: each text that is not empty or keeps its lines, under a blank line,
// then the keys.
func Foot(hint string, texts ...textfmt.MenuLine) []textfmt.MenuLine {
	var out []textfmt.MenuLine
	for _, t := range texts {
		if t.Label != "" || t.Least > 0 {
			out = append(out, textfmt.MenuLine{}, t)
		}
	}
	return append(out, textfmt.MenuLine{}, Line(textfmt.MenuHint, hint))
}

func head(title string) []textfmt.MenuLine {
	return []textfmt.MenuLine{Line(textfmt.MenuTitle, title), {}}
}

// Pick has one of items chosen, starting on cur, with a text about them;
// false when the user goes back.
func (m *Menu) Pick(title, about string, items []string, cur int) (int, bool) {
	return m.PickEach(title, func(int) string { return about }, items, cur)
}

// PickEach is Pick with a text about the item that the cursor is on.
func (m *Menu) PickEach(title string, about func(i int) string, items []string, cur int) (int, bool) {
	at := 0
	for {
		p := textfmt.Page{Top: head(title), Foot: Foot(pickHint, Line(textfmt.MenuAbout, about(cur))), At: &at}
		for i, t := range items {
			p.List = append(p.List, Row(i == cur, t, ""))
		}
		m.Show(p)
		key := m.Key()
		switch key {
		case Enter, Space:
			return cur, true
		case Esc:
			return 0, false
		}
		cur, _ = Move(key, cur, len(items))
	}
}

// Ticking is a page on which some of Names are ticked.
type Ticking struct {
	Title, About string
	Names        []string
	Ticked       []int
	// Least, when not "", is said when none is ticked, which is then not taken.
	Least string
	// Other, when not "", is a row below the names that has a further one typed: Type
	// gives it, false when the user goes back. It comes ticked.
	Other string
	Type  func() (name string, ok bool)
}

// Tick has some of names ticked; false when the user goes back. least, when
// not "", is said when none is ticked, which is then not taken.
func (m *Menu) Tick(title, about string, names, ticked []string, least string) ([]string, bool) {
	t := Ticking{Title: title, About: about, Names: names, Least: least}
	for i, n := range names {
		if slices.Contains(ticked, n) {
			t.Ticked = append(t.Ticked, i)
		}
	}
	on, all, ok := m.TickOf(t)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(on))
	for _, i := range on {
		out = append(out, all[i])
	}
	return out, true
}

// TickOf gives the indexes of those ticked among all, which are the names and behind them
// what was typed; false when the user goes back.
func (m *Menu) TickOf(t Ticking) (ticked []int, all []string, ok bool) {
	on := map[int]bool{}
	for _, i := range t.Ticked {
		on[i] = true
	}
	all = slices.Clone(t.Names)
	cur, at, note := 0, 0, ""
	for {
		p := textfmt.Page{Top: head(t.Title), At: &at,
			Foot: Foot(tickHint, Line(textfmt.MenuNote, note), Line(textfmt.MenuAbout, t.About))}
		for i, f := range all {
			box := "[ ] "
			if on[i] {
				box = "[x] "
			}
			p.List = append(p.List, Row(i == cur, box+f, ""))
		}
		rows := len(all)
		if t.Other != "" {
			p.List = append(p.List, Row(cur == rows, t.Other, ""))
			rows++
		}
		m.Show(p)
		note = ""
		key := m.Key()
		switch {
		case key == Esc:
			return nil, nil, false
		case cur == len(all) && (key == Space || key == Enter):
			name, typed := t.Type()
			if m.stopped {
				return nil, nil, false
			}
			if !typed {
				continue
			}
			if cur = slices.Index(all, name); cur < 0 {
				all, cur = append(all, name), len(all)
			}
			on[cur] = true
			continue
		case key == Space:
			on[cur] = !on[cur]
		case key == Enter:
			for i := range all {
				if on[i] {
					ticked = append(ticked, i)
				}
			}
			if len(ticked) > 0 || t.Least == "" {
				return ticked, all, true
			}
			note = t.Least
		}
		cur, _ = Move(key, cur, rows)
	}
}

// Typing is a value to be typed.
type Typing struct {
	Title, About, Note, Hint string
	Text                     string // what is there to begin with
	Secret                   bool   // shown as dots
	// Check says what is wrong with a text, "" when it is taken.
	Check func(string) string
}

// Type has a value typed until it is taken, without the spaces around it;
// false when the user goes back.
func (m *Menu) Type(t Typing) (string, bool) {
	text, wrong := t.Text, ""
	for {
		shown := text
		if t.Secret {
			shown = strings.Repeat("•", len([]rune(text)))
		}
		m.Show(textfmt.Page{Top: head(t.Title), List: []textfmt.MenuLine{{Kind: textfmt.MenuInput, On: true, Label: shown}},
			Foot: Foot(t.Hint, Line(textfmt.MenuNote, wrong), Line(textfmt.MenuNote, t.Note), Line(textfmt.MenuAbout, t.About))})
		wrong = ""
		switch key := m.Key(); key {
		case Esc:
			return "", false
		case Back:
			if r := []rune(text); len(r) > 0 {
				text = string(r[:len(r)-1])
			}
		case Enter:
			typed := strings.TrimSpace(text)
			if t.Check != nil {
				wrong = t.Check(typed)
			}
			if wrong == "" {
				return typed, true
			}
		case Up, Down, PageUp, PageDown, Home, End, "":
		default:
			text += key
		}
	}
}
