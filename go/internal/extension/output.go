package extension

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Row is one row of a command's output: the declared columns, each with a
// value of its type or null.
type Row map[string]json.RawMessage

var null = json.RawMessage("null")

// Read reads what a program printed as the rows it declares. Its error says
// what does not fit and where.
func (o *Output) Read(b []byte) ([]Row, error) {
	if len(bytes.TrimSpace(b)) == 0 {
		return []Row{}, nil
	}
	if o.Format == FormatTab {
		return o.tab(b)
	}
	return o.json(b)
}

func (o *Output) tab(b []byte) ([]Row, error) {
	rows := []Row{}
	for i, line := range strings.Split(strings.TrimSuffix(string(b), "\n"), "\n") {
		cells := strings.Split(strings.TrimSuffix(line, "\r"), "\t")
		if len(cells) != len(o.Columns) {
			return nil, fmt.Errorf("line %d has %s, not %d", i+1, counted(len(cells), "value"), len(o.Columns))
		}
		row := Row{}
		for j, c := range o.Columns {
			v, err := c.fromText(cells[j])
			if err != nil {
				return nil, fmt.Errorf("line %d, %s: %v", i+1, c.Field, err)
			}
			row[c.Field] = v
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func counted(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// fromText is a value of a tab row as the column's type.
func (c Column) fromText(s string) (json.RawMessage, error) {
	if strings.TrimSpace(s) == "" && c.As != AsText { // only spaces is empty too
		return null, nil
	}
	switch c.As {
	case AsNumber, AsBytes, AsSeconds:
		return c.number(strings.TrimSpace(s))
	}
	return c.fromWord(s)
}

// number is a number as the column's type: sizes and seconds are whole.
func (c Column) number(s string) (json.RawMessage, error) {
	var n json.Number
	if err := json.Unmarshal([]byte(s), &n); err != nil || n == "" || strings.HasPrefix(s, `"`) { // "" from null
		return nil, fmt.Errorf("%q is not a number", s)
	}
	if c.As != AsNumber {
		if i, err := n.Int64(); err != nil || i < 0 {
			return nil, fmt.Errorf("%q is not a whole number, 0 or more", s)
		}
	}
	return json.RawMessage(n.String()), nil
}

// fromWord is a text as the column's type: a time in UTC, or the text.
func (c Column) fromWord(s string) (json.RawMessage, error) {
	if c.As == AsTime {
		t, err := time.Parse(time.RFC3339, strings.TrimSpace(s))
		if err != nil {
			return nil, fmt.Errorf("%q is not a time such as 2026-12-31T09:30:00Z", s)
		}
		s = t.UTC().Format(time.RFC3339)
	}
	return json.Marshal(s)
}

func (o *Output) json(b []byte) ([]Row, error) {
	var raws []map[string]json.RawMessage
	from := b
	if o.Rows != "" {
		var top map[string]json.RawMessage
		if err := json.Unmarshal(b, &top); err != nil {
			return nil, fmt.Errorf("it is not a JSON object: %v", err)
		}
		var ok bool
		if from, ok = top[o.Rows]; !ok {
			return nil, fmt.Errorf("the JSON has no member %q", o.Rows)
		}
	}
	if err := json.Unmarshal(from, &raws); err != nil || raws == nil {
		if err == nil {
			err = fmt.Errorf("it is null")
		}
		return nil, fmt.Errorf("it is not a JSON array of objects: %v", err)
	}
	rows := []Row{}
	for i, raw := range raws {
		if raw == nil {
			return nil, fmt.Errorf("row %d is null, not an object", i+1)
		}
		row := Row{}
		for _, c := range o.Columns {
			v, err := c.fromJSON(raw[c.Field])
			if err != nil {
				return nil, fmt.Errorf("row %d, %s: %v", i+1, c.Field, err)
			}
			row[c.Field] = v
		}
		rows = append(rows, row)
	}
	return rows, nil
}

// fromJSON is a member of a JSON row as the column's type.
func (c Column) fromJSON(raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return null, nil
	}
	if c.As == AsNumber || c.As == AsBytes || c.As == AsSeconds {
		return c.number(string(raw))
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return c.fromWord(s)
	}
	if c.As == AsText && raw[0] != '{' && raw[0] != '[' {
		return json.Marshal(string(raw)) // a number, true or false
	}
	return nil, fmt.Errorf("%s is not a %s", raw, c.As)
}
