package online

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/services"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

func TestEveryServiceGetsTheExecutableInstallVerified(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	specs, _, _ := f.h.Keeper.State()
	for _, folder := range []string{core.EntryFolder, "a"} {
		if specs[ipc.Folder(folder)].Exe != testExe {
			t.Fatalf("%s: spec %+v", folder, specs[ipc.Folder(folder)])
		}
	}
}

func TestWithoutAVerifiedClaudeCodeNoServiceStartsAndTheFolderNeedsAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &world{noClaude: true})
	if specs, _, _ := f.h.Keeper.State(); len(specs) != 0 {
		t.Fatalf("specs %v", specs)
	}
	r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"})
	if r.OK || r.Error.Exit != api.ExitNoClaude {
		t.Fatalf("restart %+v", r)
	}
}

func TestAStartedServiceIsStartingThenOnlineOnceItRegisters(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.wantState("a", StateStarting, "")
	f.h.Advance(signalInterval)
	f.wantState("a", StateStarting, "")
	f.online("a")
}

func TestAServiceThatNeverRegistersIsDownAfterTheWaitAndRestartedWhenIdle(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	pid := f.service("a").PID
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateDown, reasonNotOnline)
	f.h.Advance(keyRestartAfter.Get(f.w.c.Settings()))
	if p := f.service("a"); p.PID == pid || p.State != ipc.StateRunning {
		t.Fatalf("not restarted: %+v", p)
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartOffline {
		t.Fatalf("last restart %+v", lr)
	}
}

func TestAServiceWithNothingReadableIsOnlineAndLimitedWhileTheProbeAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Advance(api.OnlineWait + signalInterval)
	// The verdict carries it, so the module that rolls out a version sees a
	// limited canary.
	f.wantState("a", StateOnline, "")
	if !f.verdict("a").Limited || !f.m.state("a").limited {
		t.Fatalf("not limited: %+v", f.verdict("a"))
	}
}

func TestACrashedServiceIsBackOnlineWithTheRestartRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	if p := f.service("a"); p.PID == pid || p.State != ipc.StateRunning {
		t.Fatalf("service %+v", p)
	}
	f.wantState("a", StateStarting, "")
	if lr := f.m.state("a").lastRestart; lr.Reason != restartExited {
		t.Fatalf("last restart %+v", lr)
	}
	f.online("a")
	if n := len(f.sentFor(ipc.TypeRestart, "a")) + len(f.sentFor(ipc.TypeStart, "a")); n != 0 {
		t.Fatalf("the warden sent %d starts or restarts; the keeper restarts a crash by itself", n)
	}
}

func TestRepeatedFailuresGiveOneDownEventAndOneRecoveredEvent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for i := 0; i < 40; i++ {
		f.h.Keeper.Exit("a", 1)
		f.h.Advance(signalInterval)
	}
	if n := len(f.open(codeFolderDown.Name(), "a")); n != 1 {
		t.Fatalf("%d open folder_down", n)
	}
	if n := len(f.sentFor(ipc.TypeRestart, "a")) + len(f.sentFor(ipc.TypeStart, "a")); n != 0 {
		t.Fatalf("the warden added %d starts to the keeper's own retries", n)
	}
	f.online("a")
	if n := len(f.open(codeFolderDown.Name(), "a")); n != 0 {
		t.Fatal("folder_down still open")
	}
	if n := len(f.h.EventsOf(codeFolderRecovered.Name())); n != 1 {
		t.Fatalf("%d folder_recovered", n)
	}
	if n := len(f.h.EventsOf(codeFolderDown.Name())); n != 1 {
		t.Fatalf("%d folder_down in all", n)
	}
}

func TestAnUnreachableServiceIsRestartedWhenIdleNotDuringATurn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	f.h.Keeper.Output("a", "·|· Reconnecting · retrying in 2.3s · disconnected 0s\n", "")
	f.h.Advance(signalInterval)
	f.wantState("a", StateDown, reasonUnreachable)
	f.h.Advance(minutes(10))
	if f.service("a").PID != pid {
		t.Fatal("restarted during a turn")
	}
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Fatal("not restarted once idle")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartOffline {
		t.Fatalf("last restart %+v", lr)
	}
}

// A connection reset leaves failed heartbeats in a session's log and the next
// ones go out: the folder was never unreachable, and its service, with the
// conversation in it, is left alone.
func TestAFailedHeartbeatFollowedByGoodOnesNeitherTakesTheFolderDownNorRestartsIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.h.Advance(minutes(2))
	pid := f.service("a").PID
	session := filepath.Join(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), "debug-cse_abc.log")
	if err := os.MkdirAll(filepath.Dir(session), 0o700); err != nil {
		t.Fatal(err)
	}
	now := f.h.Clock.Now()
	log := stamp(now.Add(-100*time.Second), "DEBUG", "spawned") +
		stamp(now.Add(-30*time.Second), "ERROR", patHeartFailed+": ECONNRESET") +
		stamp(now.Add(-10*time.Second), "ERROR", patHeartFailed+": ECONNRESET")
	for i := 0; i < 20; i++ {
		log += stamp(f.h.Clock.Now(), "DEBUG", patHeartbeat)
		if err := os.WriteFile(session, []byte(log), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(session, f.h.Clock.Now(), f.h.Clock.Now()); err != nil {
			t.Fatal(err)
		}
		f.h.Advance(signalInterval)
		f.wantState("a", StateOnline, "")
	}
	if f.service("a").PID != pid {
		t.Fatal("restarted")
	}
}

func TestARestartForAnUnreachableServiceIsDroppedWhenItIsBackBeforeTheTurnEnds(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	f.reconnecting("a", "")
	f.h.Advance(minutes(5))
	if len(f.h.W.Waits(ipc.Folder("a"))) != 1 {
		t.Fatalf("waits %+v", f.h.W.Waits(ipc.Folder("a")))
	}
	f.h.Keeper.Output("a", "[10:00:00] Reconnected after 3s\n", "")
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID != pid {
		t.Fatal("a service back online was restarted")
	}
}

func TestARestartAskedForStillHappensWhenTheServiceWasUnreachableForAWhile(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	f.reconnecting("a", "")
	f.h.Advance(minutes(5))
	f.h.Keeper.Output("a", "[10:00:00] Reconnected after 3s\n", "")
	f.h.Advance(signalInterval)
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Fatal("the restart asked for was lost")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartRequested || lr.By != "terminal" {
		t.Fatalf("last restart %+v", lr)
	}
}

func TestARestartAskedForStillHappensWhenTheNetworkWasGoneForAWhile(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(minutes(3))
	f.net.down = false
	f.h.Advance(minutes(3))
	f.wantState("a", StateDown, reasonUnreachable)
	f.h.Keeper.Output("a", "[10:00:00] Reconnected after 3s\n", "")
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Fatal("the restart asked for was lost")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartRequested || lr.By != "terminal" {
		t.Fatalf("last restart %+v", lr)
	}
}

