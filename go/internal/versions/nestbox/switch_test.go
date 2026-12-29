package nestbox

import (
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/coretest"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// journalAt is the journal of a switch from 1.0.0 to 1.1.0 at stage.
func journalAt(kind, caller, stage string) *switchlog.Journal {
	j := &switchlog.Journal{ID: "sw-1", Caller: caller, Kind: kind, From: "1.0.0", To: "1.1.0", Driver: &switchlog.Driver{PID: 1}}
	j.Begin(stage, coretest.Start)
	return j
}

func TestInstallHandsItsSwitchToTheKeeperAndGetsTheKeepersAnswer(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	path := e.Layout.SwitchJournal()
	begin := func() (api.Response, []ipc.Message) {
		before := len(e.upgrades(ipc.TypeSwitch))
		r := e.Call(coretest.Other(), false, opSwitchBegin, map[string]string{"journal": path})
		return r, e.upgrades(ipc.TypeSwitch)[before:]
	}
	r, sent := begin()
	if !r.OK || r.WaitingFor != "" || len(sent) != 1 || sent[0].Journal != path {
		t.Fatalf("%+v, sent %+v", r, sent)
	}
	e.Keeper.Refusals = map[string]*ipc.Message{ipc.TypeSwitch: {Code: switchlog.CodeRunning, Error: "a switch is under way"}}
	if r, _ := begin(); r.OK || r.Error.Code != switchlog.CodeRunning || r.Error.Message != "a switch is under way" {
		t.Errorf("a refusal: %+v", r)
	}
	// A keeper of before the message existed.
	e.Keeper.Refusals[ipc.TypeSwitch] = &ipc.Message{Code: ipc.CodeUnknownMessage, Error: "unknown message type switch"}
	if r, _ := begin(); r.OK || r.Error.Code != api.CodeUnknownOp {
		t.Errorf("a keeper that does not know it: %+v", r)
	}
}

func TestASwitchWaitsForAJobThatMayNotBeCutShort(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	usage := func(on bool) func() { return func() { e.w.jobs.Set(jobs.UsageRead, on) } }
	for _, c := range []struct {
		job        string
		begin, end func()
	}{
		{"login_renewal", func() { e.job("login_renewal", true) }, func() { e.job("login_renewal", false) }},
		{"backup", func() { e.job("backup", true) }, func() { e.job("backup", false) }},
		{"usage_read", usage(true), usage(false)},
	} {
		c.begin()
		e.Settle()
		r := e.Call(coretest.Terminal(), true, opSwitchBegin, map[string]string{"journal": e.Layout.SwitchJournal()})
		var got map[string]any
		b, _ := json.Marshal(r)
		_ = json.Unmarshal(b, &got)
		if got["ok"] != true || got["waiting_for"] != c.job || got["data"] != nil {
			t.Errorf("%s: %s", c.job, b)
		}
		c.end()
		e.Settle()
	}
	if n := len(e.upgrades(ipc.TypeSwitch)); n != 0 {
		t.Errorf("the keeper was sent %d switches", n)
	}
	if r := e.Call(coretest.Terminal(), true, opSwitchBegin, map[string]string{"journal": "x"}); r.WaitingFor != "" {
		t.Errorf("after the jobs it still waits for %s", r.WaitingFor)
	}
}

func TestTheFirstServiceIsAnOrdinaryOneWithASessionAndNotTheOneThatAsked(t *testing.T) {
	t.Parallel()
	all := []candidate{{name: "entry", entry: true, session: true}, {name: "a"}, {name: "b", session: true}, {name: "c", session: true}}
	for name, c := range map[string]struct {
		from  []candidate
		asked string
		want  string
	}{
		"with a session":             {all, "", "b"},
		"not the one that asked":     {all, "b", "c"},
		"the entry last":             {all[:2], "", "a"},
		"the entry before the asker": {all[:2], "a", "entry"},
		"the only one, asking":       {all[:1], "entry", "entry"},
		"none":                       {nil, "", ""},
		"not one that is held":       {[]candidate{{name: "a", session: true, held: true}, {name: "entry", entry: true}}, "", "entry"},
		"every one held":             {[]candidate{{name: "a", held: true}, {name: "entry", entry: true, held: true}}, "", "a"},
	} {
		if got := pickFirst(c.from, c.asked); got != c.want {
			t.Errorf("%s: %q, want %q", name, got, c.want)
		}
	}
}

func TestWhatTheFirstServiceSaysOfTheNewVersion(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		in     firstLook
		done   bool
		ok     bool
		reason string
	}{
		"online":                         {firstLook{verdict: facts.Verdict{State: "online"}, network: true}, true, true, ""},
		"starting":                       {firstLook{verdict: facts.Verdict{State: "starting"}, network: true, running: true}, false, false, ""},
		"down, with time left":           {firstLook{verdict: facts.Verdict{State: "down", Reason: "exit 1"}, network: true}, false, false, ""},
		"down":                           {firstLook{verdict: facts.Verdict{State: "down", Reason: "exit 1"}, network: true, waited: true}, true, false, "exit 1"},
		"never registered":               {firstLook{verdict: facts.Verdict{State: "starting"}, network: true, running: true, waited: true}, true, false, "not_online_after_start"},
		"never started":                  {firstLook{network: true, waited: true}, true, false, "did_not_run"},
		"a person is needed":             {firstLook{verdict: facts.Verdict{State: "needs_action", Reason: "login_invalid"}, network: true}, true, true, "login_invalid"},
		"no usable Claude Code":          {firstLook{verdict: facts.Verdict{State: "needs_action", Reason: "claude_unavailable"}, network: true}, false, false, "claude_unavailable"},
		"no usable Claude Code for long": {firstLook{verdict: facts.Verdict{State: "needs_action", Reason: "claude_unavailable"}, network: true, waited: true}, true, false, "claude_unavailable"},
		"served already":                 {firstLook{verdict: facts.Verdict{State: "starting", Reason: "already_served"}, network: true}, true, true, "already_served"},
		"no network":                     {firstLook{verdict: facts.Verdict{State: "down", Reason: "unreachable"}}, true, true, "unreachable"},
		"online, probe failing":          {firstLook{verdict: facts.Verdict{State: "online"}}, true, true, ""},
	} {
		if done, ok, reason := c.in.judge(); done != c.done || ok != c.ok || reason != c.reason {
			t.Errorf("%s: %v %v %q", name, done, ok, reason)
		}
	}
}

