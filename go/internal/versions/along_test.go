package versions

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// A new nestbox and a new Claude Code in one update, with both parts as they are and the
// keeper's side of the switch played by the test.

const (
	wasN, nowN = "1.0.0", "1.1.0"
	wasC, nowC = "2.1.350", "2.1.351"
)

// pair is a host whose services come online unless works says that the two versions do not.
type pair struct {
	*coretest.Harness
	c       core.Core
	works   func(folder, nestbox, claude string) bool
	busy    map[string]bool
	offline bool                // no service was online when the update began
	starts  map[string][]string // of each folder, the versions of each run
	runs    map[string]facts.Run
	site    *fakerelease.ClaudeSite
	own     *fakerelease.NestboxSite
}

func (*pair) Name() string       { return "pair" }
func (*pair) Declare(*decl.Decl) {}
func (p *pair) Start(c core.Core) error {
	p.c = c
	folders := c.Facts().Folders()
	c.Contribute(core.SpecPart(func(_ string, d *core.SpecDraft) {
		d.Env = append(d.Env, "CLAUDE_CODE_PLUGIN_DIRS="+c.Layout().NestboxPlugin(c.Version()))
	}))
	c.Contribute(core.OnlineReader(func() []string {
		if p.offline {
			return nil
		}
		return folders
	}))
	for _, f := range folders {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), p.busy[f]))
	}
	c.On(core.OnService(facts.FactService, decl.JudgedOnline, core.Judge, func(ch facts.Change) {
		s, ok := ch.New.(ipc.ServiceProc)
		if !ok {
			return
		}
		name := ch.Service.Name
		n, v := p.on(name)
		if r := facts.RunOf(s); s.State == ipc.StateRunning && r != p.runs[name] {
			p.runs[name] = r
			p.starts[name] = append(p.starts[name], n+" "+v)
		}
		verdict := facts.Verdict{State: "online", Run: p.runs[name]}
		if s.State != ipc.StateRunning || !p.works(name, n, v) {
			verdict.State, verdict.Reason = "down", "not_online_after_start"
		}
		c.Publish(facts.SetOnline(ch.Service, verdict))
	}))
	return nil
}

// on is the nestbox and the Claude Code that the keeper's spec for the folder names.
func (p *pair) on(folder string) (n, v string) {
	sp, _ := p.c.Facts().Spec(ipc.Folder(folder))
	for _, kv := range sp.Env {
		if dir, ok := cut(kv, "CLAUDE_CODE_PLUGIN_DIRS="); ok {
			n = filepath.Base(filepath.Dir(dir))
		}
	}
	return n, p.Layout.ClaudeVersionOf(sp.Exe)
}

func cut(s, prefix string) (string, bool) {
	if len(s) < len(prefix) || s[:len(prefix)] != prefix {
		return s, false
	}
	return s[len(prefix):], true
}

// readsProgram has a fetched program of these tests, one line of the shell's that prints
// what it is, read and not started: that is no more than its version, and macOS looks at each
// program file that is new for seconds. placing's tests start one.
var readsProgram = nestbox.WithReadExe(func(_ context.Context, _ clock.Clock, exe string) (says placing.Says, err error) {
	b, err := os.ReadFile(exe)
	if err != nil {
		return says, err
	}
	printed := strings.Trim(strings.TrimPrefix(string(b), "#!/bin/sh\necho "), "'\n")
	if err := json.Unmarshal([]byte(printed), &says); err != nil {
		return says, fmt.Errorf("%w: %s: %w", placing.ErrOtherVersion, exe, err)
	}
	return says, nil
})

func newPair(t *testing.T, also ...core.Module) *pair {
	t.Helper()
	p := &pair{works: func(string, string, string) bool { return true }, busy: map[string]bool{}, starts: map[string][]string{}, runs: map[string]facts.Run{},
		site: fakerelease.NewClaude(t), own: fakerelease.NewNestbox(t)}
	m := New(Options{
		Nestbox: []nestbox.Option{nestbox.WithSite(p.own.URL, fakerelease.NestboxRepo, p.own.Pub, p.own.Client()), readsProgram},
		Claude: []claude.Option{claude.WithNeeds(func(*settings.Set) []claudecheck.Need { return claudecheck.Always() }),
			claude.WithDist(func(c core.Core) (download.Dist, error) {
				return download.New(p.site.Config(t, c.Layout(), "linux-x64", c.Clock(), c.Log()))
			}),
			claude.WithClaude(func(_ core.Core, exe string) (claudecli.Claude, error) {
				return coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe))), nil
			})}})
	p.Harness = coretest.New(t, coretest.Options{Version: wasN, Folders: []string{"a", "b", "c"}, Before: func(l layout.Layout) {
		p.Harness = &coretest.Harness{Layout: l}
		if err := os.MkdirAll(filepath.Dir(l.ClaudeExe(wasC)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(l.ClaudeExe(wasC), program(wasC), 0o755); err != nil {
			t.Fatal(err)
		}
	}}, append([]core.Module{&rowsBefore{}, p, m}, also...)...)
	p.Keeper.Hello()
	p.Settle()
	p.site.AddVersion(t, nowC, "linux-x64", program(nowC))
	p.site.SetChannel("latest", nowC)
	p.own.Publish(nowN, []byte("#!/bin/sh\necho '{\"version\":\""+nowN+"\",\"words\":[]}'\n"))
	return p
}

// rowsBefore has a Claude Code in use before the module starts.
type rowsBefore struct{}

func (*rowsBefore) Name() string { return "rowsbefore" }
func (*rowsBefore) Declare(d *decl.Decl) {
	d.Table("setup_steps")
	d.Migration(decl.Migration{Version: 1, SQL: `CREATE TABLE setup_steps (name TEXT PRIMARY KEY, value TEXT NOT NULL, at INTEGER NOT NULL)`})
}
func (*rowsBefore) Start(c core.Core) error {
	return c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow, `{"version":"`+wasC+`","sha256":"","channel":"latest"}`)
		return err
	})
}

func (p *pair) setBusy(folder string, busy bool) {
	p.busy[folder] = busy
	p.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), busy))
	p.Settle()
}

// asked has the update asked for, by a session of the folder or, with "", at a terminal.
func (p *pair) asked(folder string) {
	p.T.Helper()
	r := api.Response{}
	if folder == "" {
		r = p.Call(coretest.Terminal(), true, asked.OpUpdate, nil)
	} else {
		r = p.Tool(folder, "s-"+folder, asked.ToolUpdate, map[string]any{})
	}
	if !r.OK {
		p.T.Fatalf("%+v", r.Error)
	}
	p.Settle()
}

// given is the journal that the keeper was handed last.
func (p *pair) given() *switchlog.Journal {
	p.T.Helper()
	if len(p.Keeper.Given) == 0 {
		var at nestbox.Progress
		p.Decode(p.Call(coretest.Terminal(), true, nestbox.OpUpdateFollow, nestbox.FollowArgs{After: -1}), &at)
		p.T.Fatalf("the keeper was handed nothing: %+v", at)
	}
	return p.Keeper.Given[len(p.Keeper.Given)-1].Clone()
}

