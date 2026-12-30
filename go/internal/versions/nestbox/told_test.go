package nestbox

import (
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/coretest"
	"nestbox/internal/releases/choice"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/items"
)

// beforeSwitch is a host of 1.0.0 on which 1.1.0 waits.
func beforeSwitch(t *testing.T) *env {
	t.Helper()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	publish(e.site, toOne())
	e.waitsForOne()
	return e
}

// waitsForOne has 1.1.0 wait as a check has found it.
func (e *env) waitsForOne() {
	e.m.st.LastCheck, e.m.st.Outcome, e.m.st.Found = e.Clock.Now(), api.OutcomeWaiting, "1.1.0"
	e.m.conversionFound(&choice.Conversion{Target: contentsOf(toOne())}, false)
	e.Settle()
}

// ended leaves the journal of a switch to 1.1.0 as change makes it.
func (e *env) ended(id string, change func(*switchlog.Journal)) {
	e.T.Helper()
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageConvert)
	j.ID = id
	change(j)
	coretest.PlantJournal(e.T, e.Layout, j)
}

func end(outcome, code, detail string) func(*switchlog.Journal) {
	return func(j *switchlog.Journal) { j.End(outcome, code, detail, coretest.Start) }
}

func TestASwitchThatDidNotTakeIsToldOnce(t *testing.T) {
	t.Parallel()
	install := func(change func(*switchlog.Journal)) func(*switchlog.Journal) {
		return func(j *switchlog.Journal) { j.Caller = switchlog.CallerInstall; change(j) }
	}
	e := beforeSwitch(t)
	for name, c := range map[string]struct {
		change func(*switchlog.Journal)
		what   string // the event's text; "" for none
		bad    bool   // the version is set aside
		shown  string // of the last switch
	}{
		"it returned": {end(switchlog.OutcomeReturned, switchlog.CodeConvertFailed, "a table is damaged"),
			"The switch to nestbox 1.1.0 failed while changing the stored data (convert failed); the previous version runs again.", true,
			"it failed while converting the stored data (a table is damaged), and 1.0.0 runs again"},
		"it returned without a word": {end(switchlog.OutcomeReturned, switchlog.CodeStartFailed, ""),
			"The switch to nestbox 1.1.0 failed while changing the stored data (start failed); the previous version runs again.", true,
			"it failed while converting the stored data (start failed), and 1.0.0 runs again"},
		"it was cut off": {end(switchlog.OutcomeReturned, switchlog.CodeCutOff, ""),
			"The switch to nestbox 1.1.0 was cut off while changing the stored data; the previous version runs again.", false,
			"it failed while converting the stored data (cut off), and 1.0.0 runs again"},
		"it was cut off twice": {func(j *switchlog.Journal) {
			j.Trial = &switchlog.Trial{Attempts: 2, Failures: []switchlog.Failure{{Stage: "warden", Code: switchlog.CodeCutOff}, {Stage: "warden", Code: switchlog.CodeCutOff}}}
			end(switchlog.OutcomeReturned, switchlog.CodeCutOff, "x")(j)
		},
			"The switch to nestbox 1.1.0 was cut off twice, by the end of the host or of nestbox; the previous version runs again.", false,
			"it failed while converting the stored data (x), and 1.0.0 runs again"},
		"the disk got full": {end(switchlog.OutcomeReturned, switchlog.CodeNoSpace, ""),
			"The switch to nestbox 1.1.0 failed while changing the stored data (no space); the previous version runs again.", false,
			"it failed while converting the stored data (no space), and 1.0.0 runs again"},
		"an install returned": {install(end(switchlog.OutcomeReturned, switchlog.CodeConvertFailed, "x")),
			"The switch to nestbox 1.1.0 failed while changing the stored data (convert failed); the previous version runs again.", false,
			"it failed while converting the stored data (x), and 1.0.0 runs again"},
		"the keeper refused it": {func(j *switchlog.Journal) {
			j.Begin(switchlog.StageBackup, coretest.Start)
			j.End(switchlog.OutcomeFailed, switchlog.CodeFileRefused, "the file is not the user's", coretest.Start)
		},
			"nestbox 1.1.0 was not switched to (backup: the file is not the user's); nestbox 1.0.0 goes on.", false,
			"it failed while copying the stored data (the file is not the user's)"},
		"the user ended the install": {install(end(switchlog.OutcomeFailed, switchlog.CodeCancelled, "")), "", false,
			"it failed while converting the stored data (cancelled)"},
		"one of Claude Code alone": {func(j *switchlog.Journal) {
			j.Kind = switchlog.KindClaude
			j.End(switchlog.OutcomeReturned, "", "", coretest.Start)
		}, "", false, ""},
	} {
		// One host reads each journal as its warden does at a start.
		n := len(e.EventsOf("nestbox_rolled_back"))
		clear(e.m.vers)
		e.m.st.LastSwitch = nil
		e.waitsForOne()
		e.ended("sw-"+name, c.change)
		for range 2 {
			e.w.c.Services().ReadSwitch()
			e.Settle()
		}
		ev := e.EventsOf("nestbox_rolled_back")[n:]
		if c.what == "" && len(ev) != 0 || c.what != "" && (len(ev) != 1 || ev[0].What != c.what) {
			t.Errorf("%s: %+v", name, ev)
		}
		if v := e.m.vers["1.1.0"]; (v != nil && v.State == items.Bad) != c.bad {
			t.Errorf("%s: the version is %+v", name, v)
		}
		if (e.waits() == "") != c.bad {
			t.Errorf("%s: %q waits", name, e.waits())
		}
		if s := e.lastSwitch(); !strings.HasSuffix(s, c.shown) || (s == "") != (c.shown == "") {
			t.Errorf("%s: shown as %q", name, s)
		}
		if s := e.switchText(); s != map[bool]string{true: "1.1.0 did not run here", false: "1.1.0 needs 'nestbox update'"}[c.bad] {
			t.Errorf("%s: the updates stand as %q", name, s)
		}
	}
}

