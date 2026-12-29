package core_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

func TestAWardenOnADatabaseForANewerReaderManagesNothingAndSaysWhy(t *testing.T) {
	started := false
	m := &testModule{name: "feature", start: func(core.Core) error { started = true; return nil }}
	h := coretest.New(t, coretest.Options{Reader: 1, WaysOut: func(n *store.NewerError) string { return "Bring " + n.WrittenBy + "." }, Before: func(lay layout.Layout) {
		if err := os.MkdirAll(lay.Data+"/state", 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(lay, store.Options{Reader: 2, Version: "9.0.0"})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		err = db.Migrate(store.Module{Name: "future", Migrations: []decl.Migration{
			{Version: 1, SQL: "CREATE TABLE future_things (x INTEGER)", MinReader: 2}}})
		if err != nil {
			t.Fatal(err)
		}
	}}, m)
	if h.W.Newer() == nil || started {
		t.Fatalf("newer %v, module started %v", h.W.Newer(), started)
	}
	r := h.Call(coretest.Terminal(), true, coredecl.OpList, nil)
	if r.OK || r.Error.Code != "database_newer" || r.Error.Where != "Bring 9.0.0." {
		t.Fatalf("answer %+v", r)
	}
	// The keeper still gets the hello, and nothing of the desired state.
	if _, ok := h.Keeper.Last("hello"); !ok {
		t.Fatal("no hello")
	}
	h.Keeper.Hello()
	h.Settle()
	if _, ok := h.Keeper.Last("set_state"); ok {
		t.Fatal("a desired state was sent")
	}
	if len(h.Logs.Find("core", "core.start", "database_newer", "")) != 1 {
		t.Fatal("not logged once")
	}
	// Once the user has moved the database away the next warden goes on without it.
	h.Advance(time.Minute)
	if h.W.Exiting() {
		t.Error("ended while the database is there")
	}
	if err := os.Rename(h.Layout.DB(), h.Layout.DB()+".moved"); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Minute)
	if !h.W.Exiting() {
		t.Error("the warden goes on over a database that was moved away")
	}
}

