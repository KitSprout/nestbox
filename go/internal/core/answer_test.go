package core_test

import (
	"encoding/json"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/decl"
)

// A request gets the public form when it asks for it, and only then: as many
// fields and rows as it says, whatever the module's own reply holds.
func TestAnAnswerHasThePublicFormThatItsRequestAsksFor(t *testing.T) {
	type row struct {
		Short string `json:"short" as:"folder" doc:"its name"`
		Size  int    `json:"size" doc:"its size"`
	}
	type list struct {
		Things []row `json:"things" as:"rows" doc:"the things"`
	}
	d := decl.New("things")
	d.Op(decl.Op{Name: "things_list", Kind: decl.Query}, decl.Op{Name: "things_free", Kind: decl.Query})
	d.Command(decl.Command{Name: "things", Op: "things_list", Kind: decl.CommandQuery, JSON: list{}, Schema: 2, Verbose: []string{"rows.size"},
		List: &decl.List{Rows: "things", Limit: 5, CutWith: []string{"all"}, Columns: []decl.Column{{Head: "NAME", Field: "short"}}}},
		decl.Command{Name: "things free", Op: "things_free", Kind: decl.CommandQuery, JSON: list{}})
	forms := decl.PublicForms([]*decl.Decl{d})
	const reply = `{"things":[{"short":"a","size":1},{"short":"b","size":2}],"own":true}`
	for _, c := range []struct {
		what, op string
		want     *api.Want
		answer   string // "" for the code of a refusal
	}{
		{"no form asked for", "things_list", nil, reply},
		{"the default", "things_list", &api.Want{}, `{"schema":2,"host":"box","total":2,"truncated":false,"rows":[{"folder":"a"},{"folder":"b"}]}`},
		{"one row, whole", "things_list", &api.Want{Verbose: true, Limit: 1}, `{"schema":2,"host":"box","total":2,"truncated":true,"rows":[{"folder":"a","size":1}]}`},
		{"named", "things_list", &api.Want{Fields: []string{"size"}}, `{"schema":2,"host":"box","total":2,"truncated":false,"rows":[{"size":1},{"size":2}]}`},
		{"a name it has not", "things_list", &api.Want{Fields: []string{"short"}}, ""},
		{"a form that is not laid out", "things_free", &api.Want{}, reply},
	} {
		r := core.PublicAnswer(forms, api.Request{Op: c.op, Want: c.want}, api.Response{OK: true, Host: "box", Data: json.RawMessage(reply)})
		if c.answer == "" {
			if r.OK || r.Host != "box" || r.Error.Code != api.CodeBadArgs || !strings.Contains(r.Error.Message, `no "short"; its fields are folder, size`) {
				t.Errorf("%s: %+v %+v", c.what, r, r.Error)
			}
		} else if !r.OK || string(r.Data) != c.answer {
			t.Errorf("%s:\n got %s\nwant %s", c.what, r.Data, c.answer)
		}
	}
	for what, r := range map[string]api.Response{"a refusal": api.Fail(&api.Error{Code: "x"}), "one to ask again": {OK: true, WaitingFor: "switch"}} {
		if got := core.PublicAnswer(forms, api.Request{Op: "things_list", Want: &api.Want{}}, r); got.OK != r.OK || got.WaitingFor != r.WaitingFor || got.Data != nil {
			t.Errorf("%s became %+v", what, got)
		}
	}
}
