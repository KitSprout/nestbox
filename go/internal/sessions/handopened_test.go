package sessions_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
)

// whoamiByHand is the answer of whoami in the session named session, opened by
// hand, whose process runs in dir.
func (w *world) whoamiByHand(session, dir string) (id sessions.Identity, r api.Response) {
	w.t.Helper()
	r = w.Call(coretest.HandToolOf(session, dir), false, coredecl.OpToolCall,
		coredecl.ToolCallArgs{Name: sessions.ToolWhoami, Args: json.RawMessage(`{}`)})
	if r.OK {
		w.Decode(r, &id)
	}
	return id, r
}

// claudeAt is a Claude Code process that no service holds.
func (w *world) claudeAt(pid int, start time.Time) {
	w.proc.Add(proc.Info{PID: pid, PPID: 1, Start: start, Exe: "/usr/local/bin/claude", Args: []string{"claude"}})
}

func TestASessionOpenedByHandIsPlacedByTheFolderItsProcessRunsInAndIsNotListed(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.claudeAt(777, coretest.Start)
	for _, c := range []struct{ dir, folder string }{
		{"/srv/web/sub", "web"}, {"/srv/docs", "docs"}, {"/srv/entry", "entry"}, {"/srv", ""}, {"/srv/website", ""}, {"/elsewhere", ""}, {"", ""},
	} {
		id, r := w.whoamiByHand("pid:777", c.dir)
		if !r.OK {
			t.Fatalf("in %q: %+v", c.dir, r.Error)
		}
		if plain(id.Folder) != c.folder {
			t.Errorf("in %q: folder %q, want %q", c.dir, plain(id.Folder), c.folder)
		}
		if id.ID != nil || id.Address != nil || id.Title != nil || id.Model != nil || id.StartedAt != nil || id.Context != nil || id.TranscriptPath != nil {
			t.Errorf("in %q it tells what only a hook does: %+v", c.dir, id)
		}
		if id.Host != "box" || id.Now == "" {
			t.Errorf("in %q: %+v", c.dir, id)
		}
	}
	if l := w.list(true); len(l) != 0 {
		t.Fatalf("listed: %+v", l)
	}
}

func TestAHookOfASessionOpenedByHandRecordsNoSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	for _, ev := range []string{"SessionStart", "UserPromptSubmit"} {
		if r := w.Call(coretest.HandHookOf("pid:777", ev), false, coredecl.OpSignal,
			coredecl.SignalArgs{Payload: json.RawMessage(`{"cwd":"/srv/web","session_id":"local-1"}`)}); !r.OK {
			t.Fatalf("%s: %+v", ev, r.Error)
		}
	}
	w.Settle()
	if l := w.list(true); len(l) != 0 || w.busy("web") {
		t.Fatalf("listed: %+v", l)
	}
}

func TestASessionNestboxClaudeOpenedIsKnownByItsRecordWhereverItGoes(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1"})
	w.claudeAt(900, coretest.Start)
	for dir, folder := range map[string]string{"/srv/web": "web", "/srv/docs/x": "docs", "/elsewhere": ""} {
		id, r := w.whoamiByHand("pid:900", dir)
		if !r.OK || plain(id.ID) != "local-1" || plain(id.Folder) != folder || id.StartedAt == nil || id.Address != nil {
			t.Errorf("in %s: %+v %+v", dir, id, r.Error)
		}
	}
	// The process id is given to another program, before nestbox looks again.
	w.claudeAt(900, coretest.Start.Add(time.Hour))
	if id, r := w.whoamiByHand("pid:900", "/srv/web"); !r.OK || id.ID != nil || plain(id.Folder) != "web" {
		t.Errorf("another process: %+v %+v", id, r.Error)
	}
}

func TestARecordNamedByAProcessIsNotTakenForALaterOneOfTheSameID(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web"})
	w.claudeProc(900, coretest.Start, "")
	if id, r := w.whoamiByHand("pid:900", "/srv/web"); !r.OK || plain(id.ID) != "pid:900" {
		t.Fatalf("%+v %+v", id, r.Error)
	}
	w.claudeProc(900, w.Clock.Now().Add(time.Hour), "another start")
	if id, r := w.whoamiByHand("pid:900", "/srv/web"); !r.OK || id.ID != nil || id.StartedAt != nil {
		t.Fatalf("another process: %+v %+v", id, r.Error)
	}
}

func TestASessionOpenedWithHooksIsKnownByItsRecordAndNoProcessAfterItIs(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.claudeAt(777, coretest.Start)
	handSignals(t, w)("SessionStart", map[string]string{"cwd": "/srv/web/sub", "session_id": "local-1"})
	if id, r := w.whoamiByHand("pid:777", "/srv/docs"); !r.OK || plain(id.ID) != "local-1" || plain(id.Folder) != "docs" {
		t.Fatalf("%+v %+v", id, r.Error)
	}
	w.claudeAt(777, w.Clock.Now().Add(time.Hour))
	if id, r := w.whoamiByHand("pid:777", "/srv/docs"); !r.OK || id.ID != nil {
		t.Fatalf("another process: %+v %+v", id, r.Error)
	}
}

func TestAServicesSessionLeftWithoutItsServiceIsNoneOpenedByHand(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_s", "SessionStart", map[string]string{"session_id": "local-s"})
	w.Signal("web", "pid:701", "SessionStart", nil)
	w.Settle()
	for _, s := range []string{"cse_s", "pid:701"} {
		if _, r := w.whoamiByHand(s, "/srv/web"); r.OK || !strings.Contains(r.Error.Error(), "Only the hook program and the tool process") {
			t.Errorf("%s: %+v", s, r)
		}
	}
	// A later process with the id of that one is not it.
	w.claudeAt(701, w.Clock.Now().Add(time.Hour))
	if id, r := w.whoamiByHand("pid:701", "/srv/web"); !r.OK || plain(id.Folder) != "web" {
		t.Errorf("another process: %+v %+v", id, r.Error)
	}
}