// The service crashes while the restart asked for waits: the keeper's new run
// takes the recorded reason, and the restart that still waits is recorded as
// asked for all the same, not as an exit nobody arranged.
func TestARestartAskedForIsRecordedAsThatAfterACrashAndAnUnreachableRun(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.w.busy("a")
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}); !r.OK {
		t.Fatalf("restart %+v", r)
	}
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(signalInterval)
	f.w.busy("a")
	f.online("a")
	pid := f.service("a").PID
	if len(f.h.W.Waits(ipc.Folder("a"))) != 1 {
		t.Fatalf("waits %+v", f.h.W.Waits(ipc.Folder("a")))
	}
	f.reconnecting("a", "")
	f.h.Advance(minutes(5))
	f.w.idle("a")
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Fatal("not restarted once idle")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartRequested || lr.By != "terminal" {
		t.Fatalf("last restart %+v", lr)
	}
}

func TestWhileTheNetworkIsDownNothingRestartsAndAfterItReturnsServicesAreRestarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.online(core.EntryFolder)
	pid := f.service("a").PID
	f.net.down = true
	f.h.Keeper.Output("a", "·|· Reconnecting · retrying in 2.3s\n", "")
	f.h.Advance(minutes(5)) // well within unreachableStopAfter: Claude Code is left to reconnect
	f.wantState("a", StateDown, reasonUnreachable)
	f.wantState(core.EntryFolder, StateDown, reasonUnreachable)
	if f.service("a").PID != pid {
		t.Fatal("restarted while the network was down")
	}
	// The entry reconnects by itself; folder a stays reconnecting.
	f.net.down = false
	f.h.Keeper.Output(core.EntryFolder, "[10:00:00] Reconnected after 3s\n", "")
	f.h.Advance(minutes(3))
	f.wantState(core.EntryFolder, StateOnline, "")
	if f.service("a").PID == pid {
		t.Fatal("a service not online after the grace was not restarted")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartNetworkRecovered {
		t.Fatalf("last restart %+v", lr)
	}
	f.online("a")
}

// reconnecting makes the folder's running service print a Reconnecting line;
// for, when not empty, is how long it says it has been disconnected.
func (f *fixture) reconnecting(folder, disconnected string) {
	line := "·|· Reconnecting · retrying in 2.3s"
	if disconnected != "" {
		line += " · disconnected " + disconnected
	}
	f.h.Keeper.Output(folder, line+"\n", "")
}

// Claude Code gives up by itself about 10 minutes after it loses the backend,
// and may then drop its environment (Claude Code 2.1.345, 2026-12-18): its
// next start is a new computer in the app. A normal stop keeps it. So a
// service cut off from the backend for unreachableStopAfter while the probe
// fails is stopped normally and held, with no start but a trial now and
// then; once the probe succeeds, each starts again, recorded as
// network_recovered.
func TestALongNetworkLossStopsEveryServiceBeforeClaudeCodeGivesUpAndStartsItOnceTheNetworkIsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.online(core.EntryFolder)
	pid := f.service("a").PID
	f.net.down = true
	f.reconnecting("a", "")
	f.reconnecting(core.EntryFolder, "")
	f.h.Advance(unreachableStopAfter - time.Minute)
	if f.service("a").PID != pid || len(f.sentFor(ipc.TypeStop, "a")) != 0 {
		t.Fatal("stopped before the bound")
	}
	f.h.Advance(2 * time.Minute)
	for _, folder := range []string{"a", core.EntryFolder} {
		if stops := f.sentFor(ipc.TypeStop, folder); len(stops) != 1 || stops[0].Mode != ipc.StopGraceful {
			t.Fatalf("%s: stops %+v, want one normal stop", folder, stops)
		}
		if p := f.service(folder); p.State != ipc.StateHeld {
			t.Fatalf("%s: service %+v, want held", folder, p)
		}
		f.wantState(folder, StateDown, reasonUnreachable)
	}
	// A trial start after trialStartInterval; without the network it ends
	// at once (exit 69) and the folder is held again.
	f.h.Advance(trialStartInterval)
	if p := f.service("a"); p.State != ipc.StateRunning {
		t.Fatalf("no trial start: %+v", p)
	}
	f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
	f.h.Settle()
	if p := f.service("a"); p.State != ipc.StateHeld {
		t.Fatalf("not held again after the trial: %+v", p)
	}
	f.h.Keeper.Exit(core.EntryFolder, claudetext.ExitCannotRegister)
	f.h.Advance(minutes(3))
	f.wantState("a", StateDown, reasonUnreachable)
	if ev := f.open(codeFolderDown.Name(), "a"); len(ev) != 1 || ev[0].Fields["reason"] != reasonUnreachable ||
		!strings.Contains(ev[0].What, "once the network is back") {
		t.Fatalf("down events %+v", ev)
	}
	if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 {
		t.Fatal("a person is asked to act")
	}

	f.net.down = false
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	for _, folder := range []string{"a", core.EntryFolder} {
		if p := f.service(folder); p.State != ipc.StateRunning || len(f.h.W.Holds(ipc.Folder(folder))) != 0 {
			t.Fatalf("%s: not started once the network was back: %+v, holds %+v", folder, p, f.h.W.Holds(ipc.Folder(folder)))
		}
		if lr := f.m.state(folder).lastRestart; lr.Reason != restartNetworkRecovered {
			t.Fatalf("%s: last restart %+v", folder, lr)
		}
	}
	f.online("a")
	if len(f.open(codeFolderDown.Name(), "a")) != 0 {
		t.Fatal("the down event stays open")
	}
}

// The probe can fail while Claude Code is fine (a proxy named only in its
// settings, a certificate only it trusts): a service still connected by its
// own text is never stopped or held, however long the probe fails.
func TestAServiceStillConnectedIsNotStoppedWhileOnlyTheProbeFails(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.net.down = true
	f.h.Advance(minutes(20))
	if f.service("a").PID != pid || len(f.sentFor(ipc.TypeStop, "a")) != 0 || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("a connected service was stopped or held: %+v, holds %+v", f.service("a"), f.h.W.Holds(ipc.Folder("a")))
	}
}

// Held while the probe still fails after the network is back: the trial
// start reaches the backend, and the connected service is not held again.
func TestATrialStartThatConnectsWhileTheProbeStillFailsIsKept(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(unreachableStopAfter + time.Minute)
	if f.service("a").State != ipc.StateHeld {
		t.Fatalf("not held: %+v", f.service("a"))
	}
	f.h.Advance(trialStartInterval)
	pid := f.service("a").PID
	if pid == 0 {
		t.Fatalf("no trial start: %+v", f.service("a"))
	}
	f.connect("a")
	f.h.Advance(minutes(20))
	if p := f.service("a"); p.PID != pid || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("the connected trial run was stopped or held: %+v, holds %+v", p, f.h.W.Holds(ipc.Folder("a")))
	}
}

