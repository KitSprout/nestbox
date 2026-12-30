package app

import (
	"context"
	"encoding/json"
	"nestbox/internal/claudeway"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/blocked"
	"nestbox/internal/changes"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/extensions"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/online"
	"nestbox/internal/reports"
	"nestbox/internal/status"
	"nestbox/internal/store"
)

// statusHost is a warden with the modules whose part of the status is read from the
// database or the extensions' files, and an extension without a manifest.
type statusHost struct {
	*coretest.Harness
	m *hosted
	// reads is how long the extensions' files take to be read.
	reads time.Duration
}

func newStatusHost(t *testing.T) *statusHost {
	t.Helper()
	s := &statusHost{m: &hosted{}}
	s.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, WorkerTakes: func(name string) time.Duration {
		if strings.HasSuffix(name, "extensions.read") {
			return s.reads
		}
		return 0
	}, Before: func(lay layout.Layout) {
		dir := filepath.Join(lay.Home, "bare")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := coretest.SaveExtension(lay, "bare", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir},
			Report: &manifest.ReportChoice{On: true}}); err != nil {
			t.Fatal(err)
		}
	}}, s.m, claudeway.New(), inbox.New(), blocked.New(), changes.New(), extensions.New(), reports.New(), status.New())
	return s
}

// asks makes the query and gives where its answer will be.
func (s *statusHost) asks(a status.StatusArgs) *api.Response {
	s.T.Helper()
	req, err := api.NewRequest(status.OpStatus, "", a)
	if err != nil {
		s.T.Fatal(err)
	}
	got := new(api.Response)
	s.W.Request(coretest.Terminal(), req, func(r api.Response) { *got = r })
	s.Settle()
	return got
}

func (s *statusHost) whole() map[string]any {
	s.T.Helper()
	var a map[string]any
	if err := json.Unmarshal(s.Public(status.OpStatus, status.StatusArgs{Verbose: true}, true), &a); err != nil {
		s.T.Fatal(err)
	}
	return a
}

func (s *statusHost) away(table string) {
	s.T.Helper()
	if err := s.m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec("ALTER TABLE " + table + " RENAME TO away_" + table)
		return err
	}); err != nil {
		s.T.Fatal(err)
	}
}

func TestTheStatusLooksAtTheExtensionsAndTheFileHasWhatWasFoundLast(t *testing.T) {
	t.Parallel()
	s := newStatusHost(t)
	inFile := func() any {
		t.Helper()
		b, err := os.ReadFile(s.Layout.StatusJSON())
		if err != nil {
			t.Fatal(err)
		}
		var a map[string]any
		if err := json.Unmarshal(b, &a); err != nil {
			t.Fatal(err)
		}
		return a["extensions"].(map[string]any)["problem"]
	}
	if p := inFile(); p != nil {
		t.Errorf("the first file, before anybody looked: %v", p)
	}
	s.Advance(30 * time.Second) // nobody asks meanwhile
	if p := inFile(); !reflect.DeepEqual(p, []any{"bare"}) {
		t.Errorf("the next file: %v", p)
	}
	s.Restart()
	if p := s.whole()["extensions"].(map[string]any)["problem"]; !reflect.DeepEqual(p, []any{"bare"}) {
		t.Errorf("the first answer: %v", p)
	}
}

// The status is what a fault is looked for with, so a folder that does not answer holds
// it up for two seconds and no longer.
func TestTheStatusIsAnsweredWhileAnExtensionsFolderHangs(t *testing.T) {
	t.Parallel()
	s := newStatusHost(t)
	s.whole()
	s.reads = time.Hour
	first, second := s.asks(status.StatusArgs{Verbose: true}), s.asks(status.StatusArgs{})
	if first.OK || second.OK {
		t.Fatal("answered before the wait was over")
	}
	s.Advance(2 * time.Second)
	if !first.OK || !second.OK || !strings.Contains(string(first.Data), `"problem":["bare"]`) {
		t.Errorf("after two seconds: %v, %v, %s", first.OK, second.OK, first.Data)
	}
	if third := s.asks(status.StatusArgs{}); !third.OK {
		t.Error("the next one waits again")
	}
	before, _ := os.ReadFile(s.Layout.StatusJSON())
	s.Advance(time.Minute)
	if now, _ := os.ReadFile(s.Layout.StatusJSON()); string(now) == string(before) {
		t.Error("the file is not written meanwhile")
	}
	s.reads = 0
	s.Advance(time.Hour)
	if last := s.asks(status.StatusArgs{}); !last.OK {
		t.Error("not answered once the folder is back")
	}
}