// stage has the keeper go on to a stage, with a new warden of the version in the ones that
// begin with one.
func (p *pair) stage(j *switchlog.Journal, stage string) {
	p.T.Helper()
	j.Driver = &switchlog.Driver{PID: 1}
	j.Begin(stage, p.Clock.Now())
	coretest.PlantJournal(p.T, p.Layout, j)
	switch stage {
	case switchlog.StageServices:
		p.RestartAs(j.To)
		p.Keeper.Hello()
	case switchlog.StageStart:
		p.W.Close()
		p.Keeper.StartAgain()
		p.RestartAs(j.To)
	}
	p.Keeper.TellSwitch(j)
	p.Settle()
	p.Advance(2 * time.Second)
}

// canary is what the warden said of the first service last, which the keeper writes down.
func (p *pair) canary(j *switchlog.Journal) *ipc.SwitchCanary {
	p.T.Helper()
	m, ok := p.Keeper.Last(ipc.TypeSwitchCanary)
	if !ok {
		return nil
	}
	j.Canary = &switchlog.Canary{Folder: m.Canary.Folder, OK: m.Canary.OK, ClaudeOK: m.Canary.ClaudeOK, Reason: m.Canary.Reason}
	return m.Canary
}

func (p *pair) writes(j *switchlog.Journal) {
	coretest.PlantJournal(p.T, p.Layout, j)
	p.Keeper.TellSwitch(j)
	p.Settle()
}

func (p *pair) ends(j *switchlog.Journal, outcome, code string) {
	j.End(outcome, code, "", p.Clock.Now())
	p.writes(j)
}

func (p *pair) wantRuns(when string, want map[string][]string) {
	p.T.Helper()
	for f, runs := range want {
		if got := p.starts[f]; !slices.Equal(got, runs) {
			p.T.Errorf("%s: %s ran %q, want %q", when, f, got, runs)
		}
	}
}

func ok(b *bool) string {
	switch {
	case b == nil:
		return "nothing"
	case *b:
		return "works"
	}
	return "fails"
}

const (
	before = wasN + " " + wasC
	both   = nowN + " " + nowC
	ownNew = nowN + " " + wasC
)

// Asked for in a session of a: the update waits for both versions, one folder tries both,
// then every service starts once on both, that of the session after the end.
func TestAnUpdateAskedForTakesBothVersionsWithOneRestart(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.asked("a")
	j := p.given()
	if j.Kind != switchlog.KindRolling || j.Claude == nil || j.Claude.From != wasC || j.Claude.To != nowC || len(p.starts["b"]) != 1 {
		t.Fatalf("handed over %+v, b ran %q", j, p.starts["b"])
	}
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	p.wantRuns("in services", map[string][]string{"a": {before}, "b": {before, both}, "c": {before}, "entry": {before}})
	if c := p.canary(j); c != nil {
		t.Fatalf("judged before a session's hook: %+v", c)
	}
	p.Signal("b", "c1", decl.HookSessionStart, nil)
	p.Settle()
	if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "works" || c.Folder != "b" {
		t.Fatalf("told the keeper %+v", c)
	}
	p.writes(j)
	if len(p.Keeper.Sent(ipc.TypeSwitchProceed)) != 1 {
		t.Fatal("not gone on")
	}
	p.stage(j, switchlog.StageStart)
	p.wantRuns("in start", map[string][]string{"a": {before}, "b": {before, both, both}, "c": {before, both}, "entry": {before, both}})
	p.ends(j, switchlog.OutcomeDone, "")
	p.Advance(time.Minute)
	p.wantRuns("at the end", map[string][]string{"a": {before, both}, "b": {before, both, both}, "c": {before, both}, "entry": {before, both}})
	if v := p.c.Facts().ClaudeInUse(); v != nowC {
		t.Errorf("%s in use", v)
	}
	p.Advance(48 * time.Hour)
	p.wantRuns("days after", map[string][]string{"a": {before, both}, "b": {before, both, both}, "c": {before, both}, "entry": {before, both}})
}

// toServices has the update asked for at a terminal and brought to the stage in which one
// folder tries it.
func (p *pair) toServices() *switchlog.Journal {
	p.T.Helper()
	p.asked("")
	j := p.given()
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	return j
}

func (p *pair) state(v string) (s string) {
	_ = p.c.Tx(func(tx *store.Tx) error {
		return tx.QueryRow(`SELECT state FROM versions_items WHERE kind = 'claude' AND version = ?`, v).Scan(&s)
	})
	return s
}

// What comes of a first service that is not online with both: once more with the Claude
// Code before, which tells whose fault it is.
func TestTheFirstServiceIsTriedOnceMoreWithTheClaudeCodeBefore(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		works  func(folder, n, v string) bool
		passes bool
		claude string
		state  string
	}{
		"the Claude Code fails": {func(_, _, v string) bool { return v == wasC }, true, "fails", "bad"},
		"nestbox fails":         {func(_, n, _ string) bool { return n == wasN }, false, "nothing", "verified"},
	} {
		for _, restarts := range []bool{false, true} {
			p := newPair(t)
			p.works = c.works
			j := p.toServices()
			if restarts { // the warden, while the first service is judged
				p.Restart()
				p.Keeper.Hello()
				p.Settle()
			}
			p.Advance(api.OnlineWait + 5*time.Second)
			p.wantRuns(name+": the second try", map[string][]string{"a": {before, both, ownNew}, "b": {before}})
			p.Advance(api.OnlineWait + 5*time.Second)
			got := p.canary(j)
			if got == nil || got.OK != c.passes || ok(got.ClaudeOK) != c.claude || p.state(nowC) != c.state {
				t.Fatalf("%s: told the keeper %+v, the version is %s", name, got, p.state(nowC))
			}
			if n := len(p.EventsOf("version_rolled_back")); (n == 1) != (c.state == "bad") {
				t.Errorf("%s: told %d times", name, n)
			}
			if !c.passes {
				continue
			}
			p.writes(j)
			p.stage(j, switchlog.StageStart)
			p.ends(j, switchlog.OutcomeDone, "")
			p.Advance(time.Hour)
			p.wantRuns(name+": at the end", map[string][]string{"a": {before, both, ownNew, ownNew}, "b": {before, ownNew}, "c": {before, ownNew}, "entry": {before, ownNew}})
		}
	}
}

