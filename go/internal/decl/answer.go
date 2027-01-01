package decl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// CommandNamed is the command of a name among the declarations; false when
// none declares it.
func CommandNamed(decls []*Decl, name string) (c Command, ok bool) {
	for _, d := range decls {
		for _, c = range d.commands {
			if c.Name == name {
				return c, true
			}
		}
	}
	return c, false
}

// PublicForms are the commands whose answer the warden makes, by the operation
// that each asks for: those with a form that is laid out. The answer of a command
// that makes or answers a change is not among them: it is told only once the change
// was answered, by the command, in the same form.
func PublicForms(decls []*Decl) map[string]Command {
	out := map[string]Command{}
	for _, d := range decls {
		for _, c := range d.commands {
			if c.Op != "" && c.JSON != nil && c.Shaped() && !c.OfChange() {
				out[c.Op] = c
			}
		}
	}
	return out
}

// OfChange says whether the command makes a change or answers one.
func (c Command) OfChange() bool { return c.Kind == CommandChange || c.Kind == CommandConfirm }

// Public makes the command's public answer of a reply: at most limit rows of a
// list (0 for all), told in total and truncated, and the fields of its form
// that pick takes, under their names. It is the one place where an answer gets
// its form: whoever hands it on changes nothing.
func (c Command) Public(reply json.RawMessage, host string, pick Pick, limit int) (json.RawMessage, error) {
	if l := c.List; l != nil && l.Rows != "" {
		var err error
		if reply, err = l.cut(reply, limit); err != nil {
			return nil, err
		}
	}
	v, err := c.Lay(reply, host, pick)
	if err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

// Pick reads what --fields names and --verbose ask of the command's answer; a
// name it does not have is an error that lists those it has.
func (c Command) Pick(names []string, verbose bool) (Pick, error) {
	f, err := c.Form()
	if err != nil {
		return Pick{}, err
	}
	p, unknown := f.Choose(names, verbose)
	if unknown != "" {
		return Pick{}, fmt.Errorf("--fields: the answer has no %q; its fields are %s", unknown, strings.Join(f.Names(), ", "))
	}
	return p, nil
}

// cut leaves at most limit rows of a list's reply (0 for all) and says, for a
// list that is ever cut, how many there are and whether some were left out.
func (l *List) cut(reply json.RawMessage, limit int) (json.RawMessage, error) {
	obj := map[string]json.RawMessage{}
	if len(reply) > 0 && string(reply) != "null" {
		if err := json.Unmarshal(reply, &obj); err != nil {
			return nil, err
		}
	}
	var rows []json.RawMessage
	if raw := obj[l.Rows]; len(raw) > 0 {
		if err := json.Unmarshal(raw, &rows); err != nil {
			return nil, err
		}
	}
	total, cut := l.Count(obj, len(rows))
	if limit > 0 && len(rows) > limit {
		cut = true
		obj[l.Rows], _ = json.Marshal(rows[:limit])
	}
	if l.Limit > 0 {
		obj["total"], _ = json.Marshal(total)
		obj["truncated"], _ = json.Marshal(cut)
	}
	return json.Marshal(obj)
}

// Count is how many rows match of a list's reply that holds rows of them, and
// whether the operation left some out: one that cuts its own rows counts them.
func (l *List) Count(reply map[string]json.RawMessage, rows int) (total int, cut bool) {
	var t int
	if l.LimitArg && json.Unmarshal(reply["total"], &t) == nil && t > rows {
		return t, true
	}
	return rows, false
}

// Lay makes of a reply the answer the command's form describes: its fields
// under their names, those that pick takes, in the order of the form. An
// answer whose form is not laid out keeps its values as they are. host is the
// name of the host that answers, for a reply that does not give it.
func (c Command) Lay(reply json.RawMessage, host string, pick Pick) (any, error) {
	f, m, err := formed(c, reply, pick.Verbose)
	if err != nil {
		return nil, err
	}
	if _, ok := m["schema"]; !ok || f.Shaped {
		m["schema"], _ = json.Marshal(f.Schema)
	}
	if _, ok := m["host"]; !ok && f.Shaped {
		m["host"], _ = json.Marshal(host)
	}
	return layer{pick, f.Shaped, c.Loose}.object(f.Fields, m, "", false, false), nil
}

// formed is the form of a command's answer, and the members of the value it
// describes.
func formed(c Command, data json.RawMessage, verbose bool) (f *Form, m map[string]json.RawMessage, err error) {
	if f, err = c.Form(); err != nil {
		return nil, nil, err
	}
	m = map[string]json.RawMessage{}
	if len(data) > 0 && string(data) != "null" {
		if err = json.Unmarshal(data, &m); err != nil {
			return nil, nil, err
		}
	}
	if c.Answer == nil {
		return f, m, nil
	}
	v, err := c.Answer(data, verbose)
	if err != nil {
		return nil, nil, err
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil, nil, err
	}
	made := map[string]json.RawMessage{}
	if err = json.Unmarshal(b, &made); err != nil {
		return nil, nil, err
	}
	for _, x := range f.Fields { // such as the count of a list
		if _, ok := made[x.From]; !ok && len(m[x.From]) > 0 {
			made[x.From] = m[x.From]
		}
	}
	return f, made, nil
}

// ordered is one member of an object that keeps its order.
type ordered struct {
	name  string
	value any
}

// object is a JSON object whose members are written in their order.
type object []ordered

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(m.name)
		v, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		b.Write(k)
		b.WriteByte(':')
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// layer writes a reply as its form says.
type layer struct {
	pick Pick
	// shaped fills in what the reply leaves out and writes an empty text as
	// null; without it the values are the reply's.
	shaped bool
	// loose are the paths of the objects whose members that the form does not
	// have are added, as they are, at --verbose.
	loose []string
}

// object writes the members m of a reply's object, which is at the path
// before. whole says the object was named in --fields, or is in one that was;
// verbose that it is itself given only with --verbose.
func (l layer) object(fields []FormField, m map[string]json.RawMessage, before string, whole, verbose bool) object {
	out := object{}
	var notRead []string
	known := map[string]bool{}
	for _, x := range fields {
		known[x.From] = true
		given, all := l.pick.Has(x, before, whole, verbose)
		raw, there := m[x.From]
		if !given || !there && (!l.shaped || x.None == nil) {
			continue
		}
		path := x.Name
		if before != "" {
			path = before + "." + x.Name
		}
		v, read := l.value(x, raw, path, all, verbose || x.Verbose)
		if !read {
			notRead = append(notRead, x.Name)
		}
		out = append(out, ordered{x.Name, v})
	}
	if slices.Contains(l.loose, before) && l.pick.Verbose && !l.pick.Named() {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if !known[k] {
				out = append(out, ordered{k, m[k]})
			}
		}
	}
	out.unread(m[NotRead], notRead)
	return out
}

