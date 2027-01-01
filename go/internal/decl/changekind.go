package decl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// ChangeKind is one kind of change that goes through the user. A command, the
// settings menu, the tool that proposes and a hand edit make a change of the
// same kind with the same content. The kind's operation has its name and takes
// its content; the tool's schema and the documents are made of what is said
// here. How a kind is planned, prepared, applied and undone is code of its own.
type ChangeKind struct {
	Name string
	Doc  string // what it does, in one sentence
	// Content is a value of the type of its content. Each field has its name, its
	// meaning in the tag doc and, where a few words say what it takes, those in the
	// tag is; one with omitempty can be left out. The tag set names who alone
	// writes a field: "nestbox" only nestbox itself, "command" the program's own
	// commands and menus too, never a session. The tag instead says where something is
	// changed that another content has and this one refuses.
	Content any
	Rule    string // which fields go together, after "give": "one of value and remove"
	// Session says that a session of the entry can propose it.
	Session bool
	// Also says who asks for it beside the commands of its operation, in words:
	// "the settings menu".
	Also string
	// Confirmed says when it needs the user's yes, in words; "" is always.
	Confirmed string
	// Undone says what a revert of it puts back; a kind without one says in
	// Instead what to do.
	Undone  string
	Instead string
	// Reserved says why the kind is declared and not there yet; it is refused, has
	// no operation and stands in no document.
	Reserved string
}

// ChangeField is a field of a kind's content.
type ChangeField struct {
	Name     string
	Doc      string
	Is       string // what it takes, in a few words
	Optional bool
	List     bool          // it is a list of Fields
	Fields   []ChangeField // of an object or of each member of a list
}

// The values of the tag set.
const (
	SetByNestbox = "nestbox"
	SetByCommand = "command"
)

// op is the kind's operation, which a kind has that somebody can ask for: a
// reserved one and a hand edit have none.
func (k ChangeKind) op() (Op, bool) {
	var op Op
	op.Name, op.Kind, op.Args, op.Doc = k.Name, Change, k.Content, k.Doc
	return op, k.Reserved == "" && len(k.Fields()) > 0
}

// Fields are the fields that a proposer writes, in their order.
func (k ChangeKind) Fields() []ChangeField {
	if k.Content == nil {
		return nil
	}
	return changeFields(reflect.TypeOf(k.Content))
}

// inside is the struct whose fields a field of type t has, and whether it is a
// list of them.
func inside(t reflect.Type) (of reflect.Type, list bool) {
	if t.Kind() == reflect.Slice && t != rawType {
		t, list = t.Elem(), true
	}
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t.Kind() != reflect.Struct {
		return nil, false
	}
	return t, list
}

func changeFields(t reflect.Type) []ChangeField {
	var out []ChangeField
	for i := range t.NumField() {
		f := t.Field(i)
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "" || name == "-" || f.Tag.Get("set") != "" {
			continue
		}
		x := ChangeField{Name: name, Doc: f.Tag.Get("doc"), Is: f.Tag.Get("is"), Optional: strings.Contains(opts, "omit")}
		if of, list := inside(f.Type); of != nil {
			x.Fields, x.List = changeFields(of), list
		}
		out = append(out, x)
	}
	return out
}

// FieldNames are the fields a proposer writes as a refusal names them, those
// inside one in brackets after it.
func (k ChangeKind) FieldNames() string { return fieldNames(k.Fields()) }

func fieldNames(fields []ChangeField) string {
	names := make([]string, len(fields))
	for i, f := range fields {
		names[i] = f.Name
		if len(f.Fields) > 0 {
			names[i] += " (" + fieldNames(f.Fields) + ")"
		}
	}
	return strings.Join(names, ", ")
}

// Brief are the fields as the tool that proposes names them, each with what it
// takes and whether it can be left out, and the rule at the end.
func (k ChangeKind) Brief() string {
	text := briefly(k.Fields())
	if k.Rule != "" {
		text += "; " + k.Rule
	}
	return text
}

func briefly(fields []ChangeField) string {
	out := make([]string, len(fields))
	for i, f := range fields {
		var more []string
		if f.Optional {
			more = append(more, "optional")
		}
		if f.Is != "" {
			more = append(more, f.Is)
		}
		if len(f.Fields) > 0 {
			inner := briefly(f.Fields)
			if f.List {
				inner = "each " + inner
			}
			more = append(more, inner)
		}
		out[i] = f.Name
		if len(more) > 0 {
			out[i] += " (" + strings.Join(more, "; ") + ")"
		}
	}
	return strings.Join(out, ", ")
}

// Refused is a field of the content, quoted, that the kind does not have or that
// the proposer may not write; "" for none. by is who writes it: "" a session. instead is
// where that is changed, for a field whose tag instead says so.
func (k ChangeKind) Refused(content json.RawMessage, by string) (field, instead string) {
	return refusedField(reflect.TypeOf(k.Content), content, by)
}