// The new nestbox goes back: every service is on both versions before, and the new Claude
// Code is tried by itself then.
func TestAnUpdateThatGoesBackTakesTheClaudeCodeBackToo(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageServices, switchlog.StageStart} {
		p := newPair(t)
		j := p.toServices()
		p.Signal("a", "c1", decl.HookSessionStart, nil)
		p.Settle()
		p.canary(j)
		p.writes(j)
		if stage == switchlog.StageStart {
			p.stage(j, stage)
			p.wantRuns("in start", map[string][]string{"b": {before, both}})
			p.Keeper.StartAgain()
		}
		p.busy["b"] = true
		j.End(switchlog.OutcomeReturned, switchlog.CodeStartFailed, "", p.Clock.Now())
		coretest.PlantJournal(t, p.Layout, j)
		p.RestartAs(wasN)
		p.Keeper.Hello()
		p.Settle()
		for f, runs := range p.starts {
			// In `services` the version has passed, and goes on; in `start` it is tried anew.
			if n := len(runs); f != "a" && runs[n-1] != before && (stage == switchlog.StageStart || runs[n-1] != wasN+" "+nowC) {
				t.Errorf("%s: %s runs %q", stage, f, runs)
			}
		}
		p.Signal("a", "c2", decl.HookSessionStart, nil)
		p.Settle()
		p.Advance(10 * time.Minute)
		if v := p.c.Facts().ClaudeInUse(); v != nowC {
			t.Errorf("%s: afterwards %s in use, a ran %q", stage, v, p.starts["a"])
		}
		for _, runs := range p.starts {
			if n := len(runs); runs[n-1] != wasN+" "+nowC {
				t.Errorf("%s: at the end %q", stage, runs)
			}
		}
	}
}

// By itself: each folder is restarted once for both, when it is idle, one after another.
func TestAnUpdateByItselfRestartsEachFolderOnceForBoth(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	for _, f := range []string{"a", "b", "c", "entry"} {
		p.setBusy(f, true)
	}
	p.Advance(25 * time.Hour)
	j := p.given()
	if j.Caller != switchlog.CallerAutomatic {
		t.Fatalf("%+v", j)
	}
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle}
	p.writes(j)
	p.Advance(5 * time.Second)
	p.wantRuns("while all are at work", map[string][]string{"a": {before}, "b": {before}, "c": {before}, "entry": {before}})
	p.setBusy("c", false)
	p.setBusy("entry", false)
	p.Advance(5 * time.Second)
	p.wantRuns("the first one", map[string][]string{"c": {before, both}, "entry": {before}})
	p.Signal("c", "c1", decl.HookSessionStart, nil)
	p.Settle()
	if c := p.canary(j); c == nil || !c.OK || c.Folder != "c" {
		t.Errorf("told the keeper %+v; ran %q", c, p.starts)
	}
	p.writes(j)
	p.Advance(time.Minute)
	if n := len(p.Keeper.Sent(ipc.TypeSwitchProceed)); n != 0 {
		t.Errorf("gone on %d times while folders are at work", n)
	}
	for _, f := range []string{"a", "b"} {
		if len(p.starts[f]) > 2 || p.starts[f][len(p.starts[f])-1] == both {
			t.Errorf("%s was interrupted: %q", f, p.starts[f])
		}
		p.setBusy(f, false)
		p.Advance(time.Minute)
	}
	if n := len(p.Keeper.Sent(ipc.TypeSwitchProceed)); n != 1 {
		t.Errorf("gone on %d times once all are idle", n)
	}
	for f, runs := range p.starts {
		if runs[len(runs)-1] != both || slices.Contains(runs, ownNew) || slices.Contains(runs, wasN+" "+nowC) {
			t.Errorf("%s ran %q", f, runs)
		}
	}
}

// Without a new nestbox the new Claude Code is taken by itself, with its record.
func TestWithoutANewNestboxTheClaudeCodeIsTakenAlone(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.own.Withdraw(nowN)
	p.asked("")
	p.Signal("a", "c1", decl.HookSessionStart, nil)
	p.Settle()
	j, err := switchlog.Read(p.Layout.SwitchJournal())
	if err != nil || j == nil || j.Kind != switchlog.KindClaude || j.Result == nil || p.c.Facts().ClaudeInUse() != nowC {
		t.Fatalf("%+v, %v; %q", j, err, p.starts)
	}
}

// What says nothing against either version ends the trial of both: the update goes on, and
// the Claude Code is tried by itself after it.
func TestAFirstServiceThatIsHeldLeavesTheClaudeCodeForAfterTheUpdate(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.works = func(_, n, v string) bool { return n+" "+v != both }
	j := p.toServices()
	p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "needs_action", Reason: "login_invalid", Run: p.runs["a"]}))
	p.Settle()
	if c := p.canary(j); c == nil || !c.OK || c.ClaudeOK != nil || c.Reason != "login_invalid" || p.state(nowC) != "verified" {
		t.Fatalf("told the keeper %+v, the version is %s", c, p.state(nowC))
	}
	p.works = func(string, string, string) bool { return true }
	p.writes(j)
	p.stage(j, switchlog.StageStart)
	p.wantRuns("in start", map[string][]string{"b": {before, ownNew}})
	p.ends(j, switchlog.OutcomeDone, "")
	p.Signal("a", "c1", decl.HookSessionStart, nil)
	p.Settle()
	p.Advance(10 * time.Minute)
	if v := p.c.Facts().ClaudeInUse(); v != nowC {
		t.Errorf("%s in use, ran %q", v, p.starts)
	}
}

// A new Claude Code that cannot be had does not hold the update up.
func TestAnUpdateGoesOnWithoutAClaudeCodeThatCannotBeFetched(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.site.SetChannel("latest", "2.1.399") // of which nothing is there
	p.asked("")
	if j := p.given(); j.Claude != nil || j.To != nowN {
		t.Errorf("%+v", j)
	}
}

// A new nestbox that comes while one folder still waits for the new Claude Code restarts
// that folder once for both, the others for itself.
func TestARolloutThatWaitsGoesOnWithTheNewNestbox(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.own.Withdraw(nowN)
	p.setBusy("b", true)
	p.Advance(25 * time.Hour)
	p.Signal("a", "c1", decl.HookSessionStart, nil)
	p.Settle()
	first := wasN + " " + nowC
	p.wantRuns("the Claude Code alone", map[string][]string{"a": {before, first}, "b": {before}, "c": {before, first}})
	p.own.Publish(nowN, []byte("#!/bin/sh\necho '{\"version\":\""+nowN+"\",\"words\":[]}'\n"))
	p.Advance(25 * time.Hour)
	j := p.given()
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	p.wantRuns("one first", map[string][]string{"a": {before, first, both}, "b": {before}, "c": {before, first}})
	if c := p.canary(j); c == nil || !c.OK || c.Folder != "a" {
		t.Fatalf("told the keeper %+v", c)
	}
	p.writes(j)
	p.Advance(5 * time.Minute)
	p.wantRuns("in services", map[string][]string{"a": {before, first, both}, "b": {before}, "c": {before, first, both}})
	p.setBusy("b", false)
	p.Advance(5 * time.Minute)
	p.wantRuns("once idle", map[string][]string{"a": {before, first, both}, "b": {before, both}, "c": {before, first, both}})
	if n := len(p.Keeper.Sent(ipc.TypeSwitchProceed)); n != 1 {
		t.Errorf("gone on %d times", n)
	}
}

