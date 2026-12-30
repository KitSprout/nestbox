package integration

import (
	"context"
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
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// driving starts nestbox install of the file exe without a terminal, to be ended
// by a signal while a step of the switch holds.
func (o *older) driving(exe string) *exec.Cmd {
	o.t.Helper()
	var c *exec.Cmd
	if err := proc.RetryBusy(context.Background(), realClock, func() error { // a test can have written exe a moment ago
		c = exec.Command(exe, "install")
		c.Env = append(o.p.env(o.home), o.cmdEnv...)
		return c.Start()
	}); err != nil {
		o.t.Fatal(err)
	}
	return c
}

// endedBy ends the install c by sig and waits until the step it ran has ended
// too.
func (o *older) endedBy(c *exec.Cmd, sig syscall.Signal) {
	o.t.Helper()
	_ = c.Process.Signal(sig)
	_ = c.Wait()
	if !eventually(func() bool { return o.stepPID() == 0 }) {
		o.t.Fatal("the command of the step outlives install")
	}
}

func (o *older) copies() []string {
	m, _ := filepath.Glob(o.data("state", "backups", "*.db"))
	return m
}

// A database that is damaged right after a conversion comes back from a copy of
// before it: the version in place converts it once more when its own install is
// run again.
func TestInstallConvertsWhatComesBackFromACopyOfBeforeTheConversion(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	lay := o.p.layout(o.home)
	o.onFormOne()
	b, err := os.ReadFile(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	says(t, "install", <-o.atTerminal(newVersion), 0, saysConverting, saysInstalled)
	o.onlineOn(newVersion)
	o.sys.down()
	// Of the copies only the one of before is whole.
	for _, c := range o.copies() {
		if err := os.Remove(c); err != nil {
			t.Fatal(err)
		}
	}
	at := filepath.Join(lay.DBBackups(), "nestbox-20260101T000000Z.db")
	if err := errors.Join(os.WriteFile(at, b, 0o600), os.WriteFile(lay.DB(), []byte(strings.Repeat("damaged ", 4096)), 0o600)); err != nil {
		t.Fatal(err)
	}
	o.sys.up()
	if !eventually(func() bool { return strings.Contains(o.command("folders").stderr, "nestbox install") }) {
		t.Fatalf("the warden does not name install: %s", o.command("folders"))
	}
	says(t, "install again", <-o.atTerminal(newVersion), 0, saysCopying, saysConverting, saysInstalled)
	o.onlineOn(newVersion)
	o.sys.down()
}

// A switch that was cut off at its very end had succeeded. The command that a
// person then types is still the version before's: it starts the new version
// and does not go back.
func TestTheProgramBeforeEndsASwitchThatWasCutOffAtItsEnd(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	lay := o.p.layout(o.home)
	j := o.prepare(func(j *switchlog.Journal) {
		j.Kind, j.Set = switchlog.KindRolling, ""
		j.Begin(switchlog.StageKeeper, realClock.Now())
	})
	o.handOver()
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(newVersion)
	o.sys.down()
	j = o.journal()
	j.Result, j.Driver = nil, &switchlog.Driver{PID: 1 << 30, Run: "gone"}
	o.writeJournal(j)
	if bin, market := switchlog.MoveLinks(lay, oldVersion); bin != nil || market != nil {
		t.Fatal(bin, market)
	}
	says(t, "install by the program before", <-o.atTerminal(oldVersion), 0, "nestbox "+newVersion+" is installed.")
	o.wantResult(j.ID, switchlog.OutcomeDone, "done", "")
	o.onlineOn(newVersion)
	o.sys.down()
}

// Another build of the number in place whose install was killed after it was
// placed is not installed: the command on the PATH, which is that build now,
// makes the switch.
func TestAnotherBuildThatWasOnlyPlacedIsSwitchedToByTheNextInstall(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	lay := o.p.layout(o.home)
	o.onFormOne()
	build := filepath.Join(o.home, "another-build")
	b, err := os.ReadFile(versioned[oldVersion])
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(build, append(b, "another build"...), 0o755); err != nil {
		t.Fatal(err)
	}
	o.steerSwitch("backup/copying the database hold")
	first := o.driving(build)
	o.waitHeld()
	o.endedBy(first, syscall.SIGKILL)
	if j := o.journal(); j.Stage != switchlog.StageBackup || j.Result != nil {
		t.Fatalf("the journal: %+v", j)
	}
	o.steerSwitch("")
	typed := o.version(oldVersion)
	typed.p = program{exe: lay.Bin()}
	out, code := typed.onTerminal("install")
	says(t, "the command that is typed", result{stdout: unwrapped(stripEscapes(out)), code: code}, 0,
		"Converting the stored data for nestbox "+oldVersion+"...", saysInstalled)
	if same, err := fsx.SameFile(build, lay.NestboxExe(oldVersion)); err != nil || same {
		t.Fatal(same, err)
	}
	if got, _ := os.ReadFile(lay.NestboxExe(oldVersion)); !slices.Equal(got, append(b, "another build"...)) {
		t.Error("the program in place is not the new build")
	}
	if left, _ := filepath.Glob(lay.NestboxExe(oldVersion) + ".before*"); len(left) != 0 {
		t.Errorf("kept: %q", left)
	}
	o.onlineOn(oldVersion)
	o.sys.down()
}

// An install that drives the switch puts everything back and starts the version
// before when its terminal closes. One that is killed cannot; the next one
// does, also when it fails itself.
func TestTheVersionBeforeRunsAgainWhateverEndsAnInstall(t *testing.T) {
	scenario(t)
	o := newOlder(t, "web")
	want := o.onFormOne()
	runs := func(when string) {
		t.Helper()
		if !eventually(func() bool { return o.wardenPID() != 0 }) {
			t.Fatalf("%s: the version before does not run\n%s", when, o.logLines("keeper.", "switch."))
		}
	}

	o.steerSwitch("convert/in the database hold")
	first := o.driving(versioned[newVersion])
	o.waitHeld()
	o.endedBy(first, syscall.SIGHUP)
	runs("its terminal closed")
	o.asBefore("its terminal closed", want)
	if r := o.journal().Result; r == nil || r.Outcome != switchlog.OutcomeReturned || r.Code != switchlog.CodeCutOff {
		t.Errorf("the result: %+v", r)
	}

	_ = clock.Sleep(t.Context(), realClock, time.Second) // no two switches of one name
	second := o.driving(versioned[newVersion])
	o.steerSwitch("convert/in the database hold")
	o.waitHeld()
	o.endedBy(second, syscall.SIGKILL)
	if o.wardenPID() != 0 {
		t.Fatal("something runs after the kill, so the next install has nothing to start")
	}
	o.steerSwitch("convert/converting settings full")
	says(t, "after a kill", <-o.atTerminal(newVersion), 1, "was cut off; the stored data is as it was before it.",
		"error: nestbox "+newVersion+" is not installed: converting the stored data failed (convert):", "nestbox "+oldVersion+" runs on")
	runs("the next one failed")
	o.asBefore("the next one failed", want)
	o.steerSwitch("")
	o.sys.down()
}
