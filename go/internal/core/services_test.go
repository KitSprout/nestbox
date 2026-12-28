package core_test

import (
	"encoding/json"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/services"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// recorded is a warden with the folder web and a module that may ask for anything.
type recorded struct {
	*coretest.Harness
	t *testing.T
	m *testModule
}

func newRecorded(t *testing.T) *recorded {
	exe := "/c/claude"
	m := exeModule(&exe)
	return &recorded{coretest.New(t, coretest.Options{Folders: []string{"web"}}, m), t, m}
}

func (r *recorded) want(of ipc.Service, restarts, short int) services.Record {
	r.t.Helper()
	rec, ok := r.m.c.Services().Record(of)
	if !ok || rec.Restarts != restarts || rec.ShortEnds != short {
		r.t.Fatalf("%v: restarts %d, short runs in a row %d; want %d and %d (%+v)", of, rec.Restarts, rec.ShortEnds, restarts, short, rec)
	}
	return rec
}

func (r *recorded) rows() string {
	r.t.Helper()
	out := ""
	if err := r.m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT service_kind || '/' || service_name || ' ' || rowid FROM services ORDER BY 1`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out += s + "\n"
		}
		return rows.Err()
	}); err != nil {
		r.t.Fatal(err)
	}
	return out
}

func TestEachServiceHasARecordThatOutlivesTheWarden(t *testing.T) {
	r := newRecorded(t)
	web, entry := ipc.Folder("web"), ipc.Folder("entry")
	r.want(web, 0, 0)
	r.Keeper.Exit("web", 3)
	r.Advance(time.Minute)
	r.Keeper.Exit("web", 4)
	r.Settle()
	was := r.want(web, 2, 2)
	if *was.ExitCode != 4 || was.Asked || !was.Ended.Equal(r.Clock.Now()) || !was.Started.Equal(r.Clock.Now()) {
		t.Fatalf("%+v", was)
	}
	r.want(entry, 0, 0)
	rows := r.rows()
	r.Restart()
	r.Advance(5 * time.Minute) // health answers
	now := r.want(web, 2, 2)
	if !now.Started.Equal(was.Started) || !now.Ended.Equal(was.Ended) || *now.ExitCode != 4 || now.Asked {
		t.Fatalf("after a restart of the warden %+v, before %+v", now, was)
	}
	if got := r.rows(); got != rows {
		t.Fatalf("written again without a change:\n%swas\n%s", got, rows)
	}
	r.Advance(5 * time.Minute)
	r.want(web, 2, 0) // the run has lasted
	r.RestartKeeper()
	r.want(web, 2, 0) // a start by a new keeper is none that followed an end of its own
	r.want(entry, 0, 0)
}

// What the keeper noted while no warden listened, and its own count, come together
// to what happened.
func TestEndsWhileNoWardenRanAreCountedOnce(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.W.Close()
	code, at := 7, r.Clock.Now().Add(time.Second)
	noted := ipc.ServiceProc{Service: web, State: ipc.StateExited, PID: r.Keeper.PID("web"), Start: r.Clock.Now(), Since: at, ExitCode: &code}
	r.Keeper.Records(ipc.Record{At: at, Kind: ipc.RecordServiceExited, Service: &web, Proc: &noted})
	r.Keeper.Exit("web", code)
	r.Restart()
	if rec := r.want(web, 1, 1); !rec.Ended.Equal(at) || *rec.ExitCode != code {
		t.Fatalf("%+v", rec)
	}
	r.Restart()
	r.want(web, 1, 1)
}

func TestOnlyWhatTheUserAskedForIsARestartOnPurpose(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	restart := func(purpose, now bool) {
		r.m.c.Services().WhenIdle(web, whenidle.Action{Kind: whenidle.Restart, Reason: "r", OnPurpose: purpose, Now: now})
		r.Settle()
	}
	busy := func(on bool) {
		r.m.c.Publish(facts.SetBusy(facts.BusySessions, web, on))
		r.Settle()
	}
	crash := func() {
		r.Keeper.Exit("web", 1)
		r.Settle()
	}
	busy(false)
	restart(false, false)
	r.want(web, 0, 0) // nestbox's own restart is none that followed an end of its own
	crash()
	r.want(web, 1, 1)
	restart(false, true)
	r.want(web, 1, 1) // and leaves the figures
	restart(true, true)
	r.want(web, 0, 0)
	crash()
	r.want(web, 1, 1)

	// A restart the user asked for waits, over another warden and a restart that
	// nestbox has a reason for; it counts once it is carried out.
	busy(true)
	restart(true, false)
	r.want(web, 1, 1)
	restart(false, false) // the same action, with a newer reason
	r.Restart()
	busy(true)
	r.want(web, 1, 1)
	busy(false)
	r.want(web, 0, 0)

	crash()
	r.want(web, 1, 1)
	busy(true)
	restart(true, false)
	restart(false, true) // carries out what waits with it
	r.want(web, 0, 0)
	r.Keeper.Exit("web", 1)
	r.Settle()
	r.want(web, 1, 1)
}

func TestAnApplyThatLeavesTheSpecAsItIsBeginsNothingAnew(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.m.c.On(core.OnIdle("applied", func(ipc.Service, json.RawMessage) {}))
	r.Keeper.Exit("web", 1)
	r.Settle()
	r.m.c.Services().WhenIdle(web, whenidle.Action{Kind: whenidle.Apply, Name: "applied", Reason: "apply", OnPurpose: true, Now: true})
	r.Settle()
	r.want(web, 1, 1)
}

func TestAFolderTurnedOnBeginsItsRecordAnewAndARemovedOneHasNone(t *testing.T) {
	r := newRecorded(t)
	web := ipc.Folder("web")
	r.Keeper.Exit("web", 1)
	r.Settle()
	r.SetEnabled("web", false)
	r.Settle()
	if rec := r.want(web, 1, 1); !rec.Asked {
		t.Fatalf("turned off: %+v", rec)
	}
	r.SetEnabled("web", true)
	r.Settle()
	r.want(web, 0, 0)
	r.m.c.Services().Hold(web, "offline")
	r.m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: web, Mode: ipc.StopGraceful}, nil)
	r.Settle()
	r.m.c.Services().Release(web, "offline")
	r.Settle()
	r.want(web, 0, 0) // nestbox stopped it and started it again

	r.RemoveFolder("web")
	if rec, ok := r.m.c.Services().Record(web); ok || r.rows() != "entry/entry 1\n" {
		t.Fatalf("a removed folder has the record %+v and the rows\n%s", rec, r.rows())
	}
}

// A new keeper can have counted as many restarts as the one before it when a warden
// comes: it is told by its process.
func TestAnotherKeeperIsToldByItsProcess(t *testing.T) {
	exe, web := "/c/claude", ipc.Folder("web")
	m := exeModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, KeeperPID: 77}, m)
	r := &recorded{h, t, m}
	h.Proc.Add(proc.Info{PID: 77, Run: "one"})
	h.Restart()
	h.Keeper.Exit("web", 1)
	h.Settle()
	r.want(web, 1, 1)
	h.W.Close()
	h.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateRunning, PID: 9, Restarts: 1})
	h.Proc.Add(proc.Info{PID: 77, Run: "two"})
	h.Restart()
	r.want(web, 2, 2) // its first start is none, the one after an end is
}
