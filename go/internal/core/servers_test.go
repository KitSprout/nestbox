package core_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// elsewhere is a warden with the folder web, whose server another than the keeper
// holds, beside api and the entry, which the keeper has.
func elsewhere(t *testing.T, exe *string, mods ...core.Module) (*coretest.Harness, *coretest.FakeHolder) {
	t.Helper()
	holder := coretest.NewFakeHolder(t, "web")
	h := coretest.New(t, coretest.Options{Folders: []string{"api", "web"}, Holder: holder}, append([]core.Module{exeModule(exe)}, mods...)...)
	return h, holder
}

func wantAsked(t *testing.T, holder *coretest.FakeHolder, want ...string) {
	t.Helper()
	if got := holder.Asked(); !slices.Equal(got, want) {
		t.Fatalf("the holder was asked %q, want %q", got, want)
	}
}

// keeperNeverHears fails when a message to the keeper named the folder's server.
func keeperNeverHears(t *testing.T, h *coretest.Harness, folder string) {
	t.Helper()
	of := ipc.Folder(folder)
	for _, m := range h.Keeper.Sent("") {
		if m.Service == of || slices.Contains(m.Disabled, of) ||
			slices.ContainsFunc(m.Specs, func(s ipc.LaunchSpec) bool { return s.Service == of }) ||
			slices.ContainsFunc(m.Holds, func(x ipc.Hold) bool { return x.Service == of }) {
			t.Fatalf("the keeper was told of a server it does not hold: %+v", m)
		}
	}
}

func TestAnotherHolderIsAskedOnlyToStartAndToStop(t *testing.T) {
	exe := "/c/claude"
	online, sessions := &testModule{name: "online"}, &testModule{name: "sessions"}
	h, holder := elsewhere(t, &exe, online, sessions)
	web := ipc.Folder("web")

	wantAsked(t, holder, "start web")
	pid, spec := holder.Runs("web")
	if spec.Exe != exe || spec.Cwd != "/srv/web" || spec.SpecID == "" {
		t.Fatalf("started from %+v", spec)
	}
	if p, ok := online.c.Servers().State("web"); !ok || p.State != ipc.StateRunning || p.PID != pid {
		t.Fatalf("state %+v, %v", p, ok)
	}

	// A hold ends nothing that runs, and is not told to the holder.
	online.c.Services().Hold(web, "login_invalid")
	h.Settle()
	wantAsked(t, holder)
	// The module that placed it has the server stopped, once.
	online.c.Servers().Stop("web")
	h.Settle()
	wantAsked(t, holder, "stop web")
	online.c.Servers().Stop("web")
	online.c.Servers().Start("web")
	h.Settle()
	wantAsked(t, holder)
	online.c.Services().Release(web, "login_invalid")
	h.Settle()
	wantAsked(t, holder, "start web")

	// A restart once idle, a changed spec with it.
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, web, true))
	exe = "/c/claude-2"
	online.c.Services().InvalidateSpecs()
	online.c.Services().WhenIdle(web, whenidle.Action{Kind: whenidle.Restart, Reason: "apply"})
	h.Settle()
	wantAsked(t, holder)
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, web, false))
	h.Settle()
	wantAsked(t, holder, "restart web")
	if _, spec := holder.Runs("web"); spec.Exe != exe {
		t.Fatalf("restarted from %+v", spec)
	}
	online.c.Services().WhenIdle(web, whenidle.Action{Kind: whenidle.Restart, Reason: "asked"})
	h.Settle()
	wantAsked(t, holder, "restart web")

	// Off, on again, and off the list.
	h.SetEnabled("web", false)
	wantAsked(t, holder, "stop web")
	h.SetEnabled("web", true)
	wantAsked(t, holder, "start web")
	h.RemoveFolder("web")
	wantAsked(t, holder, "stop web")
	if _, has := online.c.Servers().Spec("web"); has {
		t.Fatal("a folder that is gone still has a launch spec")
	}
	keeperNeverHears(t, h, "web")
}

