package plugin_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/plugin"
)

var errNoHook = errors.New("exit status 1: no such file")

func hookBroken(w *world, folder string) bool {
	for _, e := range w.open("hook_broken") {
		if e.Folder == folder {
			return true
		}
	}
	return false
}

// recovered lists the hook_recovered records of a folder.
func recovered(w *world, folder string) []events.Event {
	var out []events.Event
	for _, e := range w.h.EventsOf("hook_recovered") {
		if e.Folder == folder {
			out = append(out, e)
		}
	}
	return out
}

func statusBroken(w *world, folder string) any {
	return w.s.c.Status().Folders[folder]["hook_broken"].Value
}

func TestTheWardenWritesThePluginOfItsVersionAtStart(t *testing.T) {
	w := newWorld(t, nil, "web")
	lay := w.h.Layout
	if !plugin.InPlace(lay.NestboxPlugin("1.0.0"), lay.NestboxExe("1.0.0"), "1.0.0") {
		t.Fatal("the plugin of the warden's version is not in place")
	}
}

func TestOneOrTwoFailedSelfTestsAreOnlyLoggedAndTheThirdMarksEveryServiceOnThatVersion(t *testing.T) {
	w := newWorld(t, map[string]string{"old": "0.9.0"}, "web", "docs", "old")
	w.h.Advance(time.Second)
	w.fail("1.0.0", errNoHook)
	w.round()
	w.round()
	if hookBroken(w, "web") || !w.h.W.Facts().PluginHealthy(ipc.Folder("web")) {
		t.Fatal("marked after two failures")
	}
	if n := len(w.h.Logs.Find("plugin", "plugin.self_test", "self_test_failed", "")); n != 2 {
		t.Fatalf("%d log lines about failures", n)
	}
	w.round()
	for _, f := range []string{"web", "docs", "entry"} { // the entry's service is one too
		if !hookBroken(w, f) || w.h.W.Facts().PluginHealthy(ipc.Folder(f)) || statusBroken(w, f) != true {
			t.Fatalf("%s is not marked", f)
		}
	}
	if hookBroken(w, "old") || statusBroken(w, "old") != false {
		t.Fatal("a service on another version is marked")
	}
	ev := w.open("hook_broken")
	if len(ev) != 3 || !strings.Contains(ev[0].What, "self-test failed 3 times") || ev[0].ToDo != "Run 'nestbox restart "+ev[0].Folder+"' to start it again." ||
		!strings.Contains(ev[0].What, "do not reach its sessions") || ev[0].Fields["error"] == "" ||
		strings.Contains(ev[0].What, ev[0].Fields["error"]) {
		t.Fatalf("%+v", ev)
	}
	// The log has each failure at its time, the last one that of the events.
	if l := w.h.Logs.Find("plugin", "plugin.self_test", "self_test_failed", ""); len(l) != 3 || !l[2].T.Equal(ev[0].Started) || !l[1].T.Before(l[2].T) {
		t.Errorf("the log of the failures: %+v, the event is of %s", l, ev[0].Started)
	}
	// The folder is beside the text in every view, so the text does not
	// name it.
	if !strings.HasPrefix(ev[0].What, "The hook program does not run (") || strings.Contains(ev[0].What, ": ") ||
		strings.Contains(ev[0].What, ev[0].Folder) {
		t.Fatalf("the what names its folder or has an inner colon: %q", ev[0].What)
	}
	w.round() // a fourth failure opens nothing new
	if len(w.open("hook_broken")) != 3 {
		t.Fatalf("%d events", len(w.open("hook_broken")))
	}
}

func TestAFailureInBetweenPassesStartsTheCountAgain(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.fail("1.0.0", errNoHook)
	w.round()
	w.round()
	w.fail("1.0.0", nil)
	w.round()
	w.fail("1.0.0", errNoHook)
	w.round()
	w.round()
	if hookBroken(w, "web") {
		t.Fatal("marked by failures that were not in a row")
	}
}

