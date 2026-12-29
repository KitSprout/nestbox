package extension

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/fsx"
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
	if err := BeginMove(lay, "x", MoveUpdate); err == nil {
		t.Fatal("began over data it could not read")
	}
	if _, err := EndMove(lay, "x", MoveUpdate); err != nil {
		t.Fatal(err)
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

func put(t *testing.T, dir, text string) {
	t.Helper()
	if err := errors.Join(os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "is"), []byte(text), 0o600)); err != nil {
		t.Fatal(err)
	}
}

func holdsText(dir string) string {
	b, err := os.ReadFile(filepath.Join(dir, "is"))
	if err != nil {
		return "nothing"
	}
	return string(b)
}

// A move that is cut off anywhere is settled by its note: until the version is switched
// the data is as it was, and from then on each version has its own. Settling it is cut
// off anywhere too.
func TestAMoveIsSettledFromWhereverItWasCutOff(t *testing.T) {
	t.Parallel()
	type at = map[string]string // what each folder holds; "" for an empty one
	for name, c := range map[string]struct {
		moving     string
		found      at
		data, prev string
		aside      string
	}{
		"update, noted":                          {MoveUpdate, at{"data": "new", "data.prev": "older"}, "new", "older", ""},
		"update, half copied":                    {MoveUpdate, at{"data": "new", "data.copy": "ha", "data.prev": "older"}, "new", "older", ""},
		"update, switched":                       {Switched(MoveUpdate), at{"data": "new", "data.copy": "new", "data.prev": "older"}, "new", "new", ""},
		"update, switched, the older gone":       {Switched(MoveUpdate), at{"data": "new", "data.copy": "new"}, "new", "new", ""},
		"update, all done":                       {Switched(MoveUpdate), at{"data": "new", "data.prev": "new"}, "new", "new", ""},
		"back, noted":                            {MoveBack, at{"data": "new", "data.prev": "old"}, "new", "old", ""},
		"back, set aside":                        {MoveBack, at{"data.copy": "new", "data.prev": "old"}, "new", "old", ""},
		"back, set aside, a program wrote":       {MoveBack, at{"data": "stray", "data.copy": "new", "data.prev": "old"}, "new", "old", "stray"},
		"back, switched":                         {Switched(MoveBack), at{"data.copy": "new", "data.prev": "old"}, "old", "new", ""},
		"back, switched, a program wrote":        {Switched(MoveBack), at{"data": "stray", "data.copy": "new", "data.prev": "old"}, "old", "new", "stray"},
		"back, the older data there":             {Switched(MoveBack), at{"data": "old", "data.copy": "new"}, "old", "new", ""},
		"back, all done":                         {Switched(MoveBack), at{"data": "old", "data.prev": "new"}, "old", "new", ""},
		"back, switched, the older one had none": {Switched(MoveBack), at{"data.copy": "new"}, "nothing", "new", ""},
	} {
		home := t.TempDir()
		lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
		for dir, text := range c.found {
			put(t, filepath.Join(lay.Extension("x"), dir), text)
		}
		aside, err := EndMove(lay, "x", c.moving)
		again, err2 := EndMove(lay, "x", c.moving) // cut off before its note went
		if err != nil || err2 != nil || again != "" {
			t.Errorf("%s: %v %v %q", name, err, err2, again)
		}
		if d, p := holdsText(lay.ExtensionData("x")), holdsText(lay.ExtensionDataPrev("x")); d != c.data || p != c.prev {
			t.Errorf("%s: the data is %s, of before %s", name, d, p)
		}
		if there(dataCopy(lay, "x")) {
			t.Errorf("%s: the copy stays", name)
		}
		if c.aside != "" && holdsText(aside) != c.aside || c.aside == "" && aside != "" {
			t.Errorf("%s: put aside in %q", name, aside)
		}
	}
}

func TestAMoveKeepsTheDataOfBothVersions(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	do := func(moving string) {
		t.Helper()
		if err := BeginMove(lay, "x", moving); err != nil {
			t.Fatal(err)
		}
		if _, err := EndMove(lay, "x", Switched(moving)); err != nil {
			t.Fatal(err)
		}
	}
	do(MoveUpdate) // one that has no data yet
	put(t, lay.ExtensionData("x"), "one")
	do(MoveUpdate)
	put(t, lay.ExtensionData("x"), "two")
	shut := filepath.Join(lay.ExtensionDataPrev("x"), "shut")
	if err := errors.Join(os.Mkdir(shut, 0o700), os.WriteFile(filepath.Join(shut, "x"), nil, 0o400), os.Chmod(shut, 0o500)); err != nil {
		t.Fatal(err)
	}
	do(MoveBack)
	if d, p := holdsText(lay.ExtensionData("x")), holdsText(lay.ExtensionDataPrev("x")); d != "one" || p != "two" {
		t.Errorf("back: %s %s", d, p)
	}
	do(MoveBack)
	do(MoveUpdate) // over a folder that is only for reading
	if d, p := holdsText(lay.ExtensionData("x")), holdsText(lay.ExtensionDataPrev("x")); d != "two" || p != "two" {
		t.Errorf("forward again: %s %s", d, p)
	}
	_ = os.Chmod(filepath.Join(lay.ExtensionData("x"), "shut"), 0o700)
	_ = os.Chmod(filepath.Join(lay.ExtensionDataPrev("x"), "shut"), 0o700)
}

