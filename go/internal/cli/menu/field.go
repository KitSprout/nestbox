package menu

import (
	"slices"

	"nestbox/internal/decl"
)

const typeHint = "type · Enter done · Esc back"

// Field has the value of a row changed the way the row asks for: picked from its choices,
// ticked, or typed. set takes the values as the row gives them back and says why they do
// not fit, "" when they do; what is typed is asked for again then, and for any other the
// reason is given back.
func (m *Menu) Field(r decl.ListRow, set func(values ...string) string) (note string) {
	switch {
	case len(r.Choices) == 0:
		if r.Typed != nil {
			m.typed(*r.Typed, func(text string) string { return set(text) })
		}
		return ""
	case r.Many:
		return m.ticked(r, set)
	}
	labels := make([]string, len(r.Choices))
	cur := 0
	for j, c := range r.Choices {
		labels[j] = c.Label
		if slices.Contains(r.Chosen, c.Value) {
			cur = j
		}
	}
	about := func(j int) string {
		if a := r.Choices[j].About; a != "" {
			return a
		}
		return r.About
	}
	j, ok := m.PickEach(r.Label, about, labels, cur)
	if !ok {
		return ""
	}
	c := r.Choices[j]
	if c.Typed != nil {
		m.typed(*c.Typed, func(text string) string { return set(c.Value, text) })
		return ""
	}
	if slices.Contains(r.Chosen, c.Value) {
		return ""
	}
	return set(c.Value)
}

// ticked has the choices of a row ticked.
func (m *Menu) ticked(r decl.ListRow, set func(...string) string) string {
	t := Ticking{Title: r.Label, About: r.About}
	var values []string
	for j, c := range r.Choices {
		t.Names, values = append(t.Names, c.Label), append(values, c.Value)
		if slices.Contains(r.Chosen, c.Value) {
			t.Ticked = append(t.Ticked, j)
		}
	}
	if r.Typed != nil {
		t.Other = r.Typed.Label
		t.Type = func() (string, bool) {
			return m.Type(Typing{Title: r.Typed.Label, About: r.Typed.About, Hint: typeHint, Check: needed})
		}
	}
	on, all, ok := m.TickOf(t)
	if !ok {
		return ""
	}
	out := make([]string, 0, len(on))
	for _, j := range on {
		v := all[j]
		if j < len(values) {
			v = values[j]
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	if slices.Equal(slices.Sorted(slices.Values(out)), slices.Sorted(slices.Values(r.Chosen))) {
		return ""
	}
	return set(out...)
}

func needed(text string) string {
	if text == "" {
		return "It needs a value."
	}
	return ""
}

// typed has a text typed until take has nothing against it.
func (m *Menu) typed(t decl.ListTyped, take func(string) string) {
	hint := typeHint
	if t.Empty != "" {
		hint = "type · Enter done, empty: " + t.Empty + " · Esc back"
	}
	m.Type(Typing{Title: t.Label, About: t.About, Text: t.Text, Hint: hint, Check: func(text string) string {
		if text == t.Text && text != "" {
			return ""
		}
		if t.Empty == "" && text == "" {
			return needed(text)
		}
		return take(text)
	}})
}
