package claude

import (
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// askedIn has a session of the folder ask for an update.
func (e *env) askedIn(folder string) {
	e.T.Helper()
	if r := e.Tool(folder, "s-"+folder, asked.ToolUpdate, map[string]any{}); !r.OK {
		e.T.Fatalf("update_run in %s: %+v", folder, r.Error)
	}
	e.Settle()
}

// record is the journal of the last switch.
func (e *env) record() *switchlog.Journal {
	e.T.Helper()
	j, err := switchlog.Read(e.Layout.SwitchJournal())
	if err != nil {
		e.T.Fatal(err)
	}
	if j == nil {
		return &switchlog.Journal{}
	}
	return j
}

// ended is how the record says that the switch ended; "" while it has not.
func (e *env) ended() string {
	if r := e.record().Result; r != nil {
		return r.Outcome
	}
	return ""
}

// on are the folders whose service runs the new version.
func (e *env) on() []string {
	var out []string
	for _, f := range []string{"a", "b", "c", core.EntryFolder} {
		if e.runsNew(f) {
			out = append(out, f)
		}
	}
	return out
}

func (e *env) wantOn(when string, want ...string) {
	e.T.Helper()
	if got := e.on(); !slices.Equal(got, want) {
		e.T.Fatalf("%s: on the new version are %q, want %q; %+v", when, got, want, e.m.ro)
	}
}

func (e *env) wantStarts(when string, want map[string]int) {
	e.T.Helper()
	for f, n := range want {
		if got := e.w.starts[f]; got != n {
			e.T.Errorf("%s: %s was started %d times, want %d", when, f, got, n)
		}
	}
}

func four() setup { return setup{folders: []string{"a", "b", "c"}} }

// In an update that a session asked for, one folder tries the version, then every other
// one is restarted at once, also in the middle of a turn, and that of the session last,
// once the record says how it went. Each service is restarted once.
func TestAnUpdateAskedForSwitchesTheOthersTogetherAndTheOneThatAskedLast(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	e.publish(newV)
	e.w.setBusy("b", true)
	e.w.setBusy(core.EntryFolder, true)
	e.Keeper.Lingers = true
	e.askedIn("a") // it would be the first by the order of the folders
	e.Keeper.EndStopped()
	e.Settle()
	e.wantOn("one folder tries it", "b")
	if j := e.record(); j.Kind != switchlog.KindClaude || j.Caller != switchlog.CallerUpdate || j.Stage != "canary" || j.Result != nil || j.Driver == nil || j.Driver.PID != os.Getpid() ||
		j.From != "" || j.To != "" || j.Claude == nil || j.Claude.From != oldV || j.Claude.To != newV || j.AskedBy == nil || j.AskedBy.Type != switchlog.AskedBySession || j.AskedBy.Folder != "a" {
		t.Fatalf("the record at the first folder: %+v", j)
	}
	e.w.bad[newV] = "starting"
	e.Signal("b", "c1", "SessionStart", nil)
	e.Settle()
	e.wantOn("the others together", "b", "c", core.EntryFolder)
	if j := e.record(); j.Stage != "rollout" || j.Result != nil || j.Canary == nil || j.Canary.Folder != "b" || !j.Canary.OK || j.Canary.ClaudeOK == nil || !*j.Canary.ClaudeOK {
		t.Fatalf("the record while they come: %+v", j)
	}
	delete(e.w.bad, newV)
	e.online("c")
	e.wantOn("one of them still comes", "b", "c", core.EntryFolder)
	told := ""
	e.w.beforeStart = func(folder string) {
		if folder == "a" {
			told = e.ended()
		}
	}
	e.online(core.EntryFolder)
	e.wantOn("the one that asked", "a", "b", "c", core.EntryFolder)
	if told != switchlog.OutcomeDone {
		t.Errorf("the record said %q when the service of the one that asked was started", told)
	}
	if !e.m.ro.Over() || e.versionState(newV) != items.InUse || e.m.last.ID != e.record().ID || e.record().Driver != nil {
		t.Errorf("at the end: %+v, the version is %s", e.m.ro, e.versionState(newV))
	}
	e.wantStarts("at the end", map[string]int{"a": 2, "b": 2, "c": 2, core.EntryFolder: 2})
}

// One of the folders switched together does not come online: every service goes back to
// the version before, and the record says so.
func TestOneThatFailsTogetherBringsEveryServiceBack(t *testing.T) {
	t.Parallel()
	for _, asks := range []string{"", "a"} { // where it asked itself, the end told before is taken back
		e := newEnv(t, four())
		e.publish(newV)
		fails := "c"
		if asks != "" {
			fails = asks
		}
		e.w.badIn[fails] = "down"
		if asks == "" {
			e.updateNow()
			e.Signal("a", "c1", "SessionStart", nil)
		} else {
			e.askedIn(asks)
			e.Signal("b", "c1", "SessionStart", nil)
		}
		e.Settle()
		e.wantOn("before it fails", "a", "b", "c", core.EntryFolder)
		if got := e.ended(); (got == switchlog.OutcomeDone) != (asks != "") {
			t.Errorf("asked in %q: the record says %q before", asks, got)
		}
		e.Advance(2 * api.OnlineWait)
		e.wantOn("after it")
		if j := e.record(); j.Stage != "rollback" || j.Result == nil || j.Result.Outcome != switchlog.OutcomeReturned || j.Result.Code != rollout.ReasonNotOnline {
			t.Errorf("asked in %q: the record %+v, %+v", asks, j, j.Result)
		}
		if l := e.m.last; l.Outcome != switchlog.OutcomeReturned || e.versionState(newV) != items.Bad || len(e.EventsOf("version_rolled_back")) != 1 {
			t.Errorf("asked in %q: the last switch %+v, the version is %s", asks, l, e.versionState(newV))
		}
		e.wantStarts("asked in "+asks, map[string]int{"a": 3, "b": 3, "c": 3, core.EntryFolder: 3})
	}
}

// A warden that is replaced in any step goes on, and no service is restarted a second time.
func TestAnUpdateAskedForGoesOnAfterAWardenRestartAtEachStep(t *testing.T) {
	t.Parallel()
	for _, at := range []string{"first", "together", "last"} {
		e := newEnv(t, four())
		e.publish(newV)
		e.w.bad[newV] = "starting"
		e.askedIn("a")
		step := func(name string, folders ...string) {
			if at == name {
				e.restartWarden()
				e.restartWarden()
			}
			for _, f := range folders {
				e.online(f)
			}
		}
		step("first", "b")
		e.Signal("b", "c1", "SessionStart", nil)
		e.Settle()
		e.wantOn(at+": together", "b", "c", core.EntryFolder)
		step("together", "c", core.EntryFolder)
		e.wantOn(at+": last", "a", "b", "c", core.EntryFolder)
		if e.ended() != switchlog.OutcomeDone {
			t.Errorf("%s: before the last one the record is %+v", at, e.record())
		}
		step("last", "a")
		e.Settle()
		if !e.m.ro.Over() || e.versionState(newV) != items.InUse || e.ended() != switchlog.OutcomeDone {
			t.Errorf("%s: at the end %+v, the record %+v", at, e.m.ro, e.record())
		}
		e.wantStarts(at, map[string]int{"a": 2, "b": 2, "c": 2, core.EntryFolder: 2})
	}
}

// What stands against a switch: a held folder is left alone, one whose service cannot be
// restarted does not keep that of the session waiting, and a job of another module keeps
// the others from being switched.
func TestWhatKeepsAFolderFromBeingSwitchedWithTheOthers(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	e.publish(newV)
	e.w.c.Services().Hold(ipc.Folder("c"), "test")
	e.w.lacks[core.EntryFolder] = true
	e.askedIn("a")
	e.w.jobs.Set("backup", true)
	e.Signal("b", "c1", "SessionStart", nil)
	e.Settle()
	e.wantOn("while a backup is made", "b")
	e.w.jobs.Set("backup", false)
	e.Settle()
	e.Advance(2 * api.OnlineWait)
	if !e.runsNew("a") || e.runsNew(core.EntryFolder) || e.runsNew("c") || e.w.starts["c"] != 1 || e.ended() != switchlog.OutcomeDone {
		t.Errorf("a %v, entry %v, c %v; the record %+v", e.runsNew("a"), e.runsNew(core.EntryFolder), e.runsNew("c"), e.record())
	}
	if delete(e.w.lacks, core.EntryFolder); true {
		e.Advance(3 * api.OnlineWait)
	}
	if !e.runsNew(core.EntryFolder) || !e.m.ro.Over() {
		t.Errorf("once it can be restarted: %+v", e.m.ro)
	}
	e.wantStarts("at the end", map[string]int{"a": 2, "b": 2, "c": 1, core.EntryFolder: 2})
}

// A version that comes by itself, or with restarts at once, is taken one service at a time;
// its record names nobody. Asked for meanwhile, the rest goes together.
func TestAVersionThatComesByItselfIsTakenOneFolderAtATime(t *testing.T) {
	t.Parallel()
	for _, update := range []string{"", "restart = \"now\"\n"} {
		e := newEnv(t, setup{folders: []string{"a", "b", "c"}, world: func(w *world) { w.update = update }})
		e.publish(newV)
		e.byItself()
		e.w.bad[newV] = "starting"
		e.Signal("a", "c1", "SessionStart", nil)
		e.Settle()
		if n := len(e.on()); n != 2 {
			t.Errorf("%q: %q were switched", update, e.on())
		}
		if j := e.record(); j.Caller != switchlog.CallerAutomatic || j.AskedBy != nil || j.Stage != "rollout" {
			t.Errorf("%q: the record %+v", update, j)
		}
		e.updateNow()
		if j := e.record(); j.Caller != switchlog.CallerUpdate || j.AskedBy == nil || j.AskedBy.Type != switchlog.AskedByTerminal {
			t.Errorf("%q: once asked for, the record is %+v", update, j)
		}
		delete(e.w.bad, newV)
		for _, f := range []string{"a", "b", "c", core.EntryFolder} {
			e.online(f)
		}
		e.wantStarts("asked for", map[string]int{"a": 2, "b": 2, "c": 2, core.EntryFolder: 2})
		if !e.m.ro.Over() || e.ended() != switchlog.OutcomeDone {
			t.Errorf("%q: at the end %+v", update, e.m.ro)
		}
	}
}

// ofNestbox is a switch of nestbox's own at a stage.
func ofNestbox(id, caller, stage string) *switchlog.Journal {
	j := &switchlog.Journal{ID: id, Caller: caller, Kind: switchlog.KindRolling, From: "0.9.0", To: "1.0.0", Driver: &switchlog.Driver{PID: 1}}
	j.Begin(stage, coretest.Start)
	return j
}

// The record of a switch of nestbox is never written over while that is under way; one of
// Claude Code gives its place, and is brought up to date where it is put back.
func TestTheRecordGivesWayToASwitchOfNestbox(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	e.publish(newV)
	e.byItself()
	before := e.record()
	if before.Stage != "canary" {
		t.Fatalf("the record %+v", before)
	}
	coretest.PlantJournal(t, e.Layout, ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageFetch))
	e.w.c.Services().ReadSwitch()
	e.Signal("a", "c1", "SessionStart", nil)
	for range 5 {
		e.Advance(api.OnlineWait)
	}
	if e.record().ID != "sw-n" || !e.m.ro.Over() {
		t.Fatalf("beside an update of nestbox: %+v, %+v", e.record(), e.m.ro)
	}
	coretest.PlantJournal(t, e.Layout, before)
	e.w.c.Services().ReadSwitch()
	e.Settle()
	if e.ended() != switchlog.OutcomeDone || e.record().ID != before.ID {
		t.Errorf("put back: %+v", e.record())
	}

	e = newEnv(t, four())
	e.SwitchGoesTo(ofNestbox("sw-n", switchlog.CallerAutomatic, switchlog.StageServices))
	e.publish(newV)
	e.byItself()
	if e.record().ID != "sw-n" || e.m.ro.Over() || e.m.ro.ID != "" {
		t.Errorf("begun beside one: %+v, %+v", e.record(), e.m.ro)
	}
}