// unread puts into the not_read of an object the names of what could not be
// read: those the reply says, and those found while it was laid out. Only the
// fields the object holds are named, since a name of another says nothing to a
// reader.
func (o object) unread(said json.RawMessage, found []string) {
	at := slices.IndexFunc(o, func(m ordered) bool { return m.name == NotRead })
	if at < 0 {
		return
	}
	var names []string
	_ = json.Unmarshal(said, &names)
	all := []string{}
	for _, name := range append(names, found...) {
		if !slices.Contains(all, name) && slices.ContainsFunc(o, func(m ordered) bool { return m.name == name }) {
			all = append(all, name)
		}
	}
	o[at].value = all
}

// value is one field's value in the answer; read is false when the reply says
// that it could not be read.
func (l layer) value(x FormField, raw json.RawMessage, path string, whole, verbose bool) (v any, read bool) {
	if len(raw) == 0 || string(raw) == "null" {
		if l.shaped && !strings.HasSuffix(x.Kind, " or null") {
			return x.None, true
		}
		return json.RawMessage("null"), true
	}
	if x.List {
		var rows []map[string]json.RawMessage
		if json.Unmarshal(raw, &rows) != nil {
			return raw, true
		}
		out := make([]object, len(rows))
		for i, m := range rows {
			out[i] = l.object(x.Fields, m, path, whole, verbose)
		}
		return out, true
	}
	if len(x.Fields) > 0 {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return raw, true
		}
		return l.object(x.Fields, m, path, whole, verbose), true
	}
	var s string
	if !l.shaped || strings.HasPrefix(x.Kind, "any") || json.Unmarshal(raw, &s) != nil {
		return raw, true
	}
	if w, ok := x.Words[s]; ok {
		s = w
		if raw, _ = json.Marshal(w); strings.HasPrefix(x.Kind, "true or false") {
			raw = json.RawMessage(w)
		}
	}
	switch {
	case s == "", s == zeroTime && strings.HasPrefix(x.Kind, "time"):
		return nil, true
	case x.Unread != "" && s == x.Unread:
		return nil, false
	case x.Unsure != "" && s == x.Unsure:
		return raw, false
	}
	return raw, true
}

// zeroTime is a time that was never set, as Go writes it.
const zeroTime = "0001-01-01T00:00:00Z"
