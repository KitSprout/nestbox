package extensions_test

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/decl"
	"nestbox/internal/extension"
	"nestbox/internal/manifest"
)

func listedNames(r extension.ToolsListReply) (out []string) {
	for _, t := range r.Tools {
		out = append(out, t.Name)
	}
	return out
}

// addActs installs an extension with a query and an action, let run as allowed.
func (w *world) addActs(allowed extension.Allowed) {
	w.t.Helper()
	dir := filepath.Join(w.Layout.Home, "acts")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(extdir.Head("acts", "1.0.0", "b")+`, "commands": [
		{"name": "look", "kind": "query", "brief": "look", "run": ["sh", "-c", "true"]},
		{"name": "do", "kind": "action", "brief": "do", "run": ["sh", "-c", "true"]},
		{"name": "log in", "kind": "change", "brief": "log in", "run": ["sh"]}]}`), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if err := coretest.SaveExtension(w.Layout, "acts", extension.Record{Source: extension.Source{Kind: extension.FromFolder, Address: dir},
		Allowed: map[string]extension.Allowed{"do": allowed}}); err != nil {
		w.t.Fatal(err)
	}
}

func TestASessionsListIsHeldUntilItIsAnother(t *testing.T) {
	w := newWorld(t)
	ask := func(c core.Caller, mark string) chan api.Response {
		got := make(chan api.Response, 1)
		req, err := api.NewPluginRequest(extension.OpToolsList, "", extension.ToolsListArgs{Mark: mark})
		if err != nil {
			t.Fatal(err)
		}
		w.W.Request(c, req, func(r api.Response) { got <- r })
		w.Settle()
		return got
	}
	read := func(name string, ch chan api.Response) (r extension.ToolsListReply) {
		t.Helper()
		select {
		case resp := <-ch:
			if !resp.OK {
				t.Fatalf("%s: %+v", name, resp.Error)
			}
			w.Decode(resp, &r)
		default:
			t.Fatalf("%s: no answer", name)
		}
		return r
	}
	silent := func(name string, ch chan api.Response) {
		t.Helper()
		select {
		case r := <-ch:
			t.Fatalf("%s: answered %+v", name, r)
		default:
		}
	}
	web, docs := coretest.ToolOf("web", "cse_1"), coretest.ToolOf("docs", "cse_2")
	web.PID, docs.PID = os.Getpid(), os.Getppid() // processes that are there
	timed := 0
	first := read("the first", ask(web, ""))
	if n := listedNames(first); slices.Contains(n, "changes_propose") || !slices.Contains(n, "update_run") {
		t.Errorf("a folder's list: %v", listedNames(first))
	}
	inWeb, inDocs := ask(web, first.Mark), ask(docs, read("docs", ask(docs, "")).Mark)
	silent("unchanged", inWeb)
	install := func(allowed extension.Allowed) {
		w.addActs(allowed)
		core.Extensions(w.c).Changed("acts")
		w.Settle()
	}
	install(extension.Allowed{All: true})
	a, b := read("web after the add", inWeb), read("docs after the add", inDocs)
	for _, l := range []extension.ToolsListReply{a, b} {
		if n := strings.Join(listedNames(l), " "); !strings.Contains(n, "ext_acts_look") || !strings.Contains(n, "ext_acts_do") {
			t.Errorf("after the add: %s", n)
		}
	}
	// Unticked for one folder, its sessions alone lose the action.
	inWeb, inDocs = ask(web, a.Mark), ask(docs, b.Mark)
	install(extension.Allowed{Folders: []string{"docs"}})
	if n := listedNames(read("web after the untick", inWeb)); slices.Contains(n, "ext_acts_do") || !slices.Contains(n, "ext_acts_look") {
		t.Errorf("web after the untick: %v", n)
	}
	silent("docs after the untick", inDocs)
	// A process keeps one request open: a second one ends the first.
	again := ask(docs, b.Mark)
	if r := read("the request before", inDocs); r.Mark != b.Mark {
		t.Errorf("the request before: %+v", r)
	}
	silent("the second", again)
	// A process that ended is forgotten once another asks.
	gone := docs
	gone.PID = 1 << 30
	left := ask(gone, b.Mark)
	silent("of a process that is gone", ask(docs, b.Mark))
	read("the process that ended", left)
	// What was held is no request's time.
	for _, r := range w.Logs.Records() {
		if r.Op == "core.request" && r.Folder == "docs" && strings.Contains(fmt.Sprint(r.Attrs), extension.OpToolsList) {
			timed++
		}
	}
	if timed != 1 {
		t.Errorf("%d answers of docs are timed, want the one given at once", timed)
	}
	// Outside every listed folder there are queries alone.
	hand := coretest.HandToolOf("pid:63", "/elsewhere")
	hand.PID = os.Getpid()
	outside := read("by hand", ask(hand, ""))
	if n := listedNames(outside); slices.Contains(n, "ext_acts_do") || !slices.Contains(n, "ext_acts_look") {
		t.Errorf("by hand: %v", n)
	}
	// It goes to a listed folder, and its next call tells; then the folder goes.
	install(extension.Allowed{All: true})
	call := func() {
		w.Call(hand, false, extension.OpRun, extension.RunArgs{Extension: "acts", Command: "look"})
		w.Settle()
	}
	held := ask(hand, outside.Mark)
	call()
	silent("a call from where it was", held)
	hand.Dir = "/x/web/sub"
	call()
	inside := read("placed", held)
	if n := listedNames(inside); !slices.Contains(n, "ext_acts_do") || !slices.Contains(n, "update_run") {
		t.Errorf("placed in web: %v", n)
	}
	held = ask(hand, inside.Mark)
	w.RemoveFolder("web")
	if r := read("outside again", held); r.Mark != outside.Mark {
		t.Errorf("outside again: %v", listedNames(r))
	}
	held = ask(hand, outside.Mark)
	w.SetEnabled("web", true)
	if r := read("listed again", held); r.Mark != inside.Mark {
		t.Errorf("listed again: %v", listedNames(r))
	}
	// A call of nestbox's own tool tells as an extension's does.
	held = ask(hand, inside.Mark)
	hand.Dir = "/elsewhere"
	w.Call(hand, false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: coredecl.ToolCheckUpdate})
	if r := read("gone elsewhere", held); r.Mark != outside.Mark {
		t.Errorf("gone elsewhere: %v", listedNames(r))
	}
	// A folder that is listed and disabled has no service, and counts too.
	hand.Dir = "/x/docs"
	held = ask(hand, read("in docs", ask(hand, "")).Mark)
	w.SetEnabled("docs", false)
	if r := read("listed disabled", held); r.Mark != inside.Mark {
		t.Errorf("listed disabled: %v", listedNames(r))
	}
}