// In an update of nestbox that the user asked for no Claude Code is tried, also not between
// its hand-over and the keeper's word: that tries nestbox in one service.
func TestNoServiceIsSwitchedDuringAnUpdateOfNestboxAskedFor(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	e.publish(newV)
	j := ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageWarden)
	j.Driver = nil // handed over, and not taken yet
	coretest.PlantJournal(t, e.Layout, j)
	e.w.c.Services().ReadSwitch()
	e.updateNow()
	e.wantOn("handed over")
	e.SwitchGoesTo(ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageServices))
	e.Advance(api.OnlineWait)
	e.wantOn("while the first service is tried")
	j = ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageStart)
	j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(j)
	e.Advance(api.OnlineWait)
	if len(e.on()) == 0 {
		t.Errorf("after it: %+v", e.m.ro)
	}
}

// A record without an end whose rollout is over by the rows gets it from there, else as one
// that was cut off.
func TestARecordLeftWithoutItsEndGetsItAtTheNextStart(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		known         bool
		outcome, code string
	}{"known": {true, switchlog.OutcomeDone, ""}, "not known": {false, switchlog.OutcomeFailed, switchlog.CodeCutOff}} {
		e := newEnv(t, four())
		e.publish(newV)
		e.byItself()
		left := e.record()
		e.Signal("a", "c1", "SessionStart", nil)
		for range 5 {
			e.Advance(api.OnlineWait)
		}
		if !c.known {
			left.ID = "sw-other"
		}
		coretest.PlantJournal(t, e.Layout, left)
		e.Restart()
		if r := e.record().Result; r == nil || r.Outcome != c.outcome || r.Code != c.code {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// Whoever waits for the judging of a service is told once it is over; one that is held for
// another cause, which can last, is not waited for.
func TestTheEndOfTheJudgingIsTold(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	told := 0
	e.m.WhenJudged(func() { told++ })
	e.publish(newV)
	e.w.bad[newV] = "starting"
	e.updateNow()
	told = 0 // that a rollout has begun is told too
	if !e.m.Judging() || told != 0 {
		t.Fatalf("while the first is judged: %v, told %d times", e.m.Judging(), told)
	}
	e.w.c.Services().Hold(ipc.Folder("a"), "login_invalid")
	e.Settle()
	e.Advance(api.OnlineWait)
	if e.m.Judging() || told != 1 || e.m.ro.Over() {
		t.Errorf("held for the login: %v, told %d times, %+v", e.m.Judging(), told, e.m.ro)
	}
}

// The record is written later where it could not be at first, and an update of nestbox that
// was cut off before it had changed anything does not keep it out; the end of one stays for
// a minute.
func TestWhenTheRecordOfARolloutIsBegun(t *testing.T) {
	t.Parallel()
	over := func(j *switchlog.Journal) *switchlog.Journal {
		j.End(switchlog.OutcomeDone, "", "", coretest.Start)
		return j
	}
	gone := ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageFetch)
	gone.Driver = &switchlog.Driver{PID: 1 << 30}
	for name, c := range map[string]struct {
		journal *switchlog.Journal
		after   time.Duration
		want    bool
	}{
		"cut off in fetch": {gone, 0, true},
		"just ended":       {over(ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageStart)), 0, false},
		"ended before":     {over(ofNestbox("sw-n", switchlog.CallerUpdate, switchlog.StageStart)), time.Hour, true},
	} {
		e := newEnv(t, four())
		coretest.PlantJournal(t, e.Layout, c.journal)
		e.w.c.Services().ReadSwitch()
		e.Settle()
		e.Advance(c.after)
		e.publish(newV)
		e.updateNow()
		if got := e.record().Kind == switchlog.KindClaude; got != c.want {
			t.Errorf("%s: %+v", name, e.record())
		}
	}
	e := newEnv(t, four())
	e.publish(newV)
	path := e.Layout.SwitchJournal()
	if err := os.MkdirAll(path+"/in", 0o700); err != nil { // a folder in its place
		t.Fatal(err)
	}
	e.byItself()
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	if e.record().ID != "" {
		t.Fatalf("written: %+v", e.record())
	}
}

