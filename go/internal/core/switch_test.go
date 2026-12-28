package core_test

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/socket"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// journalOf is the journal of a switch from 0.9.0 to 1.0.0, the version of the
// warden under test, at stage.
func journalOf(kind, caller, stage string) *switchlog.Journal {
	j := &switchlog.Journal{ID: "sw-1", Caller: caller, Kind: kind, From: "0.9.0", To: "1.0.0", Driver: &switchlog.Driver{PID: 1}}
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
			changes = append(changes, c.Facts().Switch().Stage)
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
	passed := 0
	var order []string // what is done before anybody is answered
	h := coretest.New(t, coretest.Options{Socket: true, Before: plant(t, j), Passed: func() { passed++ },
		BeforeSocket: func(*settings.Set) { order = append(order, "before") }})
	signal := socket.Spooled{Event: "Stop", ID: "1"}
	h.SwitchGoesTo(j) // the start goes on
	if answers(h) || h.W.ReplaySignal(signal) != core.ReplayNotReady || passed != 0 || len(order) != 0 {
		t.Error("the socket is open, the spool is read, or the stored data is let go")
	}
	j.Begin(switchlog.StageDone, h.Clock.Now())
	h.SwitchGoesTo(j)
	if !answers(h) || h.W.ReplaySignal(signal) == core.ReplayNotReady {
		t.Error("the new version has passed, and answers nobody")
	}
	if passed != 1 || len(order) != 1 {
		t.Errorf("the stored data was let go %d times, and %d times something was done before the first answer", passed, len(order))
	}
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.SwitchGoesTo(j) // the socket is open already
	if !answers(h) || len(order) != 1 {
		t.Error("no answer after the switch, or what comes before the first was done again")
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

// A journal that is lost or cannot be read says nothing: what the keeper tells
// counts, and the socket opens at the end of the switch all the same.
func TestWhatTheKeeperTellsCountsWithoutAJournal(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	h := coretest.New(t, coretest.Options{Socket: true, Before: plant(t, j)})
	if err := os.WriteFile(h.Layout.SwitchJournal(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	j.Begin(switchlog.StageDone, h.Clock.Now())
	h.Keeper.TellSwitch(j)
	h.Settle()
	if got := h.W.Facts().Switching(); !answers(h) || got == nil || got.Stage != switchlog.StageDone {
		t.Errorf("answers %v, %+v", answers(h), got)
	}
	if err := os.Remove(h.Layout.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.Keeper.TellSwitch(j)
	h.Settle()
	if got := h.W.Facts().Switch(); got.Result == nil || got.Result.Outcome != switchlog.OutcomeDone || got.From != "0.9.0" {
		t.Errorf("%+v", got)
	}
}

func TestTheEndOfAnEarlierSwitchToTheSameVersionIsNotThatOfTheNextOne(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Before: plant(t, journalOf(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart))})
	earlier := journalOf(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	earlier.ID = "sw-0"
	earlier.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", h.Clock.Now())
	h.Keeper.TellSwitch(earlier)
	h.Settle()
	if got := h.W.Facts().Switching(); got == nil || got.ID != "sw-1" {
		t.Errorf("%+v", h.W.Facts().Switch())
	}
}

// Install writes the journal before anybody takes the switch over, and ends it
// by itself when it is refused, or never when it is killed: for the warden it
// has not begun before the keeper drives it or tells of it.
func TestASwitchThatNobodyHasTakenOverHasNotBegun(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageKeeper)
	j.Driver = nil
	h := coretest.New(t, coretest.Options{Before: plant(t, j)})
	if h.W.Facts().Switching() != nil || h.W.Facts().Switch() == nil {
		t.Fatalf("at the start %+v", h.W.Facts().Switching())
	}
	h.Keeper.TellSwitch(j)
	h.Settle()
	if h.W.Facts().Switching() == nil {
		t.Error("the keeper tells of it")
	}
	// The keeper has no part in its end; the next look at the keeper finds it.
	j.End(switchlog.OutcomeFailed, switchlog.CodeFileRefused, "", h.Clock.Now())
	coretest.PlantJournal(t, h.Layout, j)
	h.Advance(time.Minute)
	if got := h.W.Facts().Switch(); h.W.Facts().Switching() != nil || got.Result == nil {
		t.Errorf("after its end %+v", got)
	}
}

func TestARestartThatWaitedForIdleWaitsForTheEndOfASwitch(t *testing.T) {
	t.Parallel()
	j := journalOf(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	m := &testModule{name: "feature", start: func(c core.Core) error {
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe = "/c/claude" }))
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder("web"), false))
		c.Services().WhenIdle(ipc.Folder("web"), whenidle.Action{Kind: whenidle.Restart, Reason: "version_switch"})
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}, Before: plant(t, j)}, m)
	h.Advance(time.Minute)
	if n := len(h.Keeper.Sent(ipc.TypeRestart)); n != 0 {
		t.Fatalf("%d restarts during the switch", n)
	}
	j.End(switchlog.OutcomeDone, "", "", h.Clock.Now())
	h.SwitchGoesTo(j)
	if n := len(h.Keeper.Sent(ipc.TypeRestart)); n != 1 {
		t.Errorf("%d restarts after it", n)
	}
}