func TestAServerThatEndsByItselfIsLeftToItsHolder(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h, holder := elsewhere(t, &exe, m)
	wantAsked(t, holder, "start web")
	holder.Prints("web", "it broke\n")
	pid, _ := holder.Runs("web")
	holder.Exit("web", 3)
	h.Settle()
	wantAsked(t, holder)
	r, ok := m.c.Services().Record(ipc.Folder("web"))
	if !ok || r.Restarts != 1 || r.ExitCode == nil || *r.ExitCode != 3 {
		t.Fatalf("record %+v, %v", r, ok)
	}
	log, err := os.ReadFile(h.Layout.ServiceLog(ipc.Folder("web").Parts()))
	if err != nil || !strings.Contains(string(log), "it broke") {
		t.Fatalf("log %q, %v", log, err)
	}
	var out serverholder.Output
	answers := 0
	ask := func() {
		m.c.Servers().Output("web", func(o serverholder.Output) { out, answers = o, answers+1 })
		h.Settle()
	}
	if ask(); answers != 1 || out.Err != nil || !strings.Contains(string(out.Run(pid)), "it broke") {
		t.Fatalf("%d answers, %+v", answers, out)
	}
	// One that somebody stopped is started again, as nothing keeps it off.
	holder.Ends("web")
	h.Settle()
	wantAsked(t, holder, "start web")
	holder.NoOutput = true
	if ask(); answers != 2 || out.Err == nil {
		t.Fatalf("%d answers, %+v", answers, out)
	}
	keeperNeverHears(t, h, "web")
}

func TestASlowHolderIsAskedOnceAndEndsWhereItIsWanted(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	holder := coretest.NewFakeHolder(t, "web")
	holder.Slow = true
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Holder: holder}, exeModule(&exe), m)
	m.c.Services().InvalidateSpecs()
	h.Settle()
	m.c.Servers().Start("web")
	h.Settle()
	wantAsked(t, holder, "start web")

	// Turned off and on again before it began.
	h.SetEnabled("web", false)
	h.SetEnabled("web", true)
	wantAsked(t, holder, "stop web", "start web")
	holder.Do()
	h.Settle()
	if pid, _ := holder.Runs("web"); pid == 0 {
		t.Fatal("the server does not run")
	}
	wantAsked(t, holder)

	// A restart asked for while it ends is its start.
	m.c.Servers().Stop("web")
	m.c.Servers().Restart("web")
	h.Settle()
	wantAsked(t, holder, "stop web")
	holder.Do()
	h.Settle()
	wantAsked(t, holder, "start web")
	holder.Do()
	h.Settle()

	// A restart of one that is held stops it, and the end of the hold starts it.
	m.c.Services().Hold(ipc.Folder("web"), "x")
	m.c.Servers().Restart("web")
	m.c.Servers().Stop("web")
	h.Settle()
	wantAsked(t, holder, "stop web")
	m.c.Services().Release(ipc.Folder("web"), "x")
	h.Settle()
	wantAsked(t, holder)
	holder.Do()
	h.Settle()
	wantAsked(t, holder, "start web")
}

func TestAnotherHoldersServerRunsOnWhileTheWardenOrTheKeeperIsReplaced(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	holder := coretest.NewFakeHolder(t, "web")
	h := coretest.New(t, coretest.Options{Folders: []string{"api", "web"}, Holder: holder, KeeperPID: 77}, exeModule(&exe), m)
	wantAsked(t, holder, "start web")
	h.Advance(time.Hour)
	runs, restarts := 0, 0
	as := func(when string) {
		t.Helper()
		wantAsked(t, holder)
		pid, _ := holder.Runs("web")
		if p, ok := m.c.Servers().State("web"); !ok || p.PID != pid || p.State != ipc.StateRunning {
			t.Fatalf("%s: state %+v, %v, want the process %d", when, p, ok, pid)
		}
		if r, ok := m.c.Services().Record(ipc.Folder("web")); !ok || r.Restarts != restarts {
			t.Fatalf("%s: record %+v, %v, want %d restarts", when, r, ok, restarts)
		}
	}
	for range 2 {
		for name, replace := range map[string]func(){"the warden": h.Restart, "the keeper": h.RestartKeeper} {
			pid, _ := holder.Runs("web")
			runs++
			h.Proc.Add(proc.Info{PID: 77, PPID: 1, Run: fmt.Sprint("run ", runs)}) // another keeper
			replace()
			h.Advance(2 * time.Minute)
			if now, _ := holder.Runs("web"); now != pid {
				t.Fatalf("%s was replaced, and the server with it", name)
			}
			as(name + " is another")
			holder.Exit("web", 1)
			h.Settle()
			restarts++
			as("an end after " + name + " was replaced")
		}
	}
	keeperNeverHears(t, h, "web")
}