// The time cut off is the service's own: the probe failed only a moment ago
// (a warden that just started, a probe that answered once at 7:59, a long
// probe interval), but the service says it has been disconnected for more
// than unreachableStopAfter, so it is stopped at once.
func TestTheTimeCutOffIsTakenFromTheServicesOwnStatusLine(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.net.down = true
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	f.reconnecting("a", "8m 10s")
	f.h.Advance(signalInterval)
	if stops := f.sentFor(ipc.TypeStop, "a"); len(stops) != 1 || f.service("a").State != ipc.StateHeld {
		t.Fatalf("not stopped by the service's own clock: stops %+v, %+v", stops, f.service("a"))
	}
}

// The same from the debug log: the connection left the connected state 9
// minutes ago and never came back.
func TestTheTimeCutOffIsTakenFromTheServicesDebugLog(t *testing.T) {
	t.Parallel()
	for name, at := range map[string]func(layout.Layout) string{
		"": func(l layout.Layout) string { return l.ServiceDebugLog("folder", "a") },
		"one that an earlier version gave its start options": func(l layout.Layout) string { return l.OlderServiceDebugLog("a") },
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			f.online("a")
			f.h.Advance(minutes(20))
			log := at(f.h.Layout)
			os.MkdirAll(filepath.Dir(log), 0o700)
			now := f.h.Clock.Now()
			os.WriteFile(log, []byte(stamp(now.Add(-9*time.Minute), "DEBUG", patWatch+"connected -> backoff after network")+
				stamp(now.Add(-9*time.Minute), "DEBUG", patServiceFailed+" for sessionId=x: connect ECONNREFUSED")+
				stamp(now.Add(-time.Minute), "DEBUG", patServiceFailed+" for sessionId=x: connect ECONNREFUSED")), 0o600)
			f.reconnecting("a", "") // a status line that gives no time
			f.net.down = true
			f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
			if stops := f.sentFor(ipc.TypeStop, "a"); len(stops) != 1 {
				t.Fatalf("not stopped by the debug log's clock: stops %+v", stops)
			}
		})
	}
}

// The probe answers again (once, by luck) while the service has been cut off
// longer than unreachableStopAfter by its own clock: it is restarted at once,
// not after online.restart_after.
func TestAServiceCutOffLongIsRestartedAtOnceWhenTheProbeAnswers(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.reconnecting("a", "8m 30s")
	f.h.Advance(signalInterval)
	if f.service("a").PID == pid {
		t.Fatal("not restarted at once")
	}
	if lr := f.m.state("a").lastRestart; lr.Reason != restartOffline {
		t.Fatalf("last restart %+v", lr)
	}
}

// The probe answers again while the service says it has been disconnected
// longer than unreachableStopAfter: the restart ordered at once is the one
// after the network's return; the grace does not restart the new run again.
func TestARestartForALongCutIsTheOnlyOneAfterTheNetworksReturn(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.net.down = true
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	// Below the bound while the probe still fails; past it once the probe
	// answers, and the grace begins.
	f.net.down = false
	f.reconnecting("a", "7m 45s")
	f.h.Advance(2 * signalInterval)
	pid := f.service("a").PID
	if lr := f.m.state("a").lastRestart; lr.Reason != restartOffline {
		t.Fatalf("last restart %+v", lr)
	}
	f.h.Advance(keyRecoveryGrace.Get(f.w.c.Settings()) + signalInterval)
	if f.service("a").PID != pid {
		t.Fatalf("restarted again at the grace's end: %+v", f.m.state("a").lastRestart)
	}
}

// A restart asked for during the hold waits for it; the start once the
// network is back is that restart, recorded as network_recovered.
func TestARestartAskedForDuringTheHoldIsTheStartOnceTheNetworkIsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(unreachableStopAfter + time.Minute)
	if r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}); !r.OK {
		t.Fatalf("restart %+v", r.Error)
	}
	f.h.Settle()
	f.net.down = false
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	pid := f.service("a").PID
	if lr := f.m.state("a").lastRestart; lr.Reason != restartNetworkRecovered {
		t.Fatalf("last restart %+v", lr)
	}
	f.online("a")
	if f.service("a").PID != pid || len(f.h.W.Waits(ipc.Folder("a"))) != 0 {
		t.Fatalf("started twice, or a restart still waits: %+v", f.h.W.Waits(ipc.Folder("a")))
	}
}

// The hold of a long network loss outlives the warden that placed it: the
// next one shows the folder down as unreachable, not needing a person, and
// starts it once its own probe succeeds.
func TestAFolderHeldForALongNetworkLossIsStartedByTheNextWardensProbe(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.net.down = true
	f.reconnecting("a", "")
	f.h.Advance(unreachableStopAfter + 2*time.Minute)
	if f.service("a").State != ipc.StateHeld {
		t.Fatalf("not held: %+v", f.service("a"))
	}
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(signalInterval)
	f.wantState("a", StateDown, reasonUnreachable)
	if f.service("a").State != ipc.StateHeld {
		t.Fatalf("not held after the restart: %+v", f.service("a"))
	}
	f.net.down = false
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	if p := f.service("a"); p.State != ipc.StateRunning || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("not started by the probe: %+v, holds %+v", p, f.h.W.Holds(ipc.Folder("a")))
	}
	f.online("a")
}

func TestALoginErrorIsSentOnToTheLoginOnceARunAndItsHoldShowsTheFolderNeedingAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Output("a", "Error: You must be logged in to use Remote Control.\n", "")
	f.h.Advance(signalInterval)
	f.h.Advance(signalInterval)
	if len(f.w.loginChecks) != 1 || f.w.loginChecks[0] != (core.LoginCheck{Folder: "a", Reason: claudetext.NeedLogin}) {
		t.Fatalf("login checks %+v", f.w.loginChecks)
	}
	if len(f.h.W.Holds(ipc.Folder("a"))) != 0 || len(f.h.EventsOf(events.CodeFolderNeedsAction.Name())) != 0 {
		t.Fatal("online held the folder for the login itself")
	}
	// The login's module holds every service: the folder needs action, with
	// no event of its own, and no run is started.
	f.w.c.Services().Hold(ipc.Folder("a"), claudetext.NeedLogin)
	f.h.Settle()
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(trialStartInterval * 2)
	f.wantState("a", StateNeedsAction, reasonLoginInvalid)
	if p := f.service("a"); p.State != ipc.StateHeld {
		t.Fatalf("service %+v", p)
	}
	if len(f.h.EventsOf(events.CodeFolderNeedsAction.Name())) != 0 || len(f.h.EventsOf(codeFolderDown.Name())) != 0 {
		t.Fatalf("events %+v", f.h.Events(true))
	}
	// The login is valid again: the hold ends and the folder comes online.
	f.w.c.Services().Release(ipc.Folder("a"), claudetext.NeedLogin)
	f.h.Advance(signalInterval)
	if f.service("a").State != ipc.StateRunning {
		t.Fatalf("service %+v", f.service("a"))
	}
	f.online("a")
}