// A switch of Claude Code takes the place of the record of nestbox's last one, which is
// shown from what is kept beside the versions then.
func TestTheLastSwitchOfNestboxIsShownAfterOneOfClaudeCode(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{})
	j := journalAt(switchlog.KindRolling, switchlog.CallerUpdate, switchlog.StageDone)
	j.ID, j.From, j.To = "sw-0", "0.9.0", "1.0.0"
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(j)
	before, last := e.lastSwitch(), e.m.Versions().LastSwitch
	c := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerAutomatic, Kind: switchlog.KindClaude, Claude: &switchlog.Claude{From: "2.1.350", To: "2.1.351"}}
	c.Begin("canary", coretest.Start)
	coretest.PlantJournal(t, e.Layout, c)
	e.w.c.Services().ReadSwitch()
	e.Settle()
	if got := e.lastSwitch(); got != before || !strings.HasPrefix(got, "last update: 0.9.0 to 1.0.0, ") {
		t.Errorf("shown as %q, before %q", got, before)
	}
	if l := e.m.Versions().LastSwitch; last == nil || l == nil || l.From != last.From || l.At != last.At {
		t.Errorf("the last switch is %+v, before %+v", l, last)
	}
}

// Over two starts of the warden, and with nestbox update after them, which tries
// the version again whether it was set aside or not.
func TestASwitchThatDidNotTakeIsNotToldAgainAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	for _, code := range []string{switchlog.CodeConvertFailed, switchlog.CodeCutOff} {
		e := beforeSwitch(t)
		e.ended("sw-1", end(switchlog.OutcomeReturned, code, ""))
		e.Restart()
		e.Restart()
		if n := len(e.EventsOf("nestbox_rolled_back")); n != 1 {
			t.Errorf("%s: %d events", code, n)
		}
		if v := e.m.vers["1.1.0"]; (v != nil && v.State == items.Bad) != (code == switchlog.CodeConvertFailed) {
			t.Errorf("%s: the version is %+v", code, v)
		}
		if e.updateNow(); e.progress().To != "1.1.0" {
			t.Errorf("%s: nestbox update does not try it again: %+v", code, e.progress())
		}
	}
}

