package sessions_test

import (
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
	"nestbox/internal/store"
)

// open lists a session as nestbox claude does, from the process pid.
func (w *world) open(pid int, start time.Time, a sessions.OpenedArgs) api.Response {
	w.t.Helper()
	w.proc.Add(proc.Info{PID: pid, PPID: 1, Start: start, Exe: "/usr/local/bin/nestbox", Args: []string{"nestbox", "claude"}})
	c := coretest.Terminal()
	c.PID = pid
	r := w.Call(c, true, sessions.OpOpened, a)
	w.Settle()
	return r
}

func (w *world) entryOf(id string) *entry {
	w.t.Helper()
	for _, e := range w.list(true) {
		if e.ID == id {
			return &e
		}
	}
	return nil
}

func TestASessionNestboxClaudeOpensIsListedUntilItsProcessEnds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, id, listed string }{
		{"with the id it starts with", "local-1", "local-1"}, {"with no id known", "", "pid:900"},
	} {
		w := newWorld(t, "2.1.356", nil)
		if r := w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web/src", SessionID: c.id, Version: "2.1.356"}); !r.OK {
			t.Fatalf("%s: %+v", c.name, r.Error)
		}
		e := w.entryOf(c.listed)
		if e == nil || e.Folder != "web" || e.Kind != "by_hand" || e.State != "active" || e.Entry.Activity != nil || e.Entry.Turns != nil || e.Address != "" {
			t.Fatalf("%s: listed as %+v", c.name, e)
		}
		if w.c.Facts().Busy(ipc.Folder("web")) {
			t.Fatalf("%s: it makes its folder busy", c.name)
		}
		w.Restart()
		w.Advance(time.Minute)
		if e := w.entryOf(c.listed); e == nil || e.State != "active" {
			t.Fatalf("%s: after a restart of the warden %+v", c.name, e)
		}
		w.proc.Remove(900)
		w.Advance(time.Minute)
		if e := w.entryOf(c.listed); e == nil || e.State != "ended" || e.EndedAt == nil {
			t.Fatalf("%s: once its process ended %+v", c.name, e)
		}
	}
}

func TestAProcessIdGivenAgainIsAnotherSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1"})
	w.open(901, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web"})
	later := coretest.Start.Add(time.Hour)
	for _, pid := range []int{900, 901} {
		w.proc.Add(proc.Info{PID: pid, PPID: 1, Start: later, Exe: "/bin/sleep", Args: []string{"sleep"}})
	}
	w.Advance(time.Minute)
	for _, id := range []string{"local-1", "pid:901"} {
		if s := w.stateOf(id); s != "ended" {
			t.Fatalf("%s is %s though its process id was given to another process", id, s)
		}
	}
	w.open(901, later, sessions.OpenedArgs{Dir: "/srv/docs"})
	if e := w.entryOf("pid:901"); e == nil || e.State != "active" || e.Folder != "docs" || e.EndedAt != nil ||
		!e.StartedAt.After(coretest.Start) {
		t.Fatalf("the new session of the same process id: %+v", e)
	}
}

func TestNestboxClaudeNeverTakesAServiceSessionsRow(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.Signal("web", "cse_a", "SessionStart", map[string]string{"source": "startup"})
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "cse_a"})
	if e := w.entryOf("cse_a"); e == nil || e.Kind != "service" || e.Address == "" {
		t.Fatalf("the service's session is now %+v", e)
	}
	if e := w.entryOf("pid:900"); e == nil || e.Kind != "by_hand" {
		t.Fatalf("the opened one: %+v", e)
	}
}

func TestOnlyAListedFolderAndAPersonsTerminalListAnOpenedSession(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	if r := w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/elsewhere"}); r.OK || r.Error.Code != api.CodeNotFound {
		t.Fatalf("outside every listed folder: %+v", r)
	}
	if r := w.Call(coretest.Other(), false, sessions.OpOpened, sessions.OpenedArgs{Dir: "/srv/web"}); r.OK {
		t.Fatal("a command a session runs listed a session")
	}
}

