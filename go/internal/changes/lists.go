package changes

import (
	"encoding/json"
	"slices"
	"strings"

	"nestbox/internal/changes/stored"
	"nestbox/internal/changes/values"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
	"nestbox/internal/decl"
	"nestbox/internal/settings"
)

// A list in which the order counts, as what comes into the sessions, belongs to another
// module, which says where an item goes and what a change of it is in words.

// inSession says that a session asks, and not a person at a terminal or nestbox itself.
func inSession(c change.Caller) bool { return c.Class == decl.ToolProcess }

// listChange is what a change makes of the target's list, for the module that owns it; nil
// for any other setting.
func (m *Module) listChange(t target, next *settings.Set) *change.ListChange {
	cur := m.c.Settings()
	if !core.ListsOf(m.c).Owns(t.key.Name()) {
		return nil
	}
	return &change.ListChange{Key: t.key.Name(), Folder: t.of(), Was: values.Text(t.key, cur, t.folder), Now: values.Text(t.key, next, t.folder),
		Leaves: follows(t, cur) != "" && follows(t, next) == ""}
}

// ofSession has the targets that are such lists count as the asking session's alone: what
// one session asks for never takes the place of what somebody else did.
func ofSession(targets []confirm.Target, own []confirm.Target, by change.Caller) {
	for i, t := range targets {
		if t.Item = ""; slices.Contains(own, t) {
			targets[i].By = by.Session
		}
	}
}

// placed is the list of a part that names items by the places that its module gives them.
func (m *Module) placed(t target, p change.Placing, set *settings.Set) (string, error) {
	l := core.ListsOf(m.c)
	if !l.Owns(t.key.Name()) {
		return "", stored.Usage(t.key.Name() + " is no list whose items have places of their own.")
	}
	return l.Place(values.Text(t.key, set, t.folder), p)
}

// placeEdit makes the change of the list that each text has, as itemsEdit does.
func (m *Module) placeEdit(p change.Placing, t target, text string) func([]byte) ([]byte, error) {
	return func(src []byte) ([]byte, error) {
		set, _ := m.copies.Read(m.copies.With(t.file, src))
		if set == nil || t.folder != "" && !set.HasFolder(t.folder) || values.Text(t.key, set, t.folder) == values.Text(t.key, m.c.Settings(), t.folder) {
			return t.edit(text)(src)
		}
		own, err := m.placed(t, p, set)
		if change.ReasonOf(err) != "" { // a hand edit changed an item that goes
			p.Undo = true
			own, err = m.placed(t, p, set)
		}
		if err != nil {
			return nil, err
		}
		return t.edit(own)(src)
	}
}

// placedAlready has a try find a removal done that an earlier one wrote and could not
// record: the list is as that one was to leave it.
func (m *Module) placedAlready(args *stored.Many, was stored.ManyDetails, again bool) {
	for i, c := range args.Changes {
		if c.Place == nil || len(c.Place.In) > 0 {
			continue
		}
		done := again
		if t, err := m.resolve(c.Setting()); err == nil {
			own, ok := t.key.(settings.Placed)
			done = done || slices.ContainsFunc(was.Keys, func(k stored.KeyChange) bool {
				return ok && k.Name == t.key.Name() && k.Folder == t.folder && own.Own(m.c.Settings(), t.folder) == k.New
			})
		}
		p := *c.Place
		p.Undo = p.Undo || done
		args.Changes[i].Place = &p
	}
}

