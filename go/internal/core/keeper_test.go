package core_test

import (
	"encoding/json"
	"net"
	"runtime"
	"slices"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
)

func TestSpecsAreSentOnlyWhenTheyDiffer(t *testing.T) {
	exe := "/c/2.1.350/claude"
	l := exeModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, l)
	sets := h.Keeper.Sent(ipc.TypeSetState)
	if len(sets) != 1 || len(sets[0].Specs) != 2 {
		t.Fatalf("set_state %+v", sets)
	}
	web := sets[0].Specs[1]
	if web.Name != "web" || web.SpecID == "" || web.SpecID != web.ComputeID() {
		t.Fatalf("spec %+v", web)
	}
	if h.W.Facts().SpecID(ipc.Folder("web")) != web.SpecID {
		t.Fatal("spec fact")
	}
	l.c.Services().InvalidateSpecs()
	h.Settle()
	if n := len(h.Keeper.Sent(ipc.TypeSetState)); n != 1 {
		t.Fatalf("an unchanged spec was sent again (%d)", n)
	}
	// A changed spec of a running service waits for its next restart.
	exe = "/c/2.1.351/claude"
	l.c.Services().InvalidateSpecs()
	h.Settle()
	if n := len(h.Keeper.Sent(ipc.TypeSetState)); n != 1 {
		t.Fatalf("a changed spec of a running service was sent at once (%d)", n)
	}
	l.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply", Now: true})
	h.Settle()
	if n := len(h.Keeper.Sent(ipc.TypeSetState)); n != 2 {
		t.Fatalf("the changed spec was not sent with the restart (%d)", n)
	}
	if _, ok := h.Keeper.Last(ipc.TypeRestart); ok {
		t.Fatal("a restart message as well: the new spec replaces the service")
	}
	if s := h.Keeper.Services()[1]; s.SpecID != h.W.Facts().SpecID(ipc.Folder("web")) || s.PID != 5003 {
		t.Fatalf("the keeper runs %+v", s)
	}
}

func TestAFolderWhoseSpecCannotBeBuiltIsLeftOut(t *testing.T) {
	exe := "/c/claude"
	versions := &testModule{name: "claudever", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if folder == "web" {
				d.Missing = "no verified Claude Code"
			}
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), versions)
	specs, missing := h.W.Specs()
	if len(specs) != 1 || specs[0].Name != "entry" || missing["web"] != "no verified Claude Code" {
		t.Fatalf("specs %+v missing %v", specs, missing)
	}
}

// A folder whose spec cannot be built for a while (the login shell's
// environment not read yet at a warden start, say) keeps the spec the keeper
// runs: neither a later iteration nor a warden restart drops it from the
// desired state, so its service keeps running.
func TestAFolderWhoseSpecIsNotReadyKeepsTheSpecTheKeeperRuns(t *testing.T) {
	exe := "/c/claude"
	ready := true
	env := &testModule{name: "launch", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if !ready && folder == "web" {
				d.Missing = "the login shell's environment is not read yet"
			}
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), env)
	before := h.Keeper.Services()[1]
	if before.Name != "web" || before.State != ipc.StateRunning {
		t.Fatalf("web %+v", before)
	}
	check := func(when string) {
		t.Helper()
		specs, _, _ := h.Keeper.State()
		if s, ok := specs[ipc.Folder("web")]; !ok || s.SpecID != before.SpecID {
			t.Fatalf("%s: the keeper's spec of web %+v, want %s", when, s, before.SpecID)
		}
		if s := h.Keeper.Services()[1]; s.State != ipc.StateRunning || s.PID != before.PID {
			t.Fatalf("%s: web %+v, want pid %d running", when, s, before.PID)
		}
		if s, ok := h.W.Facts().Spec(ipc.Folder("web")); !ok || s.SpecID != before.SpecID {
			t.Fatalf("%s: the running spec of web %+v", when, s)
		}
	}
	ready = false
	env.c.Services().InvalidateSpecs()
	h.Settle()
	check("spec not ready")
	h.Restart()
	check("after a warden restart with the spec not ready")
}