// By itself too, a first service that is not online is started once more with the Claude
// Code before; the others then come over for the new nestbox alone.
func TestByItselfTheUpdateGoesOnWithoutAClaudeCodeThatFails(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.works = func(_, _, v string) bool { return v == wasC }
	for _, f := range []string{"a", "b", "c", "entry"} {
		p.setBusy(f, true)
	}
	p.Advance(25 * time.Hour)
	j := p.given()
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	p.setBusy("b", false)
	p.Advance(3 * api.OnlineWait)
	if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "fails" || c.Folder != "b" || p.state(nowC) != "bad" {
		t.Fatalf("told the keeper %+v, the version is %s, ran %q", c, p.state(nowC), p.starts)
	}
	p.writes(j)
	for _, f := range []string{"a", "c", "entry"} {
		p.setBusy(f, false)
	}
	p.Advance(time.Minute)
	p.wantRuns("at the end", map[string][]string{"a": {before, ownNew}, "b": {before, both, ownNew}, "c": {before, ownNew}, "entry": {before, ownNew}})
}

// converts has the site's new nestbox be one that every host converts its data to.
func (p *pair) converts() {
	p.own.Withdraw(nowN)
	p.own.PublishInfo(releases.Info{Version: nowN, MinimumCompatible: nowN, ConvertsFrom: wasN, Reads: map[string]int{"database": 1}},
		[]byte("#!/bin/sh\necho '{\"version\":\""+nowN+"\",\"words\":[]}'\n"))
}

// With a conversion there is no stage before `start` in which one service could try both:
// one starts first there, and once it is online the others start on both too. Its sessions'
// hooks are judged after the end.
func TestAnUpdateThatConvertsTakesBothVersionsWithOneRestart(t *testing.T) {
	t.Parallel()
	for _, hooks := range []bool{true, false} {
		p := newPair(t)
		p.converts()
		p.asked("a")
		j := p.given()
		if j.Kind != switchlog.KindConversion || j.Claude == nil || j.Claude.To != nowC {
			t.Fatalf("handed over %+v", j)
		}
		p.wantRuns("before", map[string][]string{"a": {before}, "b": {before}, "c": {before}})
		works := p.works
		p.works = func(string, string, string) bool { return false }
		p.stage(j, switchlog.StageStart)
		p.wantRuns("the first one", map[string][]string{"a": {before}, "b": {before, both}, "c": {before}, "entry": {before}})
		p.works = works
		p.c.Publish(facts.SetOnline(ipc.Folder("b"), facts.Verdict{State: "online", Run: p.runs["b"]}))
		p.Settle()
		if c := p.canary(j); c == nil || !c.OK || c.Folder != "b" {
			t.Fatalf("told the keeper %+v", c)
		}
		p.wantRuns("the others", map[string][]string{"a": {before}, "c": {before, both}, "entry": {before, both}})
		p.Restart() // the next warden knows that every service was started on the version
		p.Keeper.Hello()
		p.Settle()
		p.ends(j, switchlog.OutcomeDone, "")
		p.wantRuns("the one that asked", map[string][]string{"a": {before, both}})
		if p.c.Facts().ClaudeInUse() == nowC {
			t.Error("in use before a session has shown its hooks")
		}
		if hooks {
			p.Signal("b", "c1", decl.HookSessionStart, nil)
			p.Settle()
			p.Advance(time.Minute)
			if v := p.c.Facts().ClaudeInUse(); v != nowC {
				t.Errorf("%s in use", v)
			}
			p.wantRuns("at the end", map[string][]string{"a": {before, both}, "b": {before, both}, "c": {before, both}, "entry": {before, both}})
			continue
		}
		p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "b", Running: []string{"s"}, Unsignalled: []string{"s"}})
		p.Settle()
		p.Advance(time.Minute)
		if s := p.state(nowC); s != "held" {
			t.Errorf("without a hook the version is %s", s)
		}
		p.wantRuns("back on the Claude Code before", map[string][]string{"a": {before, both, ownNew}, "b": {before, both, ownNew}, "c": {before, both, ownNew}, "entry": {before, both, ownNew}})
	}
}

// In `start` too the first service is started once more with the Claude Code before, also
// where the warden is replaced meanwhile.
func TestAnUpdateThatConvertsGoesOnWithoutAClaudeCodeThatFails(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		works    func(folder, n, v string) bool
		passes   bool
		state    string
		restarts bool
	}{
		"the Claude Code fails":                 {func(_, _, v string) bool { return v == wasC }, true, "bad", false},
		"the Claude Code fails, warden anew":    {func(_, _, v string) bool { return v == wasC }, true, "bad", true},
		"nestbox fails, and the update returns": {func(_, n, _ string) bool { return n == wasN }, false, "verified", false},
	} {
		p := newPair(t)
		p.converts()
		p.asked("")
		p.works = c.works
		j := p.given()
		p.stage(j, switchlog.StageStart)
		if c.restarts {
			p.Restart()
			p.Keeper.Hello()
			p.Settle()
		}
		p.Advance(2*api.OnlineWait + 10*time.Second)
		if got := p.canary(j); got == nil || got.OK != c.passes || p.state(nowC) != c.state {
			t.Fatalf("%s: told the keeper %+v, the version is %s, ran %q", name, got, p.state(nowC), p.starts)
		}
		p.wantRuns(name, map[string][]string{"a": {before, both, ownNew}})
		if c.passes {
			p.ends(j, switchlog.OutcomeDone, "")
			p.Advance(time.Hour)
			p.wantRuns(name, map[string][]string{"a": {before, both, ownNew}, "b": {before, ownNew}, "c": {before, ownNew}, "entry": {before, ownNew}})
		}
	}
}

var all = []string{"a", "b", "c", "entry"}

// byItself brings an update by itself to the stage in which the services come over, with
// every folder at work but those named.
func (p *pair) byItself(idle ...string) *switchlog.Journal {
	p.T.Helper()
	for _, f := range all {
		p.setBusy(f, true)
	}
	p.Advance(25 * time.Hour)
	j := p.given()
	if j.Caller != switchlog.CallerAutomatic || (j.Claude != nil) != (p.state(nowC) == "verified") {
		p.T.Fatalf("handed over %+v, the version is %q", j, p.state(nowC))
	}
	p.stage(j, switchlog.StageWarden)
	p.stage(j, switchlog.StageServices)
	j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle}
	p.writes(j)
	for _, f := range idle {
		p.setBusy(f, false)
	}
	return j
}

// judged has the first service's sessions show their hooks, and the keeper write down what
// it is told.
func (p *pair) judged(j *switchlog.Journal, folder string) {
	p.T.Helper()
	p.Signal(folder, "s-"+folder, decl.HookSessionStart, nil)
	p.Settle()
	if c := p.canary(j); c == nil || c.Folder != folder || !c.OK || ok(c.ClaudeOK) != "works" {
		p.T.Fatalf("told the keeper %+v; ran %q", c, p.starts)
	}
	p.writes(j)
}

