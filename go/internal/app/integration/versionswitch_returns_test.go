package integration

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/switchlog"
)

// Data of form 1 and a switch cut off or failing in every stage, one after the
// other on one host: each time the version before runs again on its data, byte
// for byte as it was, and the version switched to is held against only where it
// failed. In the end the same host goes to the new version.
func TestASwitchThatIsCutOffOrFailsGivesTheDataBackByteForByte(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	addCI(t, o)
	o.sys.down()
	o.plantFormOne()
	want := o.stored()
	lay := o.p.layout(o.home)

	// begin has the keeper find a switch that was handed on, as it finds one
	// that install left to it.
	begin := func(steer string) *switchlog.Journal {
		o.sys.down()
		o.steerSwitch(steer)
		j := o.prepare(nil)
		o.sys.up()
		return j
	}
	const back = switchlog.OutcomeReturned
	for _, c := range []struct {
		name        string
		steer       string // of the steps
		before      func() // while the host is down
		after       func()
		cut         func(t *testing.T, j *switchlog.Journal)
		stage, code string
		detail      string
	}{
		{name: "the keeper is killed while the data is copied", steer: "backup/copying the files hold", stage: "backup", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { o.waitHeld(); o.sys.kill(syscall.SIGKILL); o.sys.up() }},
		{name: "the power goes while the data is copied", steer: "backup/writing the list hold", stage: "backup", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { o.waitHeld(); o.sys.powerLoss(); o.sys.up() }},
		{name: "the copying command is killed", steer: "backup/copying the files hold", stage: "backup", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { killed(o.waitHeld()) }},
		{name: "the host is shut down while the data is copied", steer: "backup/copying the files hold", stage: "backup", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { o.waitHeld(); o.sys.down(); o.sys.up() }},
		{name: "the disk is full while the data is copied", steer: "backup/copying the files full", stage: "backup", code: "no_space",
			detail: "no space left on device"},
		{name: "the keeper is killed while the data is converted", steer: "convert/converting settings hold", stage: "convert", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { o.waitHeld(); o.sys.kill(syscall.SIGKILL); o.sys.up() }},
		{name: "the power goes in the middle of the database", steer: "convert/in the database hold", stage: "convert", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { o.waitHeld(); o.sys.powerLoss(); o.sys.up() }},
		{name: "the converting command is killed", steer: "convert/recording hold", stage: "convert", code: "cut_off",
			cut: func(t *testing.T, _ *switchlog.Journal) { killed(o.waitHeld()) }},
		{name: "a command holds on to the data after the keeper was killed", steer: "convert/recording hold", stage: "convert", code: "cut_off",
			cut: func(t *testing.T, j *switchlog.Journal) {
				step := o.waitHeld()
				o.sys.kill(syscall.SIGKILL)
				// It ends with its driver, and with it the lock is free.
				var release func()
				if !eventually(func() (free bool) {
					if alive(step) {
						return false
					}
					var err error
					release, err = fsx.TryLock(lay.SwitchLock())
					return err == nil
				}) {
					t.Fatal("the converting command, or its lock, outlives its driver")
				}
				o.sys.up()
				if within(time.Second, func() bool {
					_, err := os.Stat(lay.BackupSet(j.Set) + "/manifest.json")
					return err != nil || o.journal().Result != nil || o.wardenPID() != 0
				}) {
					t.Errorf("the data was put back, or a warden started, while the lock was held: %+v", o.journal())
				}
				release()
			}},
		{name: "the disk is full while the data is converted", steer: "convert/converting settings full", stage: "convert", code: "no_space",
			detail: "no space left on device"},
		{name: "the data cannot be converted", stage: "convert", code: "convert_failed", detail: "handling",
			before: func() {
				// The column that the next form of the table adds is there.
				db, err := sql.Open("sqlite", "file:"+lay.DB())
				if err != nil {
					t.Fatal(err)
				}
				defer db.Close()
				if _, err := db.Exec(`ALTER TABLE inbox_messages ADD COLUMN handling TEXT`); err != nil {
					t.Fatal(err)
				}
			}},
		{name: "the new keeper ends at once", stage: "keeper", code: "cut_off",
			before: func() {
				exe := lay.NestboxExe(newVersion)
				_ = os.Remove(exe)
				if err := os.WriteFile(exe, []byte("#!/bin/sh\n[ \"$1\" = keeper ] && exit 1\nexec '"+versioned[newVersion]+"' \"$@\"\n"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			after: func() { _ = os.Remove(lay.NestboxExe(newVersion)) }},
		{name: "the new keeper is killed as it starts", stage: "start", code: "cut_off",
			cut: func(t *testing.T, j *switchlog.Journal) {
				o.waitStage(j.ID, switchlog.StageStart)
				o.sys.kill(syscall.SIGKILL)
				// The new version's warden ends by itself once its keeper is
				// gone. Nothing keeps the version before from putting the data
				// back while it still runs, so it is waited for here.
				o.wardenEnded()
				o.sys.up()
			}},
		{name: "the power goes as the new version starts", stage: "start", code: "cut_off",
			cut: func(t *testing.T, j *switchlog.Journal) {
				o.waitStage(j.ID, switchlog.StageStart)
				o.sys.powerLoss()
				o.sys.up()
			}},
		{name: "no service comes online on the new version", stage: "start", code: "start_failed", detail: "the service of web did not come online",
			before: func() { o.touch(o.refuse()); o.hurry() },
			after:  func() { _ = os.Remove(o.refuse()) }},
	} {
		t.Run(c.name, func(t *testing.T) { // in their order
			o.sys.down()
			saved := want
			if c.before != nil {
				c.before()
				saved = o.stored()
			}
			j := begin(c.steer)
			if c.cut != nil {
				c.cut(t, j)
			}
			r := o.wantResult(j.ID, back, c.stage, c.code)
			if !strings.Contains(r.Detail, c.detail) {
				t.Errorf("the detail is %q, want %q in it", r.Detail, c.detail)
			}
			o.asBefore(c.name, saved)
			said := fmt.Sprintf("nestbox %s (the switch to %s failed: %s, %s)\n", oldVersion, newVersion, c.stage, c.code)
			if r := o.command("version"); r.stdout != said {
				t.Errorf("version says %q, want %q", r.stdout, said)
			}
			// The version before runs, on its own data.
			if !eventually(func() bool { return o.wardenPID() != 0 }) {
				t.Errorf("no warden\n%s", o.logLines("switch.", "keeper."))
			}
			if c.before != nil {
				o.sys.down()
				o.restore(want)
			}
			if c.after != nil {
				c.after()
			}
		})
	}
	if t.Failed() {
		return
	}
	j := begin("")
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(newVersion)

	// Cut off between the last start check and the links: the switch had
	// succeeded, and the version before only finishes it.
	o.sys.down()
	j = o.journal()
	j.Result, j.Driver = nil, &switchlog.Driver{PID: 1 << 22, Run: "gone"}
	o.writeJournal(j)
	if bin, market := switchlog.MoveLinks(lay, oldVersion); bin != nil || market != nil {
		t.Fatal(bin, market)
	}
	o.sys.up()
	o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.onlineOn(newVersion)
	o.sys.down()
}

// wardenEnded waits until no warden of this host runs, whoever started it.
func (o *older) wardenEnded() {
	o.t.Helper()
	if !eventually(func() bool {
		o.adopt()
		for _, p := range o.group() {
			if o.p.isWarden(processArgs(p.PID)) {
				return false
			}
		}
		return true
	}) {
		o.t.Fatal("a warden outlives its keeper")
	}
}

// hurry shortens the wait for a first service that never comes online, from
// the next start of the system service on: 5 s instead of 18 s.
func (o *older) hurry() { o.extraEnv = append(o.extraEnv, "NESTBOX_TEST_WARDEN_TIMER_SCALE=0.03") }

func (o *older) touch(path string) {
	o.t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		o.t.Fatal(err)
	}
}

// restore writes the files of stored back.
func (o *older) restore(files map[string]string) {
	o.t.Helper()
	for p, text := range files {
		if err := os.WriteFile(o.data(p), []byte(text[len("0600 "):]), 0o600); err != nil {
			o.t.Fatal(err)
		}
	}
	for _, side := range []string{"-wal", "-shm"} {
		_ = os.Remove(o.data("state", "nestbox.db"+side))
	}
}

// The same with a version before that reads its data: its warden tells how the
// switch ended, once, the services are online on it again, and a message that
// waited still does. A failure before the services have stopped never touches
// them. A switch that converts nothing goes on instead of returning, also after
// the host was shut down while it waited for idle folders.
func TestTheVersionBeforeTellsWhyASwitchDidNotSucceed(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web", "docs")
	hookAs(t, o.session, o.pids["web"], "SessionStart", "s-web")
	text, _ := toolText(t, ask(t, o.session, o.pids["web"], "send", call(1, "inbox_send", map[string]any{"to": "docs", "text": "look at the logs"}))[1])
	waiting := reMsg.FindString(text)
	if waiting == "" {
		t.Fatalf("send: %s", text)
	}
	told := 0
	tells := func(what, stage, code string, words ...string) {
		t.Helper()
		told++
		o.onlineOn(oldVersion)
		var events []map[string]any
		if !eventually(func() bool { events = o.recordedEvents("nestbox_rolled_back"); return len(events) == told }) {
			t.Fatalf("%s: %d events, want %d: %v\n%s", what, len(events), told, events, o.logLines("selfupdate", "switch."))
		}
		said := unwrapped(o.command("events", "--all").stdout)
		for _, w := range words {
			if !strings.Contains(said, w) {
				t.Errorf("%s: the events do not say %q:\n%s", what, w, said)
			}
		}
		if r := o.command("version"); !strings.Contains(r.stdout, fmt.Sprintf("(the switch to %s failed: %s, %s)", newVersion, stage, code)) {
			t.Errorf("%s: version says %s", what, r)
		}
		if s := o.inboxState(waiting); s != "unread" {
			t.Errorf("%s: the message that waited is %s", what, s)
		}
	}

	o.steerSwitch("convert/converting settings full\nconvert/recording full")
	j := o.prepare(nil)
	o.handOver()
	o.wantResult(j.ID, switchlog.OutcomeReturned, "convert", "no_space")
	tells("a full disk", "convert", "no_space", "failed at its stage convert (no_space)")
	o.sameServices("after a full disk")

	// A service that takes its time to stop keeps the switch at this stage.
	o.steerSwitch("")
	o.look()
	stopped := o.pids["web"]
	if err := syscall.Kill(stopped, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	j = o.prepare(nil)
	o.handOver()
	o.waitStage(j.ID, switchlog.StageKeeper)
	o.sys.kill(syscall.SIGKILL)
	o.sys.up()
	o.wantResult(j.ID, switchlog.OutcomeReturned, "keeper", "cut_off")
	tells("a kill between the versions", "keeper", "cut_off", "was cut off at its stage keeper")
	if alive(stopped) {
		t.Error("the service of before the kill still runs")
	}

	o.touch(o.refuse())
	o.hurry()
	o.sys.down()
	o.sys.up()
	o.onlineOn(oldVersion)
	j = o.prepare(nil)
	o.handOver()
	o.wantResult(j.ID, switchlog.OutcomeReturned, "start", "start_failed")
	tells("a version on which nothing comes online", "start", "start_failed", "failed at its stage start (start_failed)")
	if err := os.Remove(o.refuse()); err != nil {
		t.Fatal(err)
	}

	// Shut down in the evening while an update waits: at the next start no
	// service runs that it had to wait for.
	o.sys.down()
	j = o.prepare(func(j *switchlog.Journal) {
		j.Caller, j.Kind, j.Set, j.AskedBy = switchlog.CallerAutomatic, switchlog.KindRolling, "", nil
		j.Begin(switchlog.StageServices, realClock.Now())
		j.Driver = &switchlog.Driver{PID: 1 << 22, Run: "gone"}
	})
	o.sys.up()
	o.waitStage(j.ID, switchlog.StageStart)
	o.sys.kill(syscall.SIGKILL)
	o.sys.up()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(newVersion)
	if n := len(o.recordedEvents("nestbox_rolled_back")); n != told {
		t.Errorf("%d events after the switch succeeded, want %d", n, told)
	}
	o.sys.down()
}
