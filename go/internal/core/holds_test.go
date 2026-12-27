package core_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

// exeModule gives every folder an executable, so its spec can be built.
func exeModule(exe *string) *testModule {
	return &testModule{name: "launcher", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			d.Exe, d.Cwd, d.Args = *exe, "/srv/"+folder, []string{"remote-control", "--name", folder}
		}))
		return nil
	}}
}

func TestAHoldReachesTheKeeperAndOutlivesAWardenRestart(t *testing.T) {
	exe := "/c/claude"
	online := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), online)
	online.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	h.Settle()
	_, _, holds := h.Keeper.State()
	if !slices.Equal(holds, []ipc.Hold{{Service: ipc.Folder("web"), Module: "online", Reason: "login_invalid"}}) {
		t.Fatalf("keeper holds %v", holds)
	}
	// A hold keeps the folder from starting; it stops no service that runs.
	if s := h.Keeper.Services(); s[1].Name != "web" || s[1].State != ipc.StateRunning {
		t.Fatalf("services %+v", s)
	}
	h.Keeper.Exit("web", 1)
	h.Settle()
	if s := h.Keeper.Services(); s[1].State != ipc.StateHeld {
		t.Fatalf("a held service that ended: %+v", s[1])
	}
	if s, _ := h.W.Facts().Service(ipc.Folder("web")); s.State != ipc.StateHeld {
		t.Fatalf("service fact %+v", s)
	}
	sets := len(h.Keeper.Sent(ipc.TypeSetState))
	h.Restart()
	if got := h.W.Holds(ipc.Folder("web")); len(got) != 1 || got[0].Reason != "login_invalid" {
		t.Fatalf("after restart: %+v", got)
	}
	// The new warden gives the keeper the same state: a compare, nothing
	// restarted.
	if len(h.Keeper.Sent(ipc.TypeSetState)) <= sets {
		t.Fatal("no desired state after the hello")
	}
	if s := h.Keeper.Services(); s[0].PID != 5001 {
		t.Fatalf("the entry's service was restarted: %+v", s[0])
	}
}

func TestReleasingTheLastHoldStartsTheService(t *testing.T) {
	exe := "/c/claude"
	online := &testModule{name: "online"}
	login := &testModule{name: "login"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), online, login)
	online.c.Services().Hold(ipc.Folder("web"), "remote_control_disabled")
	login.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	h.Settle()
	h.Keeper.Exit("web", 1)
	h.Settle()
	online.c.Services().Release(ipc.Folder("web"), "remote_control_disabled")
	h.Settle()
	if s := h.Keeper.Services()[1]; s.State != ipc.StateHeld {
		t.Fatalf("one hold left, service %+v", s)
	}
	login.c.Services().Release(ipc.Folder("web"), "login_invalid")
	h.Settle()
	if s := h.Keeper.Services()[1]; s.State != ipc.StateRunning {
		t.Fatalf("no hold left, service %+v", s)
	}
}

func TestAnActionWaitsUntilTheFolderIsIdle(t *testing.T) {
	exe := "/c/claude"
	sessions := &testModule{name: "sessions"}
	launch := &testModule{name: "launch"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, launch)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	launch.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	h.Settle()
	if _, ok := h.Keeper.Last(ipc.TypeRestart); ok {
		t.Fatal("restarted while busy")
	}
	if w := h.W.Waits(ipc.Folder("web")); len(w) != 1 || w[0].Reason != "apply" || !w[0].Since.Equal(coretest.Start) {
		t.Fatalf("waits %+v", w)
	}
	h.Advance(time.Minute)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if m, ok := h.Keeper.Last(ipc.TypeRestart); !ok || m.Name != "web" {
		t.Fatal("not restarted once idle")
	}
	if len(h.W.Waits(ipc.Folder("web"))) != 0 {
		t.Fatal("still waiting")
	}
}

func TestAnActionWithNowRunsAtOnceAndOneOnAnIdleFolderRunsNext(t *testing.T) {
	sessions := &testModule{name: "sessions"}
	ran := []string{}
	m := &testModule{name: "folders", start: func(c core.Core) error {
		c.On(core.OnIdle("finish", func(of ipc.Service, data json.RawMessage) { ran = append(ran, of.Name+":"+string(data)) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "api"}}, sessions, m)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("api"), false))
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Callback, Name: "finish", Data: json.RawMessage(`1`), Now: true})
	m.c.Services().WhenIdle(ipc.Folder("api"), whenidle.Action{Kind: whenidle.Callback, Name: "finish", Data: json.RawMessage(`2`)})
	h.Settle()
	if !slices.Equal(ran, []string{"web:1", "api:2"}) {
		t.Fatalf("ran %v", ran)
	}
}