// slowRead is an input of the launch specs that is read again before a start, once it is a
// minute old, and that takes a second.
type slowRead struct{ at time.Time }

func (*slowRead) Name() string       { return "slowread" }
func (*slowRead) Declare(*decl.Decl) {}
func (r *slowRead) Start(c core.Core) error {
	r.at = c.Now()
	c.Contribute(core.StartInput(func(done func()) bool {
		if c.Now().Sub(r.at) < time.Minute {
			return false
		}
		c.At(c.Now().Add(time.Second), core.Observe, "slowread", func() { r.at = c.Now(); done() })
		return true
	}))
	return nil
}

// A new Claude Code found while the services come over is tried at once in a folder that has
// come over already; whatever else happens meanwhile, it is not judged before it has run. The
// keeper was told of the first service before that, which ran the new nestbox alone.
func TestAClaudeCodeFoundWhileTheServicesComeOverIsReallyTried(t *testing.T) {
	t.Parallel()
	p := newPair(t, &slowRead{})
	p.site.SetChannel("latest", wasC)
	j := p.byItself("a")
	p.Advance(5 * time.Minute)
	p.wantRuns("nestbox alone", map[string][]string{"a": {before, ownNew}, "b": {before}})
	p.site.SetChannel("latest", nowC)
	for p.state(nowC) == "" {
		p.Advance(time.Minute)
	}
	p.Advance(3 * time.Second)
	p.wantRuns("as soon as it is there", map[string][]string{"a": {before, ownNew, both}})
	p.setBusy("c", false)
	p.setBusy("c", true)
	p.Advance(time.Hour)
	if got := p.starts["a"]; !slices.Equal(got, []string{before, ownNew, both}) || p.state(nowC) == "bad" {
		t.Fatalf("a ran %q, the version is %s", got, p.state(nowC))
	}
	if c := p.canary(j); c == nil || !c.OK || c.Folder != "a" || c.ClaudeOK != nil {
		t.Errorf("told the keeper %+v", c)
	}
}

// The restart of the second try waits for what the start needs; what happens in another
// folder in that moment does not drop it.
func TestTheSecondTryIsNotDroppedWhileItWaits(t *testing.T) {
	t.Parallel()
	for _, asked := range []bool{true, false} {
		p := newPair(t, &slowRead{})
		p.works = func(_, _, v string) bool { return v == wasC }
		var j *switchlog.Journal
		if asked {
			j = p.toServices()
		} else {
			j = p.byItself("a")
			p.Advance(3 * time.Second)
		}
		for i := 0; i < 4000 && p.state(nowC) != "verified"; i++ {
			p.Advance(100 * time.Millisecond)
		}
		p.setBusy("c", !p.busy["c"])
		p.Advance(2 * api.OnlineWait)
		if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "fails" || p.state(nowC) != "bad" {
			t.Errorf("asked %v: told the keeper %+v, the version is %s, a ran %q", asked, c, p.state(nowC), p.starts["a"])
		}
	}
}

// The user asks for the update that waits for idle folders: the first service twice, every
// other one once with the keepers, that of the session last, before or after the first was
// judged.
func TestAnUpdateThatWaitsAndIsAskedForRestartsEachFolderOnce(t *testing.T) {
	t.Parallel()
	for _, judged := range []bool{false, true} {
		p := newPair(t)
		var j *switchlog.Journal
		first, asker := "b", "a"
		if judged {
			j = p.byItself("b")
			p.judged(j, "b")
			p.asked(asker)
		} else {
			j = p.byItself()
			p.asked(asker)
			p.judged(j, first)
		}
		p.Advance(time.Minute)
		p.wantRuns("before the keepers change", map[string][]string{"a": {before}, "b": {before, both}, "c": {before}, "entry": {before}})
		if n := len(p.Keeper.Sent(ipc.TypeSwitchProceed)); n != 1 {
			t.Fatalf("judged %v: gone on %d times", judged, n)
		}
		j.Caller, j.AskedBy = switchlog.CallerUpdate, &switchlog.Asker{Type: switchlog.AskedBySession, Folder: asker}
		p.stage(j, switchlog.StageStart)
		p.wantRuns("in start", map[string][]string{"a": {before}, "c": {before, both}})
		p.ends(j, switchlog.OutcomeDone, "")
		p.Advance(time.Minute)
		p.wantRuns("at the end", map[string][]string{"a": {before, both}, "b": {before, both, both}, "c": {before, both}, "entry": {before, both}})
	}
}

// The first service waits for a job. Its folder comes to be at work, or is held: another one
// is tried. The warden ends meanwhile: the next one has it restarted, and does not judge
// what runs there still.
func TestAFirstServiceThatWaitsIsNeitherJudgedNorWaitedForWithoutEnd(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(p *pair){
		"at work": func(p *pair) { p.setBusy("a", true) },
		"held":    func(p *pair) { p.c.Services().Hold(ipc.Folder("a"), "test") },
		"the warden ends": func(p *pair) {
			p.Restart()
			p.Keeper.Hello()
			p.Settle()
		},
	} {
		w := &coretest.Jobs{}
		p := newPair(t, w)
		j := p.byItself()
		w.Set("backup", true)
		p.setBusy("a", false)
		p.Advance(10 * time.Second)
		p.setBusy("b", false)
		change(p)
		p.Advance(2 * api.OnlineWait)
		if c := p.canary(j); c != nil {
			t.Errorf("%s: judged before it was restarted: %+v", name, c)
		}
		w.Set("backup", false)
		p.Settle()
		p.Advance(2 * api.OnlineWait)
		want := "b"
		if name == "the warden ends" {
			want = "a"
		}
		if c := p.canary(j); c == nil || c.Folder != want || ok(c.ClaudeOK) != "works" || p.starts[want][len(p.starts[want])-1] != both {
			t.Errorf("%s: told the keeper %+v, ran %q", name, c, p.starts)
		}
	}
}

// Online, and wrong all the same: the version is held and the update goes on. The first
// service goes back once idle; in one asked for it is restarted next in any case.
func TestAClaudeCodeThatIsOnlineAndWrongIsHeldAndLeft(t *testing.T) {
	t.Parallel()
	for name, shows := range map[string]func(p *pair){
		"limited": func(p *pair) {
			p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online", Limited: true, Run: p.runs["a"]}))
		},
		"no_hook_signal": func(p *pair) {
			p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"s"}, Unsignalled: []string{"s"}})
		},
	} {
		for _, asked := range []bool{true, false} {
			p := newPair(t)
			var j *switchlog.Journal
			if asked {
				j = p.toServices()
			} else {
				j = p.byItself("a")
			}
			shows(p)
			p.Settle()
			if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "fails" || p.state(nowC) != "held" || p.c.Facts().ClaudeInUse() != wasC {
				t.Fatalf("%s, asked %v: told the keeper %+v, the version is %s", name, asked, c, p.state(nowC))
			}
			p.writes(j)
			p.Advance(time.Hour)
			want := []string{before, both, ownNew}
			if asked {
				want = want[:2]
			}
			p.wantRuns(name, map[string][]string{"a": want})
			if n := len(p.EventsOf("version_rolled_back")); n != 1 {
				t.Errorf("%s, asked %v: told %d times", name, asked, n)
			}
		}
	}
}