// Every stage and the end are in the log of the switches; a version that comes to lack what
// the settings need ends its record too, and one that fails in the first folder says so.
func TestTheLogAndTheRecordOfEachEnd(t *testing.T) {
	t.Parallel()
	e := newEnv(t, four())
	e.publish(newV)
	e.updateNow()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Settle()
	log, _ := os.ReadFile(e.Layout.SwitchLog())
	for _, want := range []string{`"stage":"canary"`, `"stage":"rollout"`, `"outcome":"done"`, `"cid":"` + e.record().ID + `"`} {
		if !strings.Contains(string(log), want) {
			t.Errorf("no %s in\n%s", want, log)
		}
	}
	e = newEnv(t, four())
	e.publish(newV)
	e.w.bad[newV] = "down"
	e.updateNow()
	e.Advance(2 * api.OnlineWait)
	if j := e.record(); j.Canary == nil || j.Canary.Folder != "a" || j.Canary.OK || j.Canary.ClaudeOK == nil || *j.Canary.ClaudeOK || e.ended() != switchlog.OutcomeReturned {
		t.Errorf("failed in the first folder: %+v", j)
	}
	end := e.record().Result.At
	e.Advance(time.Hour)
	e.Restart()
	if e.record().Result.At != end {
		t.Errorf("ended once more by the next warden: %+v", e.record().Result)
	}

	h, needed := held(t, "")
	*needed = false
	for _, f := range []string{"a", "b", core.EntryFolder} {
		h.w.setBusy(f, true)
	}
	h.byItself()
	if h.record().Stage != "canary" {
		t.Fatalf("not begun: %+v", h.record())
	}
	*needed = true
	h.w.c.Notify(core.NotifySettings, nil)
	h.Settle()
	if r := h.record().Result; r == nil || r.Outcome != switchlog.OutcomeFailed || r.Code != reasonCapability {
		t.Errorf("for what it lacks: %+v", h.record())
	}
}