// The keeper writes that a switch is done once this version's warden has said
// hello, so the warden finds the switch still under way at its start.
func TestASwitchToThisVersionIsShownAndOpensNothing(t *testing.T) {
	t.Parallel()
	e := beforeSwitch(t)
	j := journalAt(switchlog.KindRolling, switchlog.CallerInstall, switchlog.StageStart)
	j.From, j.To = "1.1.0", "1.0.0"
	coretest.PlantJournal(t, e.Layout, j)
	e.Restart()
	if s := e.switchText(); s != "switching to 1.0.0: starting it" {
		t.Errorf("before it is done: shown as %q", s)
	}
	j.End(switchlog.OutcomeDone, "", "", coretest.Start)
	e.SwitchGoesTo(j)
	for _, when := range []string{"once it is done", "after a restart"} {
		if n := len(e.EventsOf("nestbox_rolled_back")); n != 0 {
			t.Errorf("%s: %d events", when, n)
		}
		if s := e.lastSwitch(); !strings.HasPrefix(s, "last switch: 1.1.0 to 1.0.0, 2026-12-01") {
			t.Errorf("%s: shown as %q", when, s)
		}
		e.Restart()
	}
}

func TestTheTryThatFailedIsShown(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	e.w.fetching = true
	e.updateNow()
	if s := e.switchText(); s != "switching to 1.1.0: checking this host" {
		t.Errorf("under way: shown as %q", s)
	}
	e.claudeIs("", "there is none")
	if s := e.switchText(); s != "1.1.0 needs 'nestbox update'; the last try failed: nestbox 1.1.0 needs Claude Code 2.1.400 or newer: there is none" {
		t.Errorf("shown as %q", s)
	}
}

// What is newest counts: a try that failed or was dropped since a switch, or a
// switch that ended since. One host goes through all of it.
func TestATryThatFailedIsToldUntilASwitchComesAfterIt(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{update: hourly}, needsClaude("1.1.0"))
	try := func() {
		e.w.fetching = true
		e.updateNow()
		e.claudeIs("", "there is none")
	}
	switched := func(id string, change func(*switchlog.Journal)) func() {
		return func() { e.ended(id, change); e.w.c.Services().ReadSwitch() }
	}
	const tried = "; the last try failed: nestbox 1.1.0 needs Claude Code 2.1.400 or newer: there is none"
	for _, c := range []struct {
		name string
		do   func()
		want string
	}{
		{"a try", try, tried},
		{"a switch that failed since", switched("sw-failed", func(j *switchlog.Journal) {
			j.End(switchlog.OutcomeReturned, switchlog.CodeNoSpace, "", e.Clock.Now())
		}), ""},
		{"a try since", try, tried},
		{"a switch to this version since", switched("sw-done", func(j *switchlog.Journal) {
			j.From, j.To = "0.9.0", "1.0.0"
			j.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
		}), ""},
		{"a try since that", try, tried},
		{"a switch of an install that returned while an update waited", func() {
			e.w.fetching = true
			e.updateNow()
			e.Advance(time.Minute)
			switched("sw-returned", func(j *switchlog.Journal) {
				j.Caller = switchlog.CallerInstall
				j.End(switchlog.OutcomeReturned, switchlog.CodeConvertFailed, "a table is damaged", e.Clock.Now())
			})()
			e.Advance(2 * time.Second)
			e.Restart()
		}, ""},
		{"an update dropped since", func() { e.w.fetching = true; e.updateNow(); e.Restart() }, "; the update to 1.1.0 was dropped: nestbox restarted before it began"},
	} {
		e.Advance(2 * time.Second)
		c.do()
		e.Settle()
		if s := e.switchText(); s != "1.1.0 needs 'nestbox update'"+c.want {
			t.Errorf("%s: shown as %q", c.name, s)
		}
	}
}