func TestWaitingActionsOutliveAWardenRestartAndMergeByKind(t *testing.T) {
	ran := 0
	m := &testModule{name: "launch", start: func(c core.Core) error {
		c.On(core.OnIdle("swap", func(ipc.Service, json.RawMessage) { ran++ }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "swap", Reason: "apply"})
	h.Advance(time.Minute)
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "swap", Reason: "apply again"})
	h.Settle()
	if w := h.W.Waits(ipc.Folder("web")); len(w) != 1 || w[0].Reason != "apply again" || !w[0].Since.Equal(coretest.Start) {
		t.Fatalf("waits %+v", w)
	}
	h.Restart()
	if w := h.W.Waits(ipc.Folder("web")); len(w) != 1 {
		t.Fatalf("after restart %+v", w)
	}
	// With no busy source the folder counts as busy, so it keeps waiting
	// until the sessions' module says otherwise.
	if ran != 0 {
		t.Fatal("ran while busy")
	}
	m.c.Services().CancelWait(ipc.Folder("web"), whenidle.Apply, "swap")
	if len(h.W.Waits(ipc.Folder("web"))) != 0 {
		t.Fatal("not cancelled")
	}
	h.Restart()
	if len(h.W.Waits(ipc.Folder("web"))) != 0 {
		t.Fatal("cancelled wait came back")
	}
}

// A restart waiting for idle is not carried out while the folder is held and
// its service runs (it would stop the service and the hold would keep it
// down): it waits on until the last hold ends. Once the held service has
// ended by itself the restart has nothing to stop, and is carried out.
func TestARestartWaitsWhileTheFolderIsHeldAndItsServiceRuns(t *testing.T) {
	exe := "/c/claude"
	sessions := &testModule{name: "sessions"}
	online := &testModule{name: "online"}
	updates := &testModule{name: "selfupdate"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "api"}}, exeModule(&exe), sessions, online, updates)
	for _, f := range []string{"web", "api"} {
		sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), true))
		updates.c.Services().WhenIdle(ipc.Folder(f), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
		online.c.Services().Hold(ipc.Folder(f), "login_invalid")
	}
	h.Settle()
	for _, f := range []string{"web", "api"} {
		sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
	h.Settle()
	if m, ok := h.Keeper.Last(ipc.TypeRestart); ok {
		t.Fatalf("a held running service was restarted: %+v", m)
	}
	if len(h.W.Waits(ipc.Folder("web"))) != 1 || len(h.W.Waits(ipc.Folder("api"))) != 1 {
		t.Fatalf("waits %+v %+v", h.W.Waits(ipc.Folder("web")), h.W.Waits(ipc.Folder("api")))
	}
	if s := h.Keeper.Services(); s[0].State != ipc.StateRunning || s[2].State != ipc.StateRunning {
		t.Fatalf("services %+v", s)
	}
	online.c.Services().Release(ipc.Folder("web"), "login_invalid")
	h.Settle()
	if m, ok := h.Keeper.Last(ipc.TypeRestart); !ok || m.Name != "web" || len(h.W.Waits(ipc.Folder("web"))) != 0 {
		t.Fatalf("not restarted once the hold ended: %+v, waits %+v", m, h.W.Waits(ipc.Folder("web")))
	}
	h.Keeper.Exit("api", 1)
	h.Settle()
	if len(h.W.Waits(ipc.Folder("api"))) != 0 {
		t.Fatalf("api's restart still waits though its held service ended: %+v", h.W.Waits(ipc.Folder("api")))
	}
	if s := h.Keeper.Services()[0]; s.Name != "api" || s.State != ipc.StateHeld {
		t.Fatalf("api %+v", s)
	}
}

