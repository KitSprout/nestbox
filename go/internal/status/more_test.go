package status_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/extform"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/status"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
)

func TestAHeldFolderNeedingAPersonShowsTheReasonOfItsHold(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "needs_action"}))
	online.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	h.Settle()
	f := folder(t, getStatus(t, h), "web")
	if f["state"] != "needs_action" || f["reason"] != "login_invalid" {
		t.Fatalf("web %v", f)
	}
}

// defaultText is the short text of the status.
func defaultText(t *testing.T, h *coretest.Harness) string {
	t.Helper()
	var r status.StatusReply
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, nil), &r)
	return r.Text
}

func TestAWaitingActionShowsWhatItWaitsFor(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web", "api"}}, online)
	online.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested"})
	online.c.Services().Hold(ipc.Folder("api"), "login_invalid")
	online.c.Services().WhenIdle(ipc.Folder("api"), whenidle.Action{Kind: whenidle.Restart, Reason: "renewal"})
	h.Settle()
	d := getStatus(t, h)
	web, _ := folder(t, d, "web")["pending_action"].(map[string]any)
	api, _ := folder(t, d, "api")["pending_action"].(map[string]any)
	if web["action"] != "restart" || web["waiting_for"] != "idle" || web["reason"] != "requested" || web["since"] == nil {
		t.Errorf("web %v", web)
	}
	if api["waiting_for"] != "hold" || api["reason"] != "renewal" {
		t.Errorf("api %v", api)
	}
	if folder(t, d, core.EntryFolder)["pending_action"] != nil {
		t.Errorf("the entry waits for nothing: %v", folder(t, d, core.EntryFolder))
	}

	// Kept busy by a session that no list shows; a hold comes first.
	const mark = "waits for a session of another account"
	if text := defaultText(t, h); strings.Contains(text, mark) {
		t.Errorf("marked before:\n%s", text)
	}
	for _, f := range []string{"web", "api", core.EntryFolder} {
		online.c.Publish(facts.SetOnline(ipc.Folder(f), facts.Verdict{State: "online"}))
		online.c.Publish(facts.SetBusyUnshown(f, true))
	}
	h.Settle()
	d = getStatus(t, h)
	web, _ = folder(t, d, "web")["pending_action"].(map[string]any)
	api, _ = folder(t, d, "api")["pending_action"].(map[string]any)
	if web["waiting_for"] != "other_account_session" || api["waiting_for"] != "hold" {
		t.Errorf("web %v, api %v", web, api)
	}
	if folder(t, d, core.EntryFolder)["pending_action"] != nil {
		t.Error("the entry waits, though nothing was asked of it")
	}
	if text := defaultText(t, h); strings.Count(text, mark) != 1 || !strings.Contains(text, "cannot restart now") {
		t.Errorf("the marks:\n%s", text)
	}
}

func TestAFolderOnAnOlderPluginNeedsARestart(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}, PluginProtocol: api.PluginProtocol + 5})
	if folder(t, getStatus(t, h), "web")["needs_restart"] != false {
		t.Fatal("marked before any request")
	}
	h.Call(coretest.ToolOf("web", "c"), false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: "status"})
	if folder(t, getStatus(t, h), "web")["needs_restart"] != true {
		t.Fatal("not marked")
	}
}

func TestHostLimitsListTheLimitsThatHoldHere(t *testing.T) {
	lim := &feature{name: "limits"}
	h, _ := start(t, coretest.Options{Env: layout.MacOS}, lim)
	d := getStatus(t, h)
	var names []string
	for _, l := range d.Host["limits"].([]any) {
		names = append(names, l.(map[string]any)["name"].(string))
	}
	if !slices.Contains(names, "commands_bypass_confirmation") || !slices.IsSorted(names) {
		t.Fatalf("limits %v", names)
	}
	text := status.Text(d, time.UTC)
	want := fmt.Sprintf(" and %d limits apply; run 'nestbox status --json --verbose' to list them.\n", len(names))
	if !strings.Contains(text, want) || strings.Contains(text, "commands_bypass_confirmation") ||
		strings.Contains(text, "Without a sandbox in effect") {
		t.Fatalf("the full text does not count the limits in one line (%q):\n%s", want, text)
	}
	full := toolText(t, h, status.ToolStatus, map[string]any{"verbose": true})
	if !strings.Contains(full, want) || strings.Contains(full, "commands_bypass_confirmation") {
		t.Fatalf("the tool's full text does not count the limits in one line:\n%s", full)
	}
	if !strings.Contains(string(mustJSON(t, d)), "Without a sandbox in effect") {
		t.Fatal("the JSON lost the limits' texts")
	}
}

