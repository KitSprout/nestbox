package core_test

import (
	"encoding/json"
	"errors"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

var codeNoted = events.Define("sample_noted", events.Record, events.Doc("A sample matter for the transaction tests."))

// noteModule has a table of its own and an event code, for writing and
// emitting in one transaction.
func noteModule() *testModule {
	return &testModule{name: "notes",
		declare: func(d *decl.Decl) {
			d.Code(codeNoted)
			d.Table("notes_items")
			d.Migration(decl.Migration{Version: 1, SQL: "CREATE TABLE notes_items (name TEXT NOT NULL)"})
		},
		start: func(c core.Core) error {
			c.On(core.OnIdle("tidy", func(ipc.Service, json.RawMessage) {}))
			return nil
		}}
}

func countNotes(t *testing.T, c core.Core) int {
	t.Helper()
	var n int
	if err := c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow("SELECT COUNT(*) FROM notes_items").Scan(&n)
	}); err != nil {
		t.Fatal(err)
	}
	return n
}

// Every core service a module calls inside its transaction joins that
// transaction instead of waiting for it (the database has one connection),
// the events store's own forms included; what the services change is kept
// only when the transaction commits.
func TestCoreServicesCalledInsideATransactionJoinIt(t *testing.T) {
	m := noteModule()
	k := newModeKind()
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m, k)
	var proposed change.Proposed
	err := m.c.Tx(func(tx *store.Tx) error {
		if _, err := tx.Exec("INSERT INTO notes_items (name) VALUES ('one')"); err != nil {
			return err
		}
		m.c.Emit(codeNoted, events.Occurrence{What: "noted one", Key: "one"})
		if _, err := m.c.Events().Emit(t.Context(), codeNoted, events.Occurrence{What: "noted two", Key: "two"}); err != nil {
			return err
		}
		m.c.Resolve(codeNoted, "", "two")
		m.c.Services().Hold(ipc.Folder("web"), "testing")
		m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Callback, Name: "tidy"})
		if err := m.c.Tx(func(inner *store.Tx) error {
			_, err := inner.Exec("INSERT INTO notes_items (name) VALUES ('two')")
			return err
		}); err != nil {
			return err
		}
		var err error
		proposed, err = k.c.Changes().Propose(change.Proposal{Kind: "start_mode", Content: json.RawMessage(`{"folder":"web","mode":"plan"}`),
			Caller: coretest.Terminal()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if n := countNotes(t, m.c); n != 2 {
		t.Fatalf("%d rows, want 2", n)
	}
	if ev := h.EventsOf("sample_noted"); len(ev) != 2 {
		t.Fatalf("events %+v", ev)
	}
	if hs := h.W.Holds(ipc.Folder("web")); len(hs) != 1 || hs[0].Reason != "testing" {
		t.Fatalf("holds %+v", hs)
	}
	if ws := h.W.Waits(ipc.Folder("web")); len(ws) != 1 {
		t.Fatalf("waits %+v", ws)
	}
	if r := h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: proposed.ID}); !r.OK {
		t.Fatalf("the proposed change is not recorded: %+v", r.Error)
	}

	// A transaction that is rolled back keeps none of it.
	err = m.c.Tx(func(tx *store.Tx) error {
		tx.Exec("INSERT INTO notes_items (name) VALUES ('three')")
		m.c.Emit(codeNoted, events.Occurrence{What: "noted three", Key: "three"})
		m.c.Services().Hold(ipc.Folder("web"), "rolled_back")
		m.c.Services().Release(ipc.Folder("web"), "testing")
		m.c.Services().CancelWait(ipc.Folder("web"), whenidle.Callback, "tidy")
		return errors.New("changed my mind")
	})
	if err == nil {
		t.Fatal("the transaction's error was lost")
	}
	h.Settle()
	if n := countNotes(t, m.c); n != 2 {
		t.Fatalf("%d rows after the rollback, want 2", n)
	}
	if ev := h.EventsOf("sample_noted"); len(ev) != 2 {
		t.Fatalf("events after the rollback %+v", ev)
	}
	if hs := h.W.Holds(ipc.Folder("web")); len(hs) != 1 || hs[0].Reason != "testing" {
		t.Fatalf("holds after the rollback %+v", hs)
	}
	if ws := h.W.Waits(ipc.Folder("web")); len(ws) != 1 {
		t.Fatalf("waits after the rollback %+v", ws)
	}
	h.Restart()
	if hs := h.W.Holds(ipc.Folder("web")); len(hs) != 1 || hs[0].Reason != "testing" {
		t.Fatalf("holds after a warden restart %+v", hs)
	}
}
