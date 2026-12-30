package menu

import (
	"slices"
	"strconv"

	"nestbox/internal/textfmt"
)

const (
	orderHint = "↑↓ move · Enter open · Space move the row · x remove · Esc back"
	carryHint = "↑↓ move the row · Space put it here · Esc put it back"
)

// Entry is a row of a list in order: Tail ends its line and stays where that is too long,
// Under are lines below it, and Notes what is said while the cursor is on it.
type Entry struct {
	Label, Tail  string
	Under, Notes []string
}

// Order is a page with a list whose rows have an order that the user changes: a row is
// opened, carried up or down, or taken out. More are the rows below the list, each with
// what is said of it.
type Order struct {
	Title, About string
	Rows         []Entry
	More         []Entry
	Note         string // said once, as why the last thing was not done
}

// Place is where the user is on the page, kept from one showing of it to the next.
type Place struct{ Cur, at int }

// The things a user does on the page.
const (
	Opened  = "opened" // the row At, or behind the last one a row of More
	Carried = "carried"
	Taken   = "taken out"
)

// Did is what the user did with the row At; To is where it was carried.
type Did struct {
	What   string
	At, To int
}

// Order shows the page until the user does something with a row; false when they leave it.
// The list is the caller's to change.
func (m *Menu) Order(o Order, w *Place) (Did, bool) {
	rows, from := slices.Clone(o.Rows), -1 // from is where the row stood that is carried
	n := len(rows) + len(o.More)
	w.Cur = max(min(w.Cur, n-1), 0)
	for {
		p := textfmt.Page{Top: head(o.Title), At: &w.at}
		if o.About != "" {
			p.Top = append(p.Top, Line(textfmt.MenuAbout, o.About), textfmt.MenuLine{})
		}
		var notes []string
		for i, r := range rows {
			l := Row(i == w.Cur, strconv.Itoa(i+1)+"  "+r.Label, "")
			l.Tail = r.Tail
			p.List = append(p.List, l)
			for _, u := range r.Under {
				p.List = append(p.List, Line(textfmt.MenuUnder, u))
			}
			if i == w.Cur {
				notes = r.Notes
			}
		}
		if len(rows) > 0 && len(o.More) > 0 {
			p.List = append(p.List, textfmt.MenuLine{})
		}
		for i, r := range o.More {
			on := len(rows)+i == w.Cur
			p.List = append(p.List, Row(on, r.Label, ""))
			if on {
				notes = r.Notes
			}
		}
		hint := orderHint
		if from >= 0 {
			hint, notes = carryHint, []string{"Row " + strconv.Itoa(from+1) + " moves to place " + strconv.Itoa(w.Cur+1) + "."}
		} else if o.Note != "" {
			notes = append([]string{o.Note}, notes...)
		}
		p.Foot = NotesFoot(hint, notes)
		m.Show(p)
		o.Note = ""
		key := m.Key()
		if from >= 0 {
			switch key {
			case Space, Enter:
				if from == w.Cur {
					from = -1
					continue
				}
				return Did{Carried, from, w.Cur}, true
			case Esc:
				if m.stopped {
					return Did{}, false
				}
				rows, w.Cur, from = slices.Clone(o.Rows), from, -1
				continue
			}
			if to, ok := Move(key, w.Cur, len(rows)); ok {
				r := rows[w.Cur]
				rows = slices.Insert(slices.Delete(rows, w.Cur, w.Cur+1), to, r)
				w.Cur = to
			}
			continue
		}
		switch {
		case key == Esc:
			return Did{}, false
		case key == Enter, key == Space && w.Cur >= len(rows):
			if n > 0 {
				return Did{What: Opened, At: w.Cur}, true
			}
		case key == Space:
			if len(rows) > 1 {
				from = w.Cur
			}
		case key == "x" && w.Cur < len(rows):
			return Did{What: Taken, At: w.Cur}, true
		default:
			if n > 0 {
				w.Cur, _ = Move(key, w.Cur, n)
			}
		}
	}
}

// NotesFoot is the end of a page with what is said of the row the cursor is on, a line
// each, and the keys.
func NotesFoot(hint string, notes []string) []textfmt.MenuLine {
	out := []textfmt.MenuLine{{}}
	for _, t := range notes {
		out = append(out, Line(textfmt.MenuNote, t))
	}
	if len(notes) > 0 {
		out = append(out, textfmt.MenuLine{})
	}
	return append(out, Line(textfmt.MenuHint, hint))
}