// The keeper held web's server before; what it says of it is no word on the one that
// another holds now, and it is no longer told to have it.
func TestWhatTheKeeperSaysOfAServerThatAnotherHoldsChangesNothing(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h, holder := elsewhere(t, &exe, m)
	pid, spec := holder.Runs("web")
	web := ipc.Folder("web")
	same := func(when string) {
		t.Helper()
		h.Settle()
		p, _ := m.c.Servers().State("web")
		sp, _ := m.c.Servers().Spec("web")
		if r, _ := m.c.Services().Record(web); p.PID != pid || sp.SpecID != spec.SpecID || r.ExitCode != nil || r.Restarts != 0 {
			t.Fatalf("%s: state %+v, spec %+v, record %+v", when, p, sp, r)
		}
	}
	h.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateRunning, PID: 66, Restarts: 4})
	same("told that it runs")
	h.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Program: "keeper", Version: "1.0.0", KnownGoodWarden: "1.0.0",
		Specs: []ipc.LaunchSpec{{Service: web, Exe: "/old", SpecID: "old"}}, Services: []ipc.ServiceProc{{Service: web, State: ipc.StateRunning, PID: 66}}})
	same("named in its hello")
	code := 1
	h.Keeper.Report(ipc.ServiceProc{Service: web, State: ipc.StateStopped, ExitCode: &code})
	same("told that it ended")
	h.Advance(time.Minute)
	same("its answer to a health request")
	wantAsked(t, holder, "start web")
	keeperNeverHears(t, h, "web")
}

// A turn in web's session is not cut when the keeper ends.
func TestAHungKeeperEndsOnceTheFoldersOfItsOwnServersAreIdle(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "sessions"}
	holder := coretest.NewFakeHolder(t, "web")
	h := coretest.New(t, coretest.Options{Folders: []string{"api", "off", "web"}, Disabled: []string{"off"}, Holder: holder, KeeperPID: 77}, exeModule(&exe), m)
	busy := func(on bool, folders ...string) {
		for _, f := range folders {
			m.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), on))
		}
	}
	busy(false, core.EntryFolder)
	busy(true, "api", "off", "web")
	h.Keeper.Silent = true
	h.Advance(2 * time.Minute)
	if s := h.Proc.Signals(); len(s) != 0 {
		t.Fatalf("ended while api is busy: %+v", s)
	}
	busy(false, "api")
	h.Advance(time.Minute)
	if s := h.Proc.Signals(); len(s) != 1 || s[0].PID != 77 {
		t.Fatalf("signals %+v", s)
	}
}

func TestAModuleCannotAskTheKeeperForAFoldersServer(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "login"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), m)
	before, answers := len(h.Keeper.Sent("")), 0
	for _, name := range []string{"web", core.EntryFolder} {
		m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(name)}, func(a ipc.Message) {
			if answers++; !a.Refused() || !ipc.Refusal(a.Code) {
				t.Errorf("%s: %+v", name, a)
			}
		})
		m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Folder(name)}, nil)
	}
	h.Settle()
	if sent := h.Keeper.Sent("")[before:]; len(sent) != 0 || answers != 2 {
		t.Fatalf("%d answers, sent %+v", answers, sent)
	}
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeStop, Service: ipc.Extension("web")}, nil)
	h.Settle()
	if sent := h.Keeper.Sent("")[before:]; len(sent) != 1 {
		t.Fatalf("sent %+v", sent)
	}
}

