package backup_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/backup"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/switchlog"
)

// destSettings is host.toml's backup table with the destination and a
// schedule d ahead of the clock.
func destSettings(h *coretest.Harness, d string, ahead time.Duration) string {
	return "[backup]\ndestination = \"" + d + "\"\nschedule = \"" + localClock(h, ahead) + "\"\n"
}

func TestANewlySetDestinationIsBackedUpAtTheNextScheduleTimeNotAtOnce(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("a run when the destination was set: %v", runs)
	}
	h.Advance(61 * time.Minute)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs at the schedule: %v", runs)
	}
}

// A switch of versions ends the warden and with it a backup under way: one asked
// for or due meanwhile begins when the switch has ended, or as soon as it only
// waits for idle folders.
func TestABackupDuringASwitchBeginsAtItsEnd(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindRolling, From: "0.9.0", To: "1.0.0"}
	j.Begin(switchlog.StageStart, h.Clock.Now())
	h.SwitchGoesTo(j)
	h.Advance(61 * time.Minute)
	for _, r := range []api.Response{h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil), h.Tool("entry", "cse_1", backup.OpBackupNow, nil)} {
		if !r.OK || r.WaitingFor != "switch" {
			t.Errorf("asked for during the switch: %+v", r)
		}
	}
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("runs during the switch: %v", runs)
	}
	j.Begin(switchlog.StageServices, h.Clock.Now())
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle, Folders: []string{"web"}}
	h.SwitchGoesTo(j)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs while the switch waits for idle folders: %v", runs)
	}
	j.WaitingFor = nil
	h.SwitchGoesTo(j)
	h.Advance(24 * time.Hour)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs after its wait: %v", runs)
	}
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.SwitchGoesTo(j)
	if runs := runDirs(t, d); len(runs) != 2 {
		t.Errorf("runs after the switch: %v", runs)
	}
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK || r.WaitingFor != "" {
		t.Errorf("asked for after it: %+v", r)
	}
}

func TestAScheduleTimeMissedWhileTheWardenWasStoppedIsCaughtUpAtStart(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	h.Advance(61 * time.Minute)
	h.W.Close()
	h.Clock.Advance(24 * time.Hour)
	h.Restart()
	h.Settle()
	if runs := runDirs(t, d); len(runs) != 2 {
		t.Fatalf("runs after the start: %v", runs)
	}
}

func TestADestinationSetExactlyAtTheScheduleTimeWaitsForTheNextDay(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, 0), "")
	h.Advance(23 * time.Hour)
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("runs before the next day's time: %v", runs)
	}
	h.Advance(time.Hour)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs at the next day's time: %v", runs)
	}
}

// The clock is set back half an hour after a backup. The next one comes within 24
// hours awake, and so does each after it, whether the warden goes on or starts
// again, right after the change and after the next backup; a start makes none.
func TestAClockSetBackHoldsNoBackupUpAndARestartRepeatsNone(t *testing.T) {
	const step = 30 * time.Minute
	for _, back := range []time.Duration{5 * time.Second, 20 * time.Hour, 49 * time.Hour, 72 * time.Hour, 73 * time.Hour, 240 * time.Hour} {
		for name, restarts := range map[string]bool{"goes on": false, "starts again": true} {
			t.Run(back.String()+", "+name, func(t *testing.T) {
				t.Parallel()
				w := &world{t: t}
				h := coretest.New(t, coretest.Options{Folders: []string{}, HostClock: true}, w, backup.New())
				d := dest(t, h)
				w.settings(h, destSettings(h, d, time.Hour), "")
				made, waited := 1, time.Duration(0)
				restart := func() {
					if !restarts || made > 2 {
						return
					}
					for range 3 {
						h.Restart()
						h.Settle()
					}
					if n := len(runDirs(t, d)); n != made {
						t.Fatalf("%d backups after three restarts, %d before", n, made)
					}
				}
				h.Advance(90 * time.Minute)
				h.Clock.SetBack(back)
				restart()
				for range int(48 * time.Hour / step) {
					h.Advance(step)
					waited += step
					if n := len(runDirs(t, d)); n != made {
						made, waited = n, 0
						restart()
					}
					if waited > 24*time.Hour {
						t.Fatalf("no backup for %v awake, after %d", waited, made)
					}
				}
				if made != 3 {
					t.Errorf("%d backups in the 48 hours after the change, want 2", made-1)
				}
			})
		}
	}
}

func TestATimeMissedAfterAClockSetBackIsCaughtUpOnce(t *testing.T) {
	w := &world{t: t}
	h := coretest.New(t, coretest.Options{Folders: []string{}, HostClock: true}, w, backup.New())
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	h.Advance(61 * time.Minute)
	h.Clock.SetBack(240 * time.Hour)
	h.Advance(24 * time.Hour)
	h.W.Close()
	h.Clock.Advance(24 * time.Hour)
	for range 3 {
		h.Restart()
		h.Settle()
	}
	if runs := runDirs(t, d); len(runs) != 3 {
		t.Fatalf("runs, one of them missed while the warden was stopped: %v", runs)
	}
}

func TestAScheduleTimeThatComesDuringARetentionPassStillRunsTheBackup(t *testing.T) {
	var h *coretest.Harness
	var slot atomic.Pointer[time.Time]
	passes := atomic.Int32{}
	hook := func() {
		passes.Add(1)
		if s := slot.Swap(nil); s != nil {
			h.Clock.AdvanceTo(*s)
		}
	}
	w := &world{t: t}
	h = coretest.New(t, coretest.Options{Folders: []string{}}, w, backup.New(backup.WithBeforeRetain(hook)))
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	at := h.Clock.Now().Add(61 * time.Minute)
	slot.Store(&at)
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if passes.Load() != 1 {
		t.Fatalf("retention passes: %d", passes.Load())
	}
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("no backup at the schedule time that came during the retention pass: %v", runs)
	}
	h.Advance(24 * time.Hour)
	if runs := runDirs(t, d); len(runs) != 2 {
		t.Fatalf("the schedule did not go on: %v", runs)
	}
}

