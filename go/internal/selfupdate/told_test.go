package selfupdate

import (
	"strings"
	"testing"

	"nestbox/internal/switching"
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
	e.m.st.LastCheck, e.m.st.Outcome, e.m.st.Found = e.Clock.Now(), outcomeWaiting, "1.1.0"
	e.m.conversionFound(&conversion{Target: contentsOf(toOne())})
	e.Settle()
}

// ended leaves the journal of a switch to 1.1.0 as change makes it.
func (e *env) ended(id string, change func(*switching.Journal)) {
	e.T.Helper()
	j := &switching.Journal{ID: id, Caller: switching.CallerUpdate, Kind: switching.KindConversion, From: "1.0.0", To: "1.1.0"}
	j.Begin(switching.StageConvert, e.Clock.Now())
	change(j)
	if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
		e.T.Fatal(err)
	}
}

// afterSwitch is that host once its warden has started after a switch that
// ended as change says.
func afterSwitch(t *testing.T, change func(*switching.Journal)) *env {
	t.Helper()
	e := beforeSwitch(t)
	e.ended("sw-1", change)
	e.Restart()
	return e
}

func TestASwitchThatDidNotTakeIsToldOnce(t *testing.T) {
	t.Parallel()
	e := beforeSwitch(t)
	for name, c := range map[string]struct {
		change func(*env, *switching.Journal)
		what   string // the event's text; "" for none
		bad    bool   // the version is set aside
		shown  string // in the update list
	}{
		"it returned": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeReturned, switching.CodeConvertFailed, "a table is damaged", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: a table is damaged); nestbox 1.0.0 runs again.", true,
			"; the switch to 1.1.0 failed (convert: a table is damaged)"},
		"it returned without a word": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeReturned, switching.CodeStartFailed, "", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: it did not start); nestbox 1.0.0 runs again.", true,
			"; the switch to 1.1.0 failed (convert: it did not start)"},
		"it was cut off": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeReturned, switching.CodeCutOff, "", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: the switch was cut off); nestbox 1.0.0 runs again.", false,
			"1.1.0 needs 'nestbox update run'; the switch to 1.1.0 failed (convert: the switch was cut off)"},
		"the disk got full": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeReturned, switching.CodeNoSpace, "", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: too little free disk); nestbox 1.0.0 runs again.", false,
			"1.1.0 needs 'nestbox update run'; the switch to 1.1.0 failed (convert: too little free disk)"},
		"the journal could not be written": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeReturned, switching.CodeNotRecorded, "read-only file system", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: read-only file system); nestbox 1.0.0 runs again.", false,
			"1.1.0 needs 'nestbox update run'; the switch to 1.1.0 failed (convert: read-only file system)"},
		"an install returned": {func(e *env, j *switching.Journal) {
			j.Caller = switching.CallerInstall
			j.End(switching.OutcomeReturned, switching.CodeConvertFailed, "x", e.Clock.Now())
		}, "nestbox 1.1.0 could not take over (convert: x); nestbox 1.0.0 runs again.", false, "failed (convert: x)"},
		"the keeper refused it": {func(e *env, j *switching.Journal) {
			j.End(switching.OutcomeFailed, switching.CodeFileRefused, "the file is not the user's", e.Clock.Now())
		}, "nestbox 1.1.0 was not switched to (convert: the file is not the user's); nestbox 1.0.0 goes on.", false,
			"1.1.0 needs 'nestbox update run'; the switch to 1.1.0 failed (convert: the file is not the user's)"},
		"the user ended the install": {func(e *env, j *switching.Journal) {
			j.Caller = switching.CallerInstall
			j.End(switching.OutcomeFailed, switching.CodeCancelled, "", e.Clock.Now())
		}, "", false, "1.1.0 needs 'nestbox update run'; the switch to 1.1.0 was cancelled"},
		"it is under way": {func(*env, *switching.Journal) {}, "", false, ""},
		"one of Claude Code alone": {func(e *env, j *switching.Journal) {
			j.Kind = switching.KindClaude
			j.End(switching.OutcomeReturned, "", "", e.Clock.Now())
		}, "", false, ""},
	} {
		// One host reads each journal as its warden does at a start.
		n := len(e.EventsOf("nestbox_rolled_back"))
		clear(e.m.vers)
		e.waitsForOne()
		e.ended("sw-"+name, func(j *switching.Journal) { c.change(e, j) })
		e.m.tellSwitch()
		e.m.tellSwitch()
		e.Settle()
		ev := e.EventsOf("nestbox_rolled_back")[n:]
		if c.what == "" {
			if len(ev) != 0 || strings.Contains(e.switchText(), "failed") {
				t.Errorf("%s: %+v, shown as %q", name, ev, e.switchText())
			}
		} else if len(ev) != 1 || ev[0].What != c.what || ev[0].Fields["version"] != "1.1.0" {
			t.Errorf("%s: %+v", name, ev)
		}
		if v := e.m.vers["1.1.0"]; (v != nil && v.State == stateBad) != c.bad {
			t.Errorf("%s: the version is %+v", name, v)
		}
		if (e.waits() == "") != c.bad {
			t.Errorf("%s: %q waits", name, e.waits())
		}
		if s := e.switchText(); !strings.Contains(s, c.shown) {
			t.Errorf("%s: shown as %q", name, s)
		}
	}
}