func refusedField(t reflect.Type, content json.RawMessage, by string) (field, instead string) {
	if !json.Valid(content) {
		return "", "" // it does not read, which the kind says
	}
	// Every name that is written, one that stands there twice too: the decoder
	// takes something of each.
	in := json.NewDecoder(bytes.NewReader(content))
	if open, _ := in.Token(); open != json.Delim('{') {
		return "", ""
	}
	for in.More() {
		word, _ := in.Token()
		name, _ := word.(string)
		var value json.RawMessage
		_ = in.Decode(&value)
		f, ok := fieldNamed(t, name)
		if set := f.Tag.Get("set"); !ok || set != "" && by != SetByNestbox && set != by {
			return fmt.Sprintf("%q", name), f.Tag.Get("instead")
		}
		of, list := inside(f.Type)
		if of == nil || f.Tag.Get("set") != "" { // what nestbox writes is its own all the way down
			continue
		}
		members := []json.RawMessage{value}
		if list {
			members = nil
			_ = json.Unmarshal(value, &members)
		}
		for _, m := range members {
			if x, instead := refusedField(of, m, by); x != "" {
				return x, instead
			}
		}
	}
	return "", ""
}

// fieldNamed finds a field by its name in the JSON, as the decoder does: letter
// case aside.
func fieldNamed(t reflect.Type, name string) (reflect.StructField, bool) {
	for i := range t.NumField() {
		f := t.Field(i)
		if n, _, _ := strings.Cut(f.Tag.Get("json"), ","); n != "" && n != "-" && strings.EqualFold(n, name) {
			return f, true
		}
	}
	return reflect.StructField{}, false
}

// ChangeKindsOf are the kinds of change that decls declare, the reserved ones
// among them.
func ChangeKindsOf(decls []*Decl) []ChangeKind {
	var out []ChangeKind
	for _, d := range decls {
		out = append(out, d.changeKinds...)
	}
	return out
}

// ProposedKinds are those that a session of the entry can propose.
func ProposedKinds(decls []*Decl) []ChangeKind {
	return slices.DeleteFunc(ChangeKindsOf(decls), func(k ChangeKind) bool { return !k.Session || k.Reserved != "" })
}

// SchemaIn is the tool's input schema in a program with these declarations: its
// own, or for the tool that proposes a change the kinds and their fields.
func (t Tool) SchemaIn(decls []*Decl) json.RawMessage {
	if !t.Proposes {
		return t.Schema
	}
	var names []string
	text := "The fields by kind; another field is refused."
	for _, k := range ProposedKinds(decls) {
		names = append(names, k.Name)
		text += " " + k.Name + ": " + k.Brief() + "."
	}
	type property struct {
		Type        string   `json:"type"`
		Enum        []string `json:"enum,omitempty"`
		Description string   `json:"description,omitempty"`
	}
	b, _ := json.Marshal(struct {
		Type       string `json:"type"`
		Properties struct {
			Kind    property `json:"kind"`
			Content property `json:"content"`
		} `json:"properties"`
		Required []string `json:"required"`
	}{"object", struct {
		Kind    property `json:"kind"`
		Content property `json:"content"`
	}{property{Type: "string", Enum: names}, property{Type: "object", Description: text}}, []string{"kind", "content"}})
	return b
}

// Asks says whether the command asks for the operation op, by itself or with one of its
// options.
func (c Command) Asks(op string) bool {
	return c.Op == op || slices.ContainsFunc(c.Flags, func(f Flag) bool { return f.Op != "" && f.Op == op })
}

// Makes says whether the command makes a change by the operation op with these
// arguments: enable and disable make one kind, each with a state of its own.
func (c Command) Makes(op string, args json.RawMessage) bool {
	if !c.Asks(op) {
		return false
	}
	var given map[string]any
	_ = json.Unmarshal(args, &given)
	for name, v := range c.Gives {
		if given[name] != v {
			return false
		}
	}
	return true
}

func (c *checker) changeKind(k ChangeKind) {
	bad := func(format string, a ...any) { c.bad("kind of change %q: %s", k.Name, fmt.Sprintf(format, a...)) }
	if !oneSentence(k.Doc) {
		bad("the description must be one sentence starting with a capital letter")
	}
	if k.Reserved != "" {
		return
	}
	if (k.Undone == "") == (k.Instead == "") {
		bad("it says either what a revert puts back or what to do instead")
	}
	if k.Content == nil || reflect.TypeOf(k.Content).Kind() != reflect.Struct {
		bad("no type of its content")
		return
	}
	c.changeFields(k.Name, reflect.TypeOf(k.Content))
}

func (c *checker) changeFields(kind string, t reflect.Type) {
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		set := f.Tag.Get("set")
		switch {
		case !wordName.form.MatchString(name):
			c.bad("kind of change %q: the field %s has no lowercase name", kind, f.Name)
		case set != "" && set != SetByNestbox && set != SetByCommand:
			c.bad("kind of change %q: the field %s is set by %q, who is nobody", kind, name, set)
		case set == "" && f.Tag.Get("doc") == "":
			c.bad("kind of change %q: the field %s does not say what it is", kind, name)
		}
		if of, _ := inside(f.Type); of != nil && set == "" {
			c.changeFields(kind, of)
		}
	}
}
