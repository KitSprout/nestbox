package decl

import (
	"encoding/json"
	"reflect"
	"testing"
)

// A text reads an answer with the type that its form was made of: what the form
// renamed, put in other words or could not read comes back as it was.
func TestAnAnswerIsReadBackIntoTheTypeOfItsForm(t *testing.T) {
	type span struct {
		Ends string `json:"ends" as:"ends_at" doc:"when" is:"time" unread:"unknown"`
	}
	type row struct {
		Short string `json:"short" as:"folder" doc:"its name"`
		Doing string `json:"doing" doc:"what it does" words:"turn=working,off="`
		Yes   string `json:"yes" as:"confirm" is:"true or false" words:"C=true,A=false" doc:"asks"`
		Span  *span  `json:"span" doc:"its span"`
		Raw   any    `json:"raw" doc:"anything"`
	}
	type reply struct {
		Things []row `json:"things" as:"rows" doc:"the things"`
	}
	in := reply{Things: []row{{Short: "a", Doing: "turn", Yes: "C", Span: &span{Ends: "unknown"}, Raw: "x"},
		{Short: "b", Doing: "idle", Yes: "A", Span: &span{Ends: "2026-12-31T09:00:00Z"}, Raw: 3.0}, {Short: "c", Doing: "idle", Yes: "A"}}}
	data, _ := json.Marshal(in)
	c := Command{Name: "things", JSON: reply{}, Schema: 2}
	answer, err := c.Public(data, "box", Pick{Verbose: true}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var back reply
	if err := ReadAnswer(answer, &back); err != nil || !reflect.DeepEqual(back, in) {
		t.Errorf("%v\n got %+v\nwant %+v\nof %s", err, back, in, answer)
	}
}

func TestCheckFindsATableThatReadsWhatItsAnswerHasNot(t *testing.T) {
	type reply struct {
		Things []struct {
			Short string `json:"short" as:"folder" doc:"its name"`
		} `json:"things" as:"rows" doc:"the things"`
	}
	c := Command{Name: "things", Op: "things_list", Kind: CommandQuery, Examples: []Example{{Line: "nestbox things", Doc: "List them."}}, JSON: reply{},
		Schema: 2, List: &List{Rows: "things", Columns: []Column{{Head: "NAME", Field: "short"}}}}
	check := func(c Command) string {
		d := New("m")
		d.Op(Op{Name: "things_list", Kind: Query})
		d.Command(c)
		return joined(Check(d))
	}
	if got := check(c); got != `command "things": its table reads "short", which its answer does not have` {
		t.Errorf("%q", got)
	}
	if c.TextOfReply = true; check(c) != "" {
		t.Errorf("a table made of the reply: %q", check(c))
	}
	other := c
	other.Name, other.Examples = "things too", []Example{{Line: "nestbox things too", Doc: "List them."}}
	d := New("m")
	d.Op(Op{Name: "things_list", Kind: Query})
	d.Command(c, other)
	if got := joined(Check(d)); got != `the public form of the operation "things_list" is declared by nestbox things and nestbox things too` {
		t.Errorf("two forms of one operation: %q", got)
	}
}