// A newer version that the user asks for takes the place of one that still waits for idle
// folders; not of one that is judged.
func TestAnUpdateAskedForTakesTheNewestOverTheOneThatWaits(t *testing.T) {
	t.Parallel()
	const nextV = "2.1.352"
	for _, judged := range []bool{false, true} {
		e := newEnv(t, four())
		e.w.setBusy("b", true)
		e.publish(newV)
		e.w.bad[newV] = "starting"
		e.byItself()
		if !judged {
			delete(e.w.bad, newV)
			e.online("a")
			e.Signal("a", "c1", "SessionStart", nil)
			e.Settle()
		}
		if e.m.ro.Version != newV || e.m.ro.AnyJudged() != judged || e.runsNew("b") {
			t.Fatalf("judged %v: before: %+v", judged, e.m.ro)
		}
		e.publish(nextV)
		e.updateNow()
		if (e.versionState(nextV) == items.Trial || e.versionState(nextV) == items.InUse) == judged {
			t.Fatalf("judged %v: the rollout %+v", judged, e.m.ro)
		}
		if judged {
			continue
		}
		if s := e.versionState(newV); s != items.Verified {
			t.Errorf("the one before is %s", s)
		}
		e.Advance(4 * api.OnlineWait)
		for _, f := range []string{"a", "b", "c", core.EntryFolder} {
			if e.exeOf(f) != e.Layout.ClaudeExe(nextV) {
				t.Errorf("%s runs %s", f, e.exeOf(f))
			}
		}
	}
}

