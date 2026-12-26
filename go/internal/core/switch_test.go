package core_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/socket"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// journalOf is the journal of a switch from 0.9.0 to 1.0.0, the version of the
// warden under test, at stage.
func journalOf(kind, caller, stage string) *switchlog.Journal {
	j := &switchlog.Journal{ID: "sw-1", Caller: caller, Kind: kind, From: "0.9.0", To: "1.0.0"}
	j.Begin(stage, coretest.Start)
	return j
}

func plant(t *testing.T, j *switchlog.Journal) func(layout.Layout) {
	return func(lay layout.Layout) { coretest.PlantJournal(t, lay, j) }
}

func answers(h *coretest.Harness) bool {
	h.T.Helper()
	conn, err := net.Dial("unix", h.Layout.Socket())
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func TestTheWardenReadsTheSwitchAtItsStartAndWhenTheKeeperTellsOfIt(t *testing.T) {
	t.Parallel()
	var changes []string
	m := &testModule{name: "feature", start: func(c core.Core) error {
		c.On(core.OnFact(facts.FactSwitch, core.Observe, func(ch facts.Change) {
			j := ch.New.(*switchlog.Journal)
			changes = append(changes, j.Stage)
		}))
		return nil
	}}
	j := journalOf(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	h := coretest.New(t, coretest.Options{Before: plant(t, j)}, m)
	if got := h.W.Facts().Switching(); got == nil || got.ID != "sw-1" || got.Stage != switchlog.StageStart {
		t.Fatalf("at the start %+v", got)
	}
	j.Begin(switchlog.StageDone, h.Clock.Now())
	h.SwitchGoesTo(j)
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.SwitchGoesTo(j)
	if got := h.W.Facts(); got.Switching() != nil || got.Switch() == nil || got.Switch().Result.Outcome != switchlog.OutcomeDone {
		t.Fatalf("at the end %+v", got.Switch())
	}
	if want := []string{"done", "done"}; !slices.Equal(changes, want) {
		t.Errorf("told of %v, want %v", changes, want)
	}
}

// The keeper could not write the result down yet: what it says counts, so that
// nothing goes on as if the switch were under way.
func TestTheEndThatTheKeeperTellsCountsBeforeItIsWrittenDown(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageBackup)
	h := coretest.New(t, coretest.Options{Before: plant(t, j)})
	j.End(switchlog.OutcomeReturned, switchlog.CodeConvertFailed, "no space", h.Clock.Now())
	h.Keeper.TellSwitch(j)
	h.Settle()
	got := h.W.Facts().Switch()
	if h.W.Facts().Switching() != nil || got.Result == nil || got.Result.Code != switchlog.CodeConvertFailed || got.Result.Stage != switchlog.StageBackup {
		t.Fatalf("%+v", got)
	}
}

func TestOneBeingCheckedIsNoSwitchUnderWayForTheWarden(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Before: plant(t, journalOf(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageCheck))})
	if h.W.Facts().Switching() != nil || h.W.Facts().Switch() == nil {
		t.Fatal("a switch that has changed nothing yet counts as under way")
	}
}

// After a conversion the data may still go back: until the new version has
// passed, nobody is answered, so that nothing is taken that would be lost.
func TestAfterAConversionTheWardenAnswersNobodyUntilTheNewVersionHasPassed(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	h := coretest.New(t, coretest.Options{Socket: true, Before: plant(t, j)})
	signal := socket.Spooled{Event: "Stop", ID: "1"}
	if answers(h) || h.W.ReplaySignal(signal) != core.ReplayNotReady {
		t.Error("the socket is open, or the spool is read")
	}
	j.Begin(switchlog.StageDone, h.Clock.Now())
	h.SwitchGoesTo(j)
	if !answers(h) || h.W.ReplaySignal(signal) == core.ReplayNotReady {
		t.Error("the new version has passed, and answers nobody")
	}
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.SwitchGoesTo(j) // the socket is open already
	if !answers(h) {
		t.Error("no answer after the switch")
	}
}

func TestWithNothingConvertedTheNewWardenAnswersAtOnce(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Socket: true, Before: plant(t, journalOf(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart))})
	if !answers(h) || h.W.ReplaySignal(socket.Spooled{Event: "Stop", ID: "1"}) == core.ReplayNotReady {
		t.Error("no answer, though no data can go back")
	}
}

func TestAnInstallWhoseNewVersionDidNotStartWellStillGetsAnswers(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageStart)
	h := coretest.New(t, coretest.Options{Socket: true, Before: plant(t, j)})
	if answers(h) {
		t.Error("it answers before the switch has ended")
	}
	j.End(switchlog.OutcomeFailed, switchlog.CodeStartFailed, "", h.Clock.Now())
	h.SwitchGoesTo(j)
	if !answers(h) {
		t.Error("the new version stays, and answers nobody")
	}
}