func TestAnAccountChangeInTheOutputIsSentOnAndHoldsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Output("a", "Remote Control stopped: the signed-in claude.ai account or organization changed on this machine\n", "")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	if len(f.w.loginChecks) != 1 || f.w.loginChecks[0].Reason != claudetext.NeedAccount || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("login checks %+v holds %+v", f.w.loginChecks, f.h.W.Holds(ipc.Folder("a")))
	}
}

func TestALoginErrorWhileTheProbeFailsIsTheNetworkAndHoldsNothing(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.net.down = true
	f.h.Advance(minutes(2)) // the probe has failed
	f.h.Keeper.Output("a", "Error: You must be logged in to use Remote Control.\n", "")
	f.h.Advance(signalInterval)
	if h := f.h.W.Holds(ipc.Folder("a")); len(h) != 0 {
		t.Fatalf("holds %+v while the probe fails", h)
	}
	if v := f.verdict("a"); v.State == StateNeedsAction {
		t.Fatalf("verdict %+v while the probe fails", v)
	}
}

func TestAServiceThatRegistersSecondsAfterItStartedIsOnlineWithoutWaitingForTheRegularJudgement(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Advance(2 * time.Second)
	f.connect("a")
	f.h.Advance(5 * time.Second) // well before the regular judgement every signalInterval
	f.wantState("a", StateOnline, "")
}

func TestTheVariableThatTurnsFeatureFlagsOffIsNamedAsWhatStopsRemoteControl(t *testing.T) {
	t.Parallel()
	w := &world{env: []string{"DISABLE_GROWTHBOOK=1"}}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	if ev := f.open(events.CodeFolderNeedsAction.Name(), "a"); len(ev) != 1 || !strings.Contains(ev[0].What, "DISABLE_GROWTHBOOK") {
		t.Fatalf("events %+v", ev)
	}
}

func TestARemoteControlVariableHoldsTheFolderNamingItUntilItIsLeftOut(t *testing.T) {
	t.Parallel()
	w := &world{env: []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	ev := f.open(events.CodeFolderNeedsAction.Name(), "a")
	if len(ev) != 1 || !strings.Contains(ev[0].What, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC") ||
		!strings.Contains(ev[0].ToDo, "env.exclude") || ev[0].Fields["source"] != "the login shell's environment" {
		t.Fatalf("events %+v", ev)
	}
	// Left out of the services' environment: the hold ends and the service
	// comes online.
	w.env = nil
	w.c.Services().InvalidateSpecs()
	f.h.Advance(signalInterval)
	if p := f.service("a"); p.State != ipc.StateRunning {
		t.Fatalf("service %+v", p)
	}
	f.online("a")
	if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 {
		t.Fatal("event still open")
	}
}

func TestExit69WithTheProbeFailingIsTheNetworkNotACause(t *testing.T) {
	t.Parallel()
	w := &world{env: []string{"ANTHROPIC_API_KEY=x"}}
	f := newFixture(t, w)
	f.net.down = true
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
	f.h.Settle()
	if len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("held: %+v", f.h.W.Holds(ipc.Folder("a")))
	}
}

func TestATrustRefusalIsSentOnToTheFolderList(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Output("a", "Error: Workspace not trusted. Please run `claude` in /x/a first.\n", "")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	if len(f.w.trustRefused) != 1 || f.w.trustRefused[0] != "a" {
		t.Fatalf("sent %v", f.w.trustRefused)
	}
	// A start may have come before the trust was written; the next start
	// tells, so this exit is not yet called a refusal of nestbox's trust.
	for _, r := range f.h.Logs.Find("", "online.trust", "", "") {
		if strings.Contains(r.Msg, "refused") {
			t.Fatalf("the first untrusted exit is logged as a refusal: %q", r.Msg)
		}
	}
}

func TestARestartAskedByASessionHappensWithoutConfirmationAndIsRecorded(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	r := f.h.Tool("a", "c1", ToolRestart, RestartArgs{Now: true})
	if !r.OK {
		t.Fatalf("tool %+v", r)
	}
	var text string
	f.h.Decode(r, &text)
	if !strings.Contains(text, "restarting") {
		t.Fatalf("reply %q", text)
	}
	if f.service("a").PID == pid {
		t.Fatal("not restarted")
	}
	lr := f.m.state("a").lastRestart
	if lr.Reason != restartRequested || lr.By != "session c1 in a" || !lr.At.Equal(f.h.Clock.Now()) {
		t.Fatalf("last restart %+v", lr)
	}
	if recs := f.h.Logs.Find("", "online.restart", "", ""); len(recs) == 0 || !strings.Contains(recs[0].Attr("by"), "session c1") {
		t.Fatal("no log record")
	}
}

func TestARestartFromTheTerminalWaitsForIdleUnlessAskedForAtOnce(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	f.w.busy("a")
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}), &r)
	if !r.Waiting || f.service("a").PID != pid {
		t.Fatalf("reply %+v, pid %d", r, f.service("a").PID)
	}
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a", Now: true}), &r)
	if r.Waiting || f.service("a").PID == pid {
		t.Fatalf("reply %+v", r)
	}
	if bad := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "nope"}); bad.OK || bad.Error.Code != api.CodeNotFound {
		t.Fatalf("unknown folder: %+v", bad)
	}
}

func TestAStoppedServiceOfAnEnabledFolderWithNoHoldIsStarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateStopped, SpecID: f.service("a").SpecID})
	f.h.Settle()
	if len(f.sentFor(ipc.TypeStart, "a")) == 0 {
		t.Fatal("no start sent")
	}
}

func TestFirstEnableDoneIsRaisedOnceWhenTheEntryIsFirstOnline(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &world{setupDone: true})
	f.online(core.EntryFolder)
	f.h.Keeper.Exit(core.EntryFolder, 1)
	f.online(core.EntryFolder)
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.online(core.EntryFolder)
	if n := len(f.h.EventsOf(codeFirstEnableDone.Name())); n != 1 {
		t.Fatalf("%d first_enable_done", n)
	}
}

func TestARegistrationAsADifferentComputerIsAnEventAndNoRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	log := f.h.Layout.ServiceDebugLog("folder", "a")
	os.MkdirAll(filepath.Dir(log), 0o700)
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", patRegistered+"env_1")), 0o600)
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	f.h.Keeper.Exit("a", 0)
	f.h.Settle()
	pid := f.service("a").PID
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", patRegistered+"env_2")), 0o600)
	f.h.Advance(signalInterval)
	if ev := f.open(codeFolderNewComputer.Name(), "a"); len(ev) != 1 || ev[0].Fields["environment_id"] != "env_2" {
		t.Fatalf("events %+v", ev)
	}
	if !f.m.state("a").newComputer || f.service("a").PID != pid {
		t.Fatal("not marked, or restarted")
	}
}

