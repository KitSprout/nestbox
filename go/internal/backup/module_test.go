package backup_test

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/backup"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/textfmt"
)

func TestWithNoDestinationNoBackupRunsStatusShowsNotSetAndNoEventIsRecorded(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, `[backup]
schedule = "`+localClock(h, time.Hour)+`"
`, "")
	h.Advance(26 * time.Hour)
	if s := state(t, h); s.Last != nil || s.Destination != "" {
		t.Fatalf("a backup ran without a destination: %+v", s)
	}
	if got := w.hostBackup()["destination"]; got != "not set" {
		t.Fatalf("host.backup.destination = %v, want not set", got)
	}
	if evs := h.Events(true); len(evs) != 0 {
		t.Fatalf("events were recorded: %+v", evs)
	}
	if e := failure(t, h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)); e.Code != "backup_not_set" {
		t.Fatalf("backup now without a destination: %+v", e)
	}
}

func TestTheScheduleRunsOneBackupADayAndOnlyChangedFilesAreCopied(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	project := filepath.Join(h.Layout.Home, "web")
	w.folder("web", project)
	tr := transcript(t, h, project, "c1", `{"type":"user"}`+"\n")
	w.session("c1", "box/web/1", "web", "First", "ended", tr, h.Clock.Now())
	// A run made at start would catch up the slot already past; the schedule
	// is an hour ahead, so the first slot is today's.
	w.settings(h, `[backup]
destination = "`+d+`"
schedule = "`+localClock(h, time.Hour)+`"
`, "")
	// A time that passed before the destination was set was not missed.
	if runs := runDirs(t, d); len(runs) != 0 {
		t.Fatalf("runs after the destination was set: %v", runs)
	}
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	h.Advance(30 * time.Minute)
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("a run before the schedule: %v", runs)
	}
	h.Advance(31 * time.Minute)
	s := state(t, h)
	if runs := runDirs(t, d); len(runs) != 2 || s.Last == nil || s.Last.Result != "ok" || s.Last.Trigger != "schedule" {
		t.Fatalf("runs at the schedule: %v, last %+v", runs, s.Last)
	}
	if s.Last.Copied != 0 || s.Last.Files != 1 {
		t.Fatalf("an unchanged transcript was copied again: %+v", s.Last)
	}
	h.Advance(23 * time.Hour)
	if runs := runDirs(t, d); len(runs) != 2 {
		t.Fatalf("a second run the same day: %v", runs)
	}
	h.Advance(2 * time.Hour)
	if runs := runDirs(t, d); len(runs) != 3 {
		t.Fatalf("no run the next day: %v", runs)
	}
}

func TestAnUnusableDestinationSkipsTheRunWithAnEventThatClosesOnceABackupWorks(t *testing.T) {
	w, h := newWorld(t)
	d := filepath.Join(h.Layout.Home, "share")
	w.settings(h, `[backup]
destination = "`+d+`"
`, "")
	h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil)
	evs := h.EventsOf("backup_destination_unusable")
	if len(evs) != 1 || evs[0].Ended != (time.Time{}) {
		t.Fatalf("events: %+v", evs)
	}
	if _, err := os.Stat(d); err == nil {
		t.Fatal("a missing destination was created")
	}
	if s := state(t, h); s.Last == nil || s.Last.Result != "unusable" {
		t.Fatalf("last run: %+v", s.Last)
	}
	must(t, os.MkdirAll(d, 0o700))
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	if evs := h.EventsOf("backup_destination_unusable"); len(evs) != 1 || evs[0].Ended.IsZero() {
		t.Fatalf("the event did not close: %+v", evs)
	}
}

