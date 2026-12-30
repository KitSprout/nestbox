package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/claudeway"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/inbox"
	"nestbox/internal/plugin"
	"nestbox/internal/sessions"
)

// pluginRequest is a request that the hook program or the tool process of a
// release sent, as testdata/releases/<version>/plugin.json holds it.
type pluginRequest struct {
	From    string      `json:"from"` // hook <event> or tool <name>
	Request api.Request `json:"request"`
}

// pluginRequests are those of each release that left them.
func pluginRequests(t *testing.T) map[string][]pluginRequest {
	t.Helper()
	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]pluginRequest{}
	for _, e := range entries {
		b, err := os.ReadFile(filepath.Join(releasesDir, e.Name(), "plugin.json"))
		if errors.Is(err, fs.ErrNotExist) || !e.IsDir() {
			continue
		}
		var rs []pluginRequest
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.DisallowUnknownFields()
		if err == nil {
			err = dec.Decode(&rs)
		}
		if err != nil || len(rs) == 0 {
			t.Fatalf("%s: %d requests, %v", e.Name(), len(rs), err)
		}
		out[e.Name()] = rs
	}
	if len(out) == 0 {
		t.Fatal("no release left its plugin's requests")
	}
	return out
}

// notServed are the releases whose plugin protocol this version no longer serves,
// since it gave tools and operations other names: every service starts anew with the
// switch to it, and what a session opened before still asks for is refused.
var notServed = []string{"0.4.1"}

// A session that was open when nestbox was updated goes on with the hook program
// and the tools of the release before: what those send still names an operation
// and a tool of this version, a tool with arguments that it reads whole. Of a
// release of notServed every request is refused as of a former protocol, never as
// one that names nothing.
func TestTheRequestsOfAnEarlierPluginAreKnown(t *testing.T) {
	t.Parallel()
	ops, tools := map[string]decl.Op{}, map[string]decl.Tool{}
	for _, d := range Declarations() {
		for _, op := range d.Ops() {
			ops[op.Name] = op
		}
		for _, tool := range d.Tools() {
			tools[tool.Name] = tool
		}
	}
	reads := func(op string, args json.RawMessage, whole bool) error {
		o, ok := ops[op]
		if !ok {
			return errors.New("no operation " + op)
		}
		if o.Args == nil {
			if s := string(args); s != "" && s != "{}" {
				return errors.New("it takes no arguments now")
			}
			return nil
		}
		dec := json.NewDecoder(bytes.NewReader(args))
		if whole {
			dec.DisallowUnknownFields()
		}
		return dec.Decode(reflect.New(reflect.TypeOf(o.Args)).Interface())
	}
	for version, rs := range pluginRequests(t) {
		for _, r := range rs {
			e := api.CheckPluginAgainst(api.PluginProtocol, r.Request.PV)
			if slices.Contains(notServed, version) {
				if r.Request.V != api.Version || e == nil || e.Code != api.CodePluginProtocol {
					t.Errorf("%s, %s: version %d, plugin protocol %d is not refused as a former one: %v", version, r.From, r.Request.V, r.Request.PV, e)
				}
				continue
			}
			if r.Request.V != api.Version || e != nil {
				t.Errorf("%s, %s: version %d, plugin protocol %d: %v", version, r.From, r.Request.V, r.Request.PV, e)
			}
			if err := reads(r.Request.Op, r.Request.Args, false); err != nil {
				t.Errorf("%s, %s: %s: %v", version, r.From, r.Request.Op, err)
			}
			if r.Request.Op != coredecl.OpToolCall {
				continue
			}
			var call coredecl.ToolCallArgs
			if err := r.Request.DecodeArgs(&call); err != nil {
				t.Fatal(err)
			}
			tool, ok := tools[call.Name]
			if !ok {
				t.Errorf("%s: no tool %s", version, call.Name)
			} else if err := reads(tool.Op, call.Args, true); err != nil {
				t.Errorf("%s, %s: %s: %v", version, r.From, tool.Op, err)
			}
		}
	}
}

// The hook program of the release before is answered as this version's own: each
// signal is taken, and each text it asks for comes. Of a release of notServed a
// signal is taken too, since it is answered before it is looked at, and a text is
// refused as of a former protocol.
func TestTheHooksOfAnEarlierPluginAreAnswered(t *testing.T) {
	t.Parallel()
	for version, rs := range pluginRequests(t) {
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, []core.Module{
			sessions.New(sessions.WithProc(coretest.NewFakeProc())), claudeway.New(), inbox.New(),
			plugin.New(plugin.WithSelfTest(func(context.Context, string) error { return nil }))}...)
		served := 0
		for _, r := range rs {
			event, ok := strings.CutPrefix(r.From, "hook ")
			if !ok {
				continue
			}
			var got api.Response
			h.W.Request(coretest.HookOf("web", "cse_1", event), r.Request, func(a api.Response) { got = a })
			h.Settle()
			want := ""
			if slices.Contains(notServed, version) && r.Request.Op != "hook_signal" {
				want = api.CodePluginProtocol
			}
			code := ""
			if got.Error != nil {
				code = got.Error.Code
			}
			if got.OK != (want == "") || code != want {
				t.Errorf("%s, %s: %s is answered %+v, want the code %q", version, r.From, r.Request.Op, got.Error, want)
			}
			served++
		}
		if served == 0 {
			t.Errorf("%s left no hook's request", version)
		}
	}
}
