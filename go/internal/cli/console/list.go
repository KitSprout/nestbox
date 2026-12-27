package console

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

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
	if l.Rows == "" {
		err = json.Unmarshal(data, &raws)
	} else if err = json.Unmarshal(data, &obj); err == nil && len(obj[l.Rows]) > 0 {
		err = json.Unmarshal(obj[l.Rows], &raws)
	}
	if err != nil {
		r.Errf("The reply could not be read: %v.", err)
		return api.ExitError
	}
	total, truncated := l.Count(obj, len(raws))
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
		key := l.Key
		if key == "" {
			key = l.Columns[0].Field
		}
		for _, row := range rows {
			col := decl.Column{}
			for _, c := range l.Columns {
				if c.Field == key {
					col = c
				}
			}
			r.Out.Verbatim(r.cell(row[key], col))
		}
	case len(rows) == 0 && emptyBecause(l, obj) != "":
		r.Out.Notice(emptyBecause(l, obj))
	case len(rows) == 0 && r.Filtered && l.EmptyFiltered != "":
		r.Out.Notice(l.EmptyFiltered)
	case len(rows) == 0 && l.Empty != "":
		r.Out.Notice(l.Empty)
	default:
		r.table(l, rows)
		if row := footerRow(l, rows); l.Footer != "" && row != nil {
			key := l.Key
			if key == "" {
				key = l.Columns[0].Field
			}
			r.Out.Hint(strings.ReplaceAll(l.Footer, "<id>", r.cell(row[key], decl.Column{})))
		}
	}
	if truncated {
		r.Note("... %d more (--limit 0 for all)", total-len(rows))
	}
	return api.ExitOK
}

// table prints the rows as the list's table: the columns that are shown,
// the key columns never cut, the short free text cut first and a sentence
// written under its row in a window too narrow for it.
func (r *Run) table(l *decl.List, rows []map[string]json.RawMessage) {
	cols := l.Columns
	header := make([]string, len(cols))
	var texts, sentences []int
	for i, col := range cols {
		header[i] = col.Head
		switch {
		case col.Sentence:
			sentences = append(sentences, i)
		case col.Text:
			texts = append(texts, i)
		}
	}
	body := make([][]string, len(rows))
	for i, row := range rows {
		for _, col := range cols {
			body[i] = append(body[i], r.noted(row, col))
		}
	}
	var whole []int
	for i, col := range cols {
		if col.Time || col.Count || col.After != "" {
			whole = append(whole, i)
		}
	}
	r.Out.GridSentences(header, body, keyColumns(&decl.List{Key: l.Key, Columns: cols}), texts, whole, sentences)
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
		Truncated bool              `json:"truncated"`
		Total     int               `json:"total"`
		Rows      []json.RawMessage `json:"rows"`
	}
	if json.Unmarshal(data, &cut) == nil && cut.Truncated && code == api.ExitOK {
		r.Note("... %d more (--limit 0 for all)", cut.Total-len(cut.Rows))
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

// member is the value a column names in a row; a name with dots reaches into
// an object member (context.percent), and a value that is not there is null.
func member(row map[string]json.RawMessage, field string) json.RawMessage {
	head, rest, nested := strings.Cut(field, ".")
	v := row[head]
	if !nested || len(v) == 0 {
		return v
	}
	var inner map[string]json.RawMessage
	if json.Unmarshal(v, &inner) != nil {
		return nil
	}
	return member(inner, rest)
}

// noted is the cell of a column with the member its Note names written
// after it, when that member has a value.
func (r *Run) noted(row map[string]json.RawMessage, col decl.Column) string {
	v := r.cell(member(row, col.Field), col)
	if col.Left && col.From != "" {
		v = leftFrom(member(row, col.Field), member(row, col.From), col.Past)
	}
	if col.Repeats != "" && v != "" && strings.HasSuffix(r.cell(member(row, col.Repeats), decl.Column{}), "/"+v) {
		v = ""
	}
	if v == "" && col.Else != "" {
		v = r.cell(member(row, col.Else), col)
	}
	if v != "" && col.Suffix != "" {
		v += col.Suffix
	}
	if col.Share != "" && v != "" {
		if sh := r.cell(member(row, col.Share), decl.Column{}); sh != "" {
			v += " (" + sh + "%)"
		}
	}
	if v != "" && col.After != "" {
		if at := r.cell(member(row, col.After), decl.Column{Time: true}); at != "" {
			v += " " + at
		}
	}
	if col.Note == "" {
		return v
	}
	n := r.cell(member(row, col.Note), decl.Column{})
	if n != "" && !strings.HasSuffix(n, ".") {
		n += "."
	}
	switch {
	case n == "":
		return v
	case v == "":
		return col.NoteLabel + ": " + n
	}
	return v + " " + col.NoteLabel + ": " + n
}

// cell is the text of one value of a row; a time carries its year, a number
// of seconds is a duration, a list is its items one after the other and an
// object its members.
func (r *Run) cell(raw json.RawMessage, col decl.Column) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	if col.Prefix != "" {
		prefix := col.Prefix
		col.Prefix = ""
		return prefix + r.cell(raw, col)
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		if w, ok := col.Words[s]; ok {
			return w
		}
		if col.Setting {
			if s == "unset" {
				return ""
			}
			if text, err := strconv.Unquote(s); err == nil {
				return text
			}
		}
		if col.Time {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return textfmt.Time(t, r.Zone)
			}
		}
		if col.Left {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return leftUntil(t.Sub(r.Env.Clock.Now()), col.Past)
			}
		}
		if col.Path {
			return textfmt.HomePath(s, r.Env.Layout.Home)
		}
		return s
	}
	if col.Count {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return textfmt.Count(n)
		}
	}
	if col.Bytes {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return textfmt.Size(n)
		}
	}
	if col.Seconds {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return textfmt.Measured(time.Duration(n) * time.Second)
		}
	}
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) == nil && col.WordList {
		words := make([]string, 0, len(items))
		for _, it := range items {
			var w string
			if json.Unmarshal(it, &w) != nil {
				return strconv.Itoa(len(items)) + map[bool]string{true: " item", false: " items"}[len(items) == 1]
			}
			words = append(words, w)
		}
		return strings.Join(words, ",")
	}
	if json.Unmarshal(raw, &items) == nil {
		parts := make([]string, len(items))
		for i, it := range items {
			parts[i] = r.cell(it, decl.Column{})
		}
		return strings.Join(parts, ", ")
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		keys := make([]string, 0, len(obj))
		for k := range obj {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, len(keys))
		for i, k := range keys {
			parts[i] = k + "=" + r.cell(obj[k], decl.Column{})
		}
		return "{" + strings.Join(parts, " ") + "}"
	}
	return string(raw)
}

