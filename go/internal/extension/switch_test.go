package extension

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/switchlog"
)

// converting writes the journal of a switch that has begun to save the stored
// data.
func converting(t *testing.T, lay layout.Layout) {
	t.Helper()
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.4.1", To: "0.5.0"}
	j.Begin(switchlog.StageBackup, clock.Real().Now())
	if err := os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
}

// While the journal cannot be read nothing is changed either: the data may go
// back later.
func TestNothingIsChangedWhileTheJournalCannotBeRead(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	converting(t, lay)
	path := lay.SwitchJournal()
	if err := errors.Join(os.Remove(path), os.Symlink(path, path)); err != nil { // a link to itself: no user can read it
		t.Fatal(err)
	}
	if _, err := Lock(lay, clock.Real()); err == nil || !strings.HasPrefix(err.Error(), "nothing is changed: the journal of the last switch of versions cannot be read for now: ") {
		t.Errorf("a lock: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	free, err := Lock(lay, clock.Real()) // and the refused one has let the lock go
	if err != nil {
		t.Fatal(err)
	}
	free()
}

// A switch may begin while a command asks or prepares: what it wrote then would
// be lost when the data goes back, so it looks once more under the lock that the
// copy of the data takes too.
func TestNoStepWritesARecordOnceASwitchSavesTheData(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	m, err := manifest.Parse([]byte(extdir.WithEnv(`[{"name": "plain"}]`)), "0.3.0")
	if err != nil {
		t.Fatal(err)
	}
	m.Environment = nil
	if err := Save(lay, "old", Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.0.0", Previous: "0.9.0"}); err != nil {
		t.Fatal(err)
	}
	fetched := func() *Fetched {
		dir := filepath.Join(t.TempDir(), "code")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		return &Fetched{Version: "1.1.0", Dir: dir}
	}
	s := Steps{Lay: lay, Clock: clock.Real(), Host: manifest.ThisHost("0.3.0"), Out: &strings.Builder{}}
	s.BeforeData = func(string) error { converting(t, lay); return nil }
	under := func(what string, err error) {
		t.Helper()
		var u *UpdatingError
		if !errors.As(err, &u) || u.Journal.To != "0.5.0" {
			t.Errorf("%s: %v", what, err)
		}
	}
	under("the switch begins before an update is done", s.Update("old", Record{Version: "1.0.0"}, m, "1.0.0", fetched()))
	if b, _ := os.ReadFile(lay.ExtensionRecord("old")); recordVersion(b) != "1.0.0" {
		t.Errorf("record %s", b)
	}
	if _, err := os.Stat(lay.ExtensionVersion("old", "1.1.0")); !os.IsNotExist(err) {
		t.Errorf("the new version was left: %v", err)
	}
	under("taking it back", s.Update("old", Record{}, m, "1.0.0", nil))
	under("a lock", func() error { _, err := Lock(lay, clock.Real()); return err }())
	under("what is chosen for messages", SaveSending(lay, clock.Real(), "old", Sending{}))

	if err := os.Remove(lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	free := func() error { return nil }
	under("the switch begins while one is added", s.Install("new", Record{}, m, fetched(), func() error { converting(t, lay); return nil }))
	if _, err := os.Stat(lay.ExtensionRecord("new")); !os.IsNotExist(err) {
		t.Errorf("a record was written: %v", err)
	}
	if _, err := os.Stat(lay.ExtensionVersion("new", "1.1.0")); !os.IsNotExist(err) {
		t.Errorf("its code was left: %v", err)
	}
	if err := os.Remove(lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	if err := s.Install("new", Record{}, m, fetched(), free); err != nil { // the locks were let go
		t.Error(err)
	}

	// Nor does code stay whose record could not be written for another reason:
	// here the journal cannot be read any more.
	s.BeforeData = func(string) error { return os.Symlink(lay.SwitchJournal(), lay.SwitchJournal()) }
	if err := s.Update("old", Record{Version: "1.0.0"}, m, "1.0.0", fetched()); err == nil {
		t.Error("an update was recorded without the lock")
	}
	if _, err := os.Stat(lay.ExtensionVersion("old", "1.1.0")); !os.IsNotExist(err) {
		t.Errorf("the new version was left: %v", err)
	}
}

// An extension that was taken back has the later version as its previous one. An
// update to it that does not come to its end leaves that folder as it was, so
// that --back still goes there.
func TestAnUpdateThatEndsEarlyLeavesThePreviousVersion(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		environment bool // the version has one, whose preparation fails
		before      func(t *testing.T, lay layout.Layout) error
	}{
		"a switch begins": {before: func(t *testing.T, lay layout.Layout) error { converting(t, lay); return nil }},
		"its service does not stop": {before: func(*testing.T, layout.Layout) error {
			return errors.New("it runs on")
		}},
		"it is not prepared": {environment: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
			m, err := manifest.Parse([]byte(extdir.WithEnv(`[{"name": "plain", "setup": ["false"]}]`)), "0.3.0")
			if err != nil {
				t.Fatal(err)
			}
			if !c.environment {
				m.Environment = nil
			}
			rec := Record{Source: Source{Kind: FromGit, Address: "a"}, Version: "1.0.0", Previous: "1.1.0"}
			if err := Save(lay, "notes", rec); err != nil {
				t.Fatal(err)
			}
			prepared := filepath.Join(lay.ExtensionVersion("notes", "1.1.0"), "prepared")
			code := filepath.Join(t.TempDir(), "code")
			if err := errors.Join(os.MkdirAll(filepath.Dir(prepared), 0o700), os.WriteFile(prepared, []byte("before"), 0o600), os.MkdirAll(code, 0o700)); err != nil {
				t.Fatal(err)
			}
			s := Steps{Lay: lay, Clock: clock.Real(), Host: manifest.ThisHost("0.3.0"), Out: &strings.Builder{}}
			if c.before != nil {
				s.BeforeData = func(string) error { return c.before(t, lay) }
			}
			if err := s.Update("notes", rec, m, "1.0.0", &Fetched{Version: "1.1.0", Dir: code}); err == nil {
				t.Fatal("the update was done")
			}
			if b, err := os.ReadFile(prepared); string(b) != "before" {
				t.Errorf("the version to go back to: %v", err)
			}
		})
	}
}
