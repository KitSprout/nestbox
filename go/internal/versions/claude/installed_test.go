package claude

import (
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

const (
	tooOldV = "2.1.338"
	wardenV = "1.0.0" // of these tests
)

// brought is the journal of an install to the version to that brought newV along.
func brought(to string, change func(*switchlog.Journal)) *switchlog.Journal {
	j := &switchlog.Journal{ID: "a-switch", Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, From: "0.9.0", To: to,
		OnFailure: switchlog.OnFailureReport, Claude: &switchlog.Claude{From: tooOldV, To: newV}, AskedBy: &switchlog.Asker{Type: switchlog.AskedByTerminal}}
	j.Begin(switchlog.StageStart, time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	if change != nil {
		change(j)
	}
	return j
}

// installedEnv is a host whose Claude Code in use is inUse, on which a warden starts with
// the journal j; there says whether newV is on the disk.
func installedEnv(t *testing.T, inUse string, there bool, j *switchlog.Journal) *env {
	t.Helper()
	return newEnv(t, setup{world: func(w *world) { w.installV = inUse }, before: func(l layout.Layout) {
		plant(t, l, tooOldV, content(tooOldV))
		if there {
			plant(t, l, newV, content(newV))
		}
		coretest.PlantJournal(t, l, j)
	}})
}

// The version that an install brought along is in use from the warden's start on, and every
// service starts on it at once; the one before stays as the previous one, and the end is
// kept with who asked.
func TestTheVersionThatAnInstallBroughtAlongIsUsedAtOnce(t *testing.T) {
	t.Parallel()
	e := installedEnv(t, tooOldV, true, brought(wardenV, nil))
	for _, f := range []string{core.EntryFolder, "a", "b"} {
		if e.exeOf(f) != e.Layout.ClaudeExe(newV) || len(e.W.Holds(ipc.Folder(f))) != 0 {
			t.Errorf("%s has %q, holds %+v", f, e.exeOf(f), e.W.Holds(ipc.Folder(f)))
		}
	}
	if e.versionState(newV) != items.InUse || e.versionState(tooOldV) != items.Verified || e.m.previous != tooOldV || !e.m.ro.Over() {
		t.Errorf("states %s, %s, the previous one %s, rollout %+v", e.versionState(newV), e.versionState(tooOldV), e.m.previous, e.m.ro)
	}
	if l := e.m.last; l == nil || l.From != tooOldV || l.To != newV || l.Outcome != switchlog.OutcomeDone || l.By == nil || l.By.Type != switchlog.AskedByTerminal {
		t.Errorf("the last switch is %+v", l)
	}
	for _, ev := range e.EventsOf("claude_unavailable") {
		if ev.State == "open" {
			t.Errorf("told is %+v", ev)
		}
	}
	// Damage is known by the content that it had.
	e.Advance(time.Minute)
	if e.m.vers[newV].SHA != sum(content(newV)) || e.m.vers[newV].VerifiedAt.IsZero() {
		t.Errorf("kept is %+v", e.m.vers[newV])
	}
}

// Nothing is taken from the journal where the one in use will do, the version is not there
// or is too old itself, or the switch was another one.
func TestNothingElseIsTakenFromTheJournalOfASwitch(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		inUse   string
		missing bool
		to      string
		change  func(*switchlog.Journal)
	}{
		"the one in use will do":    {inUse: oldV, to: wardenV},
		"it is gone":                {inUse: tooOldV, missing: true, to: wardenV},
		"it is too old itself":      {inUse: "2.1.330", to: wardenV, change: func(j *switchlog.Journal) { j.Claude.To = tooOldV }},
		"none came along":           {inUse: tooOldV, to: wardenV, change: func(j *switchlog.Journal) { j.Claude = nil }},
		"to another nestbox":        {inUse: tooOldV, to: "9.9.9"},
		"an update, not an install": {inUse: tooOldV, to: wardenV, change: func(j *switchlog.Journal) { j.Caller = switchlog.CallerUpdate }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := installedEnv(t, c.inUse, !c.missing, brought(c.to, c.change))
			if e.m.active != c.inUse || e.m.last != nil {
				t.Errorf("in use is %s, the last switch %+v", e.m.active, e.m.last)
			}
		})
	}
}

// A rollout that was under way is over with it, and a version that was refused before counts
// as a sound one; both hold at the next start too.
func TestTheVersionBroughtAlongTakesThePlaceOfARolloutUnderWay(t *testing.T) {
	t.Parallel()
	const other = "2.1.352"
	e := belowEnv(t, func(w *world) {
		w.rows = []string{`('` + newV + `', 'refused', 'hash_mismatch', 'a mark', NULL, 0)`}
	})
	e.publish(other)
	e.updateNow()
	e.Settle()
	if e.m.ro.Version != other {
		t.Fatalf("no rollout is under way: %+v", e.m.ro)
	}
	plant(t, e.Layout, newV, content(newV))
	coretest.PlantJournal(t, e.Layout, brought(wardenV, nil))
	for range 2 {
		e.RestartKeeper() // as in a switch, which starts every service anew
		e.Advance(time.Minute)
		if !e.m.ro.Over() || e.m.active != newV || e.versionState(other) == items.Trial || e.exeOf("a") != e.Layout.ClaudeExe(newV) {
			t.Errorf("in use is %s, %s is %s, the rollout %+v; a has %q, holds %+v", e.m.active, other, e.versionState(other), e.m.ro, e.exeOf("a"), e.W.Holds(ipc.Folder("a")))
		}
		if v := e.m.vers[newV]; v.SHA != sum(content(newV)) || v.VerifiedAt.IsZero() {
			t.Errorf("kept is %+v", v)
		}
	}
}