func TestASelfTestMarkClearsWhenTheSelfTestPassesAndRecoveryIsRecorded(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.fail("1.0.0", errNoHook)
	for i := 0; i < 3; i++ {
		w.round()
	}
	if !hookBroken(w, "web") {
		t.Fatal("not marked")
	}
	w.fail("1.0.0", nil)
	w.round()
	if hookBroken(w, "web") || !w.h.W.Facts().PluginHealthy(ipc.Folder("web")) || statusBroken(w, "web") != false {
		t.Fatal("not cleared")
	}
	rec := recovered(w, "web")
	if len(rec) != 1 || !strings.Contains(rec[0].What, "self-test passes again") {
		t.Fatalf("%+v", rec)
	}
	if n := len(w.h.EventsOf("hook_broken")); n != 2 { // web's and the entry's
		t.Fatalf("%d hook_broken events in all", n)
	}
	// Broken again later: a new event, not the closed one.
	w.fail("1.0.0", errNoHook)
	for i := 0; i < 3; i++ {
		w.round()
	}
	if !hookBroken(w, "web") {
		t.Fatal("not marked the second time")
	}
}

func TestAServiceRestartRunsTheSelfTestAtOnce(t *testing.T) {
	w := newWorld(t, nil, "web")
	before := len(w.testedVersions())
	w.h.Keeper.Exit("web", 1) // the keeper starts it again
	w.h.Settle()
	if after := len(w.testedVersions()); after != before+1 {
		t.Fatalf("self-tests went from %d to %d", before, after)
	}
}

func TestAMarkFromTheLogsClearsWhenASessionOfTheServiceSendsASignalAfterIt(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.debugLog("web", "debug-cse_1.log", failedLine(w.h.Clock.Now().Add(time.Second)))
	w.round()
	if !hookBroken(w, "web") || w.h.W.Facts().PluginHealthy(ipc.Folder("web")) {
		t.Fatal("not marked by the log line")
	}
	if ev := w.open("hook_broken"); !strings.Contains(ev[0].What, "UserPromptSubmit") ||
		!strings.Contains(ev[0].What, "finished with status 1") {
		t.Fatalf("%+v", ev)
	}
	// The self-test passing does not clear what the logs set.
	w.round()
	if !hookBroken(w, "web") {
		t.Fatal("the self-test cleared a mark of the logs")
	}
	// One of a session that nestbox opened says nothing of the service's.
	of := coretest.HookOf("web", "b1", "Stop")
	of.Background = true
	w.h.Call(of, false, coredecl.OpSignal, coredecl.SignalArgs{Event: "Stop"})
	if !hookBroken(w, "web") {
		t.Fatal("cleared by a session that is none of the service's")
	}
	w.h.Signal("web", "c1", "Stop", nil)
	if hookBroken(w, "web") || !w.h.W.Facts().PluginHealthy(ipc.Folder("web")) {
		t.Fatal("not cleared by the signal")
	}
	if rec := recovered(w, "web"); len(rec) != 1 || !strings.Contains(rec[0].What, "send hook signals again") {
		t.Fatalf("%+v", rec)
	}
}

func TestAMarkFromTheLogsAlsoClearsWhenTheServiceRestartsOnAVersionThatPassesTheSelfTest(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.debugLog("web", "debug-cse_1.log", failedLine(w.h.Clock.Now().Add(time.Second)))
	w.round()
	if !hookBroken(w, "web") {
		t.Fatal("not marked")
	}
	w.fail("1.0.0", errNoHook) // a restart onto a version that fails the self-test clears nothing
	w.h.Keeper.Exit("web", 1)
	w.h.Settle()
	if !hookBroken(w, "web") {
		t.Fatal("cleared although the self-test failed")
	}
	w.fail("1.0.0", nil)
	w.h.Keeper.Exit("web", 1)
	w.h.Settle()
	if hookBroken(w, "web") {
		t.Fatal("not cleared by a restart that passes")
	}
	if rec := recovered(w, "web"); len(rec) != 1 || !strings.Contains(rec[0].What, "after the service restarted") {
		t.Fatalf("%+v", rec)
	}
}