func mustJSON(t *testing.T, d status.Doc) []byte {
	t.Helper()
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestTheFullTextLeavesOutValuesAtTheirNormalStateAndCountsThem(t *testing.T) {
	f := &feature{name: "launch", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) {
		b.Folder("web", "sandbox", map[string]any{"in_effect": false, "source": "", "extra": nil, "count": 0,
			"nested": map[string]any{"a": ""}, "none": []any{}}, "Claude Code settings")
		b.Folder("web", "can_bypass_confirmation", false, "Claude Code settings")
	}}}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, f)
	d := getStatus(t, h)
	text := status.Text(d, time.UTC)
	// The sandbox is a switch: off is shown as the one word, never left out.
	if !strings.Contains(text, ", sandbox off\n") || strings.Contains(text, "[") || strings.Contains(text, "can_bypass_confirmation") {
		t.Errorf("a value at its normal state is printed:\n%s", text)
	}
	if !strings.Contains(text, "values at their normal state are not shown") || !strings.Contains(text, "\nFolders, read 2026-12-01 09:00\n") {
		t.Errorf("the count line or the block's time is missing:\n%s", text)
	}
	if strings.Contains(text, "nested") || strings.Contains(text, "extra") {
		t.Errorf("an empty key is printed:\n%s", text)
	}
	if b, _ := json.Marshal(d); !strings.Contains(string(b), `"extra":null`) {
		t.Errorf("the JSON lost an empty key: %s", b)
	}
}

type limited struct{ feature }

func (l *limited) Declare(d *decl.Decl) {
	d.Limit(decl.Limit{Name: "one_place", Text: "One service for each folder."},
		decl.Limit{Name: "unraid_boot", Text: "Unraid starts nestbox at array start.", Environments: []string{"unraid"}},
		decl.Limit{Name: "a_quiet_line", Text: "A line may no longer come.", AtTimes: true})
}

// A limit that holds at times is listed only while its module says so, with what the
// module says, once for each time it says it.
func TestALimitThatHoldsAtTimesIsListedWhileItsModuleSaysSo(t *testing.T) {
	var held []string
	m := &limited{feature{name: "limited", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) {
		for _, text := range held {
			b.Limit("a_quiet_line", text)
		}
	}}}}
	h := coretest.New(t, coretest.Options{Env: layout.Linux, Folders: []string{"web"}}, status.New(), m)
	for _, c := range [][]string{{}, {"The second line.", "The first line."}, {}} {
		held = c
		got := []string{}
		for _, l := range getStatus(t, h).Host["limits"].([]any) {
			if l := l.(map[string]any); l["name"] == "a_quiet_line" {
				got = append(got, l["text"].(string))
			}
		}
		if !slices.Equal(got, c) {
			t.Errorf("listed %q, want %q", got, c)
		}
	}
}

func TestTheStatusListsTheLimitsOfThisEnvironmentAlone(t *testing.T) {
	h := coretest.New(t, coretest.Options{Env: layout.Linux, Folders: []string{"web"}}, status.New(), &limited{feature{name: "limited"}})
	var names []string
	for _, l := range getStatus(t, h).Host["limits"].([]any) {
		names = append(names, l.(map[string]any)["name"].(string))
	}
	if !slices.Contains(names, "one_place") || slices.Contains(names, "unraid_boot") {
		t.Fatalf("limits %v", names)
	}
}

func TestStatusJSONFileHasTheContentOfTheQueryAndIsRewrittenEveryHalfMinute(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	h.Settle()
	read := func() (string, map[string]any) {
		t.Helper()
		b, err := os.ReadFile(h.Layout.StatusJSON())
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return string(b), m
	}
	_, first := read()
	if first["summary"] == nil || first["host"] != "box" || first["sources"] == nil || first["folders"].([]any)[0].(map[string]any)["folder"] != "entry" {
		t.Fatalf("file %v", first)
	}
	h.Advance(29 * time.Second)
	if _, got := read(); got["observed_at"] != first["observed_at"] {
		t.Fatalf("the file changed before the interval: %v", got["observed_at"])
	}
	h.Advance(time.Second)
	text, second := read()
	if second["observed_at"] == first["observed_at"] {
		t.Fatal("the file was not rewritten after the interval")
	}
	// The very answer of the query, made at the same moment.
	var want bytes.Buffer
	if err := json.Indent(&want, h.Public(status.OpStatus, status.StatusArgs{Verbose: true}, true), "", "  "); err != nil {
		t.Fatal(err)
	}
	if text != want.String()+"\n" {
		t.Fatalf("file and answer differ:\nfile  %s\nanswer %s", text, want.String())
	}
	if st, err := os.Stat(h.Layout.StatusJSON()); err != nil || st.Mode().Perm() != layout.FileMode {
		t.Fatalf("mode %v %v", st, err)
	}
}

func TestChangesOfStateAreRecordedInTheOperationalLogOnce(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	h.Settle()
	h.Advance(31 * time.Second)
	if n := len(h.Logs.Find("status", "status.change", "", "web")); n != 2 {
		t.Fatalf("%d records for web: unknown, then online", n)
	}
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "down", Reason: "unreachable"}))
	h.Advance(31 * time.Second)
	h.Advance(31 * time.Second)
	var downs int
	for _, r := range h.Logs.Find("status", "status.change", "", "web") {
		if r.Attr("state") == "down" {
			downs++
			if r.Attr("was") != "online" {
				t.Errorf("the record does not say what it was: %+v", r)
			}
		}
	}
	if downs != 1 {
		t.Fatalf("%d records of the change to down", downs)
	}
}