// Waiting actions run only if the folder is still idle when their turn
// comes: a folder that became idle and busy again within one message runs
// nothing.
func TestAFolderBusyAgainBeforeItsActionsRunKeepsThemWaiting(t *testing.T) {
	sessions := &testModule{name: "sessions"}
	ran := 0
	m := &testModule{name: "launch", start: func(c core.Core) error {
		c.On(core.OnIdle("swap", func(ipc.Service, json.RawMessage) { ran++ }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, sessions, m)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Callback, Name: "swap"})
	h.Settle()
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	h.Settle()
	if ran != 0 || len(h.W.Waits(ipc.Folder("web"))) != 1 {
		t.Fatalf("ran %d, waits %+v", ran, h.W.Waits(ipc.Folder("web")))
	}
}

// A folder that leaves the list takes its holds with it: they leave the
// desired state and do not come back with a warden restart.
func TestARemovedFolderLosesItsHolds(t *testing.T) {
	exe := "/c/claude"
	online := &testModule{name: "online"}
	listed := true
	folders := &testModule{name: "folders", start: func(c core.Core) error {
		c.Publish(facts.SetEnabled("entry", true))
		if listed {
			c.Publish(facts.SetEnabled("web", true))
		}
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, exeModule(&exe), folders, online)
	online.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	h.Settle()
	listed = false
	folders.c.Publish(facts.RemoveFolder("web"))
	h.Settle()
	if hs := h.W.Holds(ipc.Folder("web")); len(hs) != 0 {
		t.Fatalf("holds %+v", hs)
	}
	if _, _, holds := h.Keeper.State(); len(holds) != 0 {
		t.Fatalf("the keeper's holds %+v", holds)
	}
	h.Restart()
	if hs := h.W.Holds(ipc.Folder("web")); len(hs) != 0 {
		t.Fatalf("holds after a restart %+v", hs)
	}
}

func TestAModuleReadsTheHoldsAndWaitingActionsOfAFolder(t *testing.T) {
	exe := "/c/claude"
	online := &testModule{name: "online"}
	reader := &testModule{name: "reader"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), online, reader)
	if len(reader.c.Services().Holds(ipc.Folder("web"))) != 0 || len(reader.c.Services().Waits(ipc.Folder("web"))) != 0 {
		t.Fatal("a folder with nothing held or waiting lists something")
	}
	online.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	online.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested"})
	h.Settle()
	holds := reader.c.Services().Holds(ipc.Folder("web"))
	if len(holds) != 1 || holds[0].Module != "online" || holds[0].Reason != "login_invalid" {
		t.Fatalf("holds %+v", holds)
	}
	waits := reader.c.Services().Waits(ipc.Folder("web"))
	if len(waits) != 1 || waits[0].Kind != whenidle.Restart || waits[0].Module != "online" || waits[0].Reason != "requested" {
		t.Fatalf("waits %+v", waits)
	}
}

func TestACarriedOutRestartIsNotifiedWithItsModuleAndReason(t *testing.T) {
	exe := "/c/claude"
	sessions := &testModule{name: "sessions"}
	launch := &testModule{name: "launch"}
	watcher := &testModule{name: "watcher"}
	var got []whenidle.Restarting
	watcher.start = func(c core.Core) error {
		c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) { got = append(got, d.(whenidle.Restarting)) }))
		return nil
	}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, launch, watcher)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	launch.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	h.Settle()
	if len(got) != 0 {
		t.Fatalf("notified while the restart waits: %+v", got)
	}
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if len(got) != 1 || !reflect.DeepEqual(got[0], whenidle.Restarting{Service: ipc.Folder("web"), Module: "launch", Reason: "apply"}) {
		t.Fatalf("notifications %+v", got)
	}
}

// versionModule's waiting action "switch" gives every folder a new
// executable; "same" changes nothing of the spec.
func versionModule(exe *string) *testModule {
	return &testModule{name: "claudever", start: func(c core.Core) error {
		c.On(core.OnIdle("switch", func(ipc.Service, json.RawMessage) { *exe = "/c/claude-2" }))
		c.On(core.OnIdle("same", func(ipc.Service, json.RawMessage) {}))
		return nil
	}}
}

func restartWatcher(got *[]whenidle.Restarting) *testModule {
	return &testModule{name: "watcher", start: func(c core.Core) error {
		c.On(core.OnNotify(whenidle.NotifyRestart, core.Observe, func(d any) { *got = append(*got, d.(whenidle.Restarting)) }))
		return nil
	}}
}

// An apply whose new spec replaces the running service is a restart like any
// other: it is notified with its module and reason. One that changes nothing
// of the spec restarts nothing and is not notified.
func TestAnApplyThatReplacesTheRunningServiceIsNotifiedAsARestart(t *testing.T) {
	exe := "/c/claude"
	var got []whenidle.Restarting
	versions := versionModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), versions, restartWatcher(&got))
	h.Settle()
	pid := h.Keeper.PID("web")
	versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "same", Reason: "version_switch", Now: true})
	h.Settle()
	if len(got) != 0 || h.Keeper.PID("web") != pid {
		t.Fatalf("an apply that changed nothing: notifications %+v, pid %d (was %d)", got, h.Keeper.PID("web"), pid)
	}
	versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "switch", Reason: "version_switch", Now: true})
	h.Settle()
	if h.Keeper.PID("web") == pid {
		t.Fatal("the service was not replaced with its new spec")
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], whenidle.Restarting{Service: ipc.Folder("web"), Module: "claudever", Reason: "version_switch"}) {
		t.Fatalf("notifications %+v", got)
	}
}

