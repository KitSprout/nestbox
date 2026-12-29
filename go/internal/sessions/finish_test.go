package sessions_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/sessions"
)

// defaultsOf is what a session's own changes must leave alone: the
// launch specifications every folder's service starts sessions from, and
// the settings files that hold the folder and host defaults.
func defaultsOf(t *testing.T, w *world) (specs []ipc.LaunchSpec, files map[string]string) {
	t.Helper()
	specs, missing := w.W.Specs()
	if len(missing) != 0 {
		t.Fatalf("specs missing: %v", missing)
	}
	files = map[string]string{}
	for _, p := range []string{w.Layout.HostSettings(), w.Layout.FolderSettings(),
		filepath.Join(w.Layout.ConfigDir, "settings.json")} {
		b, err := os.ReadFile(p)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		files[p] = string(b)
	}
	return specs, files
}

func TestAModelOrModeChangedInOneSessionChangesNoFolderOrHostDefault(t *testing.T) {
	t.Parallel()
	w := newWorldIn(t, "2.1.350", "acceptEdits", nil)
	specs, files := defaultsOf(t, w)
	if len(specs) == 0 || !strings.Contains(strings.Join(specs[0].Args, " "), "--permission-mode acceptEdits") {
		t.Fatalf("the folder's default mode is not in its launch specification: %+v", specs)
	}
	// The session is switched to plan mode and another model in the
	// app: every hook after that says so.
	changed := map[string]string{"model": "claude-haiku-4-5", "permission_mode": "plan"}
	w.Signal("web", "cse_a", "SessionStart", changed)
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "go", "model": "claude-haiku-4-5", "permission_mode": "plan"})
	w.Signal("web", "cse_a", "Stop", changed)
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other", "permission_mode": "plan"})
	w.Settle()
	w.Advance(time.Minute)
	nowSpecs, nowFiles := defaultsOf(t, w)
	if !reflect.DeepEqual(specs, nowSpecs) {
		t.Fatalf("the launch specifications changed:\nbefore %+v\nafter  %+v", specs, nowSpecs)
	}
	if !reflect.DeepEqual(files, nowFiles) {
		t.Fatalf("a settings file changed:\nbefore %v\nafter  %v", files, nowFiles)
	}
	// A new session of the folder starts from the folder's own default.
	w.Signal("web", "cse_b", "SessionStart", nil)
	after, _ := defaultsOf(t, w)
	if !reflect.DeepEqual(specs, after) {
		t.Fatal("a later session would start from changed defaults")
	}
}

func TestATitleChangeKeepsTheSessionsAddressAndIDEverywhere(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	w.Signal("web", "cse_b", "SessionStart", nil)
	before := w.whoami("cse_a")
	if before.Title == nil || *before.Title != "web/1" || before.Address == nil || *before.Address != "box/web/1" {
		t.Fatalf("start: %+v", before)
	}
	// The first prompt gives the title its topic.
	w.Signal("web", "cse_a", "UserPromptSubmit", map[string]string{"prompt": "Fix the failing build"})
	after := w.whoami("cse_a")
	if after.Title == nil || *after.Title == "web/1" || !strings.HasPrefix(*after.Title, "web/1 Fix") {
		t.Fatalf("the title did not change: %+v", after)
	}
	if plain(after.ID) != "cse_a" || *after.Address != "box/web/1" {
		t.Fatalf("the title change moved the identity: %+v", after)
	}
	// The list, the status and a later session use the same address.
	var found bool
	for _, e := range w.list(false) {
		if e.ID == "cse_a" {
			found = e.Address == "box/web/1" && e.Title == *after.Title
		}
	}
	if !found {
		t.Fatalf("the list: %+v", w.list(false))
	}
	if c, _ := w.c.Facts().Session("cse_a"); c.Address != "box/web/1" || c.Title != *after.Title {
		t.Fatalf("the fact: %+v", c)
	}
	// A resume (end, then start of the same session) is the same one.
	w.Signal("web", "cse_a", "SessionEnd", map[string]string{"reason": "other"})
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "resume"})
	again := w.whoami("cse_a")
	if *again.Address != "box/web/1" || *again.Title != *after.Title || len(w.list(true)) != 2 {
		t.Fatalf("after a resume: %+v, %d listed", again, len(w.list(true)))
	}
	if b := w.whoami("cse_b"); *b.Address != "box/web/2" {
		t.Fatalf("the next address: %+v", b)
	}
}

// pluginAheadWorld is a warden whose current plugin protocol is five later
// than the test's callers speak: their plugin is older than served.
func pluginAheadWorld(t *testing.T) *world {
	t.Helper()
	p := coretest.NewFakeProc()
	v := &versions{v: map[string]string{"web": "2.1.350", "docs": "2.1.350"}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "docs"}, PluginProtocol: api.PluginProtocol + 5,
		Before: func(layout.Layout) {}}, v, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p, c: v.c}
	w.serviceUp()
	return w
}

func TestOnAnOlderPluginSignalsAndToolsPauseAndTheFolderIsJudgedFromItsTranscriptAndProcess(t *testing.T) {
	t.Parallel()
	w := pluginAheadWorld(t)
	// A session's hook is acknowledged when queued and then refused by
	// the protocol check: nothing is recorded for it.
	w.Call(coretest.HookOf("web", "cse_q", "UserPromptSubmit"), false, coredecl.OpSignal,
		coredecl.SignalArgs{Event: "UserPromptSubmit"})
	if tr := w.Tool("web", "cse_q", sessions.ToolWhoami, struct{}{}); tr.OK || tr.Error == nil ||
		tr.Error.Code != api.CodePluginProtocol || tr.Error.Message == "" {
		t.Fatalf("an older plugin's tool: %+v", tr)
	}
	if got := w.list(true); len(got) != 0 {
		t.Fatalf("a refused signal registered a session: %+v", got)
	}
	if !w.W.Facts().PluginBehind(ipc.Folder("web")) {
		t.Fatal("the folder is not marked as needing a restart")
	}
	// Its session process runs a turn: busy while the copy shows the
	// turn under way, idle once the copy shows its end, with no signal at
	// all.
	w.sessionProc(700, "cse_q", coretest.Start)
	w.writeCopy("cse_q", recStart, recUser)
	w.Advance(20 * time.Second)
	if !w.busy("web") {
		t.Fatal("a turn under way in the copy leaves the folder idle")
	}
	w.writeCopy("cse_q", recStart, recUser, recResult)
	w.Advance(6 * time.Second)
	if w.busy("web") {
		t.Fatal("a turn the copy shows ended keeps the folder busy")
	}
	// After its restart the plugin speaks the served protocol: all works.
	req, _ := api.NewRequest(coredecl.OpSignal, "", coredecl.SignalArgs{Event: "SessionStart"})
	req.PV = api.PluginProtocol + 5
	var got *api.Response
	w.W.Request(coretest.HookOf("web", "cse_q", "SessionStart"), req, func(r api.Response) { got = &r })
	w.Settle()
	if got == nil || !got.OK || w.W.Facts().PluginBehind(ipc.Folder("web")) {
		t.Fatalf("after the restart: %+v", got)
	}
}