func TestBackupNowDuringARetentionPassRunsOnceThePassEnds(t *testing.T) {
	var h *coretest.Harness
	var ask atomic.Bool
	var got atomic.Pointer[api.Response]
	toolBusy := atomic.Pointer[api.Response]{}
	hook := func() {
		if ask.Swap(false) {
			req, _ := api.NewRequest(backup.OpBackupNow, "", nil)
			req.TTY = true
			h.W.Request(coretest.Terminal(), req, func(r api.Response) { got.Store(&r) })
			raw, _ := json.Marshal(struct{}{})
			treq, _ := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: backup.OpBackupNow, Args: raw})
			treq.PV = api.PluginProtocol
			h.W.Request(coretest.ToolOf(core.EntryFolder, "session1"), treq, func(r api.Response) { toolBusy.Store(&r) })
		}
	}
	w := &world{t: t}
	h = coretest.New(t, coretest.Options{Folders: []string{}}, w, backup.New(backup.WithBeforeRetain(hook)))
	d := dest(t, h)
	w.settings(h, destSettings(h, d, 2*time.Hour), "")
	ask.Store(true)
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if r := got.Load(); r == nil || !r.OK {
		t.Fatalf("backup now, asked during a retention pass: %+v", r)
	}
	if r := toolBusy.Load(); r == nil || !r.OK || strings.Contains(string(r.Data), "already under way") {
		t.Fatalf("the tool was told a backup is under way: %+v", r)
	}
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs: %v", runs)
	}
}

func TestTheSweepWalksTheDestinationAtMostOnceADay(t *testing.T) {
	passes := atomic.Int32{}
	w := &world{t: t}
	h := coretest.New(t, coretest.Options{Folders: []string{}}, w, backup.New(backup.WithBeforeRetain(func() { passes.Add(1) })))
	d := dest(t, h)
	w.settings(h, destSettings(h, d, 12*time.Hour), "")
	for range 3 {
		w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
		h.Settle()
		h.Advance(time.Hour)
	}
	if passes.Load() != 1 {
		t.Fatalf("retention passes in three hours: %d", passes.Load())
	}
	h.Advance(22 * time.Hour)
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if passes.Load() != 1 {
		t.Fatalf("a pass the same day as a backup, which applies retention itself: %d", passes.Load())
	}
}

func TestAScheduledBackupThatCannotReadTheRecordsIsTriedAgain(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	w.readErr = errors.New("database is locked")
	h.Advance(61 * time.Minute)
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("runs: %v", runs)
	}
	w.readErr = nil
	h.Advance(time.Hour)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("the schedule was not tried again: %v", runs)
	}
}

func TestAnEmptiedDestinationWithEarlierRunsIsUnusableAndGetsNoBackup(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, destSettings(h, d, time.Hour), "")
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	must(t, os.RemoveAll(filepath.Join(d, "box")))
	if e := failure(t, h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)); e.Code != "backup_unusable" {
		t.Fatalf("an empty mount point: %+v", e)
	}
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("written: %v", runs)
	}
	if evs := h.EventsOf("backup_destination_unusable"); len(evs) != 1 || !strings.Contains(evs[0].ToDo, "mounted") {
		t.Fatalf("events: %+v", evs)
	}
}

func TestARestoreProposedWithAnotherDestinationOrForeignTargetsIsRefused(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	web := filepath.Join(h.Layout.Home, "web")
	w.folder("web", web)
	tr := transcript(t, h, web, "c1", "{}\n")
	w.session("c1", "box/web/1", "web", "", "ended", tr, h.Clock.Now())
	w.settings(h, destSettings(h, d, time.Hour), "")
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	runs := runDirs(t, d)
	rel := strings.TrimPrefix(tr, h.Layout.ConfigDir+string(filepath.Separator))
	other := filepath.Join(h.Layout.Home, "elsewhere")
	must(t, os.MkdirAll(other, 0o700))
	propose := func(content string) api.Response {
		return h.Tool(core.EntryFolder, "session1", coredecl.ToolPropose,
			change.ProposeArgs{Kind: backup.KindRestore, Content: []byte(content)})
	}
	item := func(target string) string {
		return `[{"rel":"` + rel + `","path":"` + tr + `","target":"` + target + `","run":"box/` + runs[0] +
			`","sha256":"ca3d163bab055381827226140568f3bef7eaac187cebd76878e0b63e9e442356","size":3}]`
	}
	if r := propose(`{"request":{"address_or_id":"c1"},"what":"session c1","destination":"` + other +
		`","items":` + item(tr) + `}`); r.OK && !strings.Contains(string(r.Data), "efuse") {
		t.Errorf("another destination was proposed: %s", r.Data)
	}
	zshrc := filepath.Join(h.Layout.Home, ".zshrc")
	r := propose(`{"request":{"address_or_id":"c1"},"what":"session c1","destination":"` + d +
		`","items":` + item(zshrc) + `}`)
	var p change.Proposed
	if r.OK {
		h.Decode(r, &p)
	}
	if p.ID != "" {
		h.Tool(core.EntryFolder, "session1", coredecl.ToolConfirm, change.ConfirmArgs{ID: p.ID, Description: p.Description})
		h.Settle()
	}
	if _, err := os.Lstat(zshrc); err == nil {
		t.Fatal("a target the backups do not hold for the request was written")
	}
}