// folder.new_computer shows the open folder_new_computer event: it clears
// when the event is acknowledged, and stays clear after a warden restart.
func TestNewComputerClearsWhenItsEventIsAcknowledged(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	log := f.h.Layout.ServiceDebugLog("folder", "a")
	os.MkdirAll(filepath.Dir(log), 0o700)
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", patRegistered+"env_1")), 0o600)
	f.h.Advance(signalInterval)
	f.h.Keeper.Exit("a", 0)
	f.h.Settle()
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "DEBUG", patRegistered+"env_2")), 0o600)
	f.h.Advance(signalInterval)
	ev := f.open(codeFolderNewComputer.Name(), "a")
	if len(ev) != 1 || !f.m.state("a").newComputer {
		t.Fatalf("events %+v", ev)
	}
	if err := f.h.W.Events().Ack(t.Context(), ev[0].ID, "terminal"); err != nil {
		t.Fatal(err)
	}
	f.w.c.Notify(core.NotifyEventAcknowledged, core.EventAcknowledged{ID: ev[0].ID, Code: ev[0].Code,
		Folder: ev[0].Folder, Key: ev[0].Key})
	f.h.Settle()
	if f.m.state("a").newComputer {
		t.Fatal("still marked after the acknowledgement")
	}
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(signalInterval)
	if f.m.state("a").newComputer {
		t.Fatal("marked again after a warden restart")
	}
}

// A mark an earlier build kept after its event was acknowledged is cleared
// when the warden starts.
func TestANewComputerMarkWithoutAnOpenEventIsClearedAtStart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.m.state("a").newComputer = true
	f.m.save("a")
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Settle()
	if f.m.state("a").newComputer {
		t.Fatal("still marked with no open event")
	}
}

func TestServicesStayOnlineAcrossAWardenRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	before := len(f.h.Keeper.Sent(ipc.TypeRestart)) + len(f.h.Keeper.Sent(ipc.TypeStart))
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(signalInterval)
	f.wantState("a", StateOnline, "")
	if f.service("a").PID != pid || len(f.h.Keeper.Sent(ipc.TypeRestart))+len(f.h.Keeper.Sent(ipc.TypeStart)) != before {
		t.Fatal("the service was restarted")
	}
	if lr := f.m.state("a").lastRestart; !lr.At.IsZero() {
		t.Fatalf("a restart was recorded: %+v", lr)
	}
}

// A trial start releases the hold, so a warden that starts meanwhile finds none. It takes
// the event up all the same: online the folder closes it, refused again it goes on.
func TestTheEventOfAHoldClosesWhenTheWardenChangesDuringTheTrialStart(t *testing.T) {
	t.Parallel()
	for name, refused := range map[string]bool{"online": false, "refused again": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			refuse := func() {
				f.h.Keeper.Output("a", "Error: Remote Control isn't enabled for this account\n", "")
				f.h.Keeper.Exit("a", 1)
				f.h.Settle()
			}
			for f.service("a").State == ipc.StateRunning {
				refuse()
			}
			f.wantState("a", StateNeedsAction, reasonRCDisabled)
			f.h.Advance(trialStartInterval)
			if f.service("a").State != ipc.StateRunning || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
				t.Fatalf("no trial start: %+v", f.service("a"))
			}
			f.h.Restart()
			f.w.idle(core.EntryFolder, "a")
			want := 0
			if refused {
				for f.service("a").State == ipc.StateRunning {
					refuse()
				}
				f.wantState("a", StateNeedsAction, reasonRCDisabled)
				want = 1
			} else {
				f.online("a")
			}
			if ev := f.open(events.CodeFolderNeedsAction.Name(), "a"); len(ev) != want {
				t.Errorf("%d open, want %d: %+v", len(ev), want, ev)
			}
		})
	}
}

func TestAHeldFolderIsStillHeldAndRecoversAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for f.service("a").State == ipc.StateRunning {
		f.h.Keeper.Output("a", "Error: Remote Control isn't enabled for this account\n", "")
		f.h.Keeper.Exit("a", 1)
		f.h.Settle()
	}
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	held := f.h.Clock.Now()
	f.h.Advance(time.Second)
	f.h.Restart()
	// The log has the hold, the event stands as it was opened, and the status goes on.
	if l := f.h.Logs.Find("core", "core.hold", "", "a"); len(l) != 1 || l[0].Attr("reason") != reasonRCDisabled || !l[0].T.Equal(held) {
		t.Errorf("the log of the hold: %+v, held at %s", l, held)
	}
	if e := f.open(events.CodeFolderNeedsAction.Name(), "a"); len(e) != 1 || e[0].Fields["reason"] != reasonRCDisabled || !e[0].Started.Equal(held) {
		t.Errorf("the event: %+v, held at %s", e, held)
	}
	f.wantState("a", StateNeedsAction, reasonRCDisabled)
	f.w.idle(core.EntryFolder, "a")
	// Remote Control is on again: a trial start soon after the restart finds it.
	f.h.Advance(minutes(1))
	if f.service("a").State != ipc.StateRunning {
		t.Fatalf("no trial start after the restart: %+v", f.service("a"))
	}
	f.online("a")
	if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatal("the hold or its event stays")
	}
}

func TestAHeldRemoteControlVariableIsReReadAfterAWardenRestart(t *testing.T) {
	t.Parallel()
	w := &world{env: []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1"}}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	f.h.Restart()
	f.w.idle(core.EntryFolder, "a")
	f.h.Advance(signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	w.env = nil
	w.c.Services().InvalidateSpecs()
	f.h.Advance(signalInterval)
	if f.service("a").State != ipc.StateRunning || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
		t.Fatalf("service %+v holds %+v", f.service("a"), f.h.W.Holds(ipc.Folder("a")))
	}
	f.online("a")
	if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 {
		t.Fatal("event still open")
	}
}

func TestARemoteControlRefusalTheLoginReadCannotSeeHoldsTheFolderWithOneEvent(t *testing.T) {
	t.Parallel()
	for _, line := range []string{
		"Error: Your organization requires Trusted Devices for Remote Control.",
		"Error: Unable to determine your organization for Remote Control eligibility.",
		"Error: Your session expired for trusted-device check.",
	} {
		f := newFixture(t, nil)
		pid := f.service("a").PID
		for range 4 {
			f.h.Keeper.Output("a", line+"\n", "")
			f.h.Keeper.Exit("a", 1)
			f.h.Advance(signalInterval)
		}
		f.wantState("a", StateNeedsAction, reasonLoginInvalid)
		if p := f.service("a"); p.State == ipc.StateRunning || p.PID > pid+1 {
			t.Fatalf("%s: service %+v (first pid %d)", line, p, pid)
		}
		if n := len(f.open(events.CodeFolderNeedsAction.Name(), "a")); n != 1 {
			t.Fatalf("%s: events %d", line, n)
		}
		// The login is read as well, once for the run.
		if len(f.w.loginChecks) != 1 {
			t.Fatalf("%s: login checks %+v", line, f.w.loginChecks)
		}
		// Across a warden restart the hold stays; once the cause is gone a
		// trial start brings the folder back and closes the event.
		f.h.Restart()
		f.w.idle(core.EntryFolder, "a")
		f.wantState("a", StateNeedsAction, reasonLoginInvalid)
		f.h.Advance(minutes(1))
		f.online("a")
		if len(f.open(events.CodeFolderNeedsAction.Name(), "a")) != 0 || len(f.h.W.Holds(ipc.Folder("a"))) != 0 {
			t.Fatalf("%s: the hold or its event stays", line)
		}
	}
}

func TestAFolderHeldForNoUsableClaudeCodeNeedsAction(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.w.c.Services().Hold(ipc.Folder("a"), reasonClaudeUnavailable)
	f.h.Settle()
	f.h.Keeper.Exit("a", 1)
	f.h.Advance(signalInterval)
	f.wantState("a", StateNeedsAction, reasonClaudeUnavailable)
}

func TestANewServiceIsLookedAtOneThreeFiveTenFifteenAndTwentySecondsAfterItStarted(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ connect, seen time.Duration }{
		{2 * time.Second, 3 * time.Second},
		{6 * time.Second, 10 * time.Second},
		{16 * time.Second, 20 * time.Second},
	} {
		f := newFixture(t, nil)
		f.h.AdvanceTo(coretest.Start.Add(c.connect))
		f.connect("a")
		f.h.AdvanceTo(coretest.Start.Add(c.seen - time.Millisecond))
		f.wantState("a", StateStarting, "")
		f.h.AdvanceTo(coretest.Start.Add(c.seen))
		f.wantState("a", StateOnline, "")
	}
}

