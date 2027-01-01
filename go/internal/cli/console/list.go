package console

import (
	"encoding/json"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/decl"
	"nestbox/internal/textfmt"
)

// Cut is the number of rows of a list that its default or its --limit
// allows, or -1 for all of them.
func (r *Run) Cut(l *decl.List) int {
	if r.Limit >= 0 && l.Limit > 0 {
		if r.Limit == 0 {
			return -1
		}
		return r.Limit
	}
	if l.Limit > 0 && !r.Plain {
		return l.Limit
	}
	return -1
}

// ShowList prints the reply of a command that declares a list: as the table,
// as the keys one per line (-q), or as JSON with the cut told in "truncated"
// and "total".
func (r *Run) ShowList(c Command, data json.RawMessage) int {
	l := c.List
	if r.JSON && c.JSON != nil {
		return r.listAnswer(c, data)
	}
	var obj map[string]json.RawMessage
	var raws []json.RawMessage
	var err error
	member, answer := l.Rows, fromAnswer(c)
	if answer { // the table is laid out from the public answer
		member = decl.Rows
		data, err = r.ForText(c, data)
	}
	switch {
	case err != nil:
	case member == "":
		err = json.Unmarshal(data, &raws)
	default:
		if err = json.Unmarshal(data, &obj); err == nil && len(obj[member]) > 0 {
			err = json.Unmarshal(obj[member], &raws)
		}
	}
	if err != nil {
		r.Errf("The reply could not be read: %v.", err)
		return api.ExitError
	}
	total, truncated := l.Count(obj, len(raws))
	if answer {
		_ = json.Unmarshal(obj["total"], &total)
		_ = json.Unmarshal(obj["truncated"], &truncated)
	}
	if n := r.Cut(l); n >= 0 && len(raws) > n {
		raws, truncated = raws[:n], true
	}
	rows := make([]map[string]json.RawMessage, len(raws))
	for i, raw := range raws {
		if err := json.Unmarshal(raw, &rows[i]); err != nil {
			r.Errf("The reply could not be read: %v.", err)
			return api.ExitError
		}
	}
	switch {
	case r.JSON:
		if code := r.listJSON(c, obj, rows, total, truncated); code != api.ExitOK {
			return code
		}
	case r.Quiet:
		r.listText().Keys(l, rows)
	default:
		r.listText().Show(l, obj, rows, r.Filtered)
	}
	if truncated {
		r.Note("... %d more (--limit 0 for all)", total-len(rows))
	}
	return api.ExitOK
}

// listText lays a list out for this run's reader.
func (r *Run) listText() textfmt.ListText {
	return textfmt.ListText{Out: r.Out, Zone: r.Zone, Now: r.Env.Clock.Now(), Home: r.Env.Layout.Home, Full: r.Verbose}
}

// listJSON prints a list's reply with the rows that are kept and, for a list
// that is cut by default, its "truncated" and "total".
func (r *Run) listJSON(c Command, obj map[string]json.RawMessage, rows []map[string]json.RawMessage, total int, truncated bool) int {
	l := c.List
	kept := make([]map[string]json.RawMessage, len(rows))
	for i, row := range rows {
		kept[i] = r.OnlyFields(row)
	}
	if l.Rows == "" {
		return r.EmitJSON(kept)
	}
	obj[l.Rows], _ = json.Marshal(kept)
	if l.Limit > 0 {
		obj["truncated"], _ = json.Marshal(truncated)
		obj["total"], _ = json.Marshal(total)
	}
	if _, ok := obj["schema"]; !ok {
		obj["schema"], _ = json.Marshal(Schema)
	}
	return r.EmitJSON(obj) // --fields chose in the rows
}

// listAnswer prints the documented answer of a list and, on standard error, how
// many rows it leaves out.
func (r *Run) listAnswer(c Command, data json.RawMessage) int {
	code := r.Answer(c, data)
	var cut struct {
		Truncated bool `json:"truncated"`
		Total     int  `json:"total"`
	}
	if json.Unmarshal(data, &cut) == nil && cut.Truncated && code == api.ExitOK {
		r.Note("... %d more (--limit 0 for all)", cut.Total-r.Cut(c.List))
	}
	return code
}

// OnlyFields keeps the members --fields names of a row whose form is not
// documented; with no --fields, all of them.
func (r *Run) OnlyFields(m map[string]json.RawMessage) map[string]json.RawMessage {
	if len(r.Fields) == 0 {
		return m
	}
	out := map[string]json.RawMessage{}
	for _, f := range r.Fields {
		if v, ok := m[f]; ok {
			out[f] = v
		}
	}
	return out
}

// KeyHead is the heading, in lower case, of the column -q prints.
func KeyHead(l *decl.List) string {
	key := l.Key
	if key == "" {
		key = l.Columns[0].Field
	}
	for _, c := range l.Columns {
		if c.Field == key {
			return strings.ToLower(c.Head)
		}
	}
	return strings.ToLower(key)
}
