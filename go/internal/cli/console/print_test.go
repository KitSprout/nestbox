package console

import (
	"bytes"
	"encoding/json"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/textfmt"
)

func TestTheJSONOfAResultAndOfAnErrorHasOneShape(t *testing.T) {
	var out bytes.Buffer
	r := &Run{JSON: true, Out: textfmt.New(&out, textfmt.Plain, 0), ErrOut: textfmt.New(&out, textfmt.Plain, 0)}
	r.Env.Stdout, r.Env.Host = &out, func() string { return "studio" }
	for want, print := range map[string]func(){
		`{"host":"studio","id":"chg-1","message":"web is gone.","schema":1}`: func() { r.EmitResult("web is gone.", json.RawMessage(`{"id":"chg-1"}`)) },
		`{"host":"studio","message":"Nothing to do.","schema":1}`:            func() { r.Result("Nothing to do.") },
		`{"error":{"code":"not_allowed","message":"not here; run it in the entry","exit":3}}`: func() {
			r.PrintError(&api.Error{Code: api.CodeNotAllowed, Message: "Not here;", Where: "run it in the entry.", Exit: api.ExitNotAllowed})
		},
		`{"error":{"code":"bad_arguments","message":"unknown option --x; usage: nestbox time","exit":2}}`: func() { r.UsageError("unknown option --x", "nestbox time") },
	} {
		out.Reset()
		print()
		if got := out.String(); got != want+"\n" {
			t.Errorf("got  %swant %s", got, want)
		}
	}
}