func TestARemoteControlVariableInTheFoldersSettingsIsNamedWithThatFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := &world{cwd: dir}
	f := newFixture(t, w)
	file := filepath.Join(dir, ".claude", "settings.local.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte(`{"env":{"CLAUDE_CODE_OAUTH_TOKEN":"x"}}`), 0o600)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateNeedsAction, reasonRCEnv)
	ev := f.open(events.CodeFolderNeedsAction.Name(), "a")
	if len(ev) != 1 || ev[0].Fields["variable"] != "CLAUDE_CODE_OAUTH_TOKEN" || ev[0].Fields["source"] != file ||
		!strings.Contains(ev[0].What, file) {
		t.Fatalf("events %+v", ev)
	}
}

// The probe goes through the service's proxy, which a Claude Code settings
// file's env may name over the environment the keeper starts it with.
func TestTheProbeTakesTheProxyFromTheFoldersSettingsEnv(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	w := &world{cwd: dir, env: []string{"HTTPS_PROXY=http://shell:1"}}
	f := newFixture(t, w)
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	if f.net.proxy != "http://shell:1" {
		t.Fatalf("proxy %q from the environment", f.net.proxy)
	}
	file := filepath.Join(dir, ".claude", "settings.json")
	os.MkdirAll(filepath.Dir(file), 0o700)
	os.WriteFile(file, []byte(`{"env":{"HTTPS_PROXY":"http://settings:2"}}`), 0o600)
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()))
	if f.net.proxy != "http://settings:2" {
		t.Fatalf("proxy %q, want the settings file's", f.net.proxy)
	}
}

func TestEnablingAFolderLastOnlineThirtyDaysAgoWarnsOfANewComputer(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	if got := f.h.W.Impact("a", core.ImpactEnable); len(got) != 0 {
		t.Fatalf("never online: %v", got)
	}
	f.online("a")
	f.wantState("a", StateOnline, "")
	if got := f.h.W.Impact("a", core.ImpactEnable); len(got) != 0 {
		t.Fatalf("just online: %v", got)
	}
	// As if the folder had been disabled that long ago.
	f.m.state("a").seen = f.h.Clock.Now().Add(-newComputerAfter + 1)
	if got := f.h.W.Impact("a", core.ImpactEnable); len(got) != 0 {
		t.Fatalf("just under thirty days away: %v", got)
	}
	f.m.state("a").seen = f.h.Clock.Now().Add(-newComputerAfter)
	got := f.h.W.Impact("a", core.ImpactEnable)
	if len(got) != 1 || !strings.Contains(got[0], "new computer") {
		t.Fatalf("thirty days away: %v", got)
	}
	if got := f.h.W.Impact("a", core.ImpactDisable); len(got) != 0 {
		t.Fatalf("disabling: %v", got)
	}
}

func TestTheTimerScaleShortensTheWaitForARegistration(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil, WithTimerScale(0.1))
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.service("a")
	f.h.Advance(api.OnlineWait/10 + signalInterval/10)
	f.wantState("a", StateDown, reasonNotOnline)
}

func TestARunWhoseDebugLogStaysEmptyAfterTheWaitIsReportedSilentOnce(t *testing.T) {
	t.Parallel()
	w := &world{}
	f := newFixture(t, w)
	f.h.Advance(api.OnlineWait / 2)
	if len(w.runLogsOf("a")) != 0 {
		t.Fatalf("reported before the wait: %+v", w.runLogs)
	}
	f.h.Advance(api.OnlineWait + 2*signalInterval)
	f.h.Advance(2 * signalInterval)
	pid := f.service("a").PID
	if got := w.runLogsOf("a"); len(got) != 1 || got[0] != (services.RunLog{Folder: "a", PID: pid, Silent: true}) {
		t.Fatalf("reports %+v", w.runLogs)
	}
}

func TestARunWhoseDebugLogHasLinesIsReportedNotSilent(t *testing.T) {
	t.Parallel()
	w := &world{}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start, "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + 2*signalInterval)
	pid := f.service("a").PID
	if got := w.runLogsOf("a"); len(got) != 1 || got[0] != (services.RunLog{Folder: "a", PID: pid}) {
		t.Fatalf("reports %+v", w.runLogs)
	}
}

// shortRuns starts and ends runs of folder a, each living one signal interval.
func shortRuns(f *fixture, first, n int) {
	zero := 0
	for i := 0; i < n; i++ {
		f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateRunning, PID: first + i})
		f.h.Advance(signalInterval)
		f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, ExitCode: &zero})
		f.h.Advance(signalInterval)
	}
}

func TestShortRunsWithAnEmptyDebugLogAreEachReportedSilent(t *testing.T) {
	t.Parallel()
	w := &world{}
	f := newFixture(t, w)
	shortRuns(f, 9001, 3)
	silent := map[int]bool{}
	for _, r := range w.runLogsOf("a") {
		if !r.Silent {
			t.Fatalf("a run reported readable: %+v", w.runLogs)
		}
		silent[r.PID] = true
	}
	for _, pid := range []int{9001, 9002, 9003} {
		if !silent[pid] {
			t.Fatalf("run %d of an empty debug log is not counted: %+v", pid, w.runLogs)
		}
	}
}

func TestAShortRunWithLinesInItsDebugLogIsReportedNotSilent(t *testing.T) {
	t.Parallel()
	w := &world{}
	f := newFixture(t, w)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateRunning, PID: 9001})
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(f.h.Clock.Now().Add(time.Second), "DEBUG", "starting")), 0o600)
	f.h.Advance(signalInterval)
	zero := 0
	f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateExited, ExitCode: &zero})
	f.h.Advance(signalInterval)
	for _, r := range w.runLogsOf("a") {
		if r.PID == 9001 {
			if r.Silent {
				t.Fatalf("a run with lines reported silent: %+v", w.runLogs)
			}
			return
		}
	}
	t.Fatalf("the short run is not reported: %+v", w.runLogs)
}

