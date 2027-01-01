package setmenu

import (
	"fmt"
	"slices"

	"nestbox/internal/cli/menu"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
	"nestbox/internal/textfmt"
)

// A list whose order counts has a page of its own, where its items are opened, carried,
// added and taken out, and each item one with its fields. What an item is, and what a
// change makes of the list, the operation of the key's page says.

const itemHint = "↑↓ move · Enter change · Esc back"

// markFits is how wide a line below a row is shown whole in a window of 60 columns.
const markFits = 54

// listing is a list on its page.
type listing struct {
	p  *page
	it *item
	decl.ListShown
	note string // why the last thing was not done
}

// isList says that the setting is such a list.
func (it *item) isList() bool { return it.Form == string(settings.FormItems) }

// hostText is the host's list as it is changed in this menu; "" for a list that follows none.
func (it *item) hostText() string {
	switch h := it.parent; {
	case h == nil:
		return ""
	case h.edited:
		return h.text
	default:
		return h.Own
	}
}

// ask shows the list with do made of it. The refusal, or why nobody answered, is given
// back, and the list is as before then.
func (l *listing) ask(do *decl.ListDo) string {
	a := decl.ListAsk{Key: l.it.Key, Folder: l.it.folder, List: l.it.Own, Host: l.it.hostText(), Do: do}
	if l.it.edited {
		a.List = l.it.text
	}
	shown, err := l.p.host.List(l.it.Page, a)
	switch {
	case err != nil:
		return sentence(err.Error())
	case shown.Refused != "":
		return shown.Refused
	}
	l.ListShown = shown
	if do != nil {
		l.keep()
	}
	return ""
}

// keep has the setting hold the list as it is now.
func (l *listing) keep() {
	l.it.put(l.List, counted(len(l.Items)))
	l.it.says = nil
	if l.it.edited {
		l.it.says = l.Says
	}
}

// follows is what the row of a list without items of its own shows.
func (it *item) follows(value, from string) string {
	if it.parent != nil {
		return "host default"
	}
	return value
}

// listChange is what became of a list, which can hold as many items as before.
func (it *item) listChange(value, from string) string {
	before := it.Value
	if it.From != "" {
		before = it.follows(before, it.From)
	}
	if from != "" {
		value = it.follows(value, from)
	}
	if before == value {
		return value + ", changed"
	}
	return before + " → " + value
}

// listsSay is what the lists among the changes do, before they are saved; where there are
// several, each with whose it is.
func listsSay(changed []*item) (out []string) {
	n := 0
	for _, it := range changed {
		if it.isList() {
			n++
		}
	}
	for _, it := range changed {
		for _, s := range it.says {
			if n > 1 {
				who := it.folder
				if who == "" {
					who = "host default"
				}
				s = who + ": " + s
			}
			out = append(out, s)
		}
	}
	return out
}

func counted(n int) string {
	if n == 1 {
		return "1 item"
	}
	return fmt.Sprintf("%d items", n)
}

// back puts the list back to what it was.
func (l *listing) back(was listing, it item) { *l.it, l.ListShown = it, was.ListShown }

// list runs the page of a list.
func (p *page) list(it *item) {
	l := &listing{p: p, it: it}
	if why := l.ask(nil); why != "" {
		p.only(it, why, "")
		return
	}
	var at menu.Place
	for {
		o := menu.Order{Title: it.title(), About: l.About, Note: l.note, More: []menu.Entry{{Label: "Add"}}}
		l.note = ""
		for _, x := range l.Items {
			e := menu.Entry{Label: x.Name, Tail: x.Tail, Under: x.Marks}
			for _, m := range x.Marks { // one that a narrow window cuts stands whole below
				if textfmt.DisplayWidth(m) > markFits {
					e.Notes = append(e.Notes, m)
				}
			}
			e.Notes = append(e.Notes, x.Says...)
			o.Rows = append(o.Rows, e)
		}
		if it.parent != nil && l.List != "" {
			o.More = append(o.More, menu.Entry{Label: "Use the host default", Notes: []string{"This list is deleted; the host default is used here again."}})
		}
		did, ok := p.Order(o, &at)
		if !ok {
			return
		}
		n := len(l.Items)
		switch {
		case did.What == menu.Carried:
			l.note = l.ask(&decl.ListDo{What: decl.ListMove, Item: did.At, To: did.To})
		case did.What == menu.Taken:
			l.note = l.ask(&decl.ListDo{What: decl.ListDrop, Item: did.At})
		case did.At < n:
			l.open(did.At)
		case did.At == n:
			was, before := *l, *it
			if l.note = l.ask(&decl.ListDo{What: decl.ListAdd}); l.note != "" {
				continue
			}
			begun := l.List
			l.open(n)
			if l.List == begun { // nothing was said of the new one
				l.back(was, before)
			} else {
				at.Cur = n
			}
		default:
			it.put("", "")
			it.says = nil
			l.note = l.ask(nil)
			at = menu.Place{}
		}
		if p.Stopped() {
			return
		}
	}
}

// open runs the page of the item i.
func (l *listing) open(i int) {
	p, cur, at, note := l.p, 0, 0, ""
	for i < len(l.Items) {
		x := l.Items[i]
		out := textfmt.Page{Top: []textfmt.MenuLine{{Kind: textfmt.MenuTitle, Label: fmt.Sprintf("Item %d of %s", i+1, l.it.title())}, {}}, At: &at}
		if len(x.Marks) > 0 {
			for _, m := range x.Marks {
				out.Top = append(out.Top, menu.Line(textfmt.MenuNote, m))
			}
			out.Top = append(out.Top, textfmt.MenuLine{})
		}
		for j, r := range x.Rows {
			out.List = append(out.List, menu.Row(j == cur, r.Label, r.Value))
		}
		out.List = append(out.List, textfmt.MenuLine{}, menu.Row(cur == len(x.Rows), "Remove", ""))
		says := x.Says
		if cur < len(x.Rows) {
			says = slices.Concat(says, x.Rows[cur].Notes)
		}
		if note != "" {
			says = append([]string{note}, says...)
		}
		out.Foot = menu.NotesFoot(itemHint, says)
		p.Show(out)
		note = ""
		key := p.Key()
		switch key {
		case menu.Esc:
			return
		case menu.Enter, menu.Space:
			if cur == len(x.Rows) {
				if note = l.ask(&decl.ListDo{What: decl.ListDrop, Item: i}); note == "" {
					return
				}
				continue
			}
			note = l.field(i, x.Rows[cur])
			if p.Stopped() {
				return
			}
			cur = min(cur, len(l.Items[i].Rows))
			continue
		}
		cur, _ = menu.Move(key, cur, len(x.Rows)+1)
	}
}

// field has a field of the item i changed, the way its row asks for.
func (l *listing) field(i int, r decl.ListRow) (note string) {
	return l.p.Field(r, func(values ...string) string {
		return l.ask(&decl.ListDo{What: decl.ListSet, Item: i, Field: r.Field, Values: values})
	})
}