func TestAWardenOnAnEarlierBuildsDatabaseManagesNothingAndSaysWhatToDo(t *testing.T) {
	started := false
	m := &testModule{name: "feature", start: func(core.Core) error { started = true; return nil }}
	h := coretest.New(t, coretest.Options{Reader: 1, Before: func(lay layout.Layout) {
		if err := os.MkdirAll(lay.Data+"/state", 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := store.Open(lay, store.Options{Reader: 1, Version: "0.1.0"})
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.Tx(context.Background(), func(tx *store.Tx) error {
			_, err := tx.Exec(`UPDATE schema SET version = 1 WHERE module = 'store'`)
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}}, m)
	if started {
		t.Fatal("a module started")
	}
	r := h.Call(coretest.Terminal(), true, coredecl.OpList, nil)
	if r.OK || r.Error.Code != "data_too_old" || !strings.Contains(r.Error.Message, "nestbox 1.0.0") ||
		!strings.Contains(r.Error.Message, "no release converts this data") || !strings.Contains(r.Error.Where, h.Layout.Data) || strings.Contains(r.Error.Error(), "purge") {
		t.Fatalf("answer %+v", r)
	}
	h.Keeper.Hello()
	h.Settle()
	if _, ok := h.Keeper.Last("set_state"); ok {
		t.Fatal("a desired state was sent")
	}
	if len(h.Logs.Find("core", "core.start", "data_too_old", "")) != 1 {
		t.Fatal("not logged once")
	}
}

// Data that this version would have to convert: it manages nothing until a
// switch has converted it, and says who wrote the data, which version runs and
// what to do.
func TestAWardenOnDataOfAnEarlierFormManagesNothingAndSaysWhatToDo(t *testing.T) {
	t.Parallel()
	h := coretest.New(t, coretest.Options{Version: "0.5.0", Reader: 2, Before: func(lay layout.Layout) {
		coretest.PlantJournal(t, lay, journalOf(switchlog.KindConversion, switchlog.CallerUpdate, switchlog.StageStart))
		db, err := store.Open(lay, store.Options{Reader: 1, Version: "0.4.1"})
		if err != nil {
			t.Fatal(err)
		}
		db.Close()
	}})
	for _, c := range []core.Caller{coretest.Terminal(), coretest.ToolOf("entry", "cse_1"), coretest.HookOf("entry", "cse_1", "Stop")} {
		r := h.Call(c, false, coredecl.OpList, nil)
		if r.OK || r.Error.Code != "database_older" {
			t.Fatalf("%s: %+v", c.Class, r)
		}
		for _, part := range []string{"nestbox 0.4.1 in form 1", "nestbox 0.5.0 uses form 2", "'nestbox install'"} {
			if !strings.Contains(r.Error.Error(), part) {
				t.Errorf("%q lacks %q", r.Error.Error(), part)
			}
		}
	}
	if _, ok := h.Keeper.Last("hello"); !ok {
		t.Error("no hello")
	}
	if _, ok := h.Keeper.Last("set_state"); ok {
		t.Error("a desired state was sent")
	}
	if c, _ := h.Keeper.Last("switch_canary"); c.Canary == nil || c.Canary.OK || c.Canary.Reason != "database_older" {
		t.Errorf("the start of the switch: %+v", c.Canary)
	}
	if len(h.Logs.Find("core", "core.start", "database_older", "")) != 1 {
		t.Error("not logged once")
	}
}

// A lost database whose copies may not be read: the warden begins nothing anew, says
// what to do, and ends once it is done, so that the next one takes the copy.
func TestAWardenWithoutItsCopiesWaitsForThem(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	vault := filepath.Join(t.TempDir(), "vault")
	t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
	h := coretest.New(t, coretest.Options{Before: func(lay layout.Layout) {
		if err := errors.Join(os.MkdirAll(filepath.Join(vault, "backups"), 0o700), os.MkdirAll(filepath.Dir(lay.DB()), 0o700),
			os.Symlink(filepath.Join(vault, "backups"), lay.DBBackups()), os.Chmod(vault, 0)); err != nil {
			t.Fatal(err)
		}
	}})
	r := h.Call(coretest.Terminal(), true, coredecl.OpList, nil)
	if r.OK || r.Error.Code != "copies_unreadable" || !strings.Contains(r.Error.Message, h.Layout.DBBackups()) || !strings.Contains(r.Error.Where, "chmod -R u+rwX") {
		t.Fatalf("answer %+v", r)
	}
	if _, ok := h.Keeper.Last("hello"); !ok {
		t.Error("no hello")
	}
	h.Advance(time.Minute)
	if h.W.Exiting() {
		t.Error("ended while the copies may not be read")
	}
	if _, err := os.Stat(h.Layout.DB()); err == nil {
		t.Error("a database was begun")
	}
	if err := os.Chmod(vault, 0o700); err != nil {
		t.Fatal(err)
	}
	h.Advance(time.Minute)
	if !h.W.Exiting() {
		t.Error("the warden goes on without its database")
	}
	if len(h.Logs.Find("core", "core.start", "copies_unreadable", "")) != 1 {
		t.Error("not logged once")
	}
}

func TestADamagedDatabaseIsRecordedAsStateRestored(t *testing.T) {
	h := coretest.New(t, coretest.Options{NoKeeper: true, Before: func(lay layout.Layout) {
		if err := os.MkdirAll(lay.Data+"/state", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lay.DB(), []byte("this is not a database at all, not even close......."), 0o600); err != nil {
			t.Fatal(err)
		}
	}})
	ev := h.EventsOf("state_restored")
	if len(ev) != 1 || ev[0].Fields["cause"] != "corrupt" {
		t.Fatalf("events %+v", ev)
	}
}

// Each recovery of the database is a matter of its own: one recorded and
// acknowledged before does not keep a later one from being recorded.
func TestALaterRecoveryIsRecordedAfterAnEarlierOneWasAcknowledged(t *testing.T) {
	damage := func(lay layout.Layout) {
		if err := os.MkdirAll(lay.Data+"/state", 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(lay.DB(), []byte("this is not a database at all, not even close......."), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	h := coretest.New(t, coretest.Options{NoKeeper: true, Before: damage})
	ev := h.EventsOf("state_restored")
	if len(ev) != 1 {
		t.Fatalf("events %+v", ev)
	}
	if err := h.W.Events().Ack(t.Context(), ev[0].ID, "the terminal"); err != nil {
		t.Fatal(err)
	}
	h.Advance(24 * time.Hour) // the daily copy, with the acknowledgement in it
	h.W.Close()
	damage(h.Layout)
	h.Restart()
	ev = h.EventsOf("state_restored")
	if len(ev) != 2 || ev[1].State != "open" || ev[1].Fields["from"] == "" {
		t.Fatalf("after the second recovery: %+v", ev)
	}
}

func TestAModuleReadsTheHostTheVersionAndTheLimitsOfItsEnvironment(t *testing.T) {
	m := &testModule{name: "limited", declare: func(d *decl.Decl) {
		d.Limit(decl.Limit{Name: "mac_only", Text: "A rule that holds on macOS only.", Environments: []string{"macos"}},
			decl.Limit{Name: "unraid_only", Text: "A rule of Unraid.", Environments: []string{"unraid"}},
			decl.Limit{Name: "everywhere", Text: "A rule of every host."})
	}}
	h := coretest.New(t, coretest.Options{Env: layout.MacOS, Host: "mini", Version: "3.4.5"}, m)
	if m.c.Host() != "mini" || m.c.Version() != "3.4.5" || m.c.Environment() != "macos" ||
		m.c.Layout().Data != h.Layout.Data {
		t.Fatalf("host %q version %q environment %q layout %q", m.c.Host(), m.c.Version(),
			m.c.Environment(), m.c.Layout().Data)
	}
	var got []string
	for _, l := range m.c.Limits() {
		got = append(got, l.Name)
	}
	slices.Sort(got)
	want := []string{"commands_bypass_confirmation", "dontask_entry_confirms_by_terminal", "everywhere", "mac_only"}
	if !slices.Equal(got, want) {
		t.Fatalf("limits %v, want %v", got, want)
	}
}

// hostNameModule declares the host name setting as the folder list
// does, and emits an event at start.
func hostNameModule() *testModule {
	key := settings.String("host_name", "from-host", decl.Host, settings.Doc("The host's name."))
	code := events.Define("host_test", events.Record, events.Doc("An event to see the host it is recorded under."))
	return &testModule{name: "names", declare: func(d *decl.Decl) { d.Key(key); d.Code(code) },
		start: func(c core.Core) error {
			key.Get(c.Settings())
			c.Emit(code, events.Occurrence{What: "Started."})
			return nil
		}}
}

func hostSettings(t *testing.T, text string) *settings.Set {
	t.Helper()
	reg, err := settings.NewRegistry(settings.String("host_name", "", decl.Host, settings.Doc("The name.")))
	if err != nil {
		t.Fatal(err)
	}
	set, rep := reg.Parse(map[settings.File][]byte{settings.HostFile: []byte(string(settings.NewFile(settings.HostFile)) + text)})
	if set == nil {
		t.Fatalf("settings: %v", rep.Problems)
	}
	return set
}

func TestTheHostNameSettingNamesTheHostAndItsEvents(t *testing.T) {
	t.Run("set", func(t *testing.T) {
		m := hostNameModule()
		h := coretest.New(t, coretest.Options{Host: "box", Settings: hostSettings(t, "host_name = \"studio\"\n")}, m)
		if got := m.c.Host(); got != "studio" {
			t.Fatalf("host %q", got)
		}
		if ev := h.EventsOf("host_test"); len(ev) != 1 || ev[0].Host != "studio" {
			t.Fatalf("events %+v", ev)
		}
	})
	t.Run("its default", func(t *testing.T) {
		m := hostNameModule()
		coretest.New(t, coretest.Options{Host: "box"}, m)
		if got := m.c.Host(); got != "from-host" {
			t.Fatalf("host %q", got)
		}
	})
}

// An event that is open when the host gets another name is still closed when
// its cause clears after the next start, already while the modules start.
func TestAnOpenEventOfTheHostsFormerNameIsClosedWhenItsCauseClears(t *testing.T) {
	name, cleared := "box", false
	code := events.Define("host_waits", events.Action, events.Doc("An event that waits."))
	m := &testModule{name: "names", declare: func(d *decl.Decl) {
		d.Key(settings.String("host_name", name, decl.Host, settings.Doc("The host's name.")))
		d.Code(code)
	}, start: func(c core.Core) error {
		for _, key := range []string{"", c.Host()} { // some name the host itself as their matter
			if cleared {
				c.Resolve(code, "", key)
			} else {
				c.Emit(code, events.Occurrence{Key: key, What: "It waits.", ToDo: "Do it."})
			}
		}
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, m)
	name = "studio"
	h.Restart()
	if ev := h.EventsOf("host_waits"); len(ev) != 2 || ev[0].Host != "studio" || ev[1].Host != "studio" || ev[0].State != events.Open || ev[1].State != events.Open {
		t.Fatalf("after the new name: %+v", ev)
	}
	name, cleared = "attic", true
	h.Restart()
	if ev := h.EventsOf("host_waits"); len(ev) != 2 || ev[0].State != events.Closed || ev[1].State != events.Closed {
		t.Fatalf("once its cause cleared: %+v", ev)
	}
}

func TestAModuleGetsTheWardensClock(t *testing.T) {
	var got time.Time
	m := &testModule{name: "feature", start: func(c core.Core) error { got = c.Clock().Now(); return nil }}
	h := coretest.New(t, coretest.Options{NoKeeper: true}, m)
	if !got.Equal(coretest.Start) || !h.Clock.Now().Equal(coretest.Start) {
		t.Fatalf("clock read %v", got)
	}
}
