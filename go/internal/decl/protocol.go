package decl

import (
	"reflect"
	"slices"
	"strings"
)

// The contract between nestbox and an extension is declared in three kinds: the
// types of the envelopes that cross, the kinds of item among them, and the codes
// of a refusal.

// Who writes an envelope.
const (
	ByNestbox   = "nestbox"
	ByExtension = "the extension"
	ByBoth      = "both"
)

// ProtocolType is one type of envelope. Its form and its answer are structs whose
// tags say what a field is: json its name, doc its meaning, need:"yes" that it is
// always there, one the values it takes, line:"yes" that it is one line, min the
// least it can be.
type ProtocolType struct {
	Name string // the word in the envelope's type
	Doc  string // what it is, in one sentence
	From string // who writes it: ByNestbox, ByExtension or ByBoth
	// AnsweredBy is the type that answers it; "" when none does.
	AnsweredBy string
	// Form has the fields beside protocol, type and id.
	Form any
	// Answer has the fields of its answer beside error; nil for one whose
	// answer has none.
	Answer any
}

// Request says whether it asks something of nestbox.
func (t ProtocolType) Request() bool { return t.From == ByExtension && t.AnsweredBy == "answer" }

// ItemKind is one kind of item an extension takes.
type ItemKind struct {
	Name string // the word in the manifest and in the item
	Doc  string // what it is, in one sentence
	// Fields are the fields of an item that one of the kind can have beside kind
	// and created_at, Needs those of them that it always has.
	Fields, Needs []string
	// States are the values of its state; none: it has no state of its own.
	States []string
}

// ProtocolError is one code of a refusal.
type ProtocolError struct {
	Name  string // the code
	Doc   string // when it comes, in one sentence
	Retry bool   // the same request can succeed later
}

func (c *checker) protocolType(t ProtocolType) {
	bad := func(what string) { c.bad("protocol type %q: %s", t.Name, what) }
	if !oneSentence(t.Doc) {
		bad("the description must be one sentence starting with a capital letter")
	}
	if !slices.Contains([]string{ByNestbox, ByExtension, ByBoth}, t.From) {
		bad("it does not say who writes it")
	}
	for _, form := range []any{t.Form, t.Answer} {
		if form == nil {
			continue
		}
		of := reflect.TypeOf(form)
		if of.Kind() != reflect.Struct {
			bad("its form is no struct")
			continue
		}
		for i := range of.NumField() {
			f := of.Field(i)
			name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if name == "" || f.Tag.Get("doc") == "" {
				bad("the field " + f.Name + " has no json name or no doc")
			}
			if slices.Contains([]string{"protocol", "type", "id"}, name) {
				bad("the field " + name + " is the envelope's own")
			}
		}
	}
	if t.Form == nil {
		bad("it has no form")
	}
}

func (c *checker) itemKind(k ItemKind) {
	bad := func(what string) { c.bad("item kind %q: %s", k.Name, what) }
	if !oneSentence(k.Doc) {
		bad("the description must be one sentence starting with a capital letter")
	}
	for _, n := range k.Needs {
		if !slices.Contains(k.Fields, n) {
			bad("it always has " + n + ", which is none of its fields")
		}
	}
	if (len(k.States) > 0) != slices.Contains(k.Fields, "state") {
		bad("a kind with states has the field state, and no other")
	}
}

func (c *checker) protocolError(e ProtocolError) {
	if !oneSentence(e.Doc) {
		c.bad("protocol error %q: the description must be one sentence starting with a capital letter", e.Name)
	}
}

// ProtocolOf collects the parts of the contract that decls declare.
func ProtocolOf(decls []*Decl) (types []ProtocolType, kinds []ItemKind, errs []ProtocolError) {
	for _, d := range decls {
		types, kinds, errs = append(types, d.protocolTypes...), append(kinds, d.itemKinds...), append(errs, d.protocolErrors...)
	}
	return types, kinds, errs
}
