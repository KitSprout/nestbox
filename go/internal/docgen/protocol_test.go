package docgen

import (
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/decl"
)

type when string

func (when) InWords() string { return "a time" }

type perhaps struct{}

func (perhaps) Inner() reflect.Type { return reflect.TypeFor[shared]() }

type shared struct {
	On bool `json:"on" doc:"whether it is on" need:"yes"`
}

type once struct {
	Name string `json:"name" doc:"its name"`
}

type asks struct {
	At    *when             `json:"at" doc:"when, <now> without it" need:"yes"`
	To    string            `json:"to,omitempty" doc:"to whom" one:"amy bob"`
	Rows  []shared          `json:"rows,omitempty" doc:"the rows"`
	By    map[string]shared `json:"by,omitempty" doc:"by name"`
	Maybe perhaps           `json:"maybe,omitzero" doc:"perhaps"`
	Of    *once             `json:"of,omitempty" doc:"of whom"`
	N     int               `json:"n,omitempty" doc:"how many"`
}

func TestTheProtocolIsLaidOutFromItsDeclarations(t *testing.T) {
	p := Protocol{
		Types: []decl.ProtocolType{{Name: "ask", Doc: "It asks.", From: decl.ByExtension, AnsweredBy: "answer", Form: asks{}, Answer: once{}},
			{Name: "tell", Doc: "It tells.", From: decl.ByNestbox, Form: struct{}{}}},
		Kinds:    []decl.ItemKind{{Name: "message", Doc: "A message.", Fields: []string{"text", "from"}, Needs: []string{"text"}}, {Name: "state", Doc: "A state.", Fields: []string{"state"}, States: []string{"read"}}},
		Errors:   []decl.ProtocolError{{Name: "rate", Doc: "Too many.", Retry: true}, {Name: "size", Doc: "Too large."}},
		Programs: [][2]string{{"0", "done"}}, Commands: [][2]string{{"7", "later"}},
		Once:    []Object{{Heading: "The one", Form: once{}}},
		Samples: map[string]string{"ask": "{\"a\":1}\n", "ask-long": "{}\n", "tell": strings.Repeat("a", sampleMost+1)}, Folder: "samples",
	}
	b := p.Blocks()
	for block, wants := range map[string][]string{
		"envelope types":            {"| [`ask`](#envelope-ask) | the extension | `answer` | It asks. |", "| [`tell`](#envelope-tell) | Nestbox | - | It tells. |"},
		"item kinds":                {"| `message` | A message. | **text**, from | - |", "| `state` | A state. | state | `read` |"},
		"errors":                    {"| `rate` | Too many. | yes |", "| `size` | Too large. | no |"},
		"exit codes of a program":   {"| 0 | done |"},
		"exit codes of nestbox api": {"| 7 | later |"},
		"envelopes": {
			"#### Envelope `ask`\n\nIt asks.\n", "| `at` | a time, or null | always there: when, \\<now> without it |", "| `to` | one of `amy`, `bob` | to whom |",
			"| `rows` | a list: each an object | the rows |\n| `rows[].on` | `true` or `false` | always there: whether it is on |",
			"| `by` | an object: each value an object | by name |\n| `by.<key>.on` |", "| `maybe` | an object, or null | perhaps |\n| `maybe.on` |",
			"| `of` | [object](#the-one) | of whom |\n| `n` | a whole number | how many |", "```json\n{\"a\":1}\n```\n\nSamples: [ask-long](samples/ask-long.json)\n",
			"the fields of [the the one](#the-one)", "It has no fields of its own.", "Samples: [tell](samples/tell.json)", "#### The one\n\n| Field |",
		},
	} {
		for _, want := range wants {
			if !strings.Contains(b[block], want) {
				t.Errorf("%s has no %q:\n%s", block, want, b[block])
			}
		}
	}
}