func (e *env) running() (out []string) {
	for _, s := range e.Keeper.Services() {
		if s.State == ipc.StateRunning {
			out = append(out, s.Name)
		}
	}
	return out
}

// startOf is a host whose folders web and docs were online and whose new
// version starts, in a switch that converted.
func startOf(t *testing.T, caller string, were ...string) *env {
	t.Helper()
	j := journalAt(switchlog.KindConversion, caller, switchlog.StageStart)
	j.AskedBy = &switchlog.Asker{Type: switchlog.AskedBySession, Folder: "docs"}
	return newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"docs", "web"}, journal: j, were: were})
}

func (e *env) judged() []ipc.SwitchCanary {
	var out []ipc.SwitchCanary
	for _, m := range e.upgrades(ipc.TypeSwitchCanary) {
		out = append(out, *m.Canary)
	}
	return out
}

func TestOneServiceStartsFirstOnAnUpdatedVersionAndTheOthersOnceItIsOnline(t *testing.T) {
	t.Parallel()
	e := startOf(t, switchlog.CallerUpdate, "docs", "web")
	if got := e.running(); !slices.Equal(got, []string{"web"}) {
		t.Fatalf("running %v", got)
	}
	e.w.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "starting"}))
	e.Settle()
	if len(e.judged()) != 0 {
		t.Fatalf("judged before it is online: %+v", e.judged())
	}
	e.w.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "online"}))
	e.Settle()
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", OK: true}}) {
		t.Fatalf("told the keeper %+v", got)
	}
	if got := e.running(); !slices.Equal(got, []string{"entry", "web"}) {
		t.Errorf("running %v, and the folder that asked waits for the end", got)
	}
	e.Advance(2 * api.OnlineWait)
	if n := len(e.judged()); n != 1 {
		t.Errorf("told %d times", n)
	}
}

func TestAFirstServiceThatDoesNotComeOnlineFailsTheNewVersion(t *testing.T) {
	t.Parallel()
	e := startOf(t, switchlog.CallerUpdate, "web")
	e.Advance(api.OnlineWait / 2)
	e.Keeper.Exit("web", 1) // started again at once: the time goes on
	e.w.c.Publish(facts.SetOnline(ipc.Folder("web"), facts.Verdict{State: "down", Reason: "exit 1"}))
	e.Settle()
	if len(e.judged()) != 0 {
		t.Fatalf("judged too soon: %+v", e.judged())
	}
	e.Advance(api.OnlineWait/2 + 1)
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", Reason: "exit 1"}}) {
		t.Fatalf("told the keeper %+v", got)
	}
	if got := e.running(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("the others were started: %v", got)
	}
	// Where the new version stays all the same, it serves every folder.
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	j.End(switchlog.OutcomeFailed, switchlog.CodeStartFailed, "", e.Clock.Now())
	e.SwitchGoesTo(j)
	if got := e.running(); len(got) != 3 {
		t.Errorf("after the end only %v run", got)
	}
}