func TestOnlyTheFirstServiceStartsAndTheOthersAreNoHoldOfTheUsers(t *testing.T) {
	t.Parallel()
	var c core.Core
	m := &testModule{name: "feature", start: func(cc core.Core) error {
		c = cc
		c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe = "/c/claude" }))
		c.Contribute(core.ServicesBeside(func() []ipc.Service { return []ipc.Service{ipc.Extension("web")} }))
		c.Contribute(core.SpecPartOf(decl.OfKind(ipc.KindExtension), func(_ ipc.Service, d *core.SpecDraft) { d.Exe = "/x/notes" }))
		c.Services().Hold(ipc.Folder("held"), "login_invalid")
		c.Services().StartFirst(ipc.Folder("web"))
		return nil
	}}
	h := coretest.New(t, coretest.Options{Folders: []string{"web", "docs", "held"}}, m)
	running := func() (out []string) {
		for _, s := range h.Keeper.Services() {
			if s.State == ipc.StateRunning {
				out = append(out, s.Kind+" "+s.Name)
			}
		}
		return out
	}
	if got := running(); !slices.Equal(got, []string{"folder web"}) {
		t.Fatalf("running %v", got)
	}
	if _, _, holds := h.Keeper.State(); len(holds) != 4 {
		t.Errorf("the keeper holds %+v", holds)
	}
	if n := len(c.Services().Holds(ipc.Folder("docs"))) + len(c.Services().Holds(ipc.Folder("entry"))); n != 0 {
		t.Errorf("%d holds are shown", n)
	}
	c.Services().StartRest()
	h.Settle()
	if got := running(); !slices.Equal(got, []string{"folder docs", "entry entry", "extension web", "folder web"}) {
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

// endingLink is a keeper that takes a switch over and ends the warden before
// its acknowledgement is there.
type endingLink struct {
	clk   *clocktest.Fake
	end   func()
	asked chan handed
}

// handed is the id of the switch message, and how many timers were armed when
// it was sent.
type handed struct {
	id    string
	armed int
}

func (l *endingLink) Send(m ipc.Message) error {
	if m.Type == ipc.TypeSwitch {
		armed := l.clk.Waiters()
		l.end()
		l.asked <- handed{m.ID, armed}
	}
	return nil
}

// The switch ends this warden: the keeper takes it over and ends the warden at
// once, and the one who asked still gets the answer.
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
	clk := clocktest.New(coretest.Start)
	k := &endingLink{clk: clk, end: end, asked: make(chan handed, 1)}
	w, err := core.New(core.Options{Layout: lay, Version: "1.0.0", Reader: store.Form, Host: "box", Clock: clk, KeeperLink: k,
		Log: logx.New(&logtest.Sink{}, clk, nil, "warden"), Socket: true, UID: os.Getuid()}, m)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	conn, err := api.Dial(t.Context(), lay.Socket())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ran := make(chan error, 1)
	go func() { ran <- w.Run(ctx) }()
	go func() {
		h := <-k.asked
		clk.BlockUntil(h.armed + 1) // the warden waits for its last answers
		w.KeeperMessage(ipc.Message{Type: ipc.TypeAck, ID: h.id, OK: true})
	}()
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