func TestAnExcludedFolderIsNotInTheBackup(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	web, secret := filepath.Join(h.Layout.Home, "web"), filepath.Join(h.Layout.Home, "secret")
	w.folder("web", web)
	w.folder("secret", secret)
	t1 := transcript(t, h, web, "w1", `{"type":"user"}`+"\n")
	t2 := transcript(t, h, secret, "s1", `{"type":"user"}`+"\n")
	w.session("w1", "box/web/1", "web", "Web work", "ended", t1, h.Clock.Now())
	w.session("s1", "box/secret/1", "secret", "Secret work", "ended", t2, h.Clock.Now())
	w.settings(h, `[backup]
destination = "`+d+`"
`, `[[folder]]
short = "web"
path = "`+web+`"

[[folder]]
short = "secret"
path = "`+secret+`"

[folder.backup]
exclude = true
`)
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	runs := runDirs(t, d)
	if len(runs) != 1 {
		t.Fatalf("runs: %v", runs)
	}
	b, err := os.ReadFile(filepath.Join(d, "box", runs[0], "manifest.json"))
	must(t, err)
	if !strings.Contains(string(b), "w1.jsonl") || strings.Contains(string(b), "s1.jsonl") {
		t.Fatalf("manifest:\n%s", b)
	}
}

// The entry is left out by its own key, its sessions wherever they are recorded among
// them, and it alone; without the key it is backed up.
func TestAnExcludedEntryIsNotInTheBackup(t *testing.T) {
	for _, excluded := range []bool{false, true} {
		w, h := newWorld(t)
		d := dest(t, h)
		web, worktree := filepath.Join(h.Layout.Home, "web"), filepath.Join(h.Layout.Home, "elsewhere")
		w.folder("web", web)
		t1 := transcript(t, h, web, "w1", "{}\n")
		t2 := transcript(t, h, h.Layout.Entry, "e1", "{}\n")
		t3 := transcript(t, h, worktree, "e2", "{}\n")
		write(t, filepath.Join(h.Layout.ClaudeProjectDir(h.Layout.Entry), "memory", "MEMORY.md"), "notes\n")
		w.session("w1", "box/web/1", "web", "", "ended", t1, h.Clock.Now())
		w.session("e1", "box/entry/1", "entry", "", "ended", t2, h.Clock.Now())
		w.session("e2", "box/entry/2", "entry", "", "ended", t3, h.Clock.Now())
		w.settings(h, "[backup]\ndestination = \""+d+"\"\n\n[entry.backup]\nexclude = "+strconv.FormatBool(excluded)+"\n",
			"[[folder]]\nshort = \"web\"\npath = \""+web+"\"\n")
		if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
			t.Fatalf("backup now: %+v", r.Error)
		}
		b, err := os.ReadFile(filepath.Join(d, "box", runDirs(t, d)[0], "manifest.json"))
		must(t, err)
		for name, want := range map[string]bool{"w1.jsonl": true, "e1.jsonl": !excluded, "e2.jsonl": !excluded, "MEMORY.md": !excluded} {
			if strings.Contains(string(b), name) != want {
				t.Errorf("excluded %v: %s in the backup: %v", excluded, name, !want)
			}
		}
	}
}

func TestARestoreIsProposedWithTheFilesItWritesAndAppliedOnlyOnceConfirmed(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	web := filepath.Join(h.Layout.Home, "web")
	w.folder("web", web)
	tr := transcript(t, h, web, "c1", `{"type":"user","message":{"content":"hello"}}`+"\n")
	w.session("c1", "box/web/1", "web", "Hello", "ended", tr, h.Clock.Now())
	w.settings(h, `[backup]
destination = "`+d+`"
`, "")
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	must(t, os.Remove(tr))
	r := h.Call(coretest.Terminal(), true, backup.KindRestore, backup.RestoreArgs{AddressOrID: "box/web/1"})
	if !r.OK {
		t.Fatalf("restore: %+v", r.Error)
	}
	var p change.Proposed
	h.Decode(r, &p)
	home := func(p string) string { return textfmt.HomePath(p, h.Layout.Home) }
	if p.State != "pending" || !p.NeedsConfirm || p.What != "restore session box/web/1 (1 file) to its original place" ||
		p.Statement != "Restore session box/web/1 (1 file) to its original place.\n\nFrom: "+home(d)+"\nFile: "+home(tr)+" (no file there now)" {
		t.Fatalf("proposal: %+v", p)
	}
	if _, err := os.Stat(tr); err == nil {
		t.Fatal("the restore wrote before it was confirmed")
	}
	ok := h.Call(coretest.Terminal(), true, coredecl.OpConfirm, change.ConfirmArgs{ID: p.ID})
	if !ok.OK {
		t.Fatalf("confirm: %+v", ok.Error)
	}
	h.Settle()
	if b, err := os.ReadFile(tr); err != nil || !strings.Contains(string(b), "hello") {
		t.Fatalf("not restored: %q %v", b, err)
	}
	var st change.StateReply
	h.Decode(h.Call(coretest.Terminal(), false, coredecl.OpStatus, change.IDArgs{ID: p.ID}), &st)
	if st.Outcome != "box/web/1 is restored to its original place." {
		t.Errorf("the result line: %q", st.Outcome)
	}
}