func TestTheVersionAnOpenedSessionRunsIsToldToTheOtherModules(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1", Version: "2.1.350"})
	var got []records.SessionRecord
	if err := w.c.Tx(func(tx *store.Tx) (err error) { got, err = records.Sessions(w.c, tx); return }); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Claude != "2.1.350" || !got[0].Active {
		t.Fatalf("records %+v", got)
	}
}

// claudeProc is the opened session's process once it became Claude Code.
func (w *world) claudeProc(pid int, start time.Time, run string) {
	w.proc.Add(proc.Info{PID: pid, PPID: 1, Start: start, Run: run, Exe: "/d/versions/claude/2.1.350/claude", Args: []string{"/d/versions/claude/2.1.350/claude"}})
}

// On Linux a process's start is worked out from the boot time, which moves
// when the clock is set: the next warden reads another start for the same
// process.
func TestAnOpenedSessionStaysActiveWhenTheClockWasSet(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1", Version: "2.1.350"})
	w.claudeProc(900, coretest.Start.Add(3*time.Hour), coretest.Start.String())
	w.Restart()
	w.Advance(time.Minute)
	if s := w.stateOf("local-1"); s != "active" {
		t.Fatalf("the running session is %s", s)
	}
	w.proc.Remove(900)
	w.Advance(time.Minute)
	if s := w.stateOf("local-1"); s != "ended" {
		t.Fatalf("once closed it is %s", s)
	}
}

// versionHeld is the Claude Code version the session's record gives the other
// modules.
func (w *world) versionHeld(id string) string {
	w.t.Helper()
	var got []records.SessionRecord
	c := w.v.c
	if err := c.Tx(func(tx *store.Tx) (err error) { got, err = records.Sessions(c, tx); return }); err != nil {
		w.t.Fatal(err)
	}
	for _, r := range got {
		if r.ID == id {
			return r.Claude
		}
	}
	return "no record"
}

func TestAnOpenedSessionHoldsItsVersionWhileItRunsAlsoOnceItsFolderIsRemoved(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/docs", SessionID: "local-1", Version: "2.1.350"})
	w.claudeProc(900, coretest.Start, "")
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "docs", Path: "/srv/docs"})
	w.Settle()
	if v := w.versionHeld("local-1"); v != "2.1.350" {
		t.Fatalf("its folder removed: %q", v)
	}
	w.Restart()
	w.Advance(time.Minute)
	if v := w.versionHeld("local-1"); v != "2.1.350" {
		t.Fatalf("after a restart of the warden: %q", v)
	}
	w.proc.Remove(900)
	w.Advance(time.Minute)
	if v := w.versionHeld("local-1"); v != "" {
		t.Fatalf("once closed: %q", v)
	}
	if s := w.stateOf("local-1"); s != "folder_removed" {
		t.Fatalf("state %s", s)
	}
}

// Process ids come round again, after a reboot above all: another Claude Code
// with the session's id is not the session.
func TestAnOpenedSessionEndsWhenAnotherClaudeCodeHasItsProcessID(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1", Version: "2.1.350"})
	w.claudeProc(900, coretest.Start.Add(time.Hour), "another start")
	w.Restart()
	w.Advance(time.Minute)
	if s := w.stateOf("local-1"); s != "ended" {
		t.Fatalf("the session is %s", s)
	}
}

func TestAHookFromAnotherProcessTakesTheOpenedSessionsVersionAway(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.356", nil)
	w.open(900, coretest.Start, sessions.OpenedArgs{Dir: "/srv/web", SessionID: "local-1", Version: "2.1.350"})
	w.proc.Add(proc.Info{PID: 901, PPID: 1, Start: coretest.Start, Args: []string{"claude", "--resume", "local-1"}})
	if r := w.Call(coretest.HandHookOf("pid:901", "SessionStart"), false, coredecl.OpSignal,
		coredecl.SignalArgs{Payload: []byte(`{"session_id":"local-1","cwd":"/srv/web"}`)}); !r.OK {
		t.Fatalf("the hook: %+v", r.Error)
	}
	w.Settle()
	if v := w.versionHeld("local-1"); v != "" {
		t.Fatalf("resumed outside nestbox it holds %q", v)
	}
}
