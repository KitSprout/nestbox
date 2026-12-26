package keeper

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// quietKeeper is a keeper that a test calls itself, without its loop; its own
// executable is not there; what a state file names as its warden is started as
// the relay, as by any keeper of these tests, and finds no test listening.
func quietKeeper(l layout.Layout) (*keeper, *clocktest.Fake) {
	clk := clocktest.New(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC))
	return newKeeper(Config{Layout: l, Clock: clk, Version: harnessVersion, WardenExe: filepath.Join(l.Home, "no such nestbox"),
		WardenArgs: []string{relayArg}, WardenEnv: []string{"NESTBOX_HELPER_RELAY=" + filepath.Join(l.Home, "nobody"), "PATH=/usr/bin:/bin"}}), clk
}

// What the last run left is known by its pid and the name of its start, which
// stays the same when the host's clock is set; by the start time only where the
// file has no name for it.
func TestALeftoverIsKnownByItsStart(t *testing.T) {
	t.Parallel()
	const off = -5 * time.Second
	for name, tc := range map[string]struct {
		change func(*ProcRef)
		older  bool // the state is in the file of the first form
		ended  bool
	}{
		"the clock was set":                    {func(r *ProcRef) { r.Start = r.Start.Add(off) }, false, true},
		"the clock was set, an older file":     {func(r *ProcRef) { r.Start = r.Start.Add(off) }, true, true},
		"another process with its pid":         {func(r *ProcRef) { r.Run = "another start" }, false, false},
		"no name, another time, an older file": {func(r *ProcRef) { r.Run, r.Start = "", r.Start.Add(off) }, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			l := newLayout(t)
			info := detached(t)
			if info.Run == "" {
				t.Fatal("no name for the start of a process of this test")
			}
			ref := ProcRef{PID: info.PID, PGID: info.PGID, Start: info.Start, Run: info.Run}
			tc.change(&ref)
			st := State{Services: map[string]ProcRef{"a": ref}}
			if tc.older {
				b, err := json.Marshal(st) // the tags of State are those of that form
				if err == nil {
					err = putFile(l.KeeperState(), string(b))
				}
				if err != nil {
					t.Fatal(err)
				}
			} else {
				writeState(t, l, st)
			}
			k, _ := quietKeeper(l)
			k.open(nil)
			if gone := !proc.Alive(sysProcs, info.PID, info.Start); gone != tc.ended {
				t.Errorf("the process was ended: %v, want %v", gone, tc.ended)
			}
			if got := readState(t, l).Services["a"]; got.Run != ref.Run {
				t.Errorf("the keeper's file names the start %q, want %q", got.Run, ref.Run)
			}
		})
	}
}

// A warden that cannot be started at all is tried again by the restart delays,
// also long after the last one that ran.
func TestAWardenThatCannotBeStartedIsTriedByTheDelays(t *testing.T) {
	t.Parallel()
	k, clk := quietKeeper(newLayout(t))
	for _, ran := range []time.Time{{}, clk.Now().Add(-time.Hour)} {
		k.wardenStart, k.wardenTimer = ran, nil
		k.startWarden()
		if k.wardenTimer == nil {
			t.Fatal("no next try is waiting")
		}
		if next, _ := clk.Next(); next.Sub(clk.Now()) != 10*time.Second {
			t.Errorf("the next try comes after %s", next.Sub(clk.Now()))
		}
		k.wardenTimer.Stop()
	}
}