// placeBack undoes what a change made of such a list where the list may have become another
// one since: what it put in goes, what it took out comes back, and all else stays, an edit by
// hand that is not taken up yet too. false for any other setting.
func (m *Module) placeBack(did stored.Many, d stored.ManyDetails, k stored.KeyChange) (stored.Part, bool) {
	l := core.ListsOf(m.c)
	i := slices.IndexFunc(did.Changes, func(p stored.Part) bool {
		t, err := m.resolve(p.Setting())
		return p.Place != nil && err == nil && t.key.Name() == k.Name && t.folder == k.Folder
	})
	if i < 0 || !l.Owns(k.Name) {
		return stored.Part{}, false
	}
	part := did.Changes[i]
	t, _ := m.resolve(part.Setting())
	at := slices.IndexFunc(d.Lists, func(c change.ListChange) bool { return c.Key == k.Name && c.Folder == t.of() })
	own, ok := t.key.(settings.Placed)
	if at < 0 || !ok {
		return stored.Part{}, false
	}
	back := l.Undo(d.Lists[at])
	if d.Lists[at].Leaves && own.Own(m.c.Settings(), t.folder) == k.New { // the list was made by it, and goes with it
		out := stored.Part{Key: part.Key, Folder: part.Folder, Remove: true}
		if len(back.In) == 0 {
			out.Undoes = &stored.Undoes{Left: k.New, Drop: back.Out} // but for an edit by hand
		}
		return out, true
	}
	if left, err := m.placed(t, back, m.c.Settings()); err == nil && d.Lists[at].Leaves && len(emptied(left)) == 0 {
		return stored.Part{Key: part.Key, Folder: part.Folder, Remove: true}, true
	}
	return stored.Part{Key: part.Key, Folder: part.Folder, Place: &back}, true
}

func emptied(list string) []string { items, _ := values.Items(list); return items }

// listsText is the text of a change that a session asks for, where it changes such lists: in
// their module's words, alone or below the other settings; false where that has none.
func (m *Module) listsText(p *many) (sentence string, lines []string, short, ok bool) {
	asked := core.ListsOf(m.c).Asked(p.Lists)
	if len(asked) == 0 {
		return "", nil, false, false
	}
	var left []string
	for _, n := range p.notes {
		if strings.HasPrefix(n, leftOutText) {
			left = append(left, n)
		}
	}
	if len(p.Lists) == len(p.Rows) {
		return asked[0], append(asked[1:], left...), true, true
	}
	for _, r := range p.Rows {
		if !slices.ContainsFunc(p.Lists, func(l change.ListChange) bool { return l.Key == r.Key && l.Folder == r.Folder }) {
			lines = append(lines, r.Text())
		}
	}
	return p.summary(), append(append(lines, asked...), p.notes...), false, true
}

const leftOutText = "Left out, as nothing changes: "

// listsOutcome is what is true once a session's change of such lists alone was made, by
// their module, and what the others say of it.
func (m *Module) listsOutcome(lists []change.ListChange) string {
	out := core.ListsOf(m.c).Done(lists)
	for _, l := range lists {
		folder := l.Folder
		if folder == core.EntryFolder {
			folder = ""
		}
		if s := core.OthersSay(m.c, l.Key, folder); s != "" && !slices.Contains(out, s) {
			out = append(out, s)
		}
	}
	return strings.Join(slices.DeleteFunc(out, func(s string) bool { return s == "" }), "\n")
}

// listsMore is what there is to know of a session's change of such lists beside its text:
// what is true now once it is applied, else what it is to do to them.
func (m *Module) listsMore(r confirm.Record) string {
	lists := listsIn(r)
	switch {
	case r.AskedSession == "" || len(lists) == 0:
		return ""
	case r.State == confirm.Applied:
		return m.listsOutcome(lists)
	}
	return strings.Join(core.ListsOf(m.c).More(lists), "\n")
}

// listsIn are the lists that a recorded change changes, where it changes nothing else.
func listsIn(r confirm.Record) []change.ListChange {
	if r.Kind == KindSetting {
		var d stored.SettingDetails
		if json.Unmarshal([]byte(r.Details), &d) == nil && d.List != nil {
			return []change.ListChange{*d.List}
		}
		return nil
	}
	var d stored.ManyDetails
	if json.Unmarshal([]byte(r.Details), &d) != nil || len(d.Lists) != len(d.Rows) {
		return nil
	}
	return d.Lists
}