// Why none that is new enough comes, as the update that needs one is told.
func TestWhyNoClaudeCodeComes(t *testing.T) {
	t.Parallel()
	why := func(e *env, minimum string) string {
		e.T.Helper()
		if c := e.m.Comes(); c != nil && !lower(c.To, minimum) {
			e.T.Fatalf("%s comes", c.To)
		}
		return e.m.WhyNot(minimum)
	}
	e := newEnv(t, four())
	e.publish(oldV)
	e.updateNow()
	if got := why(e, "2.1.400"); got != "the newest on the channel latest is "+oldV {
		t.Errorf("none newer: %q", got)
	}
	e.site.Set("/latest", nil)
	e.updateNow()
	if got := why(e, "2.1.400"); got != "a newer version could not be looked up" {
		t.Errorf("not looked up: %q", got)
	}
	e = newEnv(t, four())
	e.site.SetChannel("latest", newV)
	e.updateNow()
	if got := why(e, newV); got != newV+" could not be taken" {
		t.Errorf("not fetched: %q", got)
	}
	e = newEnv(t, four())
	e.publish(newV)
	e.w.bad[newV] = "down"
	e.updateNow()
	e.Advance(2 * api.OnlineWait)
	if got := why(e, newV); got != newV+" did not work here" {
		t.Errorf("failed: %q", got)
	}
	h, _ := held(t, "")
	if got := why(h, newV); got != newV+" is not used: "+lacksGone {
		t.Errorf("held: %q", got)
	}
}

