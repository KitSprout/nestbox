package status_test

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/statusdoc"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/status"
)

var (
	codeDown = events.Define("folder_down", events.Action, events.Doc("A folder has been down for long."))
	codeDone = events.Define("setup_done", events.Record, events.Doc("First-time setup is complete."))
	codeNote = events.Define("note_taken", events.Record, events.Doc("A note kept for the record."))
)

// feature stands in for the modules that own parts of the status: it
// declares event codes, keeps its core handle and registers the contributors
// the test gives it.
type feature struct {
	name  string
	parts []statusdoc.Contributor
	begin func(c core.Core)
	c     core.Core
}

func (f *feature) Name() string { return f.name }
func (f *feature) Declare(d *decl.Decl) {
	if f.name == "codes" {
		d.Code(codeDown, codeDone, codeNote)
	}
}
func (f *feature) Start(c core.Core) error {
	f.c = c
	if f.begin != nil {
		f.begin(c)
	}
	for _, p := range f.parts {
		c.Contribute(core.StatusPart(p))
	}
	return nil
}

func start(t *testing.T, o coretest.Options, fs ...*feature) (*coretest.Harness, *feature) {
	t.Helper()
	ev := &feature{name: "codes"}
	mods := []core.Module{status.New(), ev}
	for _, f := range fs {
		mods = append(mods, f)
	}
	return coretest.New(t, o, mods...), ev
}

func getStatus(t *testing.T, h *coretest.Harness) status.Doc {
	t.Helper()
	var d status.Doc
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, nil), &d)
	return d
}

func folder(t *testing.T, d status.Doc, short string) map[string]any {
	t.Helper()
	for _, f := range d.Folders {
		if f["short"] == short {
			return f
		}
	}
	t.Fatalf("no folder %q in %v", short, d.Folders)
	return nil
}

func toolText(t *testing.T, h *coretest.Harness, tool string, args any) string {
	t.Helper()
	var text string
	h.Decode(h.Tool("web", "session1", tool, args), &text)
	return text
}

// session is a session as the sessions module lists it in a folder's status.
func session(address, lastSignal string) map[string]any {
	return map[string]any{"id": address, "address": address, "title": "", "activity": "idle", "last_signal_at": lastSignal}
}

func TestASessionAsksForStatusAndSeesEachFolderWithItsStateSessionsAndLastActivity(t *testing.T) {
	online := &feature{name: "online"}
	sessions := &feature{name: "sessions", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) {
		b.Folder("web", "sessions", []any{session("box/web/1", "2026-12-01T08:00:00Z"), session("box/web/2", "2026-12-01T08:30:00Z"),
			session("box/web/3", "2026-12-01T07:00:00Z")}, "session registry")
		b.Folder("entry", "sessions", []any{session("box/entry/1", "2026-12-01T08:45:00Z")}, "session registry")
	}}}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, online, sessions)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	online.c.Publish(facts.SetOnline(ipc.Folder(core.EntryFolder), facts.Verdict{State: "starting"}))
	online.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), "2.1.350"))
	h.Settle()

	text := toolText(t, h, status.ToolStatus, nil)
	for _, want := range []string{"box  starting  nestbox 1.0.0", "FOLDER", "SESSIONS", "LAST ACTIVE", "web", "online"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status text lacks %q:\n%s", want, text)
		}
	}
	// The entry comes first; the newest signal of the folder is its last activity.
	if strings.Index(text, "entry") > strings.Index(text, "web  ") {
		t.Errorf("the entry is not first:\n%s", text)
	}
	if !strings.Contains(text, "3") || !strings.Contains(text, "2026-12-01") {
		t.Errorf("no session count or last activity:\n%s", text)
	}
	full := toolText(t, h, status.ToolStatus, map[string]any{"verbose": true})
	for _, want := range []string{"box  starting  nestbox 1.0.0", "\nweb, read ", "\nentry, read "} {
		if !strings.Contains(full, want) {
			t.Errorf("the full status text lacks %q:\n%s", want, full)
		}
	}
	if strings.Contains(full, "\nID ") {
		t.Errorf("an event table with no open event:\n%s", full)
	}
	if strings.Index(full, "\nentry, read") > strings.Index(full, "\nweb, read") {
		t.Errorf("the entry is not first:\n%s", full)
	}
}

func TestASectionAppearsOnlyWhenItsOwnerContributesIt(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}})
	d := getStatus(t, h)
	for _, absent := range []string{"sessions", "memory_mb", "expires"} {
		if _, ok := folder(t, d, "web")[absent]; ok {
			t.Errorf("folder field %q appears with no module to give it", absent)
		}
	}
	for _, absent := range []string{"logins", "claude_update", "backup"} {
		if _, ok := d.Host[absent]; ok {
			t.Errorf("host field %q appears with no module to give it", absent)
		}
	}
}

