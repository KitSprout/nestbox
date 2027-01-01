package online

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

func TestALimitedVerdictIsStillLimitedAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Advance(api.OnlineWait + signalInterval)
	if !f.verdict("a").Limited {
		t.Fatalf("not limited: %+v", f.verdict("a"))
	}
	f.h.Restart()
	if !f.m.state("a").limited || !f.verdict("a").Limited || f.verdict("a").State != StateOnline {
		t.Fatalf("the restored verdict is not limited: %+v", f.verdict("a"))
	}
}

// writeSettings writes a Claude Code settings file.
func writeSettings(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDisableRemoteControlInASettingsFileHoldsTheFolderUntilItIsRemoved(t *testing.T) {
	t.Parallel()
	w := &world{cwd: t.TempDir()}
	f := newFixture(t, w)
	f.online("a")
	shared := filepath.Join(w.cwd, ".claude", "settings.json")
	writeSettings(t, shared, `{"disableRemoteControl": true}`)
	f.h.Advance(coredecl.RecheckInterval)
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	ev := f.open(events.CodeFolderNeedsAction.Name(), "a")
	if len(ev) != 1 || ev[0].Fields["detail"] != shared {
		t.Fatalf("events %+v", ev)
	}
	if len(f.sentFor(ipc.TypeStop, "a")) == 0 {
		t.Fatal("the held service was not stopped")
	}
	// No trial start while the setting stays.
	f.h.Advance(trialStartInterval + coredecl.RecheckInterval)
	if f.service("a").State == ipc.StateRunning {
		t.Fatal("a trial start while the setting holds")
	}
	writeSettings(t, shared, `{}`)
	f.h.Advance(coredecl.RecheckInterval)
	if len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("holds %+v", f.h.W.Holds(ipc.Folder("a")))
	}
	f.h.Advance(signalInterval)
	f.online("a")
	if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 {
		t.Fatal("event still open")
	}
}

func TestAConfigChangeSignalReReadsTheSettingAtOnce(t *testing.T) {
	t.Parallel()
	w := &world{cwd: t.TempDir()}
	f := newFixture(t, w)
	f.online("a")
	writeSettings(t, f.h.Layout.UserSettings(), `{"disableRemoteControl": true}`)
	f.h.Signal("a", "c1", "ConfigChange", map[string]any{})
	f.h.Settle()
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	// The settings file is under the home folder: the text writes it in its
	// ~ form, the fields in full.
	ev := f.open(events.CodeFolderNeedsAction.Name(), "a")
	if len(ev) != 1 || ev[0].What != "disableRemoteControl is true in ~/.claude/settings.json." ||
		ev[0].Fields["detail"] != f.h.Layout.UserSettings() {
		t.Fatalf("events %+v", ev)
	}
	writeSettings(t, f.h.Layout.UserSettings(), `{"disableRemoteControl": false}`)
	f.h.Signal("a", "c1", "ConfigChange", map[string]any{})
	f.h.Settle()
	if len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("holds %+v", f.h.W.Holds(ipc.Folder("a")))
	}
}

func TestASettingHoldIsNotTrialStartedAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	w := &world{cwd: t.TempDir()}
	f := newFixture(t, w)
	f.online("a")
	writeSettings(t, filepath.Join(w.cwd, ".claude", "settings.local.json"), `{"disableRemoteControl": true}`)
	f.h.Advance(coredecl.RecheckInterval)
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(trialStartInterval)
	if f.service("a").State == ipc.StateRunning {
		t.Fatal("a trial start while the setting holds")
	}
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
}

func TestAServiceOfAFolderHeldForARefusedTrustIsStopped(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Advance(signalInterval)
	f.w.c.Services().Hold(ipc.Folder("a"), reasonTrustRefused)
	f.h.Advance(signalInterval)
	f.wantState("a", StateNeedsAction, reasonTrustRefused)
	if len(f.sentFor(ipc.TypeStop, "a")) != 1 {
		t.Fatalf("stops %+v", f.sentFor(ipc.TypeStop, "a"))
	}
	f.h.Advance(signalInterval)
	if len(f.sentFor(ipc.TypeStop, "a")) != 1 {
		t.Fatal("stopped more than once")
	}
}

func TestARestartWaitingForIdleKeepsWhoAskedAcrossAWardenRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"})
	want, asked := f.m.state("a").pendingBy, f.h.Clock.Now()
	if want == "" {
		t.Fatal("no asker recorded")
	}
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(signalInterval)
	lr := f.m.state("a").lastRestart
	if lr.Reason != restartRequested || lr.By != want {
		t.Fatalf("last restart %+v, want requested by %q", lr, want)
	}
	shown, _ := f.m.c.Status().Folders["a"]["last_restart"].Value.(map[string]string)
	if shown["reason"] != restartRequested || shown["at"] != lr.At.UTC().Format(time.RFC3339) || lr.At.Before(asked) {
		t.Errorf("the status says %v of the restart asked for at %s", shown, asked)
	}
}

