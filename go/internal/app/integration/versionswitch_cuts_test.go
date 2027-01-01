package integration

import (
	"database/sql"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/textfmt"
)

// heldWarden places the new version so that its warden waits, before it is anything but a
// script, until the function given is called.
func (o *older) heldWarden() (goOn func()) {
	o.t.Helper()
	exe, hold := o.p.layout(o.home).NestboxExe(newVersion), filepath.Join(o.home, "hold")
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		o.t.Fatal(err)
	}
	placeProgram(o.t, versioned[newVersion], exe+".own")
	q := shellQuote
	script := "#!/bin/sh\n[ \"$1\" = warden ] || exec " + q(exe+".own") + " \"$@\"\n" +
		": > " + q(hold+".here") + "\nwhile [ -e " + q(hold) + " ]; do sleep 0.02; done\n" +
		"mv -f " + q(exe+".own") + " " + q(exe) + "\nexec " + q(exe) + " \"$@\"\n"
	if err := os.WriteFile(exe, []byte(script), 0o755); err != nil {
		o.t.Fatal(err)
	}
	o.touch(hold)
	return func() {
		o.t.Helper()
		if err := os.Remove(hold); err != nil {
			o.t.Fatal(err)
		}
	}
}

// waitWardenHeld waits until the warden of heldWarden has been started since the last call.
func (o *older) waitWardenHeld() {
	o.t.Helper()
	here := filepath.Join(o.home, "hold.here")
	if !eventually(func() bool { return os.Remove(here) == nil }) {
		o.t.Fatalf("the new warden was not started: %+v\n%s", o.journal(), o.logLines("switch.", "keeper."))
	}
}

const warden, services, backup, convert, keeper, start = switchlog.StageWarden, switchlog.StageServices,
	switchlog.StageBackup, switchlog.StageConvert, switchlog.StageKeeper, switchlog.StageStart

// cutCase is a switch that is cut off, and how it ends.
type cutCase struct {
	name   string
	change func(*switchlog.Journal)
	stage  string // in which it is cut off
	cuts   int
	kill   bool // of the keeper alone
	// The stage of an end that is not done, and its code. The version before then runs,
	// but where the install stays.
	ends, code string
	stays      bool
}

// The power goes, or the keeper alone is killed, in each stage of an update that converts
// nothing, of one that converts and of an install, where nothing else has a scenario of it.
// After the next start one version runs whole, on its data, and nestbox version says how the
// switch ended. A cut says nothing of the version: one alone never sends a host back that
// can go on.
func TestAfterACutInAnyStageOneVersionRunsWhole(t *testing.T) {
	scenario(t)
	rolling := func(stage string) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) {
			j.Kind, j.Set = switchlog.KindRolling, ""
			j.Begin(stage, realClock.Now())
		}
	}
	byItself := func(j *switchlog.Journal) {
		rolling(switchlog.StageWarden)(j)
		j.Caller, j.AskedBy = switchlog.CallerAutomatic, nil
	}
	install := func(change func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) {
			if change != nil {
				change(j)
			}
			j.Caller, j.OnFailure = switchlog.CallerInstall, switchlog.OnFailureReport
		}
	}
	for _, c := range []cutCase{
		{name: "an update, as its warden starts", change: rolling(warden), stage: warden, cuts: 1},
		{name: "an update, its keeper killed as the warden starts", change: rolling(warden), stage: warden, cuts: 1, kill: true},
		{name: "an update, again and again as its warden starts", change: rolling(warden), stage: warden, cuts: 2, ends: warden, code: "cut_off"},
		{name: "an update by itself that waits for a turn", change: byItself, stage: services, cuts: 1},
		{name: "an update by itself that waits for a turn, its keeper killed", change: byItself, stage: services, cuts: 1, kill: true},
		{name: "an update between the versions", change: rolling(keeper), stage: keeper, cuts: 1},
		{name: "an update between the versions, its keeper killed", change: rolling(keeper), stage: keeper, cuts: 1, kill: true},
		{name: "an update, as the new version starts", change: rolling(warden), stage: start, cuts: 1},
		{name: "an update, again and again as the new version starts", change: rolling(warden), stage: start, cuts: 2, ends: start, code: "cut_off"},
		{name: "an update that converts, between the versions", stage: keeper, cuts: 1, ends: keeper, code: "cut_off"},
		{name: "an install that converts, while the data is copied", change: install(nil), stage: backup, cuts: 1, ends: backup, code: "cut_off"},
		{name: "an install that converts, while the data is converted", change: install(nil), stage: convert, cuts: 1, ends: convert, code: "cut_off"},
		{name: "an install that converts, between the versions", change: install(nil), stage: keeper, cuts: 1, ends: keeper, code: "cut_off"},
		{name: "an install that converts, as the new version starts", change: install(nil), stage: start, cuts: 1},
		{name: "an install that converts, again and again as the new version starts", change: install(nil), stage: start, cuts: 3, ends: start, code: "start_failed", stays: true},
		{name: "an install that converts nothing, between the versions", change: install(rolling(keeper)), stage: keeper, cuts: 1},
		{name: "an install that converts nothing, as the new version starts", change: install(rolling(keeper)), stage: start, cuts: 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// The start of a new version lasts as long as its warden takes to say its hello,
			// so a test that is held up can come too late for the cut: then once more.
			for range 3 {
				plant := (*older).unhurried
				if c.stage != warden && c.stage != keeper { // where the keeper waits for nothing that is held still
					plant = nil
				}
				if o := olderOf(t, versioned[oldVersion], plant, "web"); cutOff(o, c) {
					return
				}
			}
			t.Fatal("three times the switch had ended before it was cut off")
		})
	}
}

