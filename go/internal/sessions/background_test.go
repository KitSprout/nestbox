package sessions_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/core/socket"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

const ownID = "0a1b2c3d-11"

// opens has nestbox open a session of web, as the module that does it says so.
func (w *world) opens(id string, pid int, words string) opened.Session {
	w.t.Helper()
	s := opened.Session{ID: id, Folder: "web", PID: pid, Start: w.c.Now(), Run: "run of " + id}
	if err := w.c.Tx(func(tx *store.Tx) error {
		n, err := core.Book(w.c).Name(tx, "web", words)
		if err != nil {
			return err
		}
		s.Address = n.Address
		return core.Book(w.c).Record(tx, s, n, "2.1.358", w.c.Now())
	}); err != nil {
		w.t.Fatal(err)
	}
	core.Opened(w.c).Known(s)
	w.c.Notify(core.NotifySessionOpened, s)
	w.Settle()
	return s
}

// signalOf sends a hook signal of a session that nestbox opened.
func (w *world) signalOf(id, event string, payload any) {
	w.t.Helper()
	raw, _ := json.Marshal(payload)
	c := coretest.HookOf("web", id, event)
	c.Background = true
	if r := w.Call(c, false, coredecl.OpSignal, coredecl.SignalArgs{Event: event, Payload: raw}); !r.OK {
		w.t.Fatalf("%s: %+v", event, r.Error)
	}
	w.Settle()
}

func (w *world) one(id string) entry {
	w.t.Helper()
	for _, e := range w.list(true) {
		if e.ID == id {
			return e
		}
	}
	w.t.Fatalf("no session %s", id)
	return entry{}
}

// It has the folder's next number, its address first in its title and nestbox's line as
// a turn that is not the user's; the hooks give it no other title.
func TestASessionThatNestboxOpenedIsListedAsItsFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.Signal("web", "cse_a", "SessionStart", nil)
	s := w.opens(ownID, 900, "the build\x00is\x1b\nred since the last change of the makefile")
	const title = "web/2 the build is red since the last change"
	if s.Address != "box/web/2" {
		t.Errorf("address %s", s.Address)
	}
	w.signalOf(ownID, "SessionStart", map[string]any{"session_id": ownID})
	if f, _ := w.c.Facts().Session(ownID); f.HookTitle != "" || !f.Background {
		t.Errorf("%+v", f)
	}
	w.signalOf(ownID, "UserPromptSubmit", map[string]any{"session_id": ownID, "prompt": question.DeliveryLine(1, "k3x")})
	e := w.one(ownID)
	if e.Kind != "background" || e.State != "active" || e.Activity != "working" || e.Turns != 0 || e.Title != title || e.Folder != "web" {
		t.Errorf("%+v", e)
	}
	w.signalOf(ownID, "Stop", map[string]any{"session_id": ownID})
	w.signalOf(ownID, "UserPromptSubmit", map[string]any{"session_id": ownID, "prompt": "and now fix it"})
	if f, _ := w.c.Facts().Session(ownID); f.HookTitle != "" || w.one(ownID).Turns != 1 || w.one(ownID).Title != title {
		t.Errorf("after the user's word: %+v, hook title %q", w.one(ownID), f.HookTitle)
	}
	b, _ := json.Marshal(w.c.Status().Folders["web"]["sessions"].Value)
	if strings.Count(string(b), `"id"`) != 2 {
		t.Errorf("status %s", b)
	}
}