func TestAProgramOfTheHostRestartsOneFolderButNeverAll(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	if r := f.h.Call(coretest.Terminal(), false, OpRestart, RestartArgs{Folder: "a"}); r.OK {
		t.Fatal("restarted without a terminal while actions.unattended is off")
	}
	f.h.AllowUnattended(f.w.c)
	for _, a := range []RestartArgs{{All: true}, {Folder: restartAllName}} {
		r := f.h.Call(coretest.Terminal(), false, OpRestart, a)
		if r.OK || r.Error.Code != api.CodeNotAllowed || r.Error.Message != "Restarting everything needs a terminal of your own." {
			t.Fatalf("%+v: %+v", a, r.Error)
		}
	}
	if r := f.h.Call(coretest.Terminal(), false, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if by := f.m.state("a").pendingBy; by != "a program" {
		t.Fatalf("asked by %q", by)
	}
	if f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); f.m.state("a").pendingBy != "terminal" {
		t.Fatalf("a terminal is recorded as %q", f.m.state("a").pendingBy)
	}
}

func TestAnExitNestboxDidNotArrangeAppendsTheRunsOutputToTheServiceLog(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.h.Keeper.Output("a", "\x1b[31mpanic: something broke\x1b[0m\n", "")
	f.h.Keeper.Exit("a", 2)
	f.h.Settle()
	b, err := os.ReadFile(f.h.Layout.ServiceLog("folder", "a"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(b)
	for _, want := range []string{"panic: something broke", "exit 2", fmt.Sprintf("pid %d", pid)} {
		if !strings.Contains(text, want) {
			t.Fatalf("service log lacks %q:\n%s", want, text)
		}
	}
	if strings.Contains(text, "\x1b[") {
		t.Fatalf("terminal codes kept:\n%q", text)
	}
	// A stop nestbox asked for adds nothing.
	f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true})
	f.h.Settle()
	if b2, _ := os.ReadFile(f.h.Layout.ServiceLog("folder", "a")); len(b2) != len(b) {
		t.Fatalf("an arranged restart was logged:\n%s", b2)
	}
}

func TestARestartAnotherModuleOrderedIsRecordedWithItsReason(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.c.Services().WhenIdle(ipc.Folder("a"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	f.h.Settle()
	if lr := f.m.state("a").lastRestart; lr.Reason != "apply" || lr.By != "world" {
		t.Fatalf("last restart %+v", lr)
	}
}

// nobody stands in for a warden that is away: it hears nothing the keeper
// says.
type nobody struct{}

func (nobody) KeeperMessage(ipc.Message) {}

// A warden that restarts after the keeper replaced the service takes the new
// run as a new run: the verdict an earlier warden recorded was of the run
// before, so it is not taken up for this one.
func TestARecordedVerdictIsNotTakenUpForARunThatStartedWhileNoWardenWasThere(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.h.W.Close()
	f.h.Keeper.Attach(nobody{})
	if err := f.h.Keeper.Send(ipc.Message{Type: ipc.TypeRestart, Service: ipc.Folder("a")}); err != nil {
		t.Fatal(err)
	}
	f.h.Restart()
	if f.service("a").PID == pid {
		t.Fatal("the stand-in keeper did not replace the service")
	}
	if v := f.verdict("a"); v.State == StateOnline {
		t.Fatalf("the new run is online before it was judged: %+v", v)
	}
}

// A restart the user asked for and another module's restart, due at the same
// idle, are one restart, recorded as the user's, with who asked.
func TestARestartAskedForAndAnotherModulesDueTogetherAreRecordedAsAskedFor(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	f.w.c.Services().WhenIdle(ipc.Folder("a"), whenidle.Action{Kind: whenidle.Restart, Reason: "renewal"})
	f.h.Advance(time.Second)
	f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"})
	by := f.m.state("a").pendingBy
	f.h.Settle()
	f.w.idle("a")
	f.h.Settle()
	if n := len(f.sentFor(ipc.TypeRestart, "a")); n != 1 || f.service("a").PID == pid {
		t.Fatalf("%d restarts sent, want one that replaced the service", n)
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartRequested || lr.By != by {
		t.Fatalf("last restart %+v, want requested by %q", lr, by)
	}
}

// An apply whose new spec replaces the running service is recorded with its
// reason, not as an exit nobody arranged.
func TestAnApplyThatReplacesTheServiceIsRecordedWithItsReason(t *testing.T) {
	t.Parallel()
	w := &world{}
	f := newFixture(t, w)
	f.online("a")
	w.c.On(core.OnIdle("swap", func(ipc.Service, json.RawMessage) { w.env = append(w.env, "NEW=1") }))
	w.c.Services().WhenIdle(ipc.Folder("a"), whenidle.Action{Kind: whenidle.Apply, Name: "swap", Reason: "version_switch"})
	f.h.Settle()
	if lr := f.m.state("a").lastRestart; lr.Reason != "version_switch" || lr.By != "world" {
		t.Fatalf("last restart %+v", lr)
	}
	if b, _ := os.ReadFile(f.h.Layout.ServiceLog("folder", "a")); len(b) != 0 {
		t.Fatalf("the replaced run was logged as an exit nobody arranged:\n%s", b)
	}
}

// A service that crashes while a restart waits for idle ended without nestbox
// asking: its output goes to the service log.
func TestACrashWhileARestartWaitsIsLogged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"})
	pid := f.service("a").PID
	f.h.Keeper.Output("a", "panic: crashed while waiting\n", "")
	f.h.Keeper.Exit("a", 2)
	f.h.Settle()
	b, _ := os.ReadFile(f.h.Layout.ServiceLog("folder", "a"))
	if !strings.Contains(string(b), fmt.Sprintf("pid %d", pid)) {
		t.Fatalf("the crash is not in the service log:\n%s", b)
	}
}

// Two runs that end before the keeper answers the first output request both
// get their segment.
func TestTwoRunsEndingBeforeTheOutputArrivesAreBothLogged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	first := f.service("a").PID
	f.h.Keeper.Silent = true
	before := len(f.h.Keeper.Sent(ipc.TypeGetOutput))
	two := 2
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, ExitCode: &two})
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateRunning, PID: 9001})
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, ExitCode: &two})
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateRunning, PID: 9002})
	f.h.Settle()
	for _, m := range f.h.Keeper.Sent(ipc.TypeGetOutput)[before:] {
		f.h.W.KeeperMessage(ipc.Message{Type: ipc.TypeOutput, ID: m.ID, CID: m.CID, Service: ipc.Folder("a"), V: ipc.ProtocolVersion})
	}
	f.h.Settle()
	b, _ := os.ReadFile(f.h.Layout.ServiceLog("folder", "a"))
	for _, pid := range []int{first, 9001} {
		if !strings.Contains(string(b), fmt.Sprintf("pid %d ", pid)) {
			t.Fatalf("the end of run %d is not in the service log:\n%s", pid, b)
		}
	}
}