// A folder held for no usable Claude Code (a version below the minimum, or
// one that cannot be repaired): a restart cannot start it, so it is refused
// with that reason rather than accepted and left waiting.
func TestARestartOfAFolderHeldForNoUsableClaudeCodeIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.w.c.Services().Hold(ipc.Folder("a"), reasonClaudeUnavailable)
	f.h.Settle()
	r := f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"})
	if r.OK || r.Error.Exit != api.ExitNoClaude || r.Error.Code != reasonClaudeUnavailable {
		t.Fatalf("restart %+v", r)
	}
}

// A restart of a folder that is idle is carried out at once, so its reply
// says the folder is restarting, not that it waits.
func TestARestartOfAnIdleFolderSaysItIsRestarting(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	pid := f.service("a").PID
	var r RestartReply
	f.h.Decode(f.h.Call(coretest.Terminal(), true, OpRestart, RestartArgs{Folder: "a"}), &r)
	if r.Waiting || r.Text() != "a is restarting.\n" {
		t.Fatalf("reply %+v", r)
	}
	f.h.Settle()
	if f.service("a").PID == pid {
		t.Fatal("not restarted")
	}
}

// A folder whose program the system refuses to start says so in words, without the
// output of the run before; the code of the reason is one of its own, not the
// number that the keeper gives such a start.
func TestAFolderWhoseProgramCannotBeStartedSaysSo(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Output("a", "starting\n", "Error: an earlier run\n")
	f.h.Keeper.Exit("a", 1)
	refused := ipc.ExitStartRefused
	for i := 1; i <= 40; i++ {
		f.h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: ipc.StateBackoff, ExitCode: &refused, Restarts: i})
		f.h.Advance(signalInterval)
	}
	f.wantState("a", StateDown, "start_refused")
	open := f.open(codeFolderDown.Name(), "a")
	if len(open) != 1 || !strings.HasSuffix(open[0].Text(), " (its program could not be started); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder a'.") {
		t.Fatalf("the event: %+v", open)
	}
	if open[0].Fields["reason"] != "start_refused" || open[0].Brief != "down: its program could not be started" {
		t.Errorf("its fields: %q, %q", open[0].Fields["reason"], open[0].Brief)
	}
}

// A folder down after runs that ended by themselves says when it went down,
// how its last run ended, the last line that run printed and that nestbox
// keeps restarting it; the service log that holds that run's whole output is
// in the event's fields. The folder's name is left to the line around the
// text.
func TestADownEventGivesTheEndOfTheLastOutputAndThatNestboxKeepsRestartingIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for i := 0; i < 40; i++ {
		f.h.Keeper.Output("a", "starting\n", "Error: the bridge refused this host\n")
		f.h.Keeper.Exit("a", 1)
		f.h.Advance(signalInterval)
	}
	open := f.open(codeFolderDown.Name(), "a")
	if len(open) != 1 {
		t.Fatalf("%d open folder_down", len(open))
	}
	log := f.h.Layout.ServiceLog("folder", "a")
	text := open[0].Text()
	for _, want := range []string{"Not online since ", "(exit 1, last output \"Error: the bridge refused this host\")",
		"; nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder a'."} {
		if !strings.Contains(text, want) {
			t.Errorf("the text lacks %q: %q", want, text)
		}
	}
	if strings.Contains(text, "folder a ") || strings.Contains(text, "tail") || strings.Contains(text, log) {
		t.Errorf("the text names the folder or points to a log: %q", text)
	}
	if open[0].Fields["log"] != log {
		t.Errorf("fields %v", open[0].Fields)
	}
	b, err := os.ReadFile(log)
	if err != nil || !strings.Contains(string(b), "Error: the bridge refused this host") {
		t.Errorf("the service log does not hold the output it is pointed to for: %v\n%s", err, b)
	}
}

// A folder down after runs that ended without printing anything says so.
func TestADownEventOfRunsThatPrintedNothingSaysNoOutput(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for i := 0; i < 40; i++ {
		f.h.Keeper.Exit("a", 1)
		f.h.Advance(signalInterval)
	}
	open := f.open(codeFolderDown.Name(), "a")
	if len(open) != 1 || !strings.HasSuffix(open[0].Text(), " (exit 1, no output); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder a'.") {
		t.Fatalf("events %+v", open)
	}
}

// A folder whose service runs while the network is down is restarted once
// the network is back, and its down event says so.
func TestADownEventOfARunningServiceWithoutTheNetworkSaysItIsRestartedOnceTheNetworkIsBack(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.net.down = true
	for i := 0; i < 40; i++ {
		f.h.Advance(signalInterval)
	}
	open := f.open(codeFolderDown.Name(), "a")
	if len(open) != 1 || !strings.HasSuffix(open[0].Text(), " (no network); nestbox restarts it once the network is back.") {
		t.Fatalf("events %+v", open)
	}
}

// A folder down while its service runs and never registers says so and that
// nestbox keeps restarting it; the service's debug log, where the service
// writes why, is in the event's fields.
func TestADownEventOfARunningServiceSaysItNeverRegisteredAndKeepsItsDebugLogInItsFields(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	var dbg strings.Builder
	for i := 0; i < 40; i++ {
		// Each run writes its debug log, and never registers.
		dbg.WriteString(stamp(f.h.Clock.Now(), "DEBUG", "starting"))
		os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(dbg.String()), 0o600)
		f.h.Advance(signalInterval)
	}
	open := f.open(codeFolderDown.Name(), "a")
	if len(open) != 1 {
		t.Fatalf("%d open folder_down", len(open))
	}
	text := open[0].Text()
	if !strings.Contains(text, "Not online since ") || !strings.HasSuffix(text, " (running, never registered); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder a'.") ||
		open[0].Fields["log"] != f.h.Layout.ServiceDebugLog("folder", "a") {
		t.Errorf("text %q, fields %v", text, open[0].Fields)
	}
}

// A registered service whose sign-in the backend refuses later writes the
// 401 line to its debug log: the login is read at once, once for the run.
func TestThe401LineOfARegisteredServiceAsksForALoginRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	log := f.h.Layout.ServiceDebugLog("folder", "a")
	os.MkdirAll(filepath.Dir(log), 0o700)
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "ERROR", patAuthFailed)), 0o600)
	f.h.Advance(signalInterval)
	f.h.Advance(signalInterval)
	if len(f.w.loginChecks) != 1 || f.w.loginChecks[0] != (core.LoginCheck{Folder: "a", Reason: claudetext.NeedLogin}) {
		t.Fatalf("login checks %+v", f.w.loginChecks)
	}
}