// The code of a version that was placed is taken back from wherever that was cut off,
// and the same version from before, to which --back goes, is there as it was.
func TestWhatWasPlacedIsTakenBackAndNothingElse(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(t *testing.T, lay layout.Layout, f Fetched){
		"before it was placed": func(*testing.T, layout.Layout, Fetched) {},
		"with that of before away": func(t *testing.T, lay layout.Layout, f Fetched) {
			move(t, lay.ExtensionVersion("x", "1.1.0"), before(lay, "x", "1.1.0"))
		},
		"placed": func(t *testing.T, lay layout.Layout, f Fetched) {
			if err := f.Place(lay, "x"); err != nil {
				t.Fatal(err)
			}
		},
		"placed and taken away again": func(t *testing.T, lay layout.Layout, f Fetched) {
			if err := f.Place(lay, "x"); err != nil {
				t.Fatal(err)
			}
			move(t, lay.ExtensionVersion("x", "1.1.0"), lay.ExtensionVersion("x", unusedPrefix+"1"))
		},
		"taken back already": func(t *testing.T, lay layout.Layout, f Fetched) {
			if err := errors.Join(f.Place(lay, "x"), UndoPlace(lay, "x", "1.1.0", "1.0.0", f.Copy())); err != nil {
				t.Fatal(err)
			}
		},
	} {
		home := t.TempDir()
		lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
		put(t, lay.ExtensionVersion("x", "1.0.0"), "in use")
		put(t, lay.ExtensionVersion("x", "1.1.0"), "before")
		f := CopyOf(filepath.Join(lay.Extensions(), fetchPrefix+"1"), "1.1.0")
		put(t, f.Dir, "new")
		prepare(t, lay, f)
		if err := UndoPlace(lay, "x", "1.1.0", "1.0.0", f.Copy()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if a, b := holdsText(lay.ExtensionVersion("x", "1.0.0")), holdsText(lay.ExtensionVersion("x", "1.1.0")); a != "in use" || b != "before" {
			t.Errorf("%s: %s, %s", name, a, b)
		}
		if left, _ := os.ReadDir(lay.ExtensionVersion("x", "")); len(left) != 2 || there(f.Copy()) {
			t.Errorf("%s: beside them %v", name, left)
		}
	}
	// One that is not added leaves nothing.
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	f := CopyOf(filepath.Join(lay.Extensions(), fetchPrefix+"1"), "1.1.0")
	put(t, f.Dir, "new")
	if err := errors.Join(f.Place(lay, "x"), UndoPlace(lay, "x", "1.1.0", "", f.Copy())); err != nil || there(lay.Extension("x")) {
		t.Errorf("%v, its folder stays: %v", err, there(lay.Extension("x")))
	}
}

func move(t *testing.T, from, to string) {
	t.Helper()
	if err := os.Rename(from, to); err != nil {
		t.Fatal(err)
	}
}

// Once the version is in use the one that it replaced goes.
func TestTheVersionReplacedGoesOnceTheNewOneIsInUse(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	put(t, lay.ExtensionVersion("x", "1.1.0"), "new")
	put(t, before(lay, "x", "1.1.0"), "before")
	if err := SettleVersions(lay, "x", "1.1.0"); err != nil || holdsText(lay.ExtensionVersion("x", "1.1.0")) != "new" || there(before(lay, "x", "1.1.0")) {
		t.Errorf("%v", err)
	}
}

// Files that another user wrote cannot be deleted, and a copy of the data that no move is
// known of may be the only one.
func TestAMoveIsNotStoppedByWhatCannotBeDeletedAndDeletesNoOnlyCopy(t *testing.T) {
	defer func() { deleteAll = fsx.RemoveTree }()
	home := t.TempDir()
	lay := layout.Layout{Home: home, Data: filepath.Join(home, "data")}
	put(t, lay.ExtensionData("x"), "new")
	put(t, lay.ExtensionDataPrev("x"), "older")
	put(t, dataCopy(lay, "x"), "only one")
	if err := BeginMove(lay, "x", MoveUpdate); err != nil {
		t.Fatal(err)
	}
	aside := besides(lay, "x", asidePrefix)
	if len(aside) != 1 || holdsText(aside[0]) != "only one" {
		t.Fatalf("%v", aside)
	}
	deleteAll = func(string) error { return errors.New("not yours") }
	if _, err := EndMove(lay, "x", Switched(MoveUpdate)); err != nil {
		t.Fatal(err)
	}
	if d, p := holdsText(lay.ExtensionData("x")), holdsText(lay.ExtensionDataPrev("x")); d != "new" || p != "new" || len(besides(lay, "x", oldPrefix)) != 1 {
		t.Errorf("%s %s %v", d, p, besides(lay, "x", oldPrefix))
	}
	deleteAll = fsx.RemoveTree
	if err := BeginMove(lay, "x", MoveBack); err != nil || len(besides(lay, "x", oldPrefix)) != 0 {
		t.Errorf("%v, there stays %v", err, besides(lay, "x", oldPrefix))
	}
	// Removed as it is, nothing that holds data goes.
	if err := os.RemoveAll(aside[0]); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(lay.ExtensionData("x"), 0o700); err != nil { // a command made it
		t.Fatal(err)
	}
	if err := Remove(lay, "x"); err != nil || holdsText(dataCopy(lay, "x")) != "new" {
		t.Errorf("%v, the copy holds %s", err, holdsText(dataCopy(lay, "x")))
	}
	if at := DataAt(lay, "x", func(p string) string { return filepath.Base(p) }); at != "data.copy" {
		t.Errorf("its data is in %q", at)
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
		DropVersion(lay, "notes", "1.0.0")
		if kept := there(lay.ExtensionVersion("notes", "1.0.0")); kept != c.kept {
			t.Errorf("%s: 1.0.0 is kept: %v", name, kept)
		}
	}
}
