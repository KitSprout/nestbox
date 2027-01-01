package core_test

import (
	"encoding/json"
	"net"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/answer"
	"nestbox/internal/coretest"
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
		{"the default", "things_list", &api.Want{}, `{"schema":2,"host":"box","total":2,"truncated":false,"not_read":[],"rows":[{"folder":"a"},{"folder":"b"}]}`},
		{"one row, whole", "things_list", &api.Want{Verbose: true, Limit: 1}, `{"schema":2,"host":"box","total":2,"truncated":true,"not_read":[],"rows":[{"folder":"a","size":1}]}`},
		{"named", "things_list", &api.Want{Fields: []string{"size"}}, `{"schema":2,"host":"box","total":2,"truncated":false,"not_read":[],"rows":[{"size":1},{"size":2}]}`},
		{"a name it has not", "things_list", &api.Want{Fields: []string{"short"}}, ""},
		{"a form that is not laid out", "things_free", &api.Want{}, reply},
	} {
		r := answer.Public(forms, api.Request{Op: c.op, Want: c.want}, api.Response{OK: true, Host: "box", Data: json.RawMessage(reply)})
		if c.answer == "" {
			if r.OK || r.Host != "box" || r.Error.Code != api.CodeBadArgs || !strings.Contains(r.Error.Message, `no "short"; its fields are folder, size`) {
				t.Errorf("%s: %+v %+v", c.what, r, r.Error)
			}
		} else if !r.OK || string(r.Data) != c.answer {
			t.Errorf("%s:\n got %s\nwant %s", c.what, r.Data, c.answer)
		}
	}
	for what, r := range map[string]api.Response{"a refusal": api.Fail(&api.Error{Code: "x"}), "one to ask again": {OK: true, WaitingFor: "switch"}} {
		if got := answer.Public(forms, api.Request{Op: "things_list", Want: &api.Want{}}, r); got.OK != r.OK || got.WaitingFor != r.WaitingFor || got.Data != nil {
			t.Errorf("%s became %+v", what, got)
		}
	}
}

// The socket gives the form, and one that cannot be made ends no warden.
func TestTheSocketGivesTheFormAskedForAndSurvivesOneThatFails(t *testing.T) {
	type form struct {
		Name string `json:"name" as:"thing" doc:"its name"`
	}
	m := &testModule{name: "things", declare: func(d *decl.Decl) {
		for _, name := range []string{"things_good", "things_bad"} {
			d.Op(decl.Op{Name: name, Kind: decl.Query})
			c := decl.Command{Name: "things " + strings.TrimPrefix(name, "things_"), Op: name, Kind: decl.CommandQuery, JSON: form{}, Schema: 2}
			if c.Examples = []decl.Example{{Line: "nestbox " + c.Name, Doc: "Show it."}}; name == "things_bad" {
				c.Answer = func(json.RawMessage, bool) (any, error) { panic("no form") }
			}
			d.Command(c)
		}
	}, start: func(c core.Core) error {
		for _, name := range []string{"things_good", "things_bad"} {
			c.Handle(name, func(call *core.Call) { call.Reply(map[string]string{"name": "a"}) })
		}
		return nil
	}}
	h := coretest.New(t, coretest.Options{Socket: true, NoKeeper: true}, m)
	ask := func(op string) api.Response {
		t.Helper()
		conn, err := net.Dial("unix", h.Layout.Socket())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		got := make(chan api.Response, 1)
		go func() {
			r, err := api.Call(conn, api.Request{V: api.Version, Op: op, Want: &api.Want{}})
			if err != nil {
				t.Error(err)
			}
			got <- r
		}()
		for {
			select {
			case r := <-got:
				return r
			default:
				h.Settle()
				runtime.Gosched()
			}
		}
	}
	if r := ask("things_good"); !r.OK || !r.Public || string(r.Data) != `{"schema":2,"host":"box","not_read":[],"thing":"a"}` {
		t.Errorf("%+v %s", r, r.Data)
	}
	if r := ask("things_bad"); r.OK || r.Error.Code != api.CodeInternal {
		t.Errorf("%+v", r)
	}
	if r := ask("things_good"); !r.OK {
		t.Errorf("after a form that failed: %+v", r.Error)
	}
}