func TestADisabledFolderIsInTheDesiredState(t *testing.T) {
	exe := "/c/claude"
	folders := &testModule{name: "folders", start: func(c core.Core) error {
		c.Publish(facts.SetEnabled("entry", true))
		c.Publish(facts.SetEnabled("web", false))
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, exeModule(&exe), folders)
	_, disabled, _ := h.Keeper.State()
	if len(disabled) != 1 || disabled[0] != ipc.Folder("web") {
		t.Fatalf("disabled %v", disabled)
	}
	folders.c.Publish(facts.RemoveFolder("web"))
	h.Settle()
	specs, disabled, _ := h.Keeper.State()
	if _, ok := specs[ipc.Folder("web")]; ok || len(disabled) != 0 {
		t.Fatal("a removed folder stayed in the desired state")
	}
}

func TestKeeperStatesBecomeFactsAndReachTheModules(t *testing.T) {
	var got []string
	m := &testModule{name: "online", start: func(c core.Core) error {
		c.On(core.OnKeeper(func(msg ipc.Message) {
			if msg.Type == ipc.TypePendingRecords {
				got = append(got, msg.Records[0].Kind)
			}
		}))
		c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Observe, func(ch facts.Change) { got = append(got, "service:"+ch.Service.Name) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, m)
	code := 1
	h.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateExited, ExitCode: &code})
	h.Settle()
	if s, ok := h.W.Facts().Service(ipc.Folder("web")); !ok || s.State != ipc.StateExited || *s.ExitCode != 1 {
		t.Fatalf("service fact %+v", s)
	}
	// Pending records come with the keeper's answer to a warden's hello.
	h.Keeper.Records(ipc.Record{At: coretest.Start, Kind: ipc.RecordServiceExited, Detail: "web"})
	h.Restart()
	if len(got) != 2 || !slices.Contains(got, "service:web") || !slices.Contains(got, ipc.RecordServiceExited) {
		t.Fatalf("got %v", got)
	}
	if k := h.W.Facts().Keeper(); k.State != facts.KeeperRunning || k.Version != "1.0.0" {
		t.Fatalf("keeper %+v", k)
	}
}

func TestAKeeperThatStopsAnsweringIsReportedAndRestartedWhenIdle(t *testing.T) {
	h2 := coretest.New(t, coretest.Options{KeeperPID: 77})
	h2.Keeper.Silent = true
	h2.Advance(30 * time.Second) // the first health check goes out
	h2.Advance(30 * time.Second) // and is still unanswered at the next
	if k := h2.W.Facts().Keeper(); k.State != facts.KeeperUnresponsive {
		t.Fatalf("keeper %+v", k)
	}
	ev := h2.EventsOf("keeper_unresponsive")
	if len(ev) != 1 || ev[0].State != "open" {
		t.Fatalf("events %+v", ev)
	}
	// No folder is known, so every folder is idle: SIGTERM, then SIGKILL.
	if s := h2.Proc.Signals(); len(s) != 1 || s[0].PID != 77 || s[0].Sig != syscall.SIGTERM {
		t.Fatalf("signals %+v", s)
	}
	h2.Advance(2 * time.Minute)
	if s := h2.Proc.Signals(); len(s) != 2 || s[1].Sig != syscall.SIGKILL {
		t.Fatalf("signals %+v", s)
	}
	h2.Keeper.Silent = false
	h2.Advance(30 * time.Second)
	if ev := h2.EventsOf("keeper_unresponsive"); ev[0].State == "open" {
		t.Fatal("still open once it answers")
	}
}

// The remedy for a keeper that does not answer ends the warden with it. The next warden has
// the answer, so the event is closed, one that was acknowledged lets go, and none is opened.
func TestTheEventOfASilentKeeperClosesUnderTheNextWarden(t *testing.T) {
	t.Parallel()
	for name, act := range map[string]func(h *coretest.Harness){
		"open": func(*coretest.Harness) {},
		"acknowledged": func(h *coretest.Harness) {
			for _, e := range h.EventsOf("keeper_unresponsive") {
				if err := h.W.Events().Ack(t.Context(), e.ID, "terminal"); err != nil {
					t.Error(err)
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := coretest.New(t, coretest.Options{KeeperPID: 77})
			silent := func() {
				h.Keeper.Silent = true
				h.Advance(30 * time.Second)
				h.Advance(30 * time.Second)
			}
			open := func() (n int) {
				for _, e := range h.EventsOf("keeper_unresponsive") {
					if e.State == "open" {
						n++
					}
				}
				return n
			}
			if silent(); open() != 1 {
				t.Fatalf("events %+v", h.EventsOf("keeper_unresponsive"))
			}
			act(h)
			h.Keeper.Silent = false
			h.RestartKeeper()
			h.Settle()
			if n := open(); n != 0 {
				t.Errorf("%d open once the keeper answers the next warden", n)
			}
			if silent(); open() != 1 {
				t.Errorf("the next silence: %+v", h.EventsOf("keeper_unresponsive"))
			}
		})
	}
}

func TestTheKeeperConnectionCarriesFramesBothWays(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	w, err := core.New(core.Options{Layout: coretest.TempLayout(t), Version: "1.2.3", Reader: store.Form, Keeper: a,
		InlineWorkers: true})
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	hello := make(chan ipc.Message, 1)
	go func() {
		m, err := ipc.ReadMessage(b)
		if err == nil {
			hello <- m
		}
		ipc.WriteMessage(b, ipc.Message{Type: ipc.TypeHello, Program: "keeper", Version: "1.2.0"})
		for {
			if _, err := ipc.ReadMessage(b); err != nil {
				return
			}
		}
	}()
	if err := w.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	m := <-hello
	if m.Program != "warden" || m.Version != "1.2.3" || m.V != ipc.ProtocolVersion {
		t.Fatalf("hello %+v", m)
	}
	for i := 0; w.Facts().Keeper().Version != "1.2.0"; i++ {
		if i > 1_000_000 {
			t.Fatal("the keeper's hello never arrived")
		}
		w.RunPending()
		runtime.Gosched()
	}
}

// A changed spec of a running service does not reach the keeper at once (a
// new nestbox version's plugin folder, a changed environment): the service
// keeps the spec it runs until a restart or an apply ordered for it is
// carried out, or until it starts again. The order of the environment is not
// part of the spec.
func TestAChangedSpecWaitsForTheServicesNextRestartOrStart(t *testing.T) {
	plugin, env := "/v/1.0.0/plugin", []string{"B=2", "A=1"}
	sessions := &testModule{name: "sessions"}
	online := &testModule{name: "online"}
	launch := &testModule{name: "launch", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			d.Exe, d.Cwd = "/c/claude", "/srv/"+folder
			d.Env = append(slices.Clone(env), "CLAUDE_CODE_PLUGIN_DIRS="+plugin)
		}))
		c.On(core.OnIdle("swap", func(ipc.Service, json.RawMessage) {}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "api", "doc"}}, sessions, online, launch)
	for _, f := range []string{"web", "api", "doc"} {
		sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), true))
	}
	online.c.Services().Hold(ipc.Folder("api"), "login_invalid")
	h.Settle()
	old := map[string]ipc.ServiceProc{}
	for _, s := range h.Keeper.Services() {
		old[s.Name] = s
	}
	sets := len(h.Keeper.Sent(ipc.TypeSetState))

	env = []string{"A=1", "B=2"}
	launch.c.Services().InvalidateSpecs()
	h.Settle()
	if n := len(h.Keeper.Sent(ipc.TypeSetState)); n != sets {
		t.Fatalf("the environment in another order sent a new desired state (%d, was %d)", n, sets)
	}

	plugin = "/v/1.1.0/plugin"
	launch.c.Services().InvalidateSpecs()
	h.Settle()
	specs, _, _ := h.Keeper.State()
	for _, f := range []string{"web", "api", "doc"} {
		if specs[ipc.Folder(f)].SpecID != old[f].SpecID {
			t.Fatalf("%s: the changed spec reached the keeper while its service runs", f)
		}
		if s, _ := h.W.Facts().Spec(ipc.Folder(f)); s.SpecID != old[f].SpecID {
			t.Fatalf("%s: the running spec %s, want %s", f, s.SpecID, old[f].SpecID)
		}
	}

	// web: a restart ordered for it swaps the new spec in when it is idle.
	launch.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "nestbox_update"})
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
	h.Settle()
	web := h.Keeper.Services()[3]
	if web.Name != "web" || web.State != ipc.StateRunning || web.PID == old["web"].PID || web.SpecID == old["web"].SpecID {
		t.Fatalf("web after its restart %+v, was %+v", web, old["web"])
	}
	if s, _ := h.W.Facts().Spec(ipc.Folder("web")); s.SpecID != web.SpecID {
		t.Fatal("the running spec of web is not the new one")
	}

	// doc: an apply carried out when it is idle swaps it in too.
	launch.c.Services().WhenIdle(ipc.Folder("doc"), whenidle.Action{Kind: whenidle.Apply, Name: "swap", Reason: "apply"})
	sessions.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("doc"), false))
	h.Settle()
	if doc := h.Keeper.Services()[1]; doc.Name != "doc" || doc.PID == old["doc"].PID || doc.SpecID == old["doc"].SpecID {
		t.Fatalf("doc after its apply %+v", doc)
	}

	// api: held, its service ends by itself; it is not running, so the new
	// spec goes to the keeper at once and the next start takes it.
	h.Keeper.Exit("api", 1)
	h.Settle()
	specs, _, _ = h.Keeper.State()
	if specs[ipc.Folder("api")].SpecID == old["api"].SpecID {
		t.Fatal("api: the new spec did not reach the keeper once its service ended")
	}
	online.c.Services().Release(ipc.Folder("api"), "login_invalid")
	h.Settle()
	if api := h.Keeper.Services()[0]; api.State != ipc.StateRunning || api.SpecID != specs[ipc.Folder("api")].SpecID {
		t.Fatalf("api after its hold %+v", api)
	}
}