// One of the folders switched together fails while a turn runs in another: in an update that
// the user asked for every service goes back at once and the record has its end; a held one
// that runs is left until its hold ends. A version that came by itself waits for the turn.
func TestInAnUpdateAskedForEveryServiceGoesBackAtOnce(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ asked, held bool }{"asked for": {true, false}, "asked for, one is held": {true, true}, "by itself": {false, false}} {
		e := newEnv(t, four())
		e.publish(newV)
		e.w.badIn["c"] = "down"
		if c.asked {
			e.updateNow()
		} else {
			e.byItself()
		}
		e.Signal("a", "c1", "SessionStart", nil)
		e.Settle()
		e.w.setBusy("b", true)
		if c.held {
			e.w.c.Services().Hold(ipc.Folder("b"), "test")
		}
		e.Advance(2 * api.OnlineWait)
		back := c.asked && !c.held
		if e.runsNew("a") || e.runsNew("c") || e.runsNew("b") == back || (e.ended() == switchlog.OutcomeReturned) != back {
			t.Errorf("%s: with a turn in b: on the new version %q, the record %q", name, e.on(), e.ended())
		}
	}
}

// Where the newest version cannot be fetched the one that waits goes on, for the user's
// request, at once; and an automatic check replaces nothing.
func TestARolloutGoesOnWhereTheNewestCannotBeFetched(t *testing.T) {
	t.Parallel()
	const nextV = "2.1.352"
	for _, asked := range []bool{true, false} {
		e := newEnv(t, four())
		e.w.setBusy("b", true)
		e.publish(newV)
		e.byItself()
		e.Signal("a", "c1", "SessionStart", nil)
		e.Settle()
		if e.runsNew("b") || e.m.ro.Version != newV {
			t.Fatalf("before: %+v", e.m.ro)
		}
		if asked {
			e.site.SetChannel("latest", nextV) // of which nothing is there
			e.updateNow()
			if !e.runsNew("b") {
				t.Errorf("b still waits: %+v", e.m.ro)
			}
			continue
		}
		e.publish(nextV)
		e.byItself()
		if e.m.ro.Version != newV || e.versionState(nextV) != items.Available {
			t.Errorf("a check by itself: %+v, %s is %s", e.m.ro, nextV, e.versionState(nextV))
		}
	}
}