func TestTheTimeOfTheFirstServiceCountsFromWhenItRuns(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"web"}, journal: j, were: []string{"web"}, held: []string{"web"}})
	e.Advance(api.OnlineWait - time.Minute)
	if got := e.running(); len(got) != 0 {
		t.Fatalf("running %v", got)
	}
	e.w.c.Services().Release(ipc.Folder("web"), "test")
	e.Settle()
	e.Advance(api.OnlineWait - time.Second)
	if len(e.judged()) != 0 {
		t.Fatalf("judged by the time it was not running: %+v", e.judged())
	}
	e.Advance(time.Second)
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", Reason: reasonNotOnline}}) {
		t.Errorf("told the keeper %+v", got)
	}
}

// What the host says of each folder decides which one starts first.
func TestTheFirstServiceIsOneThatCanStart(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"gone", "held", "off"}, journal: j,
		were: []string{"entry", "gone", "held", "off"}, held: []string{"held"}, off: []string{"off"}, gone: []string{"gone"}})
	if got := e.running(); !slices.Equal(got, []string{"entry"}) {
		t.Fatalf("running %v", got)
	}
}

func TestTheEntryIsNotTheFirstWhereAFolderCanBe(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"web"}, journal: j, were: []string{"entry", "web"}})
	if got := e.running(); !slices.Equal(got, []string{"web"}) {
		t.Errorf("running %v", got)
	}
}

func TestAFirstServiceThatIsTurnedOffIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	// Its launch spec cannot be built yet, so the keeper has nothing to say of it.
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"docs", "web"}, journal: j, were: []string{"web"}, missing: "web"})
	e.SetEnabled("web", false)
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{OK: true}}) {
		t.Errorf("told the keeper %+v", got)
	}
	if got := e.running(); !slices.Equal(got, []string{"docs", "entry"}) {
		t.Errorf("running %v", got)
	}
}

func TestANetworkThatIsLostEndsTheWaitForTheFirstService(t *testing.T) {
	t.Parallel()
	e := startOf(t, switchlog.CallerUpdate, "web")
	e.w.c.Publish(facts.SetNetwork(false))
	e.Settle()
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{Folder: "web", OK: true, Reason: "unreachable"}}) {
		t.Errorf("told the keeper %+v", got)
	}
}

// The new keeper is on the new version already, and the services come by it:
// the ways of an update without a journal have no part in it.
func TestDuringASwitchNoServiceIsRestartedForTheUpdate(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageKeeper)
	e := newEnv(t, setup{version: "1.0.0", plugin: "0.9.0", update: "restart = \"now\"\n"})
	before := len(e.w.restarts)
	e.w.plugin = "1.0.0"
	e.SwitchGoesTo(j)
	e.w.c.Services().InvalidateSpecs()
	e.Settle()
	if n := len(e.w.restarts) - before; n != 0 || len(e.m.ordered) != 0 {
		t.Fatalf("%d restarts during the switch, ordered %v", n, e.m.ordered)
	}
	j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", coretest.Start)
	e.SwitchGoesTo(j)
	if n := len(e.w.restarts) - before; n == 0 {
		t.Error("no restart after it")
	}
}

func TestWithNoServiceOnlineBeforeThereIsNoneToWaitFor(t *testing.T) {
	t.Parallel()
	e := startOf(t, switchlog.CallerAutomatic)
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{OK: true}}) {
		t.Errorf("told the keeper %+v", got)
	}
	if got := e.running(); len(got) != 3 {
		t.Errorf("running %v", got)
	}
}

func TestAnInstallStartsEveryServiceAtOnceAndJudgesNone(t *testing.T) {
	t.Parallel()
	e := startOf(t, switchlog.CallerInstall, "web")
	if got := e.running(); len(got) != 3 || len(e.judged()) != 0 {
		t.Errorf("running %v, told the keeper %+v", got, e.judged())
	}
}

func (e *env) rolledBackEvents() (out []map[string]string) {
	for _, ev := range e.EventsOf("nestbox_rolled_back") {
		out = append(out, ev.Fields)
	}
	return out
}

func TestASwitchThatFailedIsToldOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		caller, stage, outcome, code string
		told, bad                    bool
	}{
		"the start failed":        {switchlog.CallerUpdate, switchlog.StageStart, switchlog.OutcomeReturned, switchlog.CodeStartFailed, true, true},
		"cut off":                 {switchlog.CallerUpdate, switchlog.StageConvert, switchlog.OutcomeReturned, switchlog.CodeCutOff, true, false},
		"a full disk":             {switchlog.CallerUpdate, switchlog.StageConvert, switchlog.OutcomeReturned, switchlog.CodeNoSpace, true, false},
		"a journal not written":   {switchlog.CallerAutomatic, switchlog.StageStart, switchlog.OutcomeReturned, switchlog.CodeNotRecorded, true, false},
		"refused by the keeper":   {switchlog.CallerUpdate, switchlog.StageBackup, switchlog.OutcomeFailed, switchlog.CodeFileRefused, true, false},
		"an install that failed":  {switchlog.CallerInstall, switchlog.StageConvert, switchlog.OutcomeReturned, switchlog.CodeConvertFailed, true, false},
		"an install that stayed":  {switchlog.CallerInstall, switchlog.StageStart, switchlog.OutcomeFailed, switchlog.CodeStartFailed, false, false},
		"ended by the user":       {switchlog.CallerUpdate, switchlog.StageCheck, switchlog.OutcomeFailed, switchlog.CodeCancelled, false, false},
		"it succeeded, no matter": {switchlog.CallerUpdate, switchlog.StageDone, switchlog.OutcomeDone, "", false, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			j := journalAt(switchlog.KindConversion, c.caller, c.stage)
			j.End(c.outcome, c.code, "why", coretest.Start)
			e := newEnv(t, setup{version: "1.0.0", journal: j})
			var want []map[string]string
			if c.told {
				want = []map[string]string{{"version": "1.1.0", "stage": c.stage, "code": c.code, "detail": "why"}}
				if c.outcome == switchlog.OutcomeFailed { // refused before anything stopped
					want[0]["from"], want[0]["detail"] = "1.0.0", c.stage+": why"
				}
			}
			check := func(when string) {
				t.Helper()
				got := e.rolledBackEvents()
				if len(got) != len(want) || len(want) > 0 && !mapsEqual(got[0], want[0]) {
					t.Errorf("%s: events %v, want %v", when, got, want)
				}
			}
			check("at the start")
			if v := e.m.vers["1.1.0"]; (v != nil && v.State == items.Bad) != c.bad {
				t.Errorf("record %+v, want bad %v", v, c.bad)
			}
			e.Keeper.TellSwitch(j) // the keeper says it once more
			e.Settle()
			check("told again")
		})
	}
}

func mapsEqual(a, b map[string]string) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// Once told, a failure is not told again by a warden that starts later, nor is
// the version listed bad again when the user had it tried once more.
func TestAWardenThatStartsLaterDoesNotTellAFailureAgain(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", coretest.Start)
	e := newEnv(t, setup{version: "1.0.0", journal: j})
	e.m.setVersion("1.1.0", items.Verified, "", "aa")
	e.Restart()
	if n := len(e.rolledBackEvents()); n != 1 || e.m.vers["1.1.0"].State != items.Verified {
		t.Errorf("%d events, %+v", n, e.m.vers["1.1.0"])
	}
	j.ID = "sw-2"
	e.SwitchGoesTo(j)
	if n := len(e.rolledBackEvents()); n != 2 {
		t.Errorf("another failure: %d events", n)
	}
}

func TestTheOptionsOfAnUpdateEndWithTheSwitchThatReturned(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0"})
	e.m.giveOpts("1.1.0", coredecl.UpdateArgs{Now: true}, nil)
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", coretest.Start)
	e.SwitchGoesTo(j)
	if o := e.m.optsFor("1.1.0"); o.Now {
		t.Errorf("options %+v", o)
	}
}

func TestAfterASwitchTheVersionBeforeIsThePreviousOne(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageDone)
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e := newEnv(t, setup{version: "1.1.0", journal: j})
	if e.m.st.PreviousBin != "1.0.0" {
		t.Errorf("previous %q", e.m.st.PreviousBin)
	}
}

