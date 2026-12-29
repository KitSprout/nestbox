package nestbox

import (
	"slices"
	"testing"
	"time"

	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/versions/choice"
)

// Another version may refuse a release that this one can read, as one with
// file names that only its release.json tells.
func TestAReleaseThatAnotherVersionRefusedIsReadAnew(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: hourly})
	e.m.setVersion("1.1.0", choice.StateRefused, "missing_assets", "")
	e.m.st.WardenVersion = "0.9.0" // the one that ran before this start
	e.m.saveState()
	publish(e.site, info("1.1.0", "1.1.0", "1.0.0"), info("1.0.1", "1.0.0", "1.0.0"))
	e.Restart()
	e.Advance(time.Hour)
	if e.waits() != "1.1.0" || !slices.Equal(e.tried(), []string{"1.0.1"}) {
		t.Fatalf("waits %q, tried %v", e.waits(), e.tried())
	}
}

// A new version comes to its first start once: what it forgets then is stored
// with the note that it ran, or neither is.
func TestTheRefusedReleasesAreForgottenAtALaterStartWhereTheFirstCouldNotStoreIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t, setup{update: "nestbox = \"off\"\n"})
	e.m.setVersion("1.1.0", choice.StateRefused, "missing_assets", "")
	e.m.st.WardenVersion = "0.9.0"
	e.m.saveState()
	sql := func(stmt string) {
		t.Helper()
		if err := e.w.c.Tx(func(tx *store.Tx) error { _, err := tx.Exec(stmt); return err }); err != nil {
			t.Fatal(err)
		}
	}
	sql(`CREATE TRIGGER keep BEFORE DELETE ON selfupdate_versions BEGIN SELECT RAISE(ABORT, 'no'); END`)
	e.Restart()
	sql(`DROP TRIGGER keep`)
	e.Restart()
	e.m.vers = map[string]*version{}
	if err := e.m.load(); err != nil || e.m.vers["1.1.0"] != nil || e.m.st.PrevWarden != "0.9.0" {
		t.Fatalf("%v, %+v, before it %q", err, e.m.vers["1.1.0"], e.m.st.PrevWarden)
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
	e := newEnv(t, setup{update: hourly, plugin: "1.0.0"})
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
	e := newEnv(t, setup{plugin: "0.9.0"})
	for _, state := range []string{ipc.StateRunning, ipc.StateExited, ipc.StateBackoff, ipc.StateStopped} {
		e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("a"), State: state, SpecID: e.w.c.Facts().SpecID(ipc.Folder("a"))})
		e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("entry"), State: ipc.StateStopped})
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