// Why a version cannot be tried for now is said of one that nobody wants for another
// program too, while it is so and no longer.
func TestWhyAVersionCannotBeTriedForNow(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	if why := e.m.Stuck(); why != "" {
		t.Errorf("with none tried: %q", why)
	}
	e.publish(newV)
	e.w.bad[newV] = "starting"
	e.updateNow()
	if why := e.m.Stuck(); why != "" || e.m.ro.Over() {
		t.Fatalf("while it is tried: %q, %+v", why, e.m.ro)
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "down", Reason: rollout.ReasonUnreachable})
	}
	e.Settle()
	e.Advance(api.OnlineWait + time.Second)
	if want := newV + " cannot be tried now, since nothing can be reached from this host"; e.m.Stuck() != want {
		t.Errorf("with no network: %q", e.m.Stuck())
	}
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.says(f, facts.Verdict{State: "online"})
	}
	e.Settle()
	if why := e.m.Stuck(); why != "" {
		t.Errorf("once it is back: %q", why)
	}
}

// Every folder is held: the version cannot be tried, and why is said; the rollout goes on
// once a hold ends. A folder that cannot be restarted is named too.
func TestWhyNoFolderCanTryAVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	for _, f := range []string{"a", "b", core.EntryFolder} {
		e.w.c.Services().Hold(ipc.Folder(f), "login_invalid")
	}
	e.publish(newV)
	e.updateNow()
	if got := e.m.Stuck(); got != "no folder can try "+newV+" now, since every one is held (login_invalid)" {
		t.Errorf("held: %q", got)
	}
	e = newEnv(t, setup{})
	e.w.lacks["b"] = true
	e.publish(newV)
	e.updateNow()
	e.Signal("a", "c1", "SessionStart", nil)
	e.Advance(2 * api.OnlineWait)
	if got := e.m.Stuck(); got != newV+" cannot be tried now, since b could not be restarted" {
		t.Errorf("not restarted: %q", got)
	}
}

// Whether a Claude Code comes for a nestbox that needs a newer one.
func TestWhetherAClaudeCodeThatIsNewEnoughComes(t *testing.T) {
	t.Parallel()
	const low = newV
	for name, c := range map[string]struct {
		do          func(e *env)
		comes, soon bool
		why         string
	}{
		"nothing is known":     {func(*env) {}, false, false, "a newer version could not be looked up"},
		"one is being taken":   {func(e *env) { e.m.ro = rollout.New(newV, oldV, e.m.c.Now()) }, true, false, ""},
		"an older one is":      {func(e *env) { e.m.ro = rollout.New(oldV, oldV, e.m.c.Now()); e.m.chk.found = oldV }, false, false, "the newest on the channel latest is " + oldV},
		"its updates are off":  {func(e *env) { e.w.update = "claude = \"off\"\n"; e.Restart() }, false, false, ""},
		"a check runs":         {func(e *env) { e.m.taking.Store(true) }, false, true, "a newer one is still being looked for or fetched"},
		"one is being fetched": {func(e *env) { e.m.fetching = newV }, false, true, "a newer one is still being looked for or fetched"},
		"one is only found":    {func(e *env) { e.m.chk.found, e.m.vers[newV] = newV, &items.Item{State: items.Available} }, false, false, newV + " could not be taken"},
		"one is verified":      {func(e *env) { e.m.chk.found, e.m.vers[newV] = newV, &items.Item{State: items.Verified} }, false, true, newV + " waits for its turn"},
		"it did not run":       {func(e *env) { e.m.chk.found, e.m.vers[newV] = newV, &items.Item{State: items.Bad} }, false, false, newV + " did not work here"},
		"found, beside another one": {func(e *env) {
			e.m.chk.found, e.m.vers[newV], e.m.ro = newV, &items.Item{State: items.Available}, rollout.New(oldV, oldV, e.m.c.Now())
		}, false, true, newV + " waits for its turn"},
	} {
		e := newEnv(t, setup{})
		if name != "nothing is known" {
			e.m.chk.outcome = api.OutcomeNewVersion
		}
		c.do(e)
		if comes, soon, why := e.m.Brings(low); comes != c.comes || soon != c.soon || why != c.why {
			t.Errorf("%s: comes %v, soon %v, %q", name, comes, soon, why)
		}
	}
	e := newEnv(t, setup{})
	e.publish(newV)
	e.m.LookSooner()
	if e.Settle(); e.m.chk.found != newV {
		t.Errorf("a check that is made sooner finds %q", e.m.chk.found)
	}
}
