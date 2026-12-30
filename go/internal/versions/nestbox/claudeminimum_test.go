package nestbox

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
)

// overClaude is a release that the host comes to with its services running, and whose
// services need a newer Claude Code than the one in use.
func overClaude(version string) releases.Info {
	i := info(version, "1.0.0", "1.0.0")
	i.ClaudeMinimum = "2.1.400"
	return i
}

func (e *env) waitsFor(t *testing.T, when, text string) {
	t.Helper()
	ev := e.EventsOf("nestbox_update_waiting")
	if len(ev) == 0 || ev[len(ev)-1].Text() != text || e.waits() != "1.1.0" {
		t.Errorf("%s: %+v", when, ev)
	}
	if got := e.switchText(); got != "1.1.0 needs Claude Code 2.1.400 or newer" {
		t.Errorf("%s: shown as %q", when, got)
	}
	if n := e.site.Hits("1.1.0", fakerelease.Named("1.1.0")); n != 0 || len(e.tried()) != 0 {
		t.Errorf("%s: fetched %d times, tried %v", when, n, e.tried())
	}
}

// Such a release is not taken by itself, nor fetched, while no Claude Code that is new enough
// comes along: a service would not start any more.
func TestAReleaseThatNeedsANewerClaudeCodeIsNotTakenByItselfWithoutOne(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.w.claudeOff = true
	publish(e.site, overClaude("1.1.0"))
	e.Advance(time.Hour)
	const off = "nestbox 1.1.0 is available and needs Claude Code 2.1.400 or newer, and update.claude is off: run 'nestbox update' to update both."
	e.waitsFor(t, "with its updates off", off)
	e.Restart()
	e.Advance(3 * time.Hour)
	e.waitsFor(t, "after a restart and later checks", off)
	if u := e.nestboxUpdate(); u["last_outcome"] != api.OutcomeWaiting || u["last_reason"] != api.ReasonClaudeMinimum {
		t.Errorf("%+v", u)
	}
	e.w.c.Publish(facts.SetClaudeInUse("2.1.400"))
	e.Settle()
	e.Advance(time.Minute)
	if e.waits() != "" || !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("once one is in use: %q waits, tried %v", e.waits(), e.tried())
	}
}

// Where one may come before long nothing is told: Claude Code's own check is made sooner. One
// that comes goes along, and why none does is told.
func TestAReleaseThatNeedsANewerClaudeCodeLooksForOneFirst(t *testing.T) {
	t.Parallel()
	begin := func() *env {
		e := newEnv(t, setup{update: hourly})
		e.w.why = "the newest on the channel latest is 2.1.350"
		publish(e.site, overClaude("1.1.0"))
		e.w.checking = true
		e.Advance(time.Hour)
		if e.waits() != "" || len(e.tried()) != 0 || e.switchText() != "1.1.0 needs Claude Code 2.1.400 or newer" {
			t.Fatalf("while it is looked for: %q waits, tried %v, shown as %q", e.waits(), e.tried(), e.switchText())
		}
		return e
	}
	e := begin()
	e.w.checking, e.w.comes = false, "2.1.401"
	e.Advance(2 * time.Minute)
	if e.waits() != "" || !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("one comes: %q waits, tried %v", e.waits(), e.tried())
	}
	if j := e.journal(); j == nil || j.Claude == nil || j.Claude.To != "2.1.401" {
		t.Errorf("the journal: %+v", j)
	}

	e = begin()
	e.w.checking = false
	e.Advance(2 * time.Minute)
	e.waitsFor(t, "none comes", "nestbox 1.1.0 is available and needs Claude Code 2.1.400 or newer, and none comes along (the newest on the channel latest is 2.1.350): it is taken once there is one; 'nestbox update' tries at once.")
	e.claudeIs("2.1.401", "")
	e.Advance(time.Minute)
	if e.waits() != "" || !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Errorf("one comes later: %q waits, tried %v", e.waits(), e.tried())
	}

	e = newEnv(t, setup{update: hourly})
	publish(e.site, overClaude("1.1.0"))
	e.w.why = "the newest on the channel latest is 2.1.300"
	e.Advance(time.Hour)
	if e.w.looks != 1 {
		t.Errorf("its check was made sooner %d times", e.w.looks)
	}
	e.Advance(3 * time.Hour)
	if e.w.looks != 1 {
		t.Errorf("and with each later check, %d times", e.w.looks)
	}
}

// One that came along and did not work is gone again before the update has its turn.
func TestAnUpdateThatWaitsForAJobLooksAgainWhetherItsClaudeCodeStillComes(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.w.comes, e.w.why = "2.1.401", "2.1.401 did not work here"
	e.job("backup", true)
	publish(e.site, overClaude("1.1.0"))
	e.Advance(time.Hour)
	e.wantUpgrades("during the backup", 0)
	e.w.comes = ""
	e.job("backup", false)
	e.wantUpgrades("without the Claude Code", 0)
	if e.waits() != "1.1.0" || e.journal() != nil {
		t.Errorf("%q waits, the journal is %+v", e.waits(), e.journal())
	}
}

// One notice is open for the host: that of the highest release.
func TestOneNoticeIsOpenForTheHighestReleaseThatWaits(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.w.claudeOff = true
	publish(e.site, overClaude("1.1.0"))
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" {
		t.Fatalf("%q waits", e.waits())
	}
	publish(e.site, info("1.2.0", "1.2.0", "1.0.0"))
	e.Advance(time.Hour)
	if e.waits() != "1.2.0" || e.switchText() != "1.2.0 needs 'nestbox update'" {
		t.Errorf("%q waits, shown as %q", e.waits(), e.switchText())
	}
	e.site.Withdraw("1.2.0")
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" {
		t.Errorf("once it is gone %q waits", e.waits())
	}
}

// Where the services of some folders are the only older part, the notice names them, and
// their restart ends it.
func TestTheFoldersThatMakeAStopNecessaryAreNamed(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, plugin: "0.9.0"})
	e.health("1.0.0", "1.0.0")
	publish(e.site, info("1.1.0", "1.0.0", "0.9.0"))
	e.Advance(time.Hour)
	ev := e.EventsOf("nestbox_update_waiting")
	if len(ev) != 1 || ev[0].Fields["folders"] == "" || ev[0].Fields["folders"] != "entry, a" && ev[0].Fields["folders"] != "a, entry" {
		t.Errorf("%+v", ev)
	}
	e.health("0.9.0", "1.0.0")
	e.Advance(time.Hour)
	if ev = e.EventsOf("nestbox_update_waiting"); ev[len(ev)-1].Fields["folders"] != "" {
		t.Errorf("with an older keeper: %+v", ev)
	}
}
