package extension

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// loopedData is an extension "x" whose data folder cannot be read (a link
// to itself), with a file in data.prev.
func loopedData(t *testing.T) layout.Layout {
	t.Helper()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	if err := os.MkdirAll(lay.ExtensionDataPrev("x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lay.ExtensionDataPrev("x"), "kept"), []byte("1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lay.ExtensionData("x"), lay.ExtensionData("x")); err != nil {
		t.Fatal(err)
	}
	return lay
}

func TestAnUpdateStopsWhenTheDataCannotBeRead(t *testing.T) {
	lay := loopedData(t)
	if _, err := Advance(lay, "x", Record{Version: "1.0.0"}, "1.1.0", "", saves(lay, "x")); err == nil {
		t.Fatal("advanced over data it could not read")
	}
	if _, err := os.Stat(filepath.Join(lay.ExtensionDataPrev("x"), "kept")); err != nil {
		t.Errorf("data.prev lost: %v", err)
	}
}

func TestDataThatCannotBeReadCountsAsKept(t *testing.T) {
	lay := loopedData(t)
	if !Data(lay, "x") {
		t.Error("data that cannot be read counted as none")
	}
	if err := Remove(lay, "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(lay.ExtensionData("x")); err != nil {
		t.Errorf("the folder with the data went: %v", err)
	}
}

// An update deletes the version before the previous one, but where a kept backup set names
// it or cannot be read; the warden's sweep deletes that one later.
func TestAnUpdateKeepsTheVersionThatABackupSetNames(t *testing.T) {
	for name, c := range map[string]struct {
		names string // the version of notes that the set names; "-" where there is no set, "?" where it cannot be read
		kept  bool
	}{
		"no set": {"-", false}, "a set that names it": {"1.0.0", true}, "one that names another": {"1.1.0", false}, "one that cannot be read": {"?", true},
	} {
		lay := layout.Layout{Data: t.TempDir()}
		for _, v := range []string{"1.0.0", "1.1.0", "1.2.0"} {
			if err := os.MkdirAll(lay.ExtensionVersion("notes", v), 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if set := lay.BackupSet("set-20270302T141007Z-0.4.1"); c.names != "-" {
			err := errors.Join(os.MkdirAll(set, 0o700), switchlog.WriteList(set, &switchlog.List{ID: filepath.Base(set),
				Versions: switchlog.Versions{Nestbox: "0.4.1", Extensions: map[string]string{"notes": c.names}}}))
			if c.names == "?" {
				err = errors.Join(err, os.WriteFile(filepath.Join(set, "manifest.json"), []byte("{"), 0o600))
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		next, err := Advance(lay, "notes", Record{Version: "1.1.0", Previous: "1.0.0"}, "1.2.0", "", func(Record) error { return nil })
		if _, serr := os.Stat(lay.ExtensionVersion("notes", "1.0.0")); err != nil || next.Previous != "1.1.0" || (serr == nil) != c.kept {
			t.Errorf("%s: %+v, %v; 1.0.0 is kept: %v", name, next, err, serr == nil)
		}
	}
}