// It holds up no restart of the service, and the service's end is not its own; nor is
// its folder's being disabled.
func TestASessionThatNestboxOpenedAndTheServiceDoNotTouchEachOther(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.opens(ownID, 900, "")
	w.signalOf(ownID, "UserPromptSubmit", map[string]any{"session_id": ownID, "prompt": "hello"})
	w.Advance(time.Minute) // looks at the service's processes, of which it is none
	if e := w.one(ownID); e.Activity != "working" {
		t.Errorf("a look at the service's processes changed it: %+v", e)
	}
	if w.busy("web") || !w.c.Facts().BusyOpened("web") {
		t.Error("it keeps the folder's service busy, or its turn is not known")
	}
	if n := len(w.c.Facts().ServiceSessions("web")); n != 0 || len(w.c.Facts().Sessions("web")) != 1 {
		t.Errorf("%d sessions of the service", n)
	}
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateStopped, Since: w.c.Now()})
	w.Settle()
	w.SetEnabled("web", false)
	if e := w.one(ownID); e.State != "active" || e.Activity != "working" {
		t.Errorf("the service stopped: %+v", e)
	}
	if lines := w.c.Impact("web", core.ImpactDisable); len(lines) != 0 {
		t.Errorf("disabling ends %q", lines)
	}
	if lines := w.c.Impact("web", core.ImpactRemove); len(lines) != 1 || lines[0] != "1 session that nestbox opened ends and is archived" {
		t.Errorf("removal %q", lines)
	}
	// A turn without a signal for too long has ended as any other; the session goes on.
	w.Advance(5 * time.Hour)
	if e := w.one(ownID); e.State != "active" || e.Activity != "idle" {
		t.Errorf("hours later: %+v", e)
	}
}

func TestASessionThatNestboxOpenedEndsWithItsProcess(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name     string
		hook     bool // SessionEnd came before
		archived bool
		state    string
	}{{"gone", false, false, "ended"}, {"ended by itself", true, false, "ended"}, {"archived", true, true, "archived"},
		{"archived without a hook", false, true, "archived"}} {
		w := newWorld(t, "2.1.358", nil)
		s := w.opens(ownID, 900, "")
		w.signalOf(ownID, "UserPromptSubmit", map[string]any{"session_id": ownID, "prompt": "hello"})
		if c.hook {
			w.signalOf(ownID, "SessionEnd", map[string]any{"session_id": ownID, "reason": "other"})
		}
		core.Opened(w.c).Gone(s)
		w.c.Notify(core.NotifySessionGone, opened.Ended{ID: s.ID, Address: s.Address, Archived: c.archived})
		w.Settle()
		if e := w.one(ownID); e.State != c.state || e.Activity != "" {
			t.Errorf("%s: %+v", c.name, e)
		}
		if _, there := w.c.Facts().Session(ownID); there {
			t.Errorf("%s: it is still known as active", c.name)
		}
	}
}

// After a start of the warden one that still runs goes on; one of which no process is
// known has ended.
func TestAStartEndsTheSessionsOfWhichNoProcessIsKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.opens(ownID, 900, "")
	w.Restart()
	w.Settle()
	if e := w.one(ownID); e.State != "ended" {
		t.Errorf("%+v", e)
	}
}

// A signal that its hook spooled before the session was known waits for that.
func TestASpooledSignalWaitsForItsSessionToBeKnown(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	core.Opened(w.c).Begin("box/web/1", "/srv/web")
	at := w.c.Now()
	sp := socket.Spooled{Event: "UserPromptSubmit", ID: "s1", At: at, Payload: json.RawMessage(`{"session_id":"` + ownID + `","prompt":"hello"}`),
		Ancestors: []socket.SpooledAncestor{{PID: 901, PPID: 900, Start: at}, {PID: 900, PPID: 899, Start: at}}}
	if r := w.c.ReplaySignal(sp); r != core.ReplayLater {
		t.Fatalf("before: %v", r)
	}
	w.opens(ownID, 900, "")
	if r := w.c.ReplaySignal(sp); r != core.ReplayPlaced {
		t.Fatalf("after: %v", r)
	}
	if e := w.one(ownID); e.Activity != "working" {
		t.Errorf("%+v", e)
	}
}