func TestTheKeeperHoldsEveryServerWithNoOtherHolder(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), m)
	before := len(h.Keeper.Sent(""))
	s := m.c.Servers()
	if !s.OfKeeper("web") || !s.OfKeeper(core.EntryFolder) {
		t.Fatal("a server is not the keeper's")
	}
	answers := 0
	s.Stop("web")
	s.Start("web")
	s.Restart("web")
	s.Output("web", func(o serverholder.Output) {
		if answers++; o.Err != nil {
			t.Error(o.Err)
		}
	})
	s.Output("none", func(o serverholder.Output) {
		if answers++; o.Err == nil {
			t.Error("the output of a server that is not there")
		}
	})
	h.Settle()
	web := ipc.Folder("web")
	want := []ipc.Message{{Type: ipc.TypeStop, Service: web, Mode: ipc.StopGraceful}, {Type: ipc.TypeStart, Service: web},
		{Type: ipc.TypeRestart, Service: web}, {Type: ipc.TypeGetOutput, Service: web}, {Type: ipc.TypeGetOutput, Service: ipc.Folder("none")}}
	got := h.Keeper.Sent("")[before:]
	if len(got) != len(want) || answers != 2 {
		t.Fatalf("%d answers, sent %+v", answers, got)
	}
	for i, m := range got {
		if m.Type != want[i].Type || m.Service != want[i].Service || m.Mode != want[i].Mode {
			t.Errorf("message %d is %+v, want %+v", i, m, want[i])
		}
	}
}

// A hold has effect on a server that ended by itself: its holder does not start it again
// until the hold ends, whichever of the two came first.
func TestAHeldServerThatEndsByItselfStaysDown(t *testing.T) {
	exe := "/c/claude"
	web := ipc.Folder("web")
	for name, first := range map[string]bool{"held, then ended": true, "ended, then held": false} {
		m := &testModule{name: "online"}
		h, holder := elsewhere(t, &exe, m)
		wantAsked(t, holder, "start web")
		if first {
			m.c.Services().Hold(web, "x")
			h.Settle()
			wantAsked(t, holder)
			holder.Fails("web", 1)
		} else {
			holder.Fails("web", 1)
			h.Settle()
			wantAsked(t, holder)
			m.c.Services().Hold(web, "x")
		}
		h.Settle()
		wantAsked(t, holder, "stop web")
		if holder.Again("web") {
			t.Errorf("%s: its holder started it again", name)
		}
		m.c.Services().Release(web, "x")
		h.Settle()
		wantAsked(t, holder, "start web")
		holder.Fails("web", 1)
		h.Settle()
		wantAsked(t, holder) // with no hold it is its holder's to start
		if !holder.Again("web") {
			t.Errorf("%s: its holder does not start it", name)
		}
	}
}

// A warden on trial that did not pass its check says no hello, and orders nothing of
// anybody. What was asked before the hello follows it.
func TestNothingIsAskedOfAnotherHolderBeforeTheHello(t *testing.T) {
	exe := "/c/claude"
	pass, stop := true, false
	m := &testModule{name: "sessions", start: func(c core.Core) error {
		c.Contribute(core.BeforeHello("self", func(context.Context) error {
			if pass {
				return nil
			}
			return errors.New("broken")
		}, func(error) {
			if stop {
				c.Servers().Stop("web")
			}
		}))
		return nil
	}}
	holder := coretest.NewFakeHolder(t, "web")
	h := coretest.New(t, coretest.Options{Version: "2.0.0", Folders: []string{"web"}, Holder: holder,
		WorkerTakes: func(name string) time.Duration {
			if strings.Contains(name, "hello_gate") {
				return time.Second
			}
			return 0
		}}, exeModule(&exe), m)
	h.Advance(time.Second)
	wantAsked(t, holder, "start web")

	pass, stop = false, true
	sent := len(h.Keeper.Sent(""))
	h.Restart()
	h.Advance(2 * time.Minute)
	if got := h.Keeper.Sent("")[sent:]; len(got) != 0 {
		t.Fatalf("sent %+v", got)
	}
	wantAsked(t, holder)

	pass = true
	h.Restart()
	h.Advance(time.Second)
	wantAsked(t, holder, "stop web", "start web")

	// It ended while no warden ran.
	stop = false
	h.W.Close()
	holder.Ends("web")
	h.Restart()
	wantAsked(t, holder)
	h.Advance(time.Second)
	wantAsked(t, holder, "start web")
}

