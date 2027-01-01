package core_test

import (
	"encoding/json"
	"slices"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// Whoever asks for a fact about services says which kinds it means, and hears of
// no other: neither the folder nor the extension of one name is taken for the
// other.
func TestASubscriberHearsOnlyOfTheKindsItAsksFor(t *testing.T) {
	told := map[string][]ipc.Service{}
	m := &testModule{name: "watch", start: func(c core.Core) error {
		for name, of := range map[string]func(decl.ServiceKind) bool{"online": decl.JudgedOnline, "sessions": decl.HoldsSessions,
			"claude": decl.RunsClaudeCode, "extension": decl.OfKind(ipc.KindExtension)} {
			for _, f := range []facts.ServiceFact{facts.FactService, facts.FactSpec} {
				c.On(core.OnService(f, of, core.Observe, func(ch facts.Change) {
					if ch.Key != "" {
						t.Errorf("a service's change has the key %q", ch.Key)
					}
					if !slices.Contains(told[name], ch.Service) {
						told[name] = append(told[name], ch.Service)
					}
				}))
			}
		}
		return nil
	}}
	exe := "/c/claude"
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), m)
	h.RunExtension("web")
	folders := []ipc.Service{ipc.Folder("entry"), ipc.Folder("web")}
	for name, want := range map[string][]ipc.Service{"online": folders, "sessions": folders, "claude": folders, "extension": {ipc.Extension("web")}} {
		if slices.SortFunc(told[name], ipc.CompareServices); !slices.Equal(told[name], want) {
			t.Errorf("%s was told of %+v, want %+v", name, told[name], want)
		}
	}
}

// A fact about services cannot be followed without saying which kinds: a cast to
// the other type is refused at the start.
func TestAFactAboutServicesIsNotFollowedWithoutAKind(t *testing.T) {
	refused := func(f facts.Fact) (yes bool) {
		defer func() { yes = recover() != nil }()
		core.OnFact(f, core.Observe, func(facts.Change) {})
		return
	}
	for _, f := range []facts.ServiceFact{facts.FactService, facts.FactSpec, facts.FactOnline, facts.FactBusy, facts.FactClaudeVersion,
		facts.FactPluginHealthy, facts.FactPluginBehind, facts.FactWaitsFor} {
		if !refused(facts.Fact(f)) {
			t.Errorf("%s is followed as any other fact", facts.Fact(f))
		}
	}
	for _, f := range []facts.Fact{facts.FactEnabled, facts.FactKeeper, facts.FactSwitch, facts.FactClaudeInUse, facts.FactEnviron} {
		if refused(f) {
			t.Errorf("%s is refused", f)
		}
	}
}

// What the core itself does when a service's process changes is done for the
// folder alone: a restart that waits for a hold goes on waiting, and a signal is
// not placed under an extension's process.
func TestAnExtensionsServiceMovesNothingOfTheFolderOfItsName(t *testing.T) {
	exe := "/c/claude"
	m := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, exeModule(&exe), m)
	web := ipc.Folder("web")
	m.c.Publish(facts.SetBusy(facts.BusySessions, web, false))
	m.c.Services().Hold(web, "login_invalid")
	m.c.Services().WhenIdle(web, whenidle.Action{Kind: whenidle.Restart, Reason: "requested"})
	h.Settle()
	pid := h.Keeper.PID("web")
	h.ExtensionLives("web")
	if n := len(h.W.Waits(web)); n != 1 || pid == 0 || h.Keeper.PID("web") != pid {
		t.Errorf("%d restarts wait, the folder's service runs as %d, was %d", n, h.Keeper.PID("web"), pid)
	}
	h.RunExtension("web")
	sp := socket.Spooled{Event: "Stop", ID: "s1", At: coretest.Start, Payload: json.RawMessage(`{}`),
		Ancestors: []socket.SpooledAncestor{{PID: 600, PPID: h.Keeper.PIDOf(ipc.Extension("web"))}, {PID: h.Keeper.PIDOf(ipc.Extension("web"))}}}
	if r := m.c.ReplaySignal(sp); r != core.ReplayUnplaced {
		t.Errorf("a signal under the extension's process: %v", r)
	}
}

// A service whose kind is never idle has no action that waits for it: the
// request is refused and nothing is kept or carried out, not even at once.
func TestAnActionCannotWaitForAServiceThatIsNeverIdle(t *testing.T) {
	m := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	h.RunExtension("web")
	pid := h.Keeper.PIDOf(ipc.Extension("web"))
	for _, of := range []ipc.Service{ipc.Extension("web"), {Kind: "run", Name: "web"}} {
		for _, now := range []bool{false, true} {
			m.c.Services().WhenIdle(of, whenidle.Action{Kind: whenidle.Restart, Reason: "requested", Now: now})
			h.Settle()
			if n := len(h.W.Waits(of)) + len(h.W.Waits(ipc.Folder("web"))); n != 0 {
				t.Errorf("%+v, at once %v: %d actions wait", of, now, n)
			}
		}
	}
	if len(h.Keeper.Sent(ipc.TypeRestart)) != 0 || h.Keeper.PIDOf(ipc.Extension("web")) != pid {
		t.Error("the refused restart was carried out")
	}
	refused := 0
	for _, r := range h.Logs.Records() {
		if r.Code == "never_idle" {
			refused++
		}
	}
	if refused != 4 {
		t.Errorf("%d refusals in the log", refused)
	}
}

// The hold of an extension's service and that of the folder of its name are two:
// each is kept, told to the keeper and released by itself, also by the next warden.
func TestAHoldIsOfOneServiceByItsKindAndItsName(t *testing.T) {
	m := &testModule{name: "online"}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, m)
	folder, ext := ipc.Folder("web"), ipc.Extension("web")
	m.c.Services().Hold(folder, "login_invalid")
	m.c.Services().Hold(ext, "off")
	m.c.Services().Hold(ipc.Service{Kind: "run", Name: "web"}, "off") // of a kind nobody declares
	h.Settle()
	h.Restart()
	want := []ipc.Hold{{Service: ext, Module: "online", Reason: "off"}, {Service: folder, Module: "online", Reason: "login_invalid"}}
	if _, _, holds := h.Keeper.State(); !slices.Equal(holds, want) {
		t.Errorf("the keeper's holds are %+v", holds)
	}
	if own := m.c.Services().OwnHolds(ipc.KindExtension); len(own) != 1 || own[0].Service != ext {
		t.Errorf("the module's holds on extensions are %+v", own)
	}
	m.c.Services().Release(ext, "login_invalid") // the folder's reason
	m.c.Services().Release(folder, "login_invalid")
	h.Settle()
	h.Restart()
	if _, _, holds := h.Keeper.State(); !slices.Equal(holds, want[:1]) {
		t.Errorf("after the folder's hold went the keeper's are %+v", holds)
	}
}