// In an update by itself the second try waits for the turn that runs.
func TestTheSecondTryByItselfCutsNoTurn(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.works = func(_, _, v string) bool { return v == wasC }
	j := p.byItself("a")
	p.setBusy("a", true)
	p.Advance(time.Hour)
	p.wantRuns("in the turn", map[string][]string{"a": {before, both}})
	p.setBusy("a", false)
	p.Advance(2 * api.OnlineWait)
	p.wantRuns("after it", map[string][]string{"a": {before, both, ownNew}})
	if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "fails" {
		t.Errorf("told the keeper %+v", c)
	}
}

// A first service that is held in its second try, as by a login that has ended, gives its
// place to another, with the new Claude Code untried.
func TestTheSecondTryThatIsHeldGivesItsPlaceToAnotherFolder(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.works = func(f, n, _ string) bool { return f != "a" || n == wasN }
	j := p.byItself("a")
	p.Advance(api.OnlineWait + time.Second)
	p.wantRuns("the second try", map[string][]string{"a": {before, both, ownNew}, "b": {before}})
	p.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "needs_action", Reason: "login_invalid"}))
	p.setBusy("b", false)
	p.Advance(time.Minute)
	p.Signal("b", "c2", decl.HookSessionStart, nil)
	p.Settle()
	if c := p.canary(j); c == nil || !c.OK || c.Folder != "b" {
		t.Errorf("told the keeper %+v; ran %q", c, p.starts)
	}
}

// While no folder is idle none tries the new version, and each that is at work past its
// time is named all the same.
//
//gate:slow a week passes, with every check of the files in it
func TestFoldersThatKeepAnUpdateByItselfWaitingAreNamed(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.site.SetChannel("latest", wasC)
	p.byItself()
	p.Advance(6 * 24 * time.Hour)
	if n := len(p.EventsOf("version_switch_delayed")); n != 0 {
		t.Fatalf("%d folders are named too soon", n)
	}
	p.Advance(26 * time.Hour)
	var of []string
	for _, e := range p.EventsOf("version_switch_delayed") {
		of = append(of, e.Folder)
	}
	slices.Sort(of)
	if !slices.Equal(of, []string{"a", "b", "c", "entry"}) {
		t.Errorf("named are %q", of)
	}
	p.setBusy("a", false)
	p.Advance(time.Minute)
	for _, e := range p.EventsOf("version_switch_delayed") {
		if open := e.State == events.Open; open != (e.Folder != "a") {
			t.Errorf("once a has come over, that of %s is open: %v", e.Folder, open)
		}
	}
}

// A later folder that Claude Code still counts as served delays the others for a moment, and
// restarts none of them twice; one that is held for its login delays none.
func TestALaterFolderWithoutAVerdictRestartsNoOtherTwice(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	j := p.byItself("a")
	p.judged(j, "a")
	p.works = func(f, n, v string) bool { return f != "b" || n+" "+v != both }
	p.setBusy("b", false)
	p.c.Publish(facts.SetOnline(ipc.Folder("b"), facts.Verdict{State: "down", Reason: "already_served", Run: p.runs["b"]}))
	p.Settle()
	p.setBusy("c", false)
	p.Advance(5 * time.Second)
	p.wantRuns("still served", map[string][]string{"c": {before}})
	p.works = func(string, string, string) bool { return true }
	p.c.Publish(facts.SetOnline(ipc.Folder("b"), facts.Verdict{State: "online", Run: p.runs["b"]}))
	p.Settle()
	p.Advance(time.Minute)
	p.wantRuns("at the end", map[string][]string{"b": {before, both}, "c": {before, both}})

	p = newPair(t)
	j = p.byItself("a")
	p.judged(j, "a")
	p.works = func(f, n, v string) bool { return f != "b" || n+" "+v != both }
	p.setBusy("b", false)
	p.c.Services().Hold(ipc.Folder("b"), "login_invalid")
	p.Settle()
	p.setBusy("c", false)
	p.Advance(time.Minute)
	if n := len(p.starts["c"]); n != 2 {
		t.Errorf("beside a held one c ran %q", p.starts["c"])
	}
}

// Wardens that end in the second try do not begin the first one anew.
func TestAWardenThatEndsInTheSecondTryGoesOnWithIt(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.works = func(_, _, v string) bool { return v == wasC && p.c.Now().Sub(coretest.Start) > 6*time.Minute }
	j := p.toServices()
	p.Advance(api.OnlineWait + 5*time.Second)
	for range 2 {
		p.Restart()
		p.Keeper.Hello()
		p.Settle()
		p.Advance(10 * time.Second)
	}
	p.wantRuns("after two restarts", map[string][]string{"a": {before, both, ownNew}})
	p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online", Run: p.runs["a"]}))
	p.Settle()
	if c := p.canary(j); c == nil || !c.OK || ok(c.ClaudeOK) != "fails" || p.state(nowC) != "bad" {
		t.Errorf("told the keeper %+v, the version is %s", c, p.state(nowC))
	}
}

// tooOld has the new nestbox need a newer Claude Code than the one in use, for the rest of
// the test, in which no other runs beside it.
func (p *pair) tooOld(t *testing.T, publish func(releases.Info)) (raise func()) {
	was := claudecli.MinVersion
	t.Cleanup(func() { claudecli.MinVersion = was })
	publish(releases.Info{Version: nowN, MinimumCompatible: wasN, ConvertsFrom: wasN, Reads: map[string]int{"database": 1}, ClaudeMinimum: nowC})
	return func() { claudecli.MinVersion, _ = claudecli.ParseVersion(nowC) }
}

func (p *pair) publishes(i releases.Info) {
	p.own.Withdraw(nowN)
	p.own.PublishInfo(i, []byte("#!/bin/sh\necho '{\"version\":\""+nowN+"\",\"words\":[]}'\n"))
}