// A service that writes the 401 line and ends before the next judgement
// read it: the ended run's debug log is read, and the login read is asked
// for.
func TestThe401LineOfAServiceThatEndedAsksForALoginRead(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	log := f.h.Layout.ServiceDebugLog("folder", "a")
	os.MkdirAll(filepath.Dir(log), 0o700)
	os.WriteFile(log, []byte(stamp(f.h.Clock.Now(), "ERROR", patAuthFailed)), 0o600)
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	if len(f.w.loginChecks) != 1 || f.w.loginChecks[0] != (core.LoginCheck{Folder: "a", Reason: claudetext.NeedLogin}) {
		t.Fatalf("login checks %+v", f.w.loginChecks)
	}
}

// A host whose network comes up seconds after boot: the warden's first probe
// fails, and is tried again soon, so a service that registers meanwhile reads
// online within seconds, not after the next regular probe.
func TestAFailedFirstProbeIsTriedAgainSoonSoAServiceIsOnlineOnceTheNetworkIsUp(t *testing.T) {
	t.Parallel()
	f := newFixtureNet(t, nil, &netState{down: true})
	f.connect("a")
	f.h.Advance(2 * time.Second)
	f.wantState("a", StateDown, reasonUnreachable)
	f.net.down = false
	f.h.Advance(bootProbeRetryDelay + time.Second)
	f.wantState("a", StateOnline, "")
	// Once it succeeded, the probe is back to its regular interval.
	n := f.net.probes
	f.h.Advance(keyProbeInterval.Get(f.w.c.Settings()) - 2*bootProbeRetryDelay)
	if f.net.probes != n {
		t.Fatalf("%d probes after the retry succeeded, want none before the regular one", f.net.probes-n)
	}
}

// The retries are for the first probe only, and a bounded number: a probe
// that fails later, and a first probe that keeps failing, wait for the
// regular interval.
func TestOnlyAFailedFirstProbeIsTriedAgainAndOnlyAFewTimes(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	interval := keyProbeInterval.Get(f.w.c.Settings())
	f.net.down = true
	n := f.net.probes
	f.h.Advance(interval - signalInterval + time.Second) // just past the regular probe, which fails
	f.h.Advance(interval - 2*time.Second)
	if f.net.probes != n+1 {
		t.Fatalf("%d probes before the next regular one after a later failure, want 1", f.net.probes-n)
	}

	g := newFixtureNet(t, nil, &netState{down: true})
	g.h.Advance(bootProbeRetries*bootProbeRetryDelay + time.Second)
	if g.net.probes != 1+bootProbeRetries {
		t.Fatalf("%d probes, want the first and %d retries", g.net.probes, bootProbeRetries)
	}
}

const alreadyServed = "Error: This folder is already served by a terminal `claude remote-control` on this device. Stop it first.\n" +
	"Exiting in about 53 seconds.\n"

// Claude Code refuses a folder for some minutes after its service changed the
// way it keeps its environment (exit 69), and then takes it.
func TestAFolderClaudeCodeStillHoldsAsServedIsStartingThroughItsRefusedRuns(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.online("a")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	for range 3 {
		f.h.Keeper.Output("a", alreadyServed, "")
		f.h.Advance(signalInterval)
		f.wantState("a", StateStarting, reasonAlreadyServed)
		f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
		f.h.Settle()
		f.wantState("a", StateStarting, reasonAlreadyServed)
	}
	f.online("a")
	// A later end is judged on its own.
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	f.wantState("a", StateStarting, "")
}

func TestARunThatEndsForAnotherCauseIsNoLongerCalledAlreadyServed(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.h.Keeper.Output("a", alreadyServed, "")
	f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
	f.h.Settle()
	f.h.Advance(signalInterval)
	f.wantState("a", StateStarting, reasonAlreadyServed)
	f.h.Keeper.Output("a", "Error: something else\n", "")
	f.h.Keeper.Exit("a", 1)
	f.h.Settle()
	f.h.Advance(signalInterval)
	f.wantState("a", StateStarting, "")
}

// Exit 69 while a variable is set that can turn Remote Control off holds the
// folder, but not when Claude Code named another cause.
func TestARunRefusedAsAlreadyServedIsNotHeldForAVariable(t *testing.T) {
	t.Parallel()
	f := newFixture(t, &world{env: []string{"ANTHROPIC_API_KEY=x"}})
	f.h.Keeper.Output("a", alreadyServed, "")
	f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
	f.h.Settle()
	if h := f.h.W.Holds(ipc.Folder("a")); len(h) != 0 {
		t.Fatalf("held: %+v", h)
	}
}

// A refused run ends by itself within a minute, so one that neither registers
// nor ends is down like any other.
func TestARunThatHangsAfterARefusedOneIsDownAndRestarted(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	os.MkdirAll(filepath.Dir(f.h.Layout.ServiceDebugLog("folder", "a")), 0o700)
	f.h.Keeper.Output("a", alreadyServed, "")
	f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
	f.h.Settle()
	os.WriteFile(f.h.Layout.ServiceDebugLog("folder", "a"), []byte(stamp(coretest.Start.Add(time.Second), "DEBUG", "starting")), 0o600)
	f.h.Advance(api.OnlineWait + signalInterval)
	f.wantState("a", StateDown, reasonNotOnline)
}

// Claude Code lets a folder go within minutes. One it goes on refusing is
// served by something else: it counts as any failed start again, and the
// event quotes the line that says what to stop.
func TestAFolderRefusedForLongIsNoLongerWaitedFor(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	for range int(api.ServedMax/signalInterval) + 2 {
		f.h.Keeper.Output("a", alreadyServed, "")
		f.h.Advance(signalInterval)
		f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
		f.h.Settle()
	}
	if v := f.verdict("a"); v.Reason == reasonAlreadyServed {
		t.Fatalf("still waited for: %+v", v)
	}
	ev := f.open(codeFolderDown.Name(), "a")
	if len(ev) != 1 || !strings.Contains(ev[0].Fields["output"], "already served by a terminal") {
		t.Fatalf("events %+v", ev)
	}
}

func TestAFolderWaitingForClaudeCodeToLetItGoIsNotToldAsDown(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	writeHostSettings(t, f.h, f.w.c, "schema = 2\n[online]\ndown_event_after = \"1m\"\n")
	for range int(5*time.Minute/signalInterval) + 1 {
		f.h.Keeper.Output("a", alreadyServed, "")
		f.h.Advance(signalInterval)
		f.h.Keeper.Exit("a", claudetext.ExitCannotRegister)
		f.h.Settle()
	}
	if ev := f.open(codeFolderDown.Name(), "a"); len(ev) != 0 {
		t.Fatalf("events %+v", ev)
	}
}

func TestBothWordingsOfTheRefusalAreRead(t *testing.T) {
	t.Parallel()
	for _, by := range []string{"a terminal `claude remote-control`", "another Claude Code"} {
		if claudetext.ServedLine([]byte("Error: This folder is already served by "+by+" on this device. Stop it first.\nExiting in about 53 seconds.\n")) == "" {
			t.Errorf("not read: %s", by)
		}
	}
}
