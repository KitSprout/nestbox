package selfupdate

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
)

// Another version may refuse a release that this one can read, as one with
// file names that only its release.json tells.
func TestAReleaseThatAnotherVersionRefusedIsReadAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.m.setVersion("1.1.0", stateRefused, "missing_assets", "")
	e.m.st.WardenVersion = "0.9.0" // the one that ran before this start
	e.m.saveState()
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"), info("1.0.1", "1.0.0", "1.0.0"))
	e.Restart()
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || !slices.Equal(e.tried(), []string{"1.0.1"}) {
		t.Fatalf("waits %q, tried %v", e.waits(), e.tried())
	}
}

func TestUpdateRunReadsARefusedReleaseAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{before: func(s *fakerelease.NestboxSite) {
		publish(s, info("1.1.0", "1.0.0", "1.0.0"))
		s.SetAsset("1.1.0", releases.InfoAsset, []byte("{}"))
	}})
	e.updateNow()
	if n := len(e.EventsOf("nestbox_update_refused")); n != 1 || len(e.tried()) != 0 {
		t.Fatalf("still wrong: %d records, tried %v", n, e.tried())
	}
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.updateNow()
	if !slices.Equal(e.tried(), []string{"1.1.0"}) {
		t.Fatalf("put right: tried %v, %+v", e.tried(), e.nestboxUpdate())
	}
}

// A development build has no version to hold against a release's minimum.
func TestAReleaseThatDescribesItselfWaitsWhereNoPartsVersionIsKnown(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{version: "dev"})
	e.Keeper.Version = "dev"
	e.Keeper.Hello()
	publish(e.site, info("1.1.0", "1.0.0", "1.0.0"))
	e.updateNow()
	if e.waits() != "1.1.0" || len(e.tried()) != 0 {
		t.Fatalf("waits %q, tried %v", e.waits(), e.tried())
	}
}

// The notice is judged again when a part catches up, also after the warden's
// own restart, and the site is not asked for it.
func TestTheNoticeClosesOnceTheOldestPartHasCaughtUp(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly, plugin: func(l layout.Layout) string { return l.NestboxPlugin("1.0.0") }})
	e.health("0.9.0", "1.0.0", nil)
	publish(e.site, info("1.1.0", "1.0.0", "0.9.0"))
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" {
		t.Fatalf("waits %q", e.waits())
	}
	asked := e.site.Hits("1.1.0", releases.InfoAsset)
	e.Restart()
	if e.waits() != "1.1.0" {
		t.Fatalf("with the keeper as it was, after a restart: waits %q", e.waits())
	}
	e.health("1.0.0", "1.0.0", nil)
	if e.waits() != "" || e.site.Hits("1.1.0", releases.InfoAsset) != asked {
		t.Fatalf("waits %q, release.json read %d times, before %d", e.waits(), e.site.Hits("1.1.0", releases.InfoAsset), asked)
	}
	if s := e.switchText(); s != "new version found" {
		t.Errorf("shown as %q", s)
	}
}

func TestAServiceBetweenTwoStartsCountsAmongTheRunningParts(t *testing.T) {
	t.Parallel()
	for _, state := range []string{ipc.StateRunning, ipc.StateExited, ipc.StateBackoff, ipc.StateStopped} {
		e := newEnv(t, setup{plugin: func(l layout.Layout) string { return l.NestboxPlugin("0.9.0") }})
		e.Keeper.Report(ipc.ServiceProc{Folder: "a", State: state, SpecID: e.w.c.Facts().SpecID("a")})
		e.Keeper.Report(ipc.ServiceProc{Folder: "entry", State: ipc.StateStopped})
		e.Settle()
		want := "0.9.0"
		if state == ipc.StateStopped {
			want = "1.0.0"
		}
		if got := e.m.oldestPart(); got != want {
			t.Errorf("%s: the oldest part is %s, want %s", state, got, want)
		}
	}
}

func TestUpdateRunInOffModeBeforeTheKeepersHelloIsCarriedOutAfterIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{silent: true, update: "nestbox = \"off\"\n",
		before: func(s *fakerelease.NestboxSite) { publish(s, info("1.1.0", "1.0.0", "0.9.0")) }})
	e.updateNow()
	if e.site.Hits("1.1.0", "SHA256SUMS") != 0 {
		t.Fatal("checked before the keeper's hello")
	}
	e.W.KeeperMessage(ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "0.9.0", KnownGoodWarden: "1.0.0"})
	e.Settle()
	if e.waits() != "1.1.0" {
		t.Fatalf("waits %q, %+v", e.waits(), e.nestboxUpdate())
	}
}
