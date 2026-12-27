package selfupdate

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/switching"
)

// refuseUnwritten has the keeper refuse the switch it was sent last, at a
// moment in which the journal can be removed and not written: its place is a
// link to itself, which no write goes through.
func (e *env) refuseUnwritten() {
	e.T.Helper()
	path := e.Layout.SwitchJournal()
	if err := errors.Join(os.Remove(path), os.Symlink(path, path)); err != nil {
		e.T.Fatal(err)
	}
	m, ok := e.Keeper.Last(ipc.TypeSwitch)
	if !ok {
		e.T.Fatal("no switch was sent")
	}
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeAck, ID: m.ID, CID: m.CID,
		Error: "no space left on device", Code: switching.CodeNotRecorded})
	e.Settle()
	e.Keeper.Silent = false
}

// A disk that gets full between the journal and the keeper's answer: a
// journal without its result would count as handed on, and begin later with
// nobody there.
func TestASwitchWhoseRefusalCannotBeWrittenNeverBeginsByItself(t *testing.T) {
	t.Parallel()
	for name, send := range map[string]func(*env){
		"asked for now": func(e *env) {
			e.Keeper.Silent = true
			e.updateRun(coredecl.UpdateArgs{})
		},
		"left by an earlier warden": func(e *env) {
			j := &switching.Journal{ID: "sw-9", Caller: switching.CallerUpdate, Kind: switching.KindConversion, From: "1.0.0", To: "1.1.0"}
			j.Begin(switching.StageBackup, e.Clock.Now())
			if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
				t.Fatal(err)
			}
			e.Restart()
			e.Keeper.Silent = true
			e.health("1.0.0", "1.0.0", nil)
		},
	} {
		e := convertEnv(t, setup{}, toOne())
		if name != "asked for now" {
			e.Keeper.Trial = &ipc.KeeperTrial{Version: "1.0.0", Attempts: 1} // it is sent once this is over
		}
		send(e)
		e.Keeper.Trial = nil
		e.refuseUnwritten()
		if _, err := os.Lstat(e.Layout.SwitchJournal()); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: the journal is still there: %v", name, err)
		}
		if name == "asked for now" {
			if p := e.progress(); p.Outcome != outcomeFailed || p.Code != switching.CodeNotRecorded {
				t.Errorf("%s: %+v", name, p)
			}
		}
		if s := e.switchText(); !strings.HasSuffix(s, "; the switch to 1.1.0 failed (backup: no space left on device)") {
			t.Errorf("%s: shown as %q", name, s)
		}
		n := len(e.upgrades(ipc.TypeSwitch))
		e.Restart()
		e.Advance(time.Minute)
		if got := len(e.upgrades(ipc.TypeSwitch)); got != n {
			t.Errorf("%s: it was sent again after a restart", name)
		}
		ev := e.EventsOf("nestbox_rolled_back")
		if len(ev) != 1 || ev[0].What != "nestbox 1.1.0 was not switched to (backup: no space left on device); nestbox 1.0.0 goes on." {
			t.Errorf("%s: %+v", name, ev)
		}
	}
}

func TestAPeriodicCheckLeavesAnUpdateTakenUpAgainAlone(t *testing.T) {
	t.Parallel()
	for name, back := range map[string]bool{"the network comes back": true, "it does not": false} {
		e := convertEnv(t, setup{version: "0.4.1", update: hourly}, info("0.5.0", "0.5.0", "0.4.1"))
		e.busy("a", true) // the keeper is not replaced by itself while a turn runs
		e.binAt("0.4.0")
		e.health("0.4.0", "0.4.1", nil)
		e.updateRun(coredecl.UpdateArgs{})
		// The next check falls due between the first try and the second.
		e.m.st.LastCheck = e.Clock.Now().Add(resumeAgain/2 - time.Hour)
		e.m.saveState()
		src := e.m.src
		e.m.site.APIBase, e.m.site.DownloadBase = "http://127.0.0.1:1", "http://127.0.0.1:1"
		e.newKeeper()
		if back {
			e.m.src = src
		}
		e.Advance(resumeAgain - time.Second)
		if p := e.progress(); p.State != runChecking || !p.Begun {
			t.Errorf("%s: the check ended the update: %+v", name, p)
		}
		e.Advance(resumeTries * resumeAgain)
		p := e.progress()
		if back && (p.Outcome != outcomeStarted || e.journal() == nil) || !back && (p.Outcome != outcomeFailed || p.Code != codeCheckFailure) {
			t.Errorf("%s: %+v", name, p)
		}
		if !back { // the periodic checks go on after it
			e.m.src = src
			e.Advance(time.Hour)
			if e.m.st.Outcome != outcomeWaiting {
				t.Errorf("%s: no check since: %q", name, e.m.st.Outcome)
			}
		}
	}
}

