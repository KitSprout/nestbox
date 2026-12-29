package selfupdate

import (
	"slices"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
)

// A switch ends and starts what the keeper holds. A server that another holds is left as
// it is, so it neither shows that the new version works nor is interrupted.

func TestTheFirstServiceIsOneOfTheKeepers(t *testing.T) {
	t.Parallel()
	j := journalAt(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart)
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"docs", "web"}, journal: j, were: []string{"docs", "web"}, other: []string{"docs"}})
	if got, asked := e.running(), e.other.Asked(); !slices.Equal(got, []string{"web"}) || len(asked) != 0 {
		t.Fatalf("running %v, the other holder was asked %q", got, asked)
	}
	e.w.c.Publish(facts.SetOnline(ipc.Folder("docs"), facts.Verdict{State: "online"}))
	e.Settle()
	if got := e.judged(); len(got) != 0 {
		t.Fatalf("judged by a server that the keeper does not hold: %+v", got)
	}
	e.Advance(api.OnlineWait)
	if got := e.judged(); len(got) != 1 || got[0].Folder != "web" || got[0].OK {
		t.Errorf("told the keeper %+v", got)
	}

	// Where only such a one was online there is nothing to wait for.
	e = newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"docs", "web"}, journal: j, were: []string{"docs"}, other: []string{"docs"}})
	if got := e.judged(); !slices.Equal(got, []ipc.SwitchCanary{{OK: true}}) {
		t.Errorf("told the keeper %+v", got)
	}
}

func TestOnlyTurnsUnderTheKeepersServersAreInterrupted(t *testing.T) {
	t.Parallel()
	e := convertEnv(t, setup{folders: []string{"a", "b"}, other: []string{"b"}}, toOne())
	e.busy(true, "a", "b")
	e.updateRun(coredecl.UpdateArgs{})
	if p := e.progress(); !slices.Equal(p.Interrupts, []string{"a"}) {
		t.Errorf("interrupted: %+v", p)
	}
	// Another Claude Code first restarts every service, whoever holds it.
	e = convertEnv(t, setup{folders: []string{"a", "b"}, other: []string{"b"}}, needsClaude("1.1.0"))
	e.busy(true, "a", "b")
	e.updateRun(coredecl.UpdateArgs{})
	e.w.wanted.Begin()
	if p := e.progress(); !slices.Equal(p.Interrupts, []string{"a", "b"}) {
		t.Errorf("interrupted by another Claude Code: %+v", p)
	}
}

func TestTheKeeperIsReplacedOnceItsOwnFoldersAreIdle(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "1.1.0", plugin: "1.1.0", folders: []string{"a", "b"}, other: []string{"b"}})
	e.binAt("1.0.0")
	e.site.Publish("1.1.0", script("1.1.0"))
	e.busy(true, "a", "b")
	e.health("1.0.0", "1.1.0", nil)
	if len(e.upgrades(ipc.TypeUpgradeKeeper)) != 0 {
		t.Fatal("asked while a is busy")
	}
	e.busy(false, "a")
	e.health("1.0.0", "1.1.0", nil)
	if n := len(e.upgrades(ipc.TypeUpgradeKeeper)); n != 1 {
		t.Errorf("asked %d times once a is idle", n)
	}
}

// b's server ran when this version's warden began, with the plugin of the one before.
func TestAnUpdateCutsNoTurnInAServerThatTheKeeperDoesNotHold(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"now", "idle"} {
		e := updated(t, setup{update: "restart = \"" + mode + "\"\n", folders: []string{"a", "b"}, other: []string{"b"}})
		e.other.Asked()
		e.busy(false, core.EntryFolder, "a")
		e.busy(true, "b")
		e.health("1.0.0", "1.0.0", nil)
		e.Advance(specWait)
		if e.runs("a") != "1.1.0" {
			t.Errorf("%s: a runs %q", mode, e.runs("a"))
		}
		if got := e.other.Asked(); len(got) != 0 {
			t.Errorf("%s: asked %q while b is busy", mode, got)
		}
		e.busy(false, "b")
		if got := e.other.Asked(); !slices.Equal(got, []string{"restart b"}) {
			t.Errorf("%s: asked %q once b is idle", mode, got)
		}
	}
}