func TestALogLineOlderThanTheServicesNewestSignalOrItsStartIsNotAFailure(t *testing.T) {
	w := newWorld(t, nil, "web")
	start := w.h.Clock.Now()
	w.debugLog("web", "debug-cse_1.log", failedLine(start.Add(-time.Hour)), failedLine(start))
	w.h.Advance(time.Second)
	w.debugLog("web", "debug-cse_1.log", failedLine(start.Add(500*time.Millisecond)))
	w.h.Advance(time.Second)
	w.h.Signal("web", "c1", "UserPromptSubmit", nil) // a hook ran, after every line above
	w.round()
	if hookBroken(w, "web") {
		t.Fatal("marked by lines before the newest signal or before the start")
	}
}

func TestAHookThatFailedIsFoundInALogAtTheOlderPlace(t *testing.T) {
	w := newWorld(t, nil, "web")
	log := filepath.Join(w.h.Layout.OlderServiceLogs("web"), "debug-cse_1.log")
	if err := os.MkdirAll(filepath.Dir(log), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(log, []byte(failedLine(w.h.Clock.Now().Add(time.Second))+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w.round()
	if !hookBroken(w, "web") {
		t.Fatal("not marked by the log line")
	}
}

func TestEachLogLineIsReadOnce(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.debugLog("web", "debug-cse_1.log", failedLine(w.h.Clock.Now().Add(time.Second)))
	w.round()
	w.h.Signal("web", "c1", "Stop", nil) // clears
	if hookBroken(w, "web") {
		t.Fatal("not cleared")
	}
	w.round() // the same line is not read again
	w.round()
	if hookBroken(w, "web") {
		t.Fatal("a line was read twice")
	}
}

func TestADisabledFolderLosesItsMarkWithNoRecovery(t *testing.T) {
	w := newWorld(t, nil, "web", "docs")
	w.fail("1.0.0", errNoHook)
	for i := 0; i < 3; i++ {
		w.round()
	}
	if !hookBroken(w, "web") {
		t.Fatal("not marked")
	}
	w.s.c.Publish(facts.SetEnabled("web", false))
	w.h.Settle()
	if hookBroken(w, "web") || len(recovered(w, "web")) != 0 {
		t.Fatal("the disabled folder's event is still open, or a recovery was recorded")
	}
	if !hookBroken(w, "docs") {
		t.Fatal("another folder lost its mark")
	}
}

func TestAMarkOutlivesAWardenRestartAndClearsWhenTheSelfTestPasses(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.fail("1.0.0", errNoHook)
	for i := 0; i < 3; i++ {
		w.round()
	}
	w.h.Restart()
	if !hookBroken(w, "web") || w.h.W.Facts().PluginHealthy(ipc.Folder("web")) {
		t.Fatal("the mark is lost with the warden")
	}
	w.fail("1.0.0", nil)
	w.round()
	if hookBroken(w, "web") || !w.h.W.Facts().PluginHealthy(ipc.Folder("web")) {
		t.Fatal("not cleared after the restart")
	}
}

func TestAFailedSelfTestBeforeTheHelloOnAPlainStartIsLoggedCountsAsAStrikeAndTheHelloGoesOut(t *testing.T) {
	w := newWorld(t, nil, "web")
	w.fail("1.0.0", errNoHook)
	w.h.Restart() // not on trial
	if n := len(w.h.Keeper.Sent(ipc.TypeHello)); n != 2 {
		t.Fatalf("%d hellos in all", n)
	}
	if n := len(w.h.Logs.Find("core", "core.hello", "hello_gate_failed", "")); n != 1 {
		t.Fatalf("%d log lines about the failed check", n)
	}
	for i := 0; i < 3 && !hookBroken(w, "web"); i++ {
		w.round()
	}
	if !hookBroken(w, "web") {
		t.Fatal("the services are not marked, the failure before the hello being counted with the later ones")
	}
}

func TestAWardenOnTrialWithAFailingSelfTestSaysNoHello(t *testing.T) {
	w := newWorld(t, nil)
	w.fail("1.0.0", errNoHook)
	w.h.Keeper.Version = "0.9.0"
	w.h.Restart()
	if n := len(w.h.Keeper.Sent(ipc.TypeHello)); n != 1 {
		t.Fatalf("%d hellos in all", n)
	}
}

var _ = coretest.Start