// leftUntil is a time left in its largest whole unit, or past once none is.
func leftUntil(d time.Duration, past string) string {
	switch {
	case d < time.Second:
		return past
	case d < time.Minute:
		return fmt.Sprintf("%ds", d/time.Second)
	case d < time.Hour:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return fmt.Sprintf("%dh", d/time.Hour)
}

// leftFrom is the time left until a time as of another, both members of a
// row; empty when either is not a time.
func leftFrom(until, from json.RawMessage, past string) string {
	var u, f string
	if json.Unmarshal(until, &u) != nil || json.Unmarshal(from, &f) != nil {
		return ""
	}
	tu, err1 := time.Parse(time.RFC3339Nano, u)
	tf, err2 := time.Parse(time.RFC3339Nano, f)
	if err1 != nil || err2 != nil {
		return ""
	}
	return leftUntil(tu.Sub(tf), past)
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

// footerRow is the first row the line under a table is printed for: the
// first row, or when the list says when, the first that holds the members it
// names; nil prints no line.
func footerRow(l *decl.List, rows []map[string]json.RawMessage) map[string]json.RawMessage {
	if len(l.FooterWhen) == 0 {
		if len(rows) > 0 {
			return rows[0]
		}
		return nil
	}
	for _, row := range rows {
		match := true
		for k, v := range l.FooterWhen {
			var s string
			if json.Unmarshal(row[k], &s) != nil || s != v {
				match = false
			}
		}
		if match {
			return row
		}
	}
	return nil
}

// keyColumns are the indexes of the columns a narrow window never cuts: the
// first, which names the row, the list's key, which a later command takes,
// every column declared as a key (one holding addresses, ids or short names
// under another heading) and every column headed as an id, an address, a
// short name or a key.
func keyColumns(l *decl.List) []int {
	keys := []int{0}
	for i, c := range l.Columns {
		taken := c.Key || slices.Contains([]string{"ID", "ADDRESS", "NAME", "FOLDER", "KEY"}, c.Head)
		if (taken || l.Key != "" && c.Field == l.Key) && i != 0 {
			keys = append(keys, i)
		}
	}
	return keys
}

// emptyBecause is the line of the first of the list's reasons for being
// empty that the reply holds, "" for none.
func emptyBecause(l *decl.List, obj map[string]json.RawMessage) string {
	for _, e := range l.EmptyBecause {
		path := strings.Split(e.Member, ".")
		cur := obj
		var v json.RawMessage
		for i, p := range path {
			v = cur[p]
			if i < len(path)-1 && json.Unmarshal(v, &cur) != nil {
				v = nil
				break
			}
		}
		if strings.TrimSpace(string(v)) == e.Value {
			return e.Line
		}
	}
	return ""
}
