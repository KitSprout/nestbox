package manifest

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ToolPrefix starts the name of every tool made from an extension's command.
const ToolPrefix = "ext_"

// Capital writes a brief with its first letter in capitals, whatever the
// script: a brief may start with a letter of more than one byte.
func Capital(s string) string {
	r, n := utf8.DecodeRuneInString(s)
	if n == 0 {
		return s
	}
	return string(unicode.ToUpper(r)) + s[n:]
}

// Units is the sentence of a tool's description that says which fields of
// its rows are seconds or bytes, which a bare number does not show, and which
// a time, given in UTC; "" when none is.
func (c Command) Units() string {
	if c.Output == nil {
		return ""
	}
	var parts []string
	for _, col := range c.Output.Columns {
		switch col.As {
		case AsSeconds, AsBytes:
			parts = append(parts, "`"+col.Field+"` in "+col.As)
		case AsTime:
			parts = append(parts, "`"+col.Field+"` as a time in UTC")
		}
	}
	switch len(parts) {
	case 0:
		return ""
	case 1:
		return " Its rows give " + parts[0] + "."
	}
	return " Its rows give " + strings.Join(parts[:len(parts)-1], ", ") + " and " + parts[len(parts)-1] + "."
}

// property is one member of a tool's arguments.
type property struct {
	Type        string            `json:"type"`
	Description string            `json:"description,omitempty"`
	Enum        []json.RawMessage `json:"enum,omitempty"`
	Items       *property         `json:"items,omitempty"`
}

func propertyOf(typ, brief string, choices []string) property {
	p := property{Type: "string", Description: brief}
	switch typ {
	case TypeNumber:
		p.Type = "number"
	case TypeSwitch:
		p.Type = "boolean"
	}
	for _, c := range choices {
		v, _ := json.Marshal(c)
		if typ == TypeNumber {
			v = json.RawMessage(c)
		}
		p.Enum = append(p.Enum, v)
	}
	return p
}

// Schema is the command's arguments and options as one object.
func (c Command) Schema() json.RawMessage {
	props, required := map[string]property{}, []string{}
	for _, a := range c.Args {
		p := propertyOf(a.Type, a.Brief, a.Choices)
		if a.Many {
			p = property{Type: "array", Description: a.Brief, Items: &property{Type: p.Type, Enum: p.Enum}}
		}
		props[a.Name] = p
		if !a.Optional {
			required = append(required, a.Name)
		}
	}
	for _, f := range c.Flags {
		brief := f.Brief
		if f.Name == "since" || f.Name == "until" {
			brief += " (a time such as 2026-12-31 18:00, or how long ago, such as 3h or 7d)"
		}
		props[f.Name] = propertyOf(f.Type, brief, f.Choices)
	}
	b, _ := json.Marshal(map[string]any{"type": "object", "properties": props, "required": required})
	return b
}

// FromJSON reads a tool call's arguments as the options and the arguments
// of the command, which Bind then checks.
func (c Command) FromJSON(raw json.RawMessage) (flags map[string]string, args []string, err error) {
	given := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &given); err != nil {
			return nil, nil, fmt.Errorf("the arguments must be an object")
		}
	}
	for k, v := range given {
		if string(v) == "null" {
			delete(given, k)
		}
	}
	flags = map[string]string{}
	missing := ""
	for _, a := range c.Args {
		v, ok := given[a.Name]
		delete(given, a.Name)
		switch {
		case !ok && missing == "":
			missing = a.Name
		case !ok:
		case missing != "":
			return nil, nil, fmt.Errorf("missing <%s>", missing)
		case a.Many:
			var list []json.RawMessage
			if json.Unmarshal(v, &list) != nil {
				list = []json.RawMessage{v}
			}
			for _, one := range list {
				s, ok := scalar(one)
				if !ok {
					return nil, nil, fmt.Errorf("<%s>: %s is not a value", a.Name, one)
				}
				args = append(args, s)
			}
		default:
			s, ok := scalar(v)
			if !ok {
				return nil, nil, fmt.Errorf("<%s>: %s is not a value", a.Name, v)
			}
			args = append(args, s)
		}
	}
	for _, f := range c.Flags {
		v, ok := given[f.Name]
		delete(given, f.Name)
		if !ok {
			continue
		}
		s, isScalar := scalar(v)
		if f.Type == TypeSwitch {
			var on bool
			if json.Unmarshal(v, &on) != nil {
				return nil, nil, fmt.Errorf("%s must be true or false", f.Name)
			}
			if !on {
				continue
			}
			s, isScalar = On, true
		}
		if !isScalar {
			return nil, nil, fmt.Errorf("%s: %s is not a value", f.Name, v)
		}
		flags[f.Name] = s
	}
	for k := range given {
		return nil, nil, fmt.Errorf("there is no argument %q", k)
	}
	return flags, args, nil
}

// Answer is what a program printed as the answer of --json: its rows, or its
// text. The error says what of the rows does not fit.
func (c Command) Answer(stdout []byte) (any, error) {
	if c.Output == nil {
		return map[string]any{"schema": 1, "text": string(stdout)}, nil
	}
	rows, err := c.Output.Read(stdout)
	if err != nil {
		return nil, err
	}
	return map[string]any{"schema": 1, "rows": rows}, nil
}