func TestOnlyTheFirstServiceStartsAndTheOthersAreNoHoldOfTheUsers(t *testing.T) {
	t.Parallel()
	var c core.Core
	m := &testModule{name: "feature", start: func(cc core.Core) error {
		c = cc
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe = "/c/claude" }))
		c.Contribute(core.ExtensionServices(func() ([]ipc.LaunchSpec, []string) {
			return []ipc.LaunchSpec{{Folder: ipc.ExtensionKey("notes"), Exe: "/x/notes"}}, nil
		}))
		c.Services().Hold("held", "login_invalid")
		c.Services().StartFirst("web")
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "docs", "held"}}, m)
	running := func() (out []string) {
		for _, s := range h.Keeper.Services() {
			if s.State == ipc.StateRunning {
				out = append(out, s.Folder)
			}
		}
		return out
	}
	if got := running(); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("running %v", got)
	}
	if _, _, holds := h.Keeper.State(); len(holds) != 4 {
		t.Errorf("the keeper holds %+v", holds)
	}
	if n := len(c.Services().Holds("docs")) + len(c.Services().Holds("entry")); n != 0 {
		t.Errorf("%d holds are shown", n)
	}
	c.Services().StartRest()
	h.Settle()
	if got := running(); !slices.Equal(got, []string{"docs", "entry", "ext:notes", "web"}) {
		t.Fatalf("running %v", got)
	}
	if _, _, holds := h.Keeper.State(); len(holds) != 1 {
		t.Errorf("the keeper holds %+v", holds)
	}
}

// A new version that cannot read the data has failed: no first service will
// come, and the keeper need not wait for one.
func TestANewVersionThatDoesNotReadTheDataSaysThatItsStartFailed(t *testing.T) {
	t.Parallel()
	for caller, told := range map[string]int{switchlog.CallerUpdate: 1, switchlog.CallerInstall: 0} {
		h := coretest.New(t, coretest.Options{Reader: 1, Before: func(lay layout.Layout) {
			plant(t, journalOf(switchlog.KindConversion, caller, switchlog.StageStart))(lay)
			db, err := store.Open(lay, store.Options{Reader: 2, Version: "9.0.0"})
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if err := db.Migrate(store.Module{Name: "future", Migrations: []decl.Migration{
				{Version: 1, SQL: "CREATE TABLE future_things (x INTEGER)", MinReader: 2}}}); err != nil {
				t.Fatal(err)
			}
		}})
		sent := h.Keeper.Sent(ipc.TypeSwitchCanary)
		if len(sent) != told {
			t.Fatalf("%s: %+v", caller, sent)
		}
		if told > 0 && (sent[0].Canary.OK || sent[0].Canary.Reason != "database_newer") {
			t.Errorf("%s: %+v", caller, sent[0].Canary)
		}
	}
}

// The switch ends this warden: the keeper takes it over, acknowledges it and
// ends the warden at once, and the one who asked still gets the answer.
func TestTheAnswerToASwitchIsOutBeforeTheWardenEnds(t *testing.T) {
	t.Parallel()
	lay := coretest.TempLayout(t)
	if err := os.MkdirAll(filepath.Dir(lay.Socket()), 0o700); err != nil {
		t.Fatal(err)
	}
	m := &testModule{name: "feature",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "begin", Kind: decl.Action, AnyCommand: true, Doc: "Hand a switch on."})
		},
		start: func(c core.Core) error {
			c.Handle("begin", func(call *core.Call) {
				call.Later()
				c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch}, func(ipc.Message) { call.Reply(nil) })
			})
			return nil
		}}
	ctx, end := context.WithCancel(t.Context())
	defer end()
	k := coretest.NewFakeKeeper(t)
	k.Taken = end
	w, err := core.New(core.Options{Layout: lay, Version: "1.0.0", Reader: 1, Host: "box", Clock: clock.Real(), KeeperLink: k,
		Log: logx.New(&logtest.Sink{}, clock.Real(), nil, "warden"), Socket: true, UID: os.Getuid()}, m)
	if err != nil {
		t.Fatal(err)
	}
	k.Attach(w)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := api.Dial(ctx, lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ran := make(chan error, 1)
	go func() { ran <- w.Run(ctx) }()
	resp, err := api.Call(conn, api.Request{V: api.Version, Op: "begin"})
	if err != nil || !resp.OK {
		t.Errorf("answer %+v, %v", resp, err)
	}
	if err := <-ran; err != nil {
		t.Error(err)
	}
	if _, err := api.Dial(t.Context(), lay.Socket()); !errors.Is(err, api.ErrNoWarden) {
		t.Errorf("the warden still answers: %v", err)
	}
}

func TestAnyCommandMayAskForAnOperationMarkedSoAndNoOther(t *testing.T) {
	t.Parallel()
	m := &testModule{name: "feature",
		declare: func(d *decl.Decl) {
			d.Op(decl.Op{Name: "begin", Kind: decl.Action, AnyCommand: true, Doc: "Hand a switch on."},
				decl.Op{Name: "other", Kind: decl.Action, Doc: "Do something."})
		},
		start: func(c core.Core) error {
			for _, op := range []string{"begin", "other"} {
				c.Handle(op, func(call *core.Call) { call.Reply(nil) })
			}
			return nil
		}}
	h := coretest.New(t, coretest.Options{}, m)
	hand := coretest.HandHookOf("cse_1", "Stop")
	for name, c := range map[string]struct {
		caller    core.Caller
		tty, want bool
	}{
		"a terminal":            {coretest.Terminal(), true, true},
		"a script":              {coretest.Terminal(), false, true},
		"a session":             {coretest.Other(), false, true},
		"a hook":                {coretest.HookOf("entry", "cse_1", "Stop"), false, false},
		"a tool process":        {coretest.ToolOf("entry", "cse_1"), false, false},
		"a hook opened by hand": {hand, false, false},
	} {
		if r := h.Call(c.caller, c.tty, "begin", nil); r.OK != c.want {
			t.Errorf("%s: %+v", name, r)
		}
	}
	if r := h.Call(coretest.Other(), false, "other", nil); r.OK || r.Error.Code != api.CodeNotAllowed {
		t.Errorf("an operation not marked: %+v", r)
	}
}