// The spool keeps the file of such a signal, and the others are taken meanwhile.
func TestASignalThatWaitsHoldsNoOtherUp(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	core.Opened(w.c).Begin("box/web/9", "/srv/web")
	writeSpool(t, w.Layout, "s2", "SessionStart", w.c.Now(), "cse_b", map[string]any{})
	b := `{"v":1,"id":"s1","event":"Stop","t":"` + w.c.Now().Format(time.RFC3339Nano) + `","ancestors":[{"pid":900,"ppid":899,"start":"` +
		w.c.Now().Format(time.RFC3339Nano) + `"}]}`
	if err := os.WriteFile(filepath.Join(w.Layout.Spool(), "s1.json"), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
	w.Advance(time.Minute)
	if left := spoolFiles(t, w.Layout); len(left) != 1 || !strings.HasSuffix(left[0], "s1.json") {
		t.Fatalf("spool %v", left)
	}
	if _, ok := w.c.Facts().Session("cse_b"); !ok {
		t.Error("the service's session is not there")
	}
	core.Opened(w.c).GiveUp("box/web/9")
	w.Advance(time.Minute)
	if left := spoolFiles(t, w.Layout); len(left) != 0 {
		t.Errorf("spool %v", left)
	}
}

// Its account, version and history are kept as those of a service's session.
func TestTheRecordOfASessionThatNestboxOpenedNamesItsClaudeCode(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.330", nil)
	s := w.opens(ownID, 900, "")
	version := func() string {
		out := ""
		_ = w.c.Tx(func(tx *store.Tx) error {
			recs, err := records.Sessions(w.c, tx)
			for _, r := range recs {
				if r.ID == ownID {
					out = r.Claude
				}
			}
			return err
		})
		return out
	}
	if v := version(); v != "2.1.358" {
		t.Errorf("it runs %q", v)
	}
	core.Opened(w.c).Gone(s)
	w.c.Notify(core.NotifySessionGone, opened.Ended{ID: ownID})
	w.Settle()
	if v := version(); v != "" {
		t.Errorf("ended, it runs %q", v)
	}
}

// What its hooks still send once its folder is removed changes nothing of it.
func TestASessionOfARemovedFolderStaysOne(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	s := w.opens(ownID, 900, "")
	w.signalOf(ownID, "UserPromptSubmit", map[string]any{"session_id": ownID, "prompt": "hello"})
	w.RemoveFolder("web")
	w.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: "/srv/web"})
	w.Settle()
	for _, ev := range []string{"Stop", "SessionEnd"} {
		w.signalOf(ownID, ev, map[string]any{"session_id": ownID, "reason": "other"})
		if e := w.one(ownID); e.State != "folder_removed" {
			t.Errorf("after %s: %+v", ev, e)
		}
		if _, there := w.c.Facts().Session(ownID); there {
			t.Errorf("after %s it is known as active", ev)
		}
	}
	core.Opened(w.c).Gone(s)
	w.c.Notify(core.NotifySessionGone, opened.Ended{ID: ownID})
	w.Settle()
	if e := w.one(ownID); e.State != "folder_removed" {
		t.Errorf("ended: %+v", e)
	}
}

func TestASessionThatIsKnownOnlyAfterItsFoldersRemovalIsOneOfARemovedFolder(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	w.c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{Known: []records.KnownFolder{{Short: "web", Path: "/srv/web", Retired: true}}}, nil
	}))
	w.opens(ownID, 900, "")
	if e := w.one(ownID); e.State != "folder_removed" {
		t.Errorf("%+v", e)
	}
}

// While one is being opened, and until its first prompt, it is busy for a removal: it was
// opened for a turn. One that does not come holds nothing up for long.
func TestASessionThatIsBeingOpenedIsBusyForItsFoldersRemoval(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "2.1.358", nil)
	want := func(when string, busy bool) {
		t.Helper()
		if got := w.c.Facts().BusyOpened("web"); got != busy {
			t.Errorf("%s: %v", when, got)
		}
	}
	begin := func(address string) {
		core.Opened(w.c).Begin(address, "/web")
		w.c.Notify(core.NotifySessionOpening, address)
		w.Settle()
	}
	want("before", false)
	begin("box/web/1")
	want("being opened", true)
	core.Opened(w.c).GiveUp("box/web/1")
	w.c.Notify(core.NotifySessionGone, opened.Ended{Address: "box/web/1"})
	w.Settle()
	want("not opened", false)
	w.opens(ownID, 900, "")
	want("before its first prompt", true)
	w.Advance(31 * time.Second)
	want("without one", false)
}