func TestTheHostsSummaryIsItsOwnStateAndNotThatOfAFolder(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web", "api"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder(core.EntryFolder), facts.Verdict{State: "online"}))
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "down", Reason: "unreachable"}))
	online.c.Publish(facts.SetOnline(ipc.Folder("api"), facts.Verdict{State: "needs_action", Reason: "login_invalid"}))
	h.Settle()

	// Other programs read the reply directly.
	r := h.Call(coretest.Terminal(), false, status.OpStatus, nil)
	var raw struct {
		Host    map[string]any `json:"host"`
		Folders []struct {
			Short  string  `json:"short"`
			State  string  `json:"state"`
			Reason *string `json:"reason"`
		} `json:"folders"`
		Sources map[string]struct {
			Source string `json:"source"`
			ReadAt string `json:"read_at"`
		} `json:"sources"`
	}
	h.Decode(r, &raw)
	if raw.Host["summary"] != "online" || raw.Host["schema"] != float64(status.SchemaVersion) ||
		raw.Host["name"] != "box" || raw.Host["nestbox_version"] != "1.0.0" {
		t.Fatalf("host %v", raw.Host)
	}
	got := map[string]string{}
	for _, f := range raw.Folders {
		got[f.Short] = f.State
	}
	want := map[string]string{"entry": "online", "web": "down", "api": "needs_action"}
	if len(got) != 3 || got["entry"] != want["entry"] || got["web"] != want["web"] || got["api"] != want["api"] {
		t.Fatalf("folder states %v", got)
	}
	if raw.Folders[0].Short != "entry" || raw.Folders[1].Short != "api" || raw.Folders[2].Short != "web" {
		t.Fatalf("folder order %+v", raw.Folders)
	}
	for _, key := range []string{"host.summary", "host.keeper", "folders.web.state", "folders.api.reason"} {
		s, ok := raw.Sources[key]
		if !ok || s.Source == "" || s.ReadAt == "" {
			t.Errorf("no source and time for %s: %+v", key, s)
		}
	}
}

func TestTheHostsSummaryFollowsTheEntry(t *testing.T) {
	online := &feature{name: "online"}
	h, _ := start(t, coretest.Options{Folders: []string{"web"}}, online)
	online.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	for _, state := range []string{"starting", "down", "needs_action", "online"} {
		online.c.Publish(facts.SetOnline(ipc.Folder(core.EntryFolder), facts.Verdict{State: state}))
		h.Settle()
		if got := getStatus(t, h).Host["summary"]; got != state {
			t.Errorf("the entry is %s, the summary %v", state, got)
		}
	}
}

func TestAValueThatCannotBeReadShowsUnknownAndItsSourceAndContributedTimeAreInTheJSON(t *testing.T) {
	read := coretest.Start.Add(-90 * time.Second)
	f := &feature{name: "launch", parts: []statusdoc.Contributor{func(b *statusdoc.Builder) {
		b.FolderAt("web", "sandbox", map[string]any{"in_effect": true, "source": "web/.claude/settings.json"},
			"Claude Code settings", read)
		b.Folder("web", "can_bypass_confirmation", false, "Claude Code settings")
		b.UnknownFolder("api", "sandbox", "Claude Code settings")
		b.UnknownFolder("api", "can_bypass_confirmation", "Claude Code settings")
		b.Host("entry_sender_only", true, "host.toml")
	}}}
	h, _ := start(t, coretest.Options{Folders: []string{"web", "api"}}, f)
	d := getStatus(t, h)
	if folder(t, d, "api")["sandbox"] != "unknown" || folder(t, d, "api")["can_bypass_confirmation"] != "unknown" {
		t.Fatalf("api %v", folder(t, d, "api"))
	}
	if s := d.Sources["folders.web.sandbox"]; s.Source != "Claude Code settings" || !s.ReadAt.Equal(read) {
		t.Fatalf("source of the sandbox %+v", s)
	}
	if s := d.Sources["folders.api.sandbox"]; s.Source != "Claude Code settings" || !s.ReadAt.Equal(coretest.Start) {
		t.Fatalf("source of the unknown sandbox %+v", s)
	}
	if d.Host["entry_sender_only"] != true {
		t.Fatalf("host %v", d.Host)
	}
	// The text gives no source but where a value could not be read; a
	// value read a minute and a half before the status is as current as the
	// status.
	text := status.Text(d, time.FixedZone("test", 8*3600), 0)
	if !hasValue(text, "sandbox", "on, from web/.claude/settings.json") || !hasValue(text, "sandbox", "unknown, from Claude Code settings") ||
		strings.Contains(text, "[") || !strings.Contains(text, "values at their normal state are not shown") {
		t.Errorf("the sandboxes:\n%s", text)
	}
}

func TestAFolderWithoutAVerdictIsUnknownAndADisabledOrMissingOneSaysSo(t *testing.T) {
	f := &feature{name: "folders", begin: func(c core.Core) {
		for _, name := range []string{core.EntryFolder, "web", "old", "gone"} {
			c.Publish(facts.SetEnabled(name, true))
		}
		c.Publish(facts.SetEnabled("old", false))
		c.Publish(facts.SetPathPresent("gone", false))
	}}
	h, _ := start(t, coretest.Options{}, f)
	d := getStatus(t, h)
	for short, want := range map[string]string{"web": "unknown", "old": "disabled", "gone": "missing"} {
		if got := folder(t, d, short)["state"]; got != want {
			t.Errorf("%s is %v, want %s", short, got, want)
		}
	}
	if d.Host["summary"] != "unknown" {
		t.Errorf("summary %v", d.Host["summary"])
	}
}

func TestTheTerminalStillGetsTheDocumentAndTheEventList(t *testing.T) {
	h, _ := start(t, coretest.Options{Folders: []string{"web"}})
	var d status.Doc
	h.Decode(h.Call(coretest.Terminal(), false, status.OpStatus, status.StatusArgs{}), &d)
	if d.Host == nil {
		t.Error("the status operation did not answer the document")
	}
	var r status.EventsReply
	h.Decode(h.Call(coretest.Terminal(), false, status.OpEvents, status.EventsArgs{}), &r)
}

func TestAStatusThatCannotBeMadeIsAnsweredWithAnError(t *testing.T) {
	broken := &feature{name: "broken"}
	h, _ := start(t, coretest.Options{}, broken)
	broken.c.Contribute(core.StatusPart(func(*statusdoc.Builder) { panic("broken") }))
	if r := h.Call(coretest.Terminal(), true, status.OpStatus, nil); r.OK || r.Error == nil || r.Error.Code != "internal" {
		t.Errorf("%+v", r)
	}
}