func TestWhereASessionIsDecidesWhichToolsItIsOffered(t *testing.T) {
	entry, service := decl.Tool{Name: "e", EntryOnly: true}, decl.Tool{Name: "s", ServiceOnly: true}
	for _, c := range []struct {
		name string
		p    decl.Place
		t    decl.Tool
		k    decl.OpKind
		want bool
	}{
		{"the entry changes", decl.Place{Listed: true, Entry: true}, entry, decl.Change, true},
		{"a folder does not", decl.Place{Listed: true}, entry, decl.Change, false},
		{"by hand in the entry's folder neither", decl.Place{Listed: true, Entry: true, Hand: true}, entry, decl.Change, false},
		{"by hand in a listed folder it acts", decl.Place{Listed: true, Hand: true}, decl.Tool{}, decl.Action, true},
		{"but not for a service's session", decl.Place{Listed: true, Hand: true}, service, decl.Action, false},
		{"elsewhere it asks", decl.Place{Hand: true}, decl.Tool{}, decl.Query, true},
		{"and does nothing", decl.Place{Hand: true}, decl.Tool{}, decl.Action, false},
		{"nor reads what was kept", decl.Place{Hand: true}, decl.Tool{}, decl.Read, false},
	} {
		if got := c.p.Offers(c.t, c.k); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}