func TestARestoreOfASessionInProgressIsRefusedInPlace(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	web := filepath.Join(h.Layout.Home, "web")
	w.folder("web", web)
	tr := transcript(t, h, web, "c1", "{}\n")
	w.session("c1", "box/web/1", "web", "", "active", tr, h.Clock.Now())
	w.settings(h, `[backup]
destination = "`+d+`"
`, "")
	if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
		t.Fatalf("backup now: %+v", r.Error)
	}
	// A name the backups do not hold is answered with the names they do
	// hold, in the form restore takes: no command lists them.
	if e := failure(t, h.Call(coretest.Terminal(), true, backup.KindRestore, backup.RestoreArgs{AddressOrID: "nosuch"})); e.Message !=
		"The backups hold no session nosuch; give one of: box/web/1." {
		t.Errorf("a refusal that does not name what can be restored: %+v", e)
	}
	e := failure(t, h.Call(coretest.Terminal(), true, backup.KindRestore, backup.RestoreArgs{AddressOrID: "c1"}))
	if !strings.Contains(e.Message, "in progress") {
		t.Fatalf("refusal: %+v", e)
	}
	to := filepath.Join(h.Layout.Home, "elsewhere")
	if r := h.Call(coretest.Terminal(), true, backup.KindRestore, backup.RestoreArgs{AddressOrID: "c1", To: to}); !r.OK {
		t.Fatalf("restore elsewhere: %+v", r.Error)
	}
}

func TestTheSweepDeletesRunsBeyondBothTheCountAndTheAge(t *testing.T) {
	w, h := newWorld(t)
	d := dest(t, h)
	w.settings(h, `[backup]
destination = "`+d+`"
keep_count = 1
keep_age = "1h"
`, "")
	for range 2 {
		h.Advance(time.Minute)
		if r := h.Call(coretest.Terminal(), true, backup.OpBackupNow, nil); !r.OK {
			t.Fatalf("backup now: %+v", r.Error)
		}
	}
	if runs := runDirs(t, d); len(runs) != 2 {
		t.Fatalf("runs younger than keep_age were deleted: %v", runs)
	}
	// Each backup applies retention itself, and the sweep at most once a day.
	h.Advance(25 * time.Hour)
	w.c.Notify(core.NotifySweep, core.Sweep{At: h.Clock.Now()})
	h.Settle()
	if runs := runDirs(t, d); len(runs) != 1 {
		t.Fatalf("runs after the sweep: %v", runs)
	}
}

func TestTheKeptAgeIsWrittenInTheFormTheSettingsUse(t *testing.T) {
	_, h := newWorld(t)
	if s := state(t, h); s.KeepAge != "2160h" {
		t.Fatalf("keep_age %q, want 2160h", s.KeepAge)
	}
}

// Without a destination nothing is planned: the answer says so with null, and holds
// by default no more than what one looks at.
func TestTheAnswerOfABackupThatIsOffSaysNoneOfWhatThereIsNot(t *testing.T) {
	w, h := newWorld(t)
	w.settings(h, "[backup]\nschedule = \"03:30\"\n", "")
	for _, x := range []struct {
		verbose bool
		want    string
	}{
		{false, `{"schema":3,"host":"box","not_read":[],"destination":null,"running":false,"next_at":null,"last":null}`},
		{true, `{"schema":3,"host":"box","not_read":[],"destination":null,"schedule":"03:30","keep_count":14,"keep_age":"2160h","running":false,"next_at":null,"last":null}`},
	} {
		if got := string(h.Public(backup.OpBackup, nil, x.verbose)); got != x.want {
			t.Errorf("verbose %v:\n got  %s\n want %s", x.verbose, got, x.want)
		}
	}
}
