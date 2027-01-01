package textfmt

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/decl"
)

// ListText lays out a list's answer as its command declares it: the one text
// that a terminal and a session's tool are given.
type ListText struct {
	Out  *Out
	Zone *time.Location
	Now  time.Time
	Home string // the home folder, written as ~
	Full bool   // the list's full text, with all its columns
}

// Show writes the answer's table and what belongs under it, or the line that says
// why there is none, and how many rows of another account are left out. obj is the
// answer, rows its rows; filtered says that a filter was given.
func (r ListText) Show(l *decl.List, obj map[string]json.RawMessage, rows []map[string]json.RawMessage, filtered bool) {
	r.shown(l, obj, rows, filtered)
	if line := unshown(l, obj); line != "" {
		if len(rows) > 0 {
			r.Out.Blank()
		}
		r.Out.Line(0, 2, line)
	}
}

// unshown is the line on the rows that are left out since they are of another account
// than the one in use; "" where there is none.
func unshown(l *decl.List, obj map[string]json.RawMessage) string {
	var n int
	if l.Unshown == "" || json.Unmarshal(obj[decl.OfOtherAccounts], &n) != nil || n < 1 {
		return ""
	}
	if n == 1 {
		return fmt.Sprintf("1 %s of another account is not shown.", strings.TrimSuffix(l.Unshown, "s"))
	}
	return fmt.Sprintf("%d %s of another account are not shown.", n, l.Unshown)
}

// shown writes the table with what belongs to its rows, or why there is none.
func (r ListText) shown(l *decl.List, obj map[string]json.RawMessage, rows []map[string]json.RawMessage, filtered bool) {
	switch {
	case len(rows) == 0 && emptyBecause(l, obj) != "":
		r.Out.Notice(emptyBecause(l, obj))
	case len(rows) == 0 && filtered && l.EmptyFiltered != "":
		r.Out.Notice(l.EmptyFiltered)
	case len(rows) == 0 && l.Empty != "":
		r.Out.Notice(l.Empty)
	default:
		r.table(l, rows)
		if l.Below != nil {
			for i, p := range l.Below(rows) {
				if i == 0 {
					r.Out.Blank()
				}
				r.Out.Line(0, 2, p)
			}
		}
		if row, n := footerRow(l, rows); l.Footer.Text != "" && row != nil {
			id := r.cell(row[listKey(l)], decl.Column{})
			h := l.Footer
			if n > 1 && l.FooterMany.Text != "" {
				h = l.FooterMany
			}
			h = h.HintAt(id)
			h.Text = strings.ReplaceAll(h.Text, "<id>", id)
			r.Out.Do(h)
		}
	}
}

// Keys writes what a later command takes of each row, one per line (-q).
func (r ListText) Keys(l *decl.List, rows []map[string]json.RawMessage) {
	key := listKey(l)
	col := decl.Column{}
	for _, c := range l.Columns {
		if c.Field == key {
			col = c
		}
	}
	for _, row := range rows {
		r.Out.Verbatim(r.cell(row[key], col))
	}
}

// listKey is the member of a row that a later command takes.
func listKey(l *decl.List) string {
	if l.Key != "" {
		return l.Key
	}
	return l.Columns[0].Field
}

// table prints the rows as the list's table: the columns that are shown,
// the key columns never cut, the short free text cut first and a sentence
// written under its row in a window too narrow for it.
func (r ListText) table(l *decl.List, rows []map[string]json.RawMessage) {
	cols := l.Shown(r.Full)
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
func (r ListText) noted(row map[string]json.RawMessage, col decl.Column) string {
	if col.Cell != nil {
		return col.Cell(row)
	}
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
	if lead := r.cell(member(row, col.Lead), decl.Column{}); col.Lead != "" && v != "" && lead != "" {
		v = lead + ": " + v
	}
	if v != "" && col.After != "" {
		if at := r.cell(member(row, col.After), decl.Column{Time: true}); at != "" {
			v += " " + at
		}
	}
	if v == "" && col.NotRead != "" {
		var names []string
		_ = json.Unmarshal(row[decl.NotRead], &names)
		if slices.Contains(names, col.NotRead) {
			return "unknown"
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
func (r ListText) cell(raw json.RawMessage, col decl.Column) string {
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
				return Time(t, r.Zone)
			}
		}
		if col.Left {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				return leftUntil(t.Sub(r.Now), col.Past)
			}
		}
		if col.Address {
			return r.Out.Address(s)
		}
		if col.Path {
			return HomePath(s, r.Home)
		}
		return s
	}
	if w, ok := col.Words[string(raw)]; ok {
		return w
	}
	if col.Count {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return Count(n)
		}
	}
	if col.Bytes {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return Size(n)
		}
	}
	if col.Seconds {
		var n int64
		if json.Unmarshal(raw, &n) == nil {
			return Measured(time.Duration(n) * time.Second)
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

// footerRow is the first row the line under a table is printed for: the
// first row, or when the list says when, the first that holds the members it
// names; nil prints no line. n is how many rows it is for.
func footerRow(l *decl.List, rows []map[string]json.RawMessage) (first map[string]json.RawMessage, n int) {
	for _, row := range rows {
		match := true
		for k, v := range l.FooterWhen {
			var s string
			if json.Unmarshal(row[k], &s) != nil || s != v {
				match = false
			}
		}
		if !match {
			continue
		}
		if n++; n == 1 {
			first = row
		}
	}
	return first, n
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