// Over two starts of the warden, and with update run after them, which tries
// the version again whether it was set aside or not.
func TestASwitchThatDidNotTakeIsNotToldAgainAndIsTriedAgain(t *testing.T) {
	t.Parallel()
	for _, code := range []string{switching.CodeConvertFailed, switching.CodeCutOff} {
		e := afterSwitch(t, func(j *switching.Journal) { j.End(switching.OutcomeReturned, code, "", clockOf(t).Clock.Now()) })
		e.Restart()
		if n := len(e.EventsOf("nestbox_rolled_back")); n != 1 {
			t.Errorf("%s: %d events", code, n)
		}
		if v := e.m.vers["1.1.0"]; (v != nil && v.State == stateBad) != (code == switching.CodeConvertFailed) {
			t.Errorf("%s: the version is %+v", code, v)
		}
		if e.updateNow(); e.progress().To != "1.1.0" {
			t.Errorf("%s: update run does not try it again: %+v", code, e.progress())
		}
	}
}

// The keeper writes that a switch is done once this version's warden has said
// hello, so the warden finds the switch still under way at its start.
func TestASwitchToThisVersionIsShownAndOpensNothing(t *testing.T) {
	t.Parallel()
	j := &switching.Journal{}
	e := afterSwitch(t, func(at *switching.Journal) {
		at.From, at.To, at.Caller = "1.1.0", "1.0.0", switching.CallerInstall
		at.Begin(switching.StageStart, clockOf(t).Clock.Now())
		*j = *at
	})
	if s := e.switchText(); strings.Contains(s, "switched from") {
		t.Errorf("before it is done: shown as %q", s)
	}
	j.End(switching.OutcomeDone, "", "", e.Clock.Now())
	if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	for _, when := range []string{"once it is done", "after a restart"} {
		if n := len(e.EventsOf("nestbox_rolled_back")); n != 0 {
			t.Errorf("%s: %d events", when, n)
		}
		if s := e.switchText(); !strings.Contains(s, "; switched from 1.1.0 on 2026-12-01") {
			t.Errorf("%s: shown as %q", when, s)
		}
		e.Restart()
	}
}

func TestTheTryThatFailedIsShownInTheUpdateList(t *testing.T) {
	t.Parallel()
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
	e := convertEnv(t, setup{}, i)
	e.updateNow()
	if s := e.switchText(); s != "switching to 1.1.0" {
		t.Errorf("under way: shown as %q", s)
	}
	e.w.wanted.Done("there is none")
	e.Settle()
	if s := e.switchText(); s != "1.1.0 needs 'nestbox update run'; the last try failed: nestbox 1.1.0 needs Claude Code 2.1.400 or newer: there is none" {
		t.Errorf("shown as %q", s)
	}
}