func TestStatusAnswersTheNewerDatabaseReasonInsteadOfAStatus(t *testing.T) {
	h := coretest.New(t, coretest.Options{Reader: 1, Before: func(lay layout.Layout) {
		if err := os.MkdirAll(lay.Data+"/state", 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(lay, store.Options{Reader: 2, Version: "9.0.0"})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Migrate(store.Module{Name: "future", Migrations: []decl.Migration{
			{Version: 1, SQL: "CREATE TABLE future_things (x INTEGER)", MinReader: 2}}}); err != nil {
			t.Fatal(err)
		}
	}}, status.New())
	r := h.Call(coretest.Terminal(), false, status.OpStatus, nil)
	if r.OK || r.Error.Code != "database_newer" || !strings.Contains(r.Error.Message, "9.0.0") {
		t.Fatalf("%+v", r)
	}
}

func TestTheDeclarationsAreConsistentAndTheCommandsRenderTheirReplies(t *testing.T) {
	m := status.New()
	if errs := decl.Check(core.Decls(m)...); len(errs) != 0 {
		t.Fatal(errs)
	}
	h, ev := start(t, coretest.Options{Folders: []string{"web"}})
	ev.c.Emit(codeDown, eventOf("web"))
	h.Settle()
	cmds := map[string]decl.Command{}
	for _, d := range core.Decls(m) {
		for _, c := range d.Commands() {
			cmds[c.Name] = c
		}
	}
	render := func(name string, reply api.Response) string {
		t.Helper()
		var buf bytes.Buffer
		if err := cmds[name].Render(reply.Data, textfmt.New(&buf, textfmt.Plain, 0)); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}
	out := render("status", h.Call(coretest.Terminal(), false, status.OpStatus, nil))
	if !strings.Contains(out, "FOLDER") || !strings.Contains(out, "web  unknown, from online verdict  0  -  1  state unknown") || strings.Contains(out, "more") {
		t.Errorf("status:\n%s", out)
	}
	out = render("status", h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{Verbose: true}))
	if !strings.Contains(out, "\nFolders, read ") || !strings.Contains(out, "\n1 open event; ") {
		t.Errorf("full status:\n%s", out)
	}
	if cmds["events"].List == nil || cmds["events"].List.Rows != "events" || len(cmds["events"].List.CutWith) != 1 {
		t.Errorf("the events command does not declare its list: %+v", cmds["events"].List)
	}
	out = render("events ack", h.Call(coretest.Terminal(), true, status.OpEventAck, status.AckArgs{ID: 1}))
	if out != "evt-1 is acknowledged.\n" {
		t.Errorf("ack: %q", out)
	}
}

func TestAFolderWithNoEnabledFactShowsItsOnlineVerdictAndIsNotCalledDisabled(t *testing.T) {
	online := &feature{name: "online"}
	named := &feature{name: "sessions", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) {
		b.Folder("ghost", "sessions", 2, "session registry")
	}}}
	h, _ := start(t, coretest.Options{}, online, named)
	online.c.Publish(facts.SetOnline(ipc.Folder("ghost"), facts.Verdict{State: "online"}))
	h.Settle()
	if f := folder(t, getStatus(t, h), "ghost"); f["state"] != "online" {
		t.Errorf("ghost %v, want online", f)
	}
}

// The limit holds until an extension is given events, and again once that is removed.
func TestHostLimitsStateThatNestboxHasNoNotificationChannelOfItsOwn(t *testing.T) {
	x := &feature{name: "x"}
	h, _ := start(t, coretest.Options{Env: layout.MacOS}, x)
	is := func(want bool, when string) {
		t.Helper()
		found := false
		for _, l := range getStatus(t, h).Host["limits"].([]any) {
			found = found || l.(map[string]any)["name"] == "no_active_notification"
		}
		if found != want {
			t.Errorf("%s: the limit is listed: %v", when, found)
		}
	}
	is(true, "without an extension")
	save := func(s extform.Sending) {
		t.Helper()
		s.Credential = "c"
		s.Subscribe = []manifest.Take{{Kind: manifest.TakesEvent, Code: []string{"disk_low"}, State: []string{"open"}, Run: []string{"sh"}}}
		if err := coretest.SaveExtension(h.Layout, "alarm", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: "/x"}, Messages: &s}); err != nil {
			t.Fatal(err)
		}
		if err := coretest.ChangeExtension(h.Layout, "alarm", func(r *extform.Row) {
			r.Manifest = `{"interface": 2, "messages": {"subscribe": [{"kind": "event", "code": "disk_low", "run": ["sh"]}]}}`
		}); err != nil {
			t.Fatal(err)
		}
		core.Extensions(x.c).Changed("alarm")
		h.Settle()
	}
	save(extform.Sending{})
	is(false, "with one that is given events")
	save(extform.Sending{Events: map[string]bool{"disk_low": false}})
	is(true, "with its events turned off")
	save(extform.Sending{})
	if err := coretest.RemoveExtension(h.Layout, "alarm"); err != nil {
		t.Fatal(err)
	}
	core.Extensions(x.c).Changed("alarm")
	h.Settle()
	is(true, "removed")
}
