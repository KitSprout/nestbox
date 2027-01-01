package decl

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type when struct {
	At string `json:"at" doc:"when" is:"a time"`
	By string `json:"by,omitempty" set:"nestbox"`
}

type one struct {
	Name string          `json:"name" doc:"its name"`
	Keep json.RawMessage `json:"keep,omitempty" set:"command"`
}

type content struct {
	Path    string          `json:"path" doc:"where"`
	Until   *when           `json:"until,omitempty" doc:"until when"`
	Parts   []one           `json:"parts,omitempty" doc:"its parts"`
	Value   json.RawMessage `json:"value,omitempty" doc:"anything"`
	Yes     bool            `json:"yes,omitempty" set:"command"`
	Source  *when           `json:"source,omitempty" set:"nestbox"`
	private bool
}

var kind = ChangeKind{Name: "leaf_add", Doc: "Adds a leaf.", Content: content{private: false}, Rule: "path or value", Session: true, Undone: "the leaf"}

func TestAKindOfChangeSaysItsFields(t *testing.T) {
	if got, want := kind.FieldNames(), "path, until (at), parts (name), value"; got != want {
		t.Errorf("names %q, want %q", got, want)
	}
	if got, want := kind.Brief(), "path, until (optional; at (a time)), parts (optional; each name), value (optional); path or value"; got != want {
		t.Errorf("in brief %q, want %q", got, want)
	}
}

func TestAFieldOfAContentIsRefusedByWhoWritesIt(t *testing.T) {
	for _, c := range []struct{ content, session, command, nestbox string }{
		{`{"path":"a","until":{"at":"1"},"parts":[{"name":"b"}],"value":{"leaf":1}}`, "", "", ""},
		{`{"PATH":"a"}`, "", "", ""},
		{`{"path":"a","leaf":1}`, `"leaf"`, `"leaf"`, `"leaf"`},
		{`{"private":true}`, `"private"`, `"private"`, `"private"`},
		{`{"until":{"on":"1"}}`, `"on"`, `"on"`, `"on"`},
		{`{"until":{"by":"1"}}`, `"by"`, `"by"`, ""},
		{`{"parts":[{"name":"b"},{"keep":1}]}`, `"keep"`, "", ""},
		{`{"parts":[{"name":"b"},{"kept":1}]}`, `"kept"`, `"kept"`, `"kept"`},
		{`{"parts":[{"keep":1}],"parts":[{"name":"b"}]}`, `"keep"`, "", ""}, // twice
		{`{"yes":true}`, `"yes"`, "", ""},
		{`{"source":{"anything":1}}`, `"source"`, `"source"`, ""}, // its own all the way down
		{`no JSON`, "", "", ""},                                   // which the kind says
		{`null`, "", "", ""},
	} {
		for by, want := range map[string]string{"": c.session, SetByCommand: c.command, SetByNestbox: c.nestbox} {
			if got, _ := kind.Refused(json.RawMessage(c.content), by); got != want {
				t.Errorf("%s by %q: %q, want %q", c.content, by, got, want)
			}
		}
	}
}

func TestTheProposingToolIsGivenTheKindsASessionCanAskFor(t *testing.T) {
	a, b := New("a"), New("b")
	a.Tool(Tool{Name: "changes_propose", Op: "changes_propose", Proposes: true, EntryOnly: true})
	b.ChangeKind(kind, ChangeKind{Name: "leaf_cut", Content: one{}, Instead: "add it"}, ChangeKind{Name: "leaf_dry", Session: true, Reserved: "not yet"})
	var got struct {
		Properties struct {
			Kind    struct{ Enum []string }
			Content struct{ Description string }
		}
		Required []string
	}
	schema := ToolsAt([]*Decl{a, b}, Place{Listed: true, Entry: true})[0].InputSchema
	if err := json.Unmarshal(schema, &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Properties.Kind.Enum, []string{"leaf_add"}) || !slices.Equal(got.Required, []string{"kind", "content"}) ||
		got.Properties.Content.Description != "The fields by kind; another field is refused. leaf_add: "+kind.Brief()+"." {
		t.Errorf("%s", schema)
	}
	// Each has the operation of its name, but one that is not there and one that
	// nobody can ask for.
	b.ChangeKind(ChangeKind{Name: "leaf_edit", Instead: "x", Content: struct {
		File string `json:"file" set:"nestbox"`
	}{}})
	var ops []string
	for _, o := range b.Ops() {
		ops = append(ops, o.Name+" "+o.Kind.String())
	}
	if !slices.Equal(ops, []string{"leaf_add change", "leaf_cut change"}) {
		t.Errorf("operations %q", ops)
	}
}

func TestTwoCommandsOfOneKindAreToldApartByWhatTheyGive(t *testing.T) {
	on := Command{Name: "on", Op: "leaf_state", Gives: map[string]any{"state": "on"}}
	for args, want := range map[string]bool{`{"state":"on","leaf":"a"}`: true, `{"state":"off"}`: false, `{}`: false, ``: false} {
		if on.Makes("leaf_state", json.RawMessage(args)) != want {
			t.Errorf("%s: %v", args, !want)
		}
	}
	if on.Makes("leaf_add", json.RawMessage(`{"state":"on"}`)) || !(Command{Op: "leaf_add"}).Makes("leaf_add", nil) {
		t.Error("the operation is not looked at")
	}
}

func TestAKindOfChangeThatSaysTooLittleIsRefused(t *testing.T) {
	d := New("m")
	d.ChangeKind(ChangeKind{Name: "Leaf", Doc: "a leaf", Content: struct {
		A string `json:"a"`
		B string `doc:"b"`
		C string `json:"c" set:"me"`
		D []struct {
			E string `json:"e"`
		} `json:"d" doc:"d"`
	}{}, Undone: "a", Instead: "b"}, ChangeKind{Name: "leaf_add", Doc: "Adds one.", Undone: "a"}, ChangeKind{Name: "run", Doc: "Runs.", Reserved: "no"})
	var got []string
	for _, err := range Check(d) {
		got = append(got, err.Error())
	}
	for _, want := range []string{`kind of change "Leaf": not a lowercase name`, `the description must be one sentence`, `it says either what a revert puts back or what to do instead`,
		`"Leaf": the field a does not say what it is`, `"Leaf": the field B has no lowercase name`, `"Leaf": the field c is set by "me", who is nobody`,
		`"Leaf": the field e does not say what it is`, `kind of change "leaf_add": no type of its content`} {
		if !slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("not told: %s\nof %q", want, got)
		}
	}
	if slices.ContainsFunc(got, func(s string) bool { return strings.Contains(s, `"run"`) }) {
		t.Errorf("a kind that is not there yet needs no more: %q", got)
	}
}