func TestTheUpdateListShowsWhatEndedLast(t *testing.T) {
	t.Parallel()
	const switched = "1.1.0 needs 'nestbox update run'; switched from 1.1.0 on 2026-12-01"
	i := toOne()
	i.ClaudeMinimum = "2.1.400"
	back := func(e *env) *switching.Journal {
		j := &switching.Journal{ID: "sw-1", Caller: switching.CallerInstall, Kind: switching.KindConversion, From: "1.1.0", To: "1.0.0"}
		j.Begin(switching.StageStart, e.Clock.Now())
		return j
	}
	write := func(e *env, j *switching.Journal) {
		if err := switching.Write(e.Layout.SwitchJournal(), j); err != nil {
			t.Fatal(err)
		}
	}
	shows := func(when string, e *env, want string) {
		if s := e.switchText(); !strings.HasPrefix(s, want) {
			t.Errorf("%s: shown as %q", when, s)
		}
	}

	e := convertEnv(t, setup{}, i)
	j := back(e)
	j.End(switching.OutcomeDone, "", "", e.Clock.Now())
	write(e, j)
	e.Restart()
	e.Advance(time.Minute)
	e.updateRun(coredecl.UpdateArgs{})
	e.w.wanted.Done("there is none")
	e.Settle()
	shows("a try that failed after a switch", e, "1.1.0 needs 'nestbox update run'; the last try failed: nestbox 1.1.0 needs Claude Code 2.1.400")

	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	e.Restart()
	shows("a request dropped after a switch", e, "1.1.0 needs 'nestbox update run'; the update to 1.1.0 was dropped")

	// The keeper writes the end of a switch only after the warden's start.
	e = convertEnv(t, setup{}, i)
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	j = back(e)
	write(e, j)
	e.Restart()
	shows("a request dropped while a switch ends", e, "1.1.0 needs 'nestbox update run'; the update to 1.1.0 was dropped")
	e.Advance(time.Minute)
	j.End(switching.OutcomeDone, "", "", e.Clock.Now())
	write(e, j)
	shows("the switch has ended since", e, switched)

	// An install switches and returns while a request waits: the drop at the
	// start after it, some seconds later, does not hide why it returned.
	e = convertEnv(t, setup{}, i)
	e.w.c.Publish(facts.SetRestartBlock("backup", true))
	e.updateRun(coredecl.UpdateArgs{})
	e.Advance(time.Minute)
	e.ended("sw-2", func(j *switching.Journal) {
		j.Caller = switching.CallerInstall
		j.End(switching.OutcomeReturned, switching.CodeConvertFailed, "a table is damaged", e.Clock.Now())
	})
	e.Advance(2 * time.Second)
	e.Restart()
	shows("a switch returned while a request waited", e, "1.1.0 needs 'nestbox update run'; the switch to 1.1.0 failed (convert: a table is damaged)")
}

// The keeper's record that this version was rolled back ends an update taken
// up again while the site is being read for it; the next request is not left
// to a read that no longer counts.
func TestAnUpdateRunAfterOneTakenUpAgainHasFailedIsCheckedForAnew(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t)
	e.updateRun(coredecl.UpdateArgs{})
	e.newKeeper()
	r := e.m.newRun(switching.AskedBy{Type: switching.AskedTerminal})
	r.resumed, r.own, r.p.Begun, r.p.To = true, true, true, "0.5.0"
	e.m.findAgain(r)
	e.m.abandonCheck()
	e.m.fail(switching.CodeStartFailed, "it failed its trial")
	e.post(coredecl.OpUpdateNw, struct{}{}) // before the read is back
	e.Settle()
	if p := e.progress(); p.State == runChecking {
		t.Errorf("%+v", p)
	}
}

// An update run that joins an update taken up again ends with it, its options
// too: the periodic check after it counts as nobody's.
func TestTheOptionsOfAnUpdateRunEndWithTheUpdateItJoined(t *testing.T) {
	t.Parallel()
	e := oldKeeperEnv(t)
	e.updateRun(coredecl.UpdateArgs{})
	e.newKeeper()
	r := e.m.newRun(switching.AskedBy{Type: switching.AskedTerminal})
	r.resumed, r.own, r.p.Begun, r.p.To = true, true, true, "0.5.0"
	r.siteTries = resumeTries - 1 // its last try
	e.offline()
	e.m.findAgain(r)
	e.post(coredecl.OpUpdateNw, coredecl.UpdateArgs{Now: true}) // while the site is being read
	e.Settle()
	if p := e.progress(); p.Outcome != outcomeFailed || e.m.asked != nil {
		t.Errorf("%+v, options left %+v", p, e.m.asked)
	}
}