// cutOff carries out one of cutCases; false where the switch had ended before its cut.
func cutOff(o *older, c cutCase) bool {
	t := o.t
	waiting := o.leavesAMessage("entry")
	goOn := func() {}
	switch c.stage {
	case warden:
		goOn = o.heldWarden()
	case services:
		o.beginTurn("web")
	case backup:
		o.steerSwitch("backup/copying the files hold")
	case convert:
		o.steerSwitch("convert/recording hold")
	case keeper: // which lasts as long as a service takes to stop
		if err := syscall.Kill(o.pids["web"], syscall.SIGSTOP); err != nil {
			t.Fatal(err)
		}
	}
	j := o.prepare(c.change)
	o.handOver()
	for n := range c.cuts {
		switch c.stage {
		case warden:
			o.waitWardenHeld()
		case backup, convert:
			o.waitHeld()
		case start:
			if !o.waitAttempt(j.ID, start, n+1) {
				o.sys.down()
				return false
			}
		default:
			o.waitStage(j.ID, c.stage)
		}
		switch {
		case c.stage == services: // the idle one comes over, the one at work stays
			if !eventually(func() bool { return pluginOf(o.running()["entry"]) == newVersion }) {
				t.Fatalf("the entry does not come over\n%s", o.logLines("nestbox.", "core.wait"))
			}
			if !alive(o.pids["web"]) {
				t.Error("the turn was cut before the power was")
			}
		case n == 0 && c.stage != keeper && c.stage != start:
			o.sameServices("until the cut")
		}
		o.sys.kill(syscall.SIGKILL) // the first to go, since it alone can end the switch
		if !c.kill {
			o.sys.powerLoss()
		}
		switch now := o.journal(); {
		case now.Result != nil && c.stage == start:
			return false // of this host nothing runs any more
		case now.Result != nil || now.Stage != c.stage:
			t.Fatalf("cut off elsewhere than in %s: %+v", c.stage, now)
		}
		if n == c.cuts-1 {
			if o.usualPace(); c.ends == "" {
				goOn()
			}
		}
		o.sys.up()
	}
	o.steerSwitch("")
	v, line := newVersion, "last update: "+oldVersion+" to "+newVersion
	switch {
	case c.ends == "":
		o.wantResult(j.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	case c.stays:
		o.wantResult(j.ID, switchlog.OutcomeFailed, c.ends, c.code)
		line = failedAt(c.ends, c.code)
	default:
		o.wantResult(j.ID, switchlog.OutcomeReturned, c.ends, c.code)
		v, line = oldVersion, failedAt(c.ends, c.code)
	}
	o.onlineOn(v)
	if s := o.command("version"); !strings.Contains(unwrapped(s.stdout), line) {
		t.Errorf("version says %s, want %q", s, line)
	}
	if s := o.inboxState(waiting); s != "unclaimed" {
		t.Errorf("the message that waited is %s", s)
	}
	// What a conversion had begun is taken back whole: the copy was moved into its place.
	if sets, _ := filepath.Glob(o.data("state", "backups", "set-*")); v == oldVersion && len(sets) != 0 {
		t.Errorf("the copy was not put back: %q", sets)
	}
	o.sys.down()
	o.noneIsBad()
	return true
}

// noneIsBad fails where a version of nestbox is listed as one that does not run. Nothing
// runs on the host.
func (o *older) noneIsBad() {
	o.t.Helper()
	db, err := sql.Open("sqlite", "file:"+o.p.layout(o.home).DB())
	if err != nil {
		o.t.Fatal(err)
	}
	defer db.Close()
	var listed, bad int
	if err := db.QueryRow(`SELECT count(*), count(CASE state WHEN 'bad' THEN 1 END) FROM versions_items WHERE kind = 'nestbox'`).Scan(&listed, &bad); err != nil {
		o.t.Fatal(err)
	}
	if listed == 0 || bad != 0 {
		o.t.Errorf("of %d versions %d are listed as bad", listed, bad)
	}
}

// waitAttempt looks closely until the switch is at the stage for the nth time: an install
// is there for the time that a warden takes to say its hello. It is false where the switch
// has ended before.
func (o *older) waitAttempt(id, stage string, n int) bool {
	o.t.Helper()
	deadline := realClock.Now().Add(patience)
	for {
		j := o.journal()
		if j != nil && j.ID == id && j.Stage == stage && j.Result == nil && j.Trial != nil && j.Trial.Attempts == n {
			return true
		}
		if j != nil && j.ID == id && j.Result != nil {
			return false
		}
		if realClock.Now().After(deadline) {
			o.t.Fatalf("no attempt %d was seen at %s: %+v\n%s", n, stage, j, o.logLines("switch.", "keeper."))
		}
		_ = clock.Sleep(o.t.Context(), realClock, 2*time.Millisecond)
	}
}

// leavesAMessage has a session of web send one to the folder to, where it waits, and gives
// its id.
func (o *older) leavesAMessage(to string) string {
	o.t.Helper()
	hookAs(o.t, o.session, o.pids["web"], "SessionStart", "s-web")
	text, _ := toolText(o.t, ask(o.t, o.session, o.pids["web"], "send", call(1, "inbox_send", map[string]any{"to": to, "text": "look at the logs"}))[1])
	id := reMsg.FindString(text)
	if id == "" {
		o.t.Fatalf("send: %s", text)
	}
	return id
}

// Going back to a copy of the data moves one file after the other. Cut off after any of them,
// the keeper that starts goes on with the rest, and no warden runs on half of the data; one
// that an install drives beside a stopped host is ended by the keeper that starts next. In
// the end the data is that of the copy, byte for byte.
func TestAWayBackToACopyIsFinishedWhereverItIsCutOff(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	addCI(t, o, extdir.Interface)
	want := o.onFormOne()
	lay := o.p.layout(o.home)
	says(t, "install", <-o.atTerminal(newVersion), 0, saysConverting, saysInstalled)
	o.onlineOn(newVersion)
	set := o.journal().Set
	o.sys.down()
	list, err := switchlog.ReadList(lay.BackupSet(set))
	if err != nil || list == nil || len(list.Files) < 4 {
		t.Fatalf("the copy holds %+v (%v)", list, err)
	}
	after := filepath.Join(o.home, "after")
	parts := []string{"state", "config", "extensions", "run", "bin"}
	copyAll := func(from, to string) {
		t.Helper()
		for _, p := range parts {
			if err := os.RemoveAll(filepath.Join(to, p)); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command("cp", "-Rp", filepath.Join(from, p), to).CombinedOutput(); err != nil {
				t.Fatalf("%v: %s", err, out)
			}
		}
	}
	if err := os.Mkdir(after, 0o700); err != nil {
		t.Fatal(err)
	}
	copyAll(lay.Data, after)

	// The files in their order, and one that was not there when the copy was made, which goes
	// once all of them are back.
	var places []string
	for _, f := range list.Files {
		places = append(places, f.Path)
	}
	if len(list.Absent) == 0 {
		t.Fatal("the copy names nothing that goes")
	}
	if os.Geteuid() != 0 { // whom no mode keeps from removing it
		places = append(places, list.Absent[0])
	}
	// blocked has the i-th place hold something that cannot make way, and gives what clears
	// that.
	blocked := func(i int) (clear func()) {
		at := switchlog.Place(lay, places[i])
		// Not even a removal of all that is there gets through a folder that may not be written.
		if err := errors.Join(os.RemoveAll(at), os.MkdirAll(filepath.Join(at, "in it"), 0o700), os.Chmod(at, 0o500)); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := errors.Join(os.Chmod(at, 0o700), os.RemoveAll(at)); err != nil {
				t.Fatal(err)
			}
		}
	}
	// halfBack waits until the files before the i-th are back, and only they.
	halfBack := func(i int) {
		t.Helper()
		left := func() (n int) {
			for _, f := range list.Files {
				if _, err := os.Stat(filepath.Join(lay.BackupSet(set), filepath.FromSlash(f.Stored))); err == nil {
					n++
				}
			}
			return n
		}
		if !eventually(func() bool { return left() == len(list.Files)-i && o.journal().Stage == switchlog.StageConvert }) {
			t.Fatalf("%d of %d files are left at %+v\n%s", left(), len(list.Files), o.journal(), o.logLines("switch."))
		}
		if pid := o.wardenPID(); pid != 0 {
			t.Errorf("a warden runs on half of the data: %d", pid)
		}
	}
	for i, at := range places {
		copyAll(after, lay.Data)
		clear := blocked(i)
		back := &switchlog.Journal{ID: switchlog.NewID(realClock.Now(), oldVersion), Caller: switchlog.CallerInstall, Kind: switchlog.KindRestore,
			From: newVersion, To: oldVersion, OnFailure: switchlog.OnFailureReport, Set: set}
		back.Begin(switchlog.StageBackup, realClock.Now())
		o.writeJournal(back)
		o.sys.up()
		halfBack(i)
		if i%2 == 0 {
			o.sys.powerLoss()
		} else {
			o.sys.kill(syscall.SIGKILL)
		}
		clear()
		o.sys.up()
		o.wantResult(back.ID, switchlog.OutcomeDone, switchlog.StageDone, "")
		o.asBefore("cut off before "+at, want)
		o.sys.down()
	}

	copyAll(after, lay.Data)
	b, err := os.ReadFile(versioned[oldVersion])
	if err != nil {
		t.Fatal(err)
	}
	site := fakerelease.NewNestbox(t)
	site.PublishInfo(releases.Info{Version: oldVersion, MinimumCompatible: oldVersion, ConvertsFrom: oldVersion,
		Reads: map[string]int{"database": 1, "settings": 1, "switch": 1, "backup_set": 1, "spool": 1, "session_backup": 1}}, b)
	c := o.version(newVersion)
	c.cmdEnv = append(slices.Clone(c.cmdEnv), "NESTBOX_TEST_RELEASE_SITE="+site.URL, "NESTBOX_TEST_RELEASE_REPO="+fakerelease.NestboxRepo,
		"NESTBOX_TEST_RELEASE_KEY="+site.KeyBase64())
	c.termTime = 2 * patience
	middle := len(list.Files) / 2
	clear := blocked(middle)
	out, code := c.onTerminal("install", "--version", oldVersion)
	says(t, "an install that cannot go on", result{stdout: unwrapped(stripEscapes(out)), code: code}, 1, "[y/N]", "the data goes back to the copy already",
		"run nestbox install --version "+oldVersion+" again once the cause is gone") // the system service was stopped
	halfBack(middle)
	clear()
	o.sys.up()
	o.wantResult(o.journal().ID, switchlog.OutcomeDone, switchlog.StageDone, "")
	o.asBefore("begun by an install", want)
	o.sys.down()
}

// failedAt is how nestbox version says that the update to the new version failed.
func failedAt(stage, code string) string {
	return "(the update to " + newVersion + " failed " + textfmt.SwitchFailed(stage, oldVersion, newVersion) + ": " + strings.ReplaceAll(code, "_", " ") + ")"
}