// Restarts that several modules ordered and that are due at the same idle
// restart the service once, with the newest spec, and one notification names
// every one of them, oldest first.
func TestRestartsOfTwoModulesDueTogetherRestartTheServiceOnce(t *testing.T) {
	exe := "/c/claude"
	var got []whenidle.Restarting
	sessions := &testModule{name: "sessions"}
	online := &testModule{name: "online"}
	versions := versionModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, online, versions,
		restartWatcher(&got))
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	online.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested"})
	h.Advance(time.Second)
	versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "switch", Reason: "version_switch"})
	h.Settle()
	pid := h.Keeper.PID("web")
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if n := h.Keeper.PID("web") - pid; n != 1 {
		t.Fatalf("the service was started %d times, want once", n)
	}
	if specs, _, _ := h.Keeper.State(); specs[ipc.Folder("web")].Exe != "/c/claude-2" {
		t.Fatalf("the service runs %q, want the new executable", specs[ipc.Folder("web")].Exe)
	}
	want := whenidle.Restarting{Service: ipc.Folder("web"), Module: "online", Reason: "requested",
		Also: []whenidle.Restarting{{Service: ipc.Folder("web"), Module: "claudever", Reason: "version_switch"}}}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("notifications %+v, want one: %+v", got, want)
	}
}

// A restart asked for at once takes along the restarts and applies of every
// module that wait for the same folder to be idle: the service restarts once,
// with the newest spec, and nothing is left to restart it again at idle.
func TestARestartAtOnceTakesAlongTheRestartsThatWaitForIdle(t *testing.T) {
	exe := "/c/claude"
	var got []whenidle.Restarting
	sessions := &testModule{name: "sessions"}
	online := &testModule{name: "online"}
	updater := &testModule{name: "selfupdate"}
	versions := versionModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, online, updater,
		versions, restartWatcher(&got))
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	updater.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "switch", Reason: "version_switch"})
	h.Settle()
	pid := h.Keeper.PID("web")
	online.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: true})
	h.Settle()
	if n := h.Keeper.PID("web") - pid; n != 1 {
		t.Fatalf("the service was started %d times by the restart at once, want once", n)
	}
	if specs, _, _ := h.Keeper.State(); specs[ipc.Folder("web")].Exe != "/c/claude-2" {
		t.Fatalf("the service runs %q, want the new executable", specs[ipc.Folder("web")].Exe)
	}
	if w := online.c.Services().Waits(ipc.Folder("web")); len(w) != 0 {
		t.Fatalf("actions still wait: %+v", w)
	}
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if n := h.Keeper.PID("web") - pid; n != 1 {
		t.Fatalf("the service was started %d times in all, want once", n)
	}
	want := whenidle.Restarting{Service: ipc.Folder("web"), Module: "online", Reason: "requested",
		Also: []whenidle.Restarting{{Service: ipc.Folder("web"), Module: "selfupdate", Reason: "nestbox_update"},
			{Service: ipc.Folder("web"), Module: "claudever", Reason: "version_switch"}}}
	if len(got) != 1 || !reflect.DeepEqual(got[0], want) {
		t.Fatalf("notifications %+v, want one: %+v", got, want)
	}
}

// An apply at once that leaves the spec as it is restarts nothing, so the
// restarts that wait for idle keep waiting.
func TestAnApplyAtOnceThatRestartsNothingLeavesTheWaitingRestarts(t *testing.T) {
	exe := "/c/claude"
	sessions := &testModule{name: "sessions"}
	updater := &testModule{name: "selfupdate"}
	versions := versionModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, updater, versions)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	updater.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	h.Settle()
	pid := h.Keeper.PID("web")
	versions.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Apply, Name: "same", Reason: "version_switch", Now: true})
	h.Settle()
	if h.Keeper.PID("web") != pid {
		t.Fatal("an apply at once that changed nothing restarted the busy service")
	}
	if w := updater.c.Services().Waits(ipc.Folder("web")); len(w) != 1 || w[0].Module != "selfupdate" {
		t.Fatalf("waits %+v, want the update's restart still waiting", w)
	}
}

