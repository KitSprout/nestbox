package online

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// recorded is the state of the folder that a warden started now would find.
func (f *fixture) recorded(folder string) (state string) {
	f.t.Helper()
	if err := f.w.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT state FROM online_runtime WHERE folder = ?`, folder).Scan(&state)
	}); err != nil {
		f.t.Fatal(err)
	}
	return state
}

// The new version tries the update on a service that was online when the
// switch began, so what is on record of that stays through the restart of
// everything, whichever warden runs, until the switch has ended.
func TestWhatWasOnlineWhenASwitchBeganStaysOnRecordUntilItHasEnded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: "1.0.0", To: "1.1.0", Driver: &switchlog.Driver{PID: 1}}
	j.Begin(switchlog.StageKeeper, f.h.Clock.Now())
	f.h.SwitchGoesTo(j)
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped})
	f.h.Settle()
	f.wantState("a", StateDown, reasonStopped)
	if got := f.recorded("a"); got != StateOnline {
		t.Fatalf("on record %q while everything stops", got)
	}

	j.Begin(switchlog.StageStart, f.h.Clock.Now())
	coretest.PlantJournal(t, f.h.Layout, j)
	f.h.RestartKeeper()
	f.wantState("a", StateStarting, "")
	if got := records.WereOnline(f.w.c); !slices.Equal(got, []string{"a"}) {
		t.Errorf("online when the switch began: %q", got)
	}
	if got := f.recorded("a"); got != StateOnline {
		t.Fatalf("on record %q while the new version starts", got)
	}

	j.End(switchlog.OutcomeDone, "", "", f.h.Clock.Now())
	f.h.SwitchGoesTo(j)
	if got := f.recorded("a"); got != StateStarting {
		t.Errorf("on record %q after the switch", got)
	}
	f.online("a")
	if got := f.recorded("a"); got != StateOnline {
		t.Errorf("on record %q once it is online", got)
	}
}

func TestAServiceThatWaitsForTheFirstOneOnANewVersionIsStarting(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.w.c.Services().StartFirst(ipc.Folder("a"))
	f.h.Settle()
	f.h.Keeper.Exit(core.EntryFolder, 0)
	f.h.Settle()
	if p := f.service(core.EntryFolder); p.State != ipc.StateHeld {
		t.Fatalf("the entry's service is %+v", p)
	}
	f.h.Advance(time.Minute)
	f.wantState(core.EntryFolder, StateStarting, "")
	f.w.c.Services().StartRest()
	f.h.Settle()
	f.online(core.EntryFolder)
}
