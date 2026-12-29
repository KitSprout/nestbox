package core_test

import (
	"context"
	"errors"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func TestTheTextIsJoinedFromTheContributorsInTheOrderTheyRegisteredAndTheFirstTitleStands(t *testing.T) {
	var asked []hooktext.Request
	first := &testModule{name: "first", start: func(c core.Core) error {
		c.Contribute(core.TextPart(func(r hooktext.Request) hooktext.Piece {
			asked = append(asked, r)
			return hooktext.Piece{Context: "one", Title: "web/1"}
		}))
		return nil
	}}
	second := &testModule{name: "second", start: func(c core.Core) error {
		c.Contribute(core.TextPart(func(hooktext.Request) hooktext.Piece { return hooktext.Piece{} }))
		c.Contribute(core.TextPart(func(hooktext.Request) hooktext.Piece { return hooktext.Piece{Context: "two", Title: "other"} }))
		return nil
	}}
	coretest.New(t, coretest.Options{NoKeeper: true}, first, second)
	req := hooktext.Request{Event: "SessionStart", Folder: "web", Session: "cse_1", LocalSession: "s1"}
	got := first.c.Text(req)
	if got.Context != "one\ntwo" || got.Title != "web/1" {
		t.Fatalf("%+v", got)
	}
	if len(asked) != 1 || asked[0] != req {
		t.Fatalf("asked %+v", asked)
	}
}

func TestTheTextWithNoContributorIsEmpty(t *testing.T) {
	m := &testModule{name: "m"}
	coretest.New(t, coretest.Options{NoKeeper: true}, m)
	if got := m.c.Text(hooktext.Request{Event: "SessionStart"}); got.Context != "" || got.Title != "" || got.Fill != nil || got.Login {
		t.Fatalf("%+v", got)
	}
}

func helloCount(h *coretest.Harness) int { return len(h.Keeper.Sent(ipc.TypeHello)) }

func gateModule(results map[string]error, after func(string, error)) *testModule {
	return &testModule{name: "m", start: func(c core.Core) error {
		for _, name := range []string{"one", "two"} {
			err := results[name]
			c.Contribute(core.BeforeHello(name, func(context.Context) error { return err }, func(e error) { after(name, e) }))
		}
		return nil
	}}
}

func TestTheWardenSaysHelloOnceTheChecksBeforeItHavePassed(t *testing.T) {
	got := map[string]error{}
	h := coretest.New(t, coretest.Options{}, gateModule(nil, func(n string, e error) { got[n] = e }))
	if len(got) != 2 || helloCount(h) != 1 {
		t.Fatalf("checks ended %d, hellos %d", len(got), helloCount(h))
	}
}

func TestAWardenOnTrialSaysNoHelloWhenACheckBeforeItFails(t *testing.T) {
	fail := map[string]error{"two": errors.New("the hook does not run")}
	var ended []string
	h := coretest.New(t, coretest.Options{}, gateModule(fail, func(n string, _ error) { ended = append(ended, n) }))
	if n := helloCount(h); n != 1 {
		t.Fatalf("%d hellos from a warden that is not on trial", n)
	}
	// The keeper names a known-good warden of another version: the restarted
	// warden is on trial.
	h.Keeper.Version = "0.9.0"
	h.Restart()
	if n := helloCount(h); n != 1 {
		t.Fatalf("%d hellos in all: the warden on trial said hello after a failed check", n)
	}
	if n := len(h.Logs.Find("core", "core.hello", "hello_withheld", "")); n != 1 {
		t.Fatalf("%d records of the withheld hello", n)
	}
	if len(ended) != 4 {
		t.Fatalf("results given to the modules: %v", ended)
	}
}

func TestAWardenThatIsNotOnTrialLogsAFailedCheckAndSaysHelloAnyway(t *testing.T) {
	fail := map[string]error{"one": errors.New("the hook does not run")}
	h := coretest.New(t, coretest.Options{}, gateModule(fail, func(string, error) {}))
	if n := helloCount(h); n != 1 {
		t.Fatalf("%d hellos", n)
	}
	if n := len(h.Logs.Find("core", "core.hello", "hello_gate_failed", "")); n != 1 {
		t.Fatalf("%d log lines about the failed check", n)
	}
}

func TestTheWardenSaysHelloAtOnceWhenNoCheckIsRegistered(t *testing.T) {
	h := coretest.New(t, coretest.Options{}, &testModule{name: "m"})
	if n := helloCount(h); n != 1 {
		t.Fatalf("%d hellos", n)
	}
}
