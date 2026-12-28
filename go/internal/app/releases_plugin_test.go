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
	"strings"
	"testing"

	"nestbox/internal/api"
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

// laterNames are the tools that have another name since a release: the warden
// refuses the name of before, and the session gets the new one with its restart.
var laterNames = map[string]map[string]string{
	"0.4.1": {"send": "inbox_send", "reply": "inbox_reply", "sent_status": "inbox_sent_status"},
}

// A session that was open when nestbox was updated goes on with the hook program
// and the tools of the release before: what those send still names an operation
// and a tool of this version, a tool with arguments that it reads whole, but for
// the tools of laterNames.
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
			if e := api.CheckPluginAgainst(api.PluginProtocol, r.Request.PV); r.Request.V != api.Version || e != nil {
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
			if later := laterNames[version][call.Name]; later != "" {
				if _, there := tools[later]; ok || !there {
					t.Errorf("%s: the tool %s is there: %v; %s is there: %v", version, call.Name, ok, later, there)
				}
				continue
			}
			if !ok {
				t.Errorf("%s: no tool %s", version, call.Name)
			} else if err := reads(tool.Op, call.Args, true); err != nil {
				t.Errorf("%s, %s: %s: %v", version, r.From, tool.Op, err)
			}
		}
	}
}

// The hook program of the release before is answered as this version's own: each
// signal is taken, and each text it asks for comes.
func TestTheHooksOfAnEarlierPluginAreServed(t *testing.T) {
	t.Parallel()
	for version, rs := range pluginRequests(t) {
		h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, []core.Module{
			sessions.New(sessions.WithProc(coretest.NewFakeProc())), inbox.New(),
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
			if !got.OK {
				t.Errorf("%s, %s: %s is answered %+v", version, r.From, r.Request.Op, got.Error)
			}
			served++
		}
		if served == 0 {
			t.Errorf("%s left no hook's request", version)
		}
	}
}