// The failed try is one of nestbox: a switch of Claude Code since does not hide it, a switch
// under way does, and so do checks that are off for good.
func TestAFailedTryIsToldBesideClaudeCodeAndNotDuringASwitch(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	e.w.fetching = true
	e.updateNow()
	e.claudeIs("", "there is none")
	e.Advance(time.Minute)
	const tried = "the last try failed: nestbox 1.1.0 needs Claude Code 2.1.400 or newer: there is none"
	c := &switchlog.Journal{ID: "sw-c", Caller: switchlog.CallerUpdate, Kind: switchlog.KindClaude, Claude: &switchlog.Claude{From: "2.1.1", To: "2.1.2"}}
	c.Begin("canary", e.Clock.Now())
	c.End(switchlog.OutcomeDone, "", "", e.Clock.Now())
	e.SwitchGoesTo(c)
	if v := e.m.Versions(); v.LastTry != tried {
		t.Errorf("after a switch of Claude Code: %q", v.LastTry)
	}
	j := journalAt(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageBackup)
	e.SwitchGoesTo(j)
	if v := e.m.Versions(); v.Switch == nil || v.LastTry != "" {
		t.Errorf("during a switch: %+v, %q", v.Switch, v.LastTry)
	}
	n := convertEnv(t, setup{}, needsClaude("1.1.0"))
	n.w.fetching = true
	n.updateNow()
	n.claudeIs("", "there is none")
	n.m.src = nil
	if v := n.m.Versions(); v.LastTry != "" {
		t.Errorf("in a build that does not check: %q", v.LastTry)
	}
}

// A session's request that failed before its switch began is kept for that session, until it
// is told.
func TestARequestThatFailedBeforeItsSwitchIsKeptForWhoAsked(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{}, needsClaude("1.1.0"))
	if s, _ := e.m.Unbegun(); s != nil {
		t.Errorf("before one was asked for: %+v", s)
	}
	e.w.fetching = true
	if r := e.Tool("a", "cse_1", asked.ToolUpdate, struct{}{}); !r.OK {
		t.Fatalf("%+v", r.Error)
	}
	if s, _ := e.m.Unbegun(); s != nil {
		t.Errorf("under way: %+v", s)
	}
	e.claudeIs("", "there is none")
	s, told := e.m.Unbegun()
	if s == nil || s.To != "1.1.0" || s.Outcome != switchlog.OutcomeFailed || s.By.Folder != "a" || e.m.Why(s) != "nestbox 1.1.0 needs Claude Code 2.1.400 or newer: there is none" {
		t.Fatalf("%+v", s)
	}
	told()
	if s, _ := e.m.Unbegun(); s != nil {
		t.Errorf("told: %+v", s)
	}
	e.w.fetching = true
	e.updateNow()
	if !e.cancel() {
		t.Fatal("not cancelled")
	}
	if s, _ := e.m.Unbegun(); s != nil {
		t.Errorf("cancelled by the user: %+v", s)
	}
}

// Once a switch of Claude Code has taken the place of its record, the notes of a conversion
// are found by what is kept: of one that is done or stays, not of one that went back.
func TestTheNotesStayAfterASwitchOfClaudeCode(t *testing.T) {
	t.Parallel()
	for outcome, want := range map[string]int{switchlog.OutcomeDone: 1, switchlog.OutcomeFailed: 1, switchlog.OutcomeReturned: 0} {
		e := newEnv(t, setup{})
		if err := switchlog.WriteRecord(e.Layout, e.Clock, "sw-0", "1.0.0", []switchlog.Line{{What: "x", Entry: "y", Text: "Gone.", Tell: true}}); err != nil {
			t.Fatal(err)
		}
		j := journalAt(switchlog.KindConversion, switchlog.CallerInstall, switchlog.StageStart)
		j.ID, j.From, j.To = "sw-0", "0.9.0", "1.0.0"
		j.End(outcome, "", "", e.Clock.Now())
		e.SwitchGoesTo(j)
		c := &switchlog.Journal{ID: "sw-c", Caller: switchlog.CallerUpdate, Kind: switchlog.KindClaude, Claude: &switchlog.Claude{From: "2.1.1", To: "2.1.2"}}
		c.Begin("canary", e.Clock.Now())
		e.SwitchGoesTo(c)
		if l := e.m.Versions().LastSwitch; l == nil || l.To != "1.0.0" || len(l.Notes) != want {
			t.Errorf("%s: %+v", outcome, l)
		}
	}
}
