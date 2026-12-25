package console

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/decl"
)

// Answer prints a reply as the JSON of the command: the fields of its form
// under their names, all of the level asked for or those --fields names. A
// form the command line does not lay out is printed as the reply is but for
// what --fields leaves out, and so is an answer without one.
func (r *Run) Answer(c Command, data json.RawMessage) int {
	if c.JSON == nil {
		return r.PrintJSON(data)
	}
	f, m, err := formed(c, data)
	if err != nil {
		r.Errf("The reply could not be shown: %v.", err)
		return api.ExitError
	}
	if !f.Shaped && !r.Pick.Named() {
		return r.PrintJSON(data)
	}
	if _, ok := m["schema"]; !ok || f.Shaped {
		m["schema"], _ = json.Marshal(f.Schema)
	}
	if _, ok := m["host"]; !ok && f.Shaped {
		name := r.host
		if name == "" && r.Env.Host != nil {
			name = r.Env.Host()
		}
		m["host"], _ = json.Marshal(name)
	}
	return r.EmitJSON(layer{r.Pick, f.Shaped, c.Loose}.object(f.Fields, m, "", false, false))
}

// formed is the form of a command's answer, and the members of the value it
// describes.
func formed(c Command, data json.RawMessage) (f *decl.Form, m map[string]json.RawMessage, err error) {
	if f, err = c.Form(); err != nil {
		return nil, nil, err
	}
	m = map[string]json.RawMessage{}
	if len(data) > 0 {
		if err = json.Unmarshal(data, &m); err != nil {
			return nil, nil, err
		}
	}
	if c.Answer == nil {
		return f, m, nil
	}
	v, err := c.Answer(data)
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
	pick decl.Pick
	// shaped fills in what the reply leaves out and writes an empty text as
	// null; without it the values are the reply's.
	shaped bool
	// loose adds the members the form does not have, as they are, at
	// --verbose.
	loose bool
}

// object writes the members m of a reply's object, which is at the path
// before. whole says the object was named in --fields, or is in one that was;
// verbose that it is itself given only with --verbose.
func (l layer) object(fields []decl.FormField, m map[string]json.RawMessage, before string, whole, verbose bool) object {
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
	if len(notRead) > 0 {
		out = append(out, ordered{decl.NotRead, notRead})
	}
	if l.loose && l.pick.Verbose && !l.pick.Named() {
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if !known[k] {
				out = append(out, ordered{k, m[k]})
			}
		}
	}
	return out
}

// value is one field's value in the answer; read is false when the reply says
// that it could not be read.
func (l layer) value(x decl.FormField, raw json.RawMessage, path string, whole, verbose bool) (v any, read bool) {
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
	}
	return raw, true
}

// zeroTime is a time that was never set, as Go writes it.
const zeroTime = "0001-01-01T00:00:00Z"
