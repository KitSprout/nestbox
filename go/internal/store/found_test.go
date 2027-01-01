package store

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// One confirmed copy ahead of this program decides, whatever the others state;
// else the one furthest behind does.
func TestTheFormOfConfirmedCopiesThatDiffer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		host, folders string
		want          int
	}{
		"one ahead, one behind": {"schema = 9\n", "schema = 1\n", 9},
		"one behind":            {"schema = 2\n", "schema = 1\n", 1},
		"none behind":           {"schema = 2\n", "", 2},
	} {
		lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
		if err := os.MkdirAll(lay.Confirmed(), 0o700); err != nil {
			t.Fatal(err)
		}
		for f, text := range map[string]string{"host.toml": c.host, "folders.toml": c.folders} {
			if err := os.WriteFile(filepath.Join(lay.Confirmed(), f), []byte(text), 0o600); text != "" && err != nil {
				t.Fatal(err)
			}
		}
		if got, err := SettingsForm(lay, decl.Found{Present: true, Form: Form}); err != nil || got.Form != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}

// A database that cannot be read is not taken for a damaged one: nothing is
// set aside, and no copy takes its place.
func TestADatabaseThatCannotBeReadIsNotSetAside(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	db, err := Open(lay, Options{Reader: Form, Version: "1.0.0"})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	db.Close()
	for _, side := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(lay.DB() + side)
	}
	if err := os.Mkdir(lay.DB(), 0o700); err != nil { // a read of it fails, as of a bad disk
		t.Fatal(err)
	}
	if db, err := Open(lay, Options{Reader: Form, Version: "1.0.0"}); err == nil {
		db.Close()
		t.Error("a copy took its place")
	}
	if fi, err := os.Stat(lay.DB()); err != nil || !fi.IsDir() {
		t.Errorf("it was set aside: %v", err)
	}
	if aside, _ := filepath.Glob(lay.DB() + ".corrupt-*"); len(aside) > 0 {
		t.Errorf("set aside as %v", aside)
	}
}