// How a switch ended is kept with who asked for it, also where there is nothing to
// tell, and stays when its journal is gone.
func TestTheLastSwitchIsKeptHoweverItEnded(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		caller, outcome, code string
		told                  int
	}{
		"done":              {switchlog.CallerUpdate, switchlog.OutcomeDone, "", 0},
		"returned":          {switchlog.CallerUpdate, switchlog.OutcomeReturned, switchlog.CodeStartFailed, 1},
		"cancelled":         {switchlog.CallerUpdate, switchlog.OutcomeFailed, switchlog.CodeCancelled, 0},
		"a refused install": {switchlog.CallerInstall, switchlog.OutcomeFailed, switchlog.CodeNoSpace, 0},
	} {
		j := journalAt(switchlog.KindConversion, c.caller, switchlog.StageStart)
		j.AskedBy = &switchlog.Asker{Type: switchlog.AskedByTerminal}
		j.End(c.outcome, c.code, "", coretest.Start)
		e := newEnv(t, setup{version: "1.0.0", journal: j})
		if err := os.Remove(e.Layout.SwitchJournal()); err != nil {
			t.Fatal(err)
		}
		e.Restart()
		l := e.m.st.LastSwitch
		if l == nil || l.ID != j.ID || l.From != j.From || l.To != j.To || l.Outcome != c.outcome || l.Code != c.code || !l.At.Equal(coretest.Start) || l.By == nil || l.By.Type != switchlog.AskedByTerminal {
			t.Errorf("%s: the last switch is %+v", name, l)
		}
		if n := len(e.rolledBackEvents()); n != c.told {
			t.Errorf("%s: told %d times", name, n)
		}
	}
}

// The version that runs is the one in use, the one before a verified one again,
// and one that failed here stays set aside though it runs.
func TestTheRunningVersionIsTheOneInUse(t *testing.T) {
	t.Parallel()
	states := func(e *env) string {
		e.T.Helper()
		var out []string
		for _, v := range []string{"1.0.0", "1.1.0"} {
			if err := e.w.c.Tx(func(tx *store.Tx) error {
				var s string
				err := tx.QueryRow(`SELECT state FROM versions_items WHERE kind = 'nestbox' AND version = ?`, v).Scan(&s)
				out = append(out, s)
				return err
			}); err != nil {
				e.T.Fatal(err)
			}
		}
		return strings.Join(out, " ")
	}
	for before, want := range map[string]string{items.Verified: "verified in_use", items.Available: "verified in_use", items.Bad: "verified bad"} {
		e := newEnv(t, setup{version: "1.1.0", update: "nestbox = \"off\"\n"})
		e.m.st.WardenVersion = "1.0.0"
		e.m.st.Waiting = "1.1.0" // else a row of one that is only found would go
		e.m.saveState()
		e.m.setVersion("1.0.0", items.InUse, "", "aa")
		e.m.setVersion("1.1.0", before, "", "bb")
		e.Restart()
		if got := states(e); got != want {
			t.Errorf("with 1.1.0 %s before it ran: %s, want %s", before, got, want)
		}
	}
}

func TestTheSweepLeavesTheVersionsThatASwitchNames(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageCheck)
	j.From, j.ByWay, j.To = "0.7.0", []string{"0.8.0"}, "0.9.0"
	e := newEnv(t, setup{version: "1.1.0", journal: j})
	dirs := []string{"0.6.0", "0.7.0", "0.8.0", "0.9.0"}
	for _, v := range dirs {
		if err := os.MkdirAll(e.Layout.NestboxDir(v), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	left := func(gone string) (out []string) {
		e.sweep(gone)
		for _, v := range dirs {
			if _, err := os.Stat(e.Layout.NestboxDir(v)); err == nil {
				out = append(out, v)
			}
		}
		return out
	}
	if got := left("0.6.0"); !slices.Equal(got, dirs[1:]) {
		t.Fatalf("left %v", got)
	}
	// A journal that cannot be read may name any of them.
	if err := os.WriteFile(e.Layout.SwitchJournal(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := left(""); !slices.Equal(got, dirs[1:]) {
		t.Fatalf("with a damaged journal %v are left", got)
	}
	j.End(switchlog.OutcomeFailed, switchlog.CodeCancelled, "", coretest.Start)
	coretest.PlantJournal(t, e.Layout, j)
	if got := left("0.7.0"); len(got) != 0 {
		t.Errorf("after the switch %v are left", got)
	}
}

func TestTheUpdateListSaysTheStageOfASwitch(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.0.0", journal: journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageKeeper)})
	if got := e.switchText(); got != "switching to 1.1.0: keeper" {
		t.Errorf("%q", got)
	}
	if u := e.nestboxUpdate(); u["switching_to"] != "1.1.0" || u["switching_done_at"] != "" {
		t.Errorf("%+v", u)
	}
}

func TestNoOtherUpdateBeginsDuringASwitch(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageStart)
	e := newEnv(t, setup{version: "1.1.0", journal: j, before: func(s *fakerelease.NestboxSite) { s.Publish("1.2.0", script("1.2.0")) }})
	if v := e.m.vers["1.2.0"]; v == nil || v.State != items.Verified {
		t.Fatalf("1.2.0 was not placed: %+v", v)
	}
	e.wantUpgrades("during the switch", 0)
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(j)
	e.health("1.1.0", "1.1.0")
	e.wantUpgrades("after it", 1)
}