func TestAWardenAskedToEndCarriesOutNoWaitingActionAndTheNextWardenDoes(t *testing.T) {
	exe := "/c/claude"
	sessions := &testModule{name: "sessions"}
	launch := &testModule{name: "launch"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), sessions, launch)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	launch.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	h.Settle()
	launch.c.Exit()
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if !h.W.Exiting() {
		t.Fatal("the warden does not end")
	}
	if len(h.Keeper.Sent(ipc.TypeWardenEnding)) != 1 {
		t.Fatal("the keeper was not told the end is asked for")
	}
	if _, ok := h.Keeper.Last(ipc.TypeRestart); ok || len(h.W.Waits(ipc.Folder("web"))) != 1 {
		t.Fatalf("the action ran in the warden that ends, waits %+v", h.W.Waits(ipc.Folder("web")))
	}
	h.Restart()
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if m, ok := h.Keeper.Last(ipc.TypeRestart); !ok || m.Name != "web" {
		t.Fatal("the next warden did not carry it out")
	}
}

// oldInput is an input of the launch specs that is too old for a start until
// read is called.
type oldInput struct {
	testModule
	fresh   bool
	waiting []func()
}

func newOldInput() *oldInput {
	o := &oldInput{testModule: testModule{name: "input"}}
	o.start = func(c core.Core) error {
		c.Contribute(core.StartInput(func(done func()) bool {
			if o.fresh {
				return false
			}
			o.waiting = append(o.waiting, done)
			return true
		}))
		return nil
	}
	return o
}

func (o *oldInput) read(h *coretest.Harness) {
	o.fresh = true
	for _, done := range o.waiting {
		done()
	}
	o.waiting = nil
	h.Settle()
}

// restarting is a busy folder whose service was told to restart at once while
// an input of its spec is read again.
func restarting(t *testing.T) (h *coretest.Harness, input *oldInput, m *testModule, pid int) {
	t.Helper()
	exe := "/c/claude"
	input, m = newOldInput(), &testModule{name: "online"}
	input.fresh = true
	h = coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), input, m)
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), true))
	h.Settle()
	pid = h.Keeper.PID("web")
	input.fresh = false
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: true})
	h.Settle()
	if h.Keeper.PID("web") != pid {
		t.Fatal("it did not wait for the input")
	}
	return h, input, m, pid
}

func TestARestartAtOnceFollowsOnceTheInputsOfTheSpecWereReadAgain(t *testing.T) {
	h, input, _, pid := restarting(t)
	input.read(h)
	if got := h.Keeper.PID("web"); got == pid || got == 0 {
		t.Fatalf("pid %d, was %d", got, pid)
	}
	if w := h.W.Waits(ipc.Folder("web")); len(w) != 0 {
		t.Fatalf("still waiting: %+v", w)
	}
}

func TestTwoRestartsAskedForDuringTheReadAreOne(t *testing.T) {
	h, input, m, pid := restarting(t)
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: true})
	input.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply", Now: true})
	m.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "at idle"})
	input.read(h)
	if got := h.Keeper.PID("web"); got != pid+1 {
		t.Fatalf("pid %d, was %d", got, pid)
	}
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if got := h.Keeper.PID("web"); got != pid+1 {
		t.Fatalf("restarted again at idle: pid %d, was %d", got, pid)
	}
}

// Carried out, it would stop the service and the hold would keep it down.
func TestAFolderHeldDuringTheReadKeepsItsServiceUntilTheHoldEnds(t *testing.T) {
	h, input, m, pid := restarting(t)
	m.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	input.read(h)
	if got := h.Keeper.PID("web"); got != pid {
		t.Fatalf("pid %d, was %d", got, pid)
	}
	m.c.Services().Release(ipc.Folder("web"), "login_invalid")
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if got := h.Keeper.PID("web"); got != pid+1 {
		t.Fatalf("not restarted after the hold: pid %d, was %d", got, pid)
	}
}

func TestARestartCancelledDuringTheReadIsNotCarriedOut(t *testing.T) {
	h, input, m, pid := restarting(t)
	m.c.Services().CancelWait(ipc.Folder("web"), whenidle.Restart, "")
	input.read(h)
	if got := h.Keeper.PID("web"); got != pid {
		t.Fatalf("pid %d, was %d", got, pid)
	}
}

func TestARestartAskedForBeforeTheWardenEndedIsNotLost(t *testing.T) {
	h, input, m, pid := restarting(t)
	h.Restart()
	input.read(h)
	m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	if got := h.Keeper.PID("web"); got != pid+1 {
		t.Fatalf("pid %d, was %d", got, pid)
	}
}