// A desired state the keeper refused is sent again at the next health check,
// not only when something else changes.
func TestARefusedDesiredStateIsSentAgain(t *testing.T) {
	exe := "/c/claude"
	online := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), online)
	h.Keeper.Refuse = &ipc.Message{Code: ipc.CodeUnproven, Error: "not yet"}
	online.c.Services().Hold(ipc.Folder("web"), "login_invalid")
	h.Settle()
	if _, _, holds := h.Keeper.State(); len(holds) != 0 {
		t.Fatalf("a refused state was kept: %+v", holds)
	}
	h.Keeper.Refuse = nil
	h.Advance(30 * time.Second)
	if _, _, holds := h.Keeper.State(); len(holds) != 1 {
		t.Fatalf("the refused state was not sent again: %+v", holds)
	}
}

// A contributor that puts a file in place for the spec it gives is told
// whether that spec is the one the keeper gets: the service does not run, or a
// restart or an apply is being carried out for it.
func TestAContributorIsToldWhenItsSpecIsTheOneSent(t *testing.T) {
	exe := "/c/claude"
	var sending []bool
	probe := &testModule{name: "probe", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
			if folder == "web" {
				sending = append(sending, d.Sending)
			}
		}))
		return nil
	}}
	l := exeModule(&exe)
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, l, probe)
	if len(sending) == 0 || !sending[0] {
		t.Fatalf("a folder the keeper holds no spec for is sent its first one: %v", sending)
	}
	sending = nil
	l.c.Services().InvalidateSpecs()
	h.Settle()
	if len(sending) == 0 {
		t.Fatal("the contributor was not asked again")
	}
	for _, s := range sending {
		if s {
			t.Fatalf("a running service's new spec is not being sent: %v", sending)
		}
	}
	exe = "/c/other"
	sending = nil
	l.c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "apply", Now: true})
	h.Settle()
	if !slices.Contains(sending, true) {
		t.Fatalf("the spec of a restart being carried out was not marked as sent: %v", sending)
	}
}