// The Claude Code in use is too old for the new nestbox: the first service tries both all the
// same, and where the new one fails the update goes back, instead of ending with no service.
func TestAClaudeCodeThatIsTooOldDoesNotKeepTheFirstServiceFromBeingTried(t *testing.T) {
	was := claudecli.MinVersion
	for _, works := range []bool{true, false} {
		for _, converts := range []bool{false, true} {
			p := newPair(t)
			raise := p.tooOld(t, func(i releases.Info) {
				if converts {
					i.MinimumCompatible = nowN
				}
				p.publishes(i)
			})
			p.asked("")
			j := p.given()
			if !works {
				p.works = func(_, _, v string) bool { return v == wasC }
			}
			raise()
			if converts {
				p.stage(j, switchlog.StageStart)
			} else {
				p.stage(j, switchlog.StageWarden)
				p.stage(j, switchlog.StageServices)
			}
			p.wantRuns("the first one", map[string][]string{"a": {before, both}})
			p.Signal("a", "c1", decl.HookSessionStart, nil)
			p.Settle()
			p.Advance(api.OnlineWait + 5*time.Second)
			c := p.canary(j)
			if c == nil || c.OK != works || c.Folder != "a" {
				t.Fatalf("works %v, converts %v: told the keeper %+v", works, converts, c)
			}
			if works {
				if p.writes(j); !converts {
					p.stage(j, switchlog.StageStart)
				}
				p.ends(j, switchlog.OutcomeDone, "")
				p.Advance(time.Minute)
				p.wantRuns("the others", map[string][]string{"b": {before, both}, "c": {before, both}, "entry": {before, both}})
				if v := p.c.Facts().ClaudeInUse(); v != nowC {
					t.Errorf("%s in use", v)
				}
			}
			claudecli.MinVersion = was
		}
	}
}

// The folder that was switched to the new Claude Code is held for another cause and gives no
// verdict: another one tries it with the new nestbox.
func TestAnotherFolderTriesWhereTheFirstGivesNoVerdict(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.own.Withdraw(nowN)
	p.byClaudeAlone()
	p.c.Services().Hold(ipc.Folder("a"), "path_missing")
	p.Settle()
	p.converts()
	p.asked("")
	j := p.given()
	if j.Claude == nil || j.Claude.To != nowC {
		t.Fatalf("handed over %+v", j)
	}
	p.stage(j, switchlog.StageStart)
	if c := p.canary(j); c == nil || !c.OK || c.Folder != "b" {
		t.Fatalf("told the keeper %+v, ran %q", c, p.starts)
	}
	p.wantRuns("in start", map[string][]string{"b": {before, both}, "c": {before, both}, "entry": {before, both}})
}

// byClaudeAlone has the periodic check begin to try the new Claude Code in a, which is not
// online yet.
func (p *pair) byClaudeAlone() {
	p.T.Helper()
	works := p.works
	p.works = func(_, _, v string) bool { return v == wasC }
	for i := 0; i < 48 && len(p.starts["a"]) == 1; i++ {
		p.Advance(time.Hour)
	}
	p.works = works
	if !slices.Equal(p.starts["a"], []string{before, wasN + " " + nowC}) {
		p.T.Fatalf("a ran %q", p.starts["a"])
	}
}

const laterC = "2.1.352"

// A newer Claude Code comes out while the one before is judged: the update waits for that and
// brings the newest along. In the second try of an update it takes nobody's place.
func TestANewerClaudeCodeThatComesOutMeanwhile(t *testing.T) {
	t.Parallel()
	p := newPair(t)
	p.own.Withdraw(nowN)
	p.byClaudeAlone()
	p.site.AddVersion(t, laterC, "linux-x64", program(laterC))
	p.site.SetChannel("latest", laterC)
	p.publishes(releases.Info{Version: nowN, MinimumCompatible: nowN, ConvertsFrom: wasN, Reads: map[string]int{"database": 1}, ClaudeMinimum: laterC})
	p.asked("")
	p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online", Run: p.runs["a"]}))
	p.Signal("a", "c1", decl.HookSessionStart, nil)
	p.Settle()
	p.Advance(time.Minute)
	if j := p.given(); j.Claude == nil || j.Claude.To != laterC {
		t.Errorf("handed over %+v", j)
	}

	p = newPair(t)
	p.works = func(_, _, v string) bool { return v == wasC }
	j := p.byItself("a")
	p.setBusy("a", true)
	p.Advance(time.Hour) // the second try waits for the turn
	p.site.AddVersion(t, laterC, "linux-x64", program(laterC))
	p.site.SetChannel("latest", laterC)
	p.asked("")
	p.setBusy("a", false)
	p.Advance(2 * api.OnlineWait)
	if c := p.canary(j); c == nil || !c.OK || p.state(nowC) != "bad" || p.state(laterC) == "bad" {
		t.Errorf("told the keeper %+v; %s is %q, %s is %q", c, nowC, p.state(nowC), laterC, p.state(laterC))
	}
}

// Where the Claude Code before is too old to go back to, an update that converts the data waits
// for the hooks of the first service's sessions before the others start and nestbox has
// passed: without them it goes back with its data, as no service could start again later.
func TestWithNoWayBackTheHooksAreSeenBeforeTheOthersStart(t *testing.T) {
	was := claudecli.MinVersion
	for name, c := range map[string]struct {
		shows func(p *pair)
		works bool
	}{
		"hooks":                      {func(p *pair) { p.c.Notify(core.NotifyHooksRan, core.HooksRan{Folder: "a"}) }, true},
		"no session within the time": {func(p *pair) { p.Advance(api.OnlineWait) }, true},
		"no hooks": {func(p *pair) {
			p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"s"}, Unsignalled: []string{"s"}})
		}, false},
		"limited": {func(p *pair) {
			p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online", Limited: true, Run: p.runs["a"]}))
		}, false},
	} {
		p, j := convertsPast(t, name, nil)
		if got := p.canary(j); got != nil {
			t.Fatalf("%s: told the keeper %+v before anything was seen", name, got)
		}
		p.wantRuns(name+", before", map[string][]string{"a": {before, both}, "b": {before}, "c": {before}, "entry": {before}})
		c.shows(p)
		p.Settle()
		p.Advance(5 * time.Second)
		got := p.canary(j)
		if got == nil || got.OK != c.works || ok(got.ClaudeOK) != map[bool]string{true: "works", false: "fails"}[c.works] {
			t.Fatalf("%s: told the keeper %+v", name, got)
		}
		if c.works {
			p.ends(j, switchlog.OutcomeDone, "")
			p.Advance(time.Minute)
			p.wantRuns(name, map[string][]string{"a": {before, both}, "b": {before, both}, "c": {before, both}, "entry": {before, both}})
			if v := p.c.Facts().ClaudeInUse(); v != nowC {
				t.Errorf("%s: %s in use", name, v)
			}
		} else {
			p.wantRuns(name, map[string][]string{"b": {before}, "c": {before}, "entry": {before}})
		}
		claudecli.MinVersion = was
	}
}

// convertsPast is an update asked for that converts the data, whose first service has come online on
// both, with a Claude Code before that the new nestbox cannot run.
func convertsPast(t *testing.T, name string, before func(*pair), also ...core.Module) (*pair, *switchlog.Journal) {
	t.Helper()
	p := newPair(t, also...)
	raise := p.tooOld(t, func(i releases.Info) {
		i.MinimumCompatible = nowN
		p.publishes(i)
	})
	p.asked("")
	j := p.given()
	if j.Kind != switchlog.KindConversion {
		t.Fatalf("%s: handed over %+v", name, j)
	}
	raise()
	if before != nil {
		before(p)
	}
	p.stage(j, switchlog.StageStart)
	return p, j
}