// The keeper had web's server until an earlier warden ended.
func TestWhatTheKeeperNotedOfAServerThatAnotherHoldsIsNotItsRecord(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h, holder := elsewhere(t, &exe, m)
	web, code := ipc.Folder("web"), 9
	h.Keeper.Records(ipc.Record{At: h.Clock.Now(), Kind: ipc.RecordServiceExited, Service: &web,
		Proc: &ipc.ServiceProc{Service: web, State: ipc.StateExited, PID: 66, ExitCode: &code, Restarts: 1}})
	h.Restart()
	if r, _ := m.c.Services().Record(web); r.ExitCode != nil || r.Restarts != 0 || r.ShortEnds != 0 {
		t.Fatalf("record %+v", r)
	}
	// A run that began long before this warden is no short one.
	h.Advance(3 * time.Hour)
	h.Restart()
	h.Advance(time.Minute)
	holder.Exit("web", 1)
	h.Settle()
	if r, _ := m.c.Services().Record(web); r.ShortEnds != 0 || r.Restarts != 1 {
		t.Fatalf("record %+v", r)
	}
}

func TestAnotherHoldersServersAreLeftAloneWhileTheFirstServiceIsAwaited(t *testing.T) {
	exe := "/c/claude"
	var m *testModule
	first := true
	m = &testModule{name: "selfupdate", start: func(c core.Core) error {
		if first {
			c.Services().StartFirst(ipc.Folder("api"))
		}
		return nil
	}}
	h, holder := elsewhere(t, &exe, m)
	h.Advance(time.Minute)
	wantAsked(t, holder)
	m.c.Services().StartRest()
	h.Settle()
	wantAsked(t, holder, "start web")
	// One that runs, runs on, whatever the new version would start it with.
	exe = "/c/claude-2"
	h.Restart()
	h.Advance(time.Minute)
	m.c.Services().StartRest()
	h.Advance(time.Minute)
	wantAsked(t, holder)
}

// The warden reads the start of a server itself, by which it knows the callers under it:
// a holder that began before the host's clock was set can say another.
func TestTheStartOfAnotherHoldersServerIsReadByTheWarden(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h, holder := elsewhere(t, &exe, m)
	next, _ := holder.Runs("web")
	next++
	start := h.Clock.Now().Add(-time.Minute)
	h.Proc.Add(proc.Info{PID: next, PPID: holder.PID, Start: start})
	holder.Exit("web", 1)
	h.Settle()
	if p, _ := m.c.Servers().State("web"); p.PID != next || !p.Start.Equal(start) {
		t.Fatalf("state %+v, want the start %s", p, start)
	}
}

// The keeper saw a service start, and names the start: what the warden reads of the
// process, after the host's clock was set, changes neither the start nor whose hooks
// are under it. The start of a keeper that names none is read by the warden.
func TestTheStartOfAServiceIsTheKeepersWhereItNamesIt(t *testing.T) {
	const keeper = 40
	m := &testModule{name: "sessions"}
	h := coretest.New(t, coretest.Options{Folders: []string{"api", "web"}, KeeperPID: keeper}, m)
	start := h.Clock.Now().Add(-time.Hour)
	later := start.Add(27 * time.Hour)
	web := ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: 500, Start: start, Run: "boot-b:100"}
	api := ipc.ServiceProc{Service: ipc.Folder("api"), State: ipc.StateRunning, PID: 501, Start: start}
	h.Proc.Add(proc.Info{PID: 500, PPID: keeper, Start: later, Run: "boot-b:100"},
		proc.Info{PID: 501, PPID: keeper, Start: later, Run: "boot-b:101"})
	h.Keeper.Report(web)
	h.Keeper.Report(api)
	h.Settle()
	if s, _ := m.c.Servers().State("web"); !s.Start.Equal(start) || s.Run != "boot-b:100" {
		t.Errorf("web: %s %q, want the keeper's %s", s.Start, s.Run, start)
	}
	if s, _ := m.c.Servers().State("api"); !s.Start.Equal(later) || s.Run != "boot-b:101" {
		t.Errorf("api: %s %q, want what the warden reads, %s", s.Start, s.Run, later)
	}
	// Told again when it can no longer be read, it is the same run.
	was, _ := m.c.Servers().State("api")
	h.Proc.Remove(501)
	h.Keeper.Report(api)
	h.Settle()
	if s, _ := m.c.Servers().State("api"); facts.RunOf(s) != facts.RunOf(was) {
		t.Errorf("api, read no more: %+v, was %+v", facts.RunOf(s), facts.RunOf(was))
	}
}