// Each module that cannot read its part says so, in the JSON and in the texts.
func TestWhatAModuleCannotReadIsNamedByTheStatus(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		table, object string
		fields        []string
		short         string
	}{
		{"changes", "changes", []string{"pending"}, "The pending changes could not be read."},
		{"inbox_messages", "inbox", []string{"unclaimed", "failed", "unread", "unread_per_target", "new_sessions"}, "inbox unknown, from the inbox"},
		{"blocked_entries", "inbox", []string{"blocked"}, ""},
		{"extensions_installed", "extensions", []string{"problem"}, "extensions unknown, from the installed extensions"},
	} {
		s := newStatusHost(t)
		s.away(c.table)
		of := s.whole()[c.object].(map[string]any)
		for _, f := range c.fields {
			if v, there := of[f]; !there || v != nil || !strings.Contains(asText(of["not_read"]), `"`+f+`"`) {
				t.Errorf("without %s: %s.%s is %v, not read %v", c.table, c.object, f, v, of["not_read"])
			}
		}
		if text := s.asks(status.StatusArgs{}); !strings.Contains(string(text.Data), c.short) {
			t.Errorf("without %s the short text lacks %q: %s", c.table, c.short, text.Data)
		}
	}
	// Nothing is known of the extensions when their rows could not be read since the start.
	s := newStatusHost(t)
	s.away("extensions_installed")
	s.Restart()
	of := s.whole()["extensions"].(map[string]any)
	for _, f := range []string{"problem", "late_reports", "services"} {
		if of[f] != nil || !strings.Contains(asText(of["not_read"]), `"`+f+`"`) {
			t.Errorf("%s is %v, not read %v", f, of[f], of["not_read"])
		}
	}
	// One record that cannot be read makes nothing unknown of the others.
	s = newStatusHost(t)
	if err := coretest.ChangeExtension(s.Layout, "bare", func(r *extform.Row) { r.Unread = "its record x cannot be read" }); err != nil {
		t.Fatal(err)
	}
	s.whole()
	if of := s.whole()["extensions"].(map[string]any); asText(of) != `{"late_reports":[],"not_read":[],"problem":["bare"],"services":[]}` {
		t.Errorf("one record unread: %s", asText(of))
	}
	if text := string(s.asks(status.StatusArgs{}).Data); strings.Contains(text, "extensions unknown") || !strings.Contains(text, "extension problem: bare") {
		t.Errorf("one record unread, the short text: %s", text)
	}
}

// An extension's service that keeps ending is no event, as a folder's that stays down is: the
// status names the extension.
func TestAnExtensionWhoseServiceKeepsEndingIsNamedByTheStatusAndNoEvent(t *testing.T) {
	t.Parallel()
	s := &starts{t: t, claude: "/c/claude", env: []string{"PATH=/bin"}}
	s.Harness = coretest.New(t, coretest.Options{Folders: []string{"web"}, Before: s.pinger}, s,
		launch.New(launch.WithLoginShell(func(context.Context, string) ([]string, error) { return s.env, nil })),
		online.New(online.WithProbe(func(context.Context, string) error { return nil })), extensions.New(), status.New())
	short := func() string {
		t.Helper()
		r := s.Call(coretest.Terminal(), true, status.OpStatus, status.StatusArgs{})
		if !r.OK {
			t.Fatalf("%+v", r.Error)
		}
		return string(r.Data)
	}
	s.Advance(time.Minute)
	before := len(s.Events(true))
	if text := short(); strings.Contains(text, "extension problem") {
		t.Fatalf("before: %s", text)
	}
	for range 5 {
		if s.Keeper.PIDOf(pinger) == 0 {
			t.Fatal("it does not run")
		}
		s.Keeper.ExitOf(pinger, 1)
		s.Settle()
	}
	if text := short(); !strings.Contains(text, "extension problem: pinger") {
		t.Errorf("the status: %s", text)
	}
	// Beside it a folder's goes on ending in the same way, for longer than one may be down.
	for range 40 {
		for _, of := range []ipc.Service{pinger, ipc.Folder("web")} {
			if s.Keeper.PIDOf(of) != 0 {
				s.Keeper.ExitOf(of, 1)
			}
		}
		s.Advance(30 * time.Second)
	}
	if all := s.Events(true); len(all) != before+1 || !slices.ContainsFunc(all, func(e events.Event) bool { return e.Code == "folder_down" && e.Folder == "web" }) {
		t.Errorf("events: %+v", all)
	}
}

func asText(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestAnExtensionThatIsRemovedIsNotNamedAnyMore(t *testing.T) {
	t.Parallel()
	s := newStatusHost(t)
	s.whole()
	if err := s.m.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec("DELETE FROM extensions_installed"); return err }); err != nil {
		t.Fatal(err)
	}
	core.Extensions(s.m.c).Changed("bare")
	if v := s.m.c.Status().Host["extensions.problem"]; asText(v.Value) != "[]" || v.At.IsZero() {
		t.Errorf("%+v", v)
	}
}

// Who asks for the status looks at how the extensions stand, so their health checks run and
// what they say is waited for; the writing of the file is no look.
func TestTheStatusRunsTheHealthChecksAndItsFileDoesNot(t *testing.T) {
	t.Parallel()
	s := newStatusHost(t)
	dir := filepath.Join(s.Layout.Home, "share")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		manifest.File: `{"interface": 2, "name": "share", "version": "1.0.0", "brief": "b",
			"commands": [{"name": "list", "kind": "query", "brief": "b", "run": ["sh"]}], "health": {"run": ["sh", "./health.sh"], "timeout": "20s"}}`,
		"health.sh": `echo run >> "$NESTBOX_EXT_DIR/runs"; echo '{"state": "problem", "message": "asleep"}'`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := coretest.SaveExtension(s.Layout, "share", extform.Record{Source: extform.Source{Kind: extform.FromFolder, Address: dir}}); err != nil {
		t.Fatal(err)
	}
	s.m.c.Publish(facts.SetEnviron([]string{"PATH=/usr/bin:/bin"}))
	core.Extensions(s.m.c).Changed("share")
	s.Settle()
	s.Advance(5 * time.Minute)
	if _, err := os.Stat(filepath.Join(dir, "runs")); err == nil {
		t.Error("it ran while nobody looked")
	}
	if p := s.whole()["extensions"].(map[string]any)["problem"]; !reflect.DeepEqual(p, []any{"bare", "share"}) {
		t.Errorf("the answer names %v", p)
	}
	s.Advance(5 * time.Minute)
	if b, _ := os.ReadFile(filepath.Join(dir, "runs")); string(b) != "run\n" {
		t.Errorf("it ran %q", b)
	}
}