// A folder_down an earlier warden opened is closed, with one
// folder_recovered, once the folder is online under the next warden, which
// has no memory of having opened it.
func TestADownEventAnEarlierWardenOpenedClosesWhenTheFolderIsOnlineAfterARestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for i := 0; i < 40; i++ {
		f.h.Keeper.Exit("a", 1)
		f.h.Advance(signalInterval)
	}
	if n := len(f.open(codeFolderDown.Name(), "a")); n != 1 {
		t.Fatalf("%d open folder_down before the restart", n)
	}
	f.h.Restart()
	f.online("a")
	if n := len(f.open(codeFolderDown.Name(), "a")); n != 0 {
		t.Fatal("the earlier warden's folder_down is still open with the folder online")
	}
	if n := len(f.h.EventsOf(codeFolderRecovered.Name())); n != 1 {
		t.Fatalf("%d folder_recovered", n)
	}
}

// The last restart is the latest start of the folder's service whatever
// caused it: a stop and start of the whole system service too, which the
// day's record counts as a planned restart.
func TestAStopAndStartOfTheSystemServiceIsTheFoldersLastRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.h.Keeper.Exit("a", 1)
	f.online("a")
	first := f.m.state("a").lastRestart
	if first.Reason != restartExited {
		t.Fatalf("after an exit: %+v", first)
	}
	f.h.Advance(10 * time.Minute)
	f.h.W.Close()
	f.h.Keeper.Exit("a", 0)
	f.h.Restart()
	f.h.Settle()
	f.online("a")
	lr := f.m.state("a").lastRestart
	if lr.Reason != restartSystemService || lr.At.Sub(first.At) < 10*time.Minute {
		t.Fatalf("after the system service started again: %+v", lr)
	}
}

// The time a folder has been cut off, where Claude Code's text gives no
// count of its own, is kept across a warden restart: the stop still comes
// unreachableStopAfter after the first look that saw the cut.
func TestTheTimeCutOffIsKeptAcrossAWardenRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(unreachableStopAfter - 3*time.Minute)
	f.h.Restart()
	if f.service("a").PID != pid {
		t.Fatal("the warden restart restarted the service")
	}
	f.h.Advance(4 * time.Minute)
	if stops := f.sentFor(ipc.TypeStop, "a"); len(stops) != 1 {
		t.Fatalf("stops %+v, want the stop unreachableStopAfter after the cut was first seen", stops)
	}
}

// Whether the probe reaches the backend is a fact other modules read.
func TestTheProbesAnswerIsPublishedForOtherModules(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	if up, known := f.w.c.Facts().Network(); !known || !up {
		t.Fatalf("network %v known %v, want reachable", up, known)
	}
	f.net.down = true
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	if up, _ := f.w.c.Facts().Network(); up {
		t.Fatal("the network is still reachable after a failed probe")
	}
}