func TestAModuleReadsTheDeclarationsOfEveryModule(t *testing.T) {
	var got []string
	probe := &testModule{name: "probe", start: func(c core.Core) error {
		for _, d := range c.Declarations() {
			got = append(got, d.Module())
		}
		return nil
	}}
	coretest.New(t, coretest.Options{}, probe)
	if !slices.Contains(got, "probe") || !slices.Contains(got, "core") {
		t.Fatalf("modules %v", got)
	}
}

func TestTheKeeperTimerScaleShortensTheHealthWait(t *testing.T) {
	h := coretest.New(t, coretest.Options{KeeperPID: 77, TimerScale: 0.1})
	h.Keeper.Silent = true
	h.Advance(3 * time.Second) // the first health check goes out
	h.Advance(3 * time.Second) // and is still unanswered at the next
	if k := h.W.Facts().Keeper(); k.State != facts.KeeperUnresponsive {
		t.Fatalf("keeper %+v", k)
	}
	h.Advance(12 * time.Second)
	if s := h.Proc.Signals(); len(s) != 2 || s[1].Sig != syscall.SIGKILL {
		t.Fatalf("signals %+v", s)
	}
}

// A service is taken for what its kind says: an extension's with a folder's
// name, and one of a kind this version does not know, change nothing of the
// folder's, in the keeper's hello, its reports and its answers to a health check.
func TestAServiceOfAnotherKindIsNotTakenForAFolders(t *testing.T) {
	exe := "/c/claude"
	var told []string
	m := &testModule{name: "watch", start: func(c core.Core) error {
		c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Observe, func(ch facts.Change) { told = append(told, ch.Service.Name) }))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), m)
	before, _ := h.W.Facts().Service(ipc.Folder("web"))
	spec, _ := h.W.Facts().Spec(ipc.Folder("web"))
	told = nil
	ext, run := ipc.Extension("web"), ipc.Service{Kind: "run", Name: "web"}
	procs := []ipc.ServiceProc{{Service: ext, State: ipc.StateRunning, PID: 71}, {Service: run, State: ipc.StateRunning, PID: 72}}
	h.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHealthReply, Version: "1.0.0", KnownGoodWarden: "1.0.0", Services: procs})
	entry, _ := h.W.Facts().Spec(ipc.Folder("entry"))
	specs := []ipc.LaunchSpec{entry, spec, {Service: ext, SpecID: "of the extension"}, {Service: run, SpecID: "of the run"}}
	h.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Program: "keeper", Version: "1.0.0", KnownGoodWarden: "1.0.0", Specs: specs, Services: procs})
	for _, p := range procs {
		h.Keeper.Report(p)
	}
	h.Settle()
	if now, _ := h.W.Facts().Service(ipc.Folder("web")); now.PID != before.PID || len(told) != 0 {
		t.Errorf("the folder's service is %+v, was %+v; told of %q", now, before, told)
	}
	if now, _ := h.W.Facts().Spec(ipc.Folder("web")); now.SpecID != spec.SpecID {
		t.Errorf("the folder's spec is %+v", now)
	}
	if p, ok := h.W.Facts().Service(ext); !ok || p.PID != 71 {
		t.Errorf("the extension's service is %+v", p)
	}
	if got := h.W.Facts().Folders(); !slices.Equal(got, []string{"entry", "web"}) {
		t.Errorf("the folders are %q", got)
	}
}