// Once nestbox has passed, nothing goes back any more: a service that fails later stays on the
// new Claude Code as the others do, and what that one lacks is shown.
func TestWithNoWayBackALaterFailureKeepsTheVersion(t *testing.T) {
	lacks := &lacking{}
	p, j := convertsPast(t, "", nil, lacks)
	p.works = func(folder, _, _ string) bool { return folder != "b" }
	p.Advance(api.OnlineWait)
	if got := p.canary(j); got == nil || !got.OK {
		t.Fatalf("told the keeper %+v", got)
	}
	p.ends(j, switchlog.OutcomeDone, "")
	p.Advance(2 * api.OnlineWait)
	p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "c", Running: []string{"s"}, Unsignalled: []string{"s"}})
	p.Settle()
	p.Advance(time.Hour)
	p.wantRuns("later", map[string][]string{"a": {before, both}, "b": {before, both}, "c": {before, both}, "entry": {before, both}})
	if v := p.c.Facts().ClaudeInUse(); v != nowC || p.state(nowC) != "in_use" {
		t.Errorf("%s in use, the new one is %s", v, p.state(nowC))
	}
	if n := len(p.EventsOf("version_rolled_back")); n != 0 {
		t.Errorf("told %d times that it went back", n)
	}
	if !slices.Contains(lacks.seen, core.CapabilitySeen{Version: nowC, Capability: "service_plugin", Folder: "c", NoLonger: true}) {
		t.Errorf("what it lacks: %+v", lacks.seen)
	}
}

// lacking keeps what was seen of the versions' capabilities.
type lacking struct{ seen []core.CapabilitySeen }

func (*lacking) Name() string       { return "lacking" }
func (*lacking) Declare(*decl.Decl) {}
func (l *lacking) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Observe, func(data any) {
		if s, ok := data.(core.CapabilitySeen); ok {
			l.seen = append(l.seen, s)
		}
	}))
	return nil
}

// Whatever the first service came to that says nothing against the versions, no service is
// left on a Claude Code that nestbox cannot run: they all start on the new one and stay there.
func TestWithNoWayBackNoServiceIsLeftWithoutAClaudeCode(t *testing.T) {
	was := claudecli.MinVersion
	for name, c := range map[string]func(p *pair){
		"a login that is over": func(p *pair) {
			p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "needs_action", Reason: "login_invalid", Run: p.runs["a"]}))
		},
		"still served elsewhere": func(p *pair) {
			p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "down", Reason: facts.ReasonAlreadyServed, Run: p.runs["a"]}))
		},
		"no network": func(p *pair) { p.c.Publish(facts.SetNetwork(false)) },
	} {
		p, j := convertsPast(t, name, func(p *pair) { p.works = func(string, string, string) bool { return false } })
		c(p)
		p.Settle()
		if got := p.canary(j); got == nil || !got.OK {
			t.Fatalf("%s: told the keeper %+v", name, got)
		}
		p.staysOn(name, j)
		claudecli.MinVersion = was
	}

	// None was online before.
	p, j := convertsPast(t, "none online", func(p *pair) { p.offline = true })
	if got := p.canary(j); got == nil || !got.OK || got.Folder != "" {
		t.Fatalf("none online: told the keeper %+v", got)
	}
	p.staysOn("none online", j)
}

// staysOn ends the update j, has no session's hooks run then, and wants every service on both.
func (p *pair) staysOn(name string, j *switchlog.Journal) {
	p.T.Helper()
	p.ends(j, switchlog.OutcomeDone, "")
	p.works = func(string, string, string) bool { return true }
	for _, f := range all {
		p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: f, Running: []string{"s"}, Unsignalled: []string{"s"}})
	}
	p.Advance(20 * time.Minute)
	if s := p.state(nowC); s == "held" || s == "bad" {
		p.T.Errorf("%s: the version is %s", name, s)
	}
	for _, f := range all {
		if h := p.W.Holds(ipc.Folder(f)); len(h) != 0 {
			p.T.Errorf("%s: %s is held: %+v", name, f, h)
		}
		if n, v := p.on(f); n+" "+v != both {
			p.T.Errorf("%s: %s is on %s %s", name, f, n, v)
		}
	}
}

// A service that comes online late has its time for the hooks from then on.
func TestWithNoWayBackALateFirstServiceStillShowsItsHooks(t *testing.T) {
	p, j := convertsPast(t, "", func(p *pair) { p.works = func(string, string, string) bool { return false } })
	p.Advance(api.OnlineWait - 20*time.Second)
	p.works = func(string, string, string) bool { return true }
	p.c.Publish(facts.SetOnline(ipc.Folder("a"), facts.Verdict{State: "online", Run: p.runs["a"]}))
	p.Settle()
	p.Advance(time.Minute)
	if got := p.canary(j); got != nil {
		t.Fatalf("told the keeper %+v before anything was seen", got)
	}
	p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"s"}, Unsignalled: []string{"s"}})
	p.Settle()
	if got := p.canary(j); got == nil || got.OK || ok(got.ClaudeOK) != "fails" {
		t.Errorf("told the keeper %+v", got)
	}
}

// The Claude Code that had passed with the nestbox before is judged with the new one too, by
// the first service's hooks.
func TestWithNoWayBackAVersionThatPassedBeforeIsJudgedToo(t *testing.T) {
	was := claudecli.MinVersion
	for _, hooks := range []bool{true, false} {
		p := newPair(t)
		p.own.Withdraw(nowN)
		p.setBusy("b", true)
		p.Advance(25 * time.Hour)
		p.Signal("a", "c1", decl.HookSessionStart, nil)
		p.Settle()
		if p.wantRuns("before", map[string][]string{"b": {before}, "c": {before, wasN + " " + nowC}}); p.state(nowC) != "trial" {
			t.Fatalf("the version is %s", p.state(nowC))
		}
		raise := p.tooOld(t, func(i releases.Info) {
			i.MinimumCompatible = nowN
			p.publishes(i)
		})
		p.asked("")
		j := p.given()
		raise()
		p.stage(j, switchlog.StageStart)
		if got := p.canary(j); got != nil {
			t.Fatalf("hooks %v: told the keeper %+v before anything was seen", hooks, got)
		}
		if hooks {
			p.c.Notify(core.NotifyHooksRan, core.HooksRan{Folder: "a"})
		} else {
			p.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"s"}, Unsignalled: []string{"s"}})
		}
		p.Settle()
		p.Advance(5 * time.Second)
		if got := p.canary(j); got == nil || got.OK != hooks || got.ClaudeOK == nil || *got.ClaudeOK != hooks {
			t.Fatalf("hooks %v: told the keeper %+v", hooks, got)
		}
		if hooks {
			p.staysOn("passed before", j)
		}
		claudecli.MinVersion = was
	}
}
