package switching

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
)

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

const setID = "set-20270302T141007Z-0.4.1"

// converted is a data location after a conversion, with the set the sample
// list describes.
func converted(t *testing.T) layout.Layout {
	lay := layout.Layout{Data: t.TempDir()}
	write(t, lay.DB(), "new database")
	write(t, lay.DB()+"-wal", "new wal")
	write(t, lay.DB()+"-shm", "new shm")
	write(t, lay.HostSettings(), "schema = 2\n")
	write(t, lay.RulesSettings(), "made by the conversion")
	write(t, lay.ExtensionRecord("notes"), "new record")
	set := lay.BackupSet(setID)
	write(t, filepath.Join(set, "files/state/nestbox.db"), "old database")
	write(t, filepath.Join(set, "files/config/host.toml"), "schema = 1\n")
	write(t, filepath.Join(set, "files/extensions/notes/record.json"), "old record")
	write(t, filepath.Join(set, ListName), string(sample(t, "manifest.json")))
	return lay
}

// checkBack fails unless the data is as it was before the conversion.
func checkBack(t *testing.T, lay layout.Layout) {
	t.Helper()
	for path, want := range map[string]string{lay.DB(): "old database", lay.HostSettings(): "schema = 1\n",
		lay.ExtensionRecord("notes"): "old record"} {
		b, err := os.ReadFile(path)
		if err != nil || string(b) != want {
			t.Errorf("%s: %q, %v, want %q", path, b, err, want)
		}
		if fi, err := os.Stat(path); err == nil && fi.Mode().Perm() != 0o600 {
			t.Errorf("%s has the mode %v", path, fi.Mode())
		}
	}
	for _, path := range []string{lay.DB() + "-wal", lay.DB() + "-shm", lay.RulesSettings(), lay.BackupSet(setID)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
}

func TestTheListOfASetIsReadInItsForm(t *testing.T) {
	lay := converted(t)
	l, err := ReadSet(lay, setID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, b, sample(t, "manifest.json"))
}

func TestASetIsPutBack(t *testing.T) {
	lay := converted(t)
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	checkBack(t, lay)
}

// A cut leaves some files moved and some not: whatever has been moved, doing
// it again gives the same data.
func TestPuttingBackGoesOnAfterACut(t *testing.T) {
	stored := []string{"state/nestbox.db", "config/host.toml", "extensions/notes/record.json"}
	for n := range len(stored) + 1 {
		lay := converted(t)
		for i, p := range stored[:n] {
			if i == 0 {
				_ = os.Remove(lay.DB() + "-wal")
				_ = os.Remove(lay.DB() + "-shm")
			}
			if err := os.Rename(filepath.Join(lay.BackupSet(setID), "files", p), filepath.Join(lay.Data, p)); err != nil {
				t.Fatal(err)
			}
		}
		if err := PutBack(lay, setID); err != nil {
			t.Fatalf("after %d moves: %v", n, err)
		}
		checkBack(t, lay)
	}
}

func TestASetWithoutAUsableListMovesNothing(t *testing.T) {
	good := string(sample(t, "manifest.json"))
	for what, c := range map[string]struct{ list, says string }{
		"no list":               {"", ErrNoList.Error()},
		"not JSON":              {"{", "cannot be read"},
		"an absolute path":      {strings.Replace(good, `"path": "extensions/notes/record.json"`, `"path": "/etc/passwd"`, 1), "not a path inside"},
		"a path that goes out":  {strings.Replace(good, `"path": "extensions/notes/record.json"`, `"path": "../x"`, 1), "not a path inside"},
		"a path with ..":        {strings.Replace(good, `"path": "extensions/notes/record.json"`, `"path": "config/../x"`, 1), "not a path inside"},
		"a copy outside":        {strings.Replace(good, `"stored": "files/extensions/notes/record.json"`, `"stored": "../../../x"`, 1), "not a path inside"},
		"an absent that is all": {strings.Replace(good, `["config/rules.toml"]`, `["."]`, 1), "not a path inside"},
		"nothing in it":         {"{}", "schema"},
		"null":                  {"null", "schema"},
		"a later schema":        {strings.Replace(good, `"schema": 1`, `"schema": 2`, 1), "schema"},
		"another set's list":    {strings.Replace(good, `"id": "set-2027`, `"id": "set-2026`, 1), "the id"},
		"no list of files":      {`{"schema":1,"id":"` + setID + `"}`, "names no files"},
		"one copy for two":      {strings.Replace(good, `files/extensions/notes/record.json`, `files/config/host.toml`, 1), "twice"},
		"one place twice":       {strings.Replace(good, `"path": "extensions/notes/record.json"`, `"path": "config/host.toml"`, 1), "twice"},
		"absent above a file":   {strings.Replace(good, `["config/rules.toml"]`, `["config"]`, 1), "holds what stays"},
		"absent the backups":    {strings.Replace(good, `["config/rules.toml"]`, `["state/backups"]`, 1), "holds what stays"},
		"absent a set's file":   {strings.Replace(good, `["config/rules.toml"]`, `["state/backups/x"]`, 1), "holds what stays"},
		"the journal as a file": {strings.Replace(good, `"path": "extensions/notes/record.json"`, `"path": "state/switch.json"`, 1), "itself uses"},
		"a wrong mode":          {strings.Replace(good, `"mode": "0600"`, `"mode": "rw"`, 1), "four octal digits"},
	} {
		lay := converted(t)
		list := filepath.Join(lay.BackupSet(setID), ListName)
		_ = os.Remove(list)
		if c.list != "" {
			write(t, list, c.list)
		}
		err := PutBack(lay, setID)
		if err == nil || !strings.Contains(err.Error(), c.says) || (what == "no list") != errors.Is(err, ErrNoList) {
			t.Errorf("%s: %v", what, err)
		}
		if b, _ := os.ReadFile(lay.DB()); string(b) != "new database" {
			t.Errorf("%s: the database was changed to %q", what, b)
		}
		if _, err := os.Stat(lay.DB() + "-wal"); err != nil {
			t.Errorf("%s: %v", what, err)
		}
	}
	for _, name := range []string{"", ".", "..", "a/b", "/x"} {
		if err := PutBack(layout.Layout{Data: t.TempDir()}, name); err == nil || errors.Is(err, ErrNoList) {
			t.Errorf("the set %q: %v", name, err)
		}
	}
}

// Files that the conversion made leave their folder as it is, one of its own
// included, and the mode of a file is that of the list.
func TestASetGivesFoldersModesAndLinksBack(t *testing.T) {
	lay := converted(t)
	set := lay.BackupSet(setID)
	if err := os.RemoveAll(lay.Extension("notes")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(set, "files/state/nestbox.db"), 0o640); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(t.TempDir(), "host.toml")
	write(t, mine, "schema = 2\n")
	if err := os.Remove(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	checkBack(t, lay)
	if to, err := os.Readlink(lay.HostSettings()); err != nil || to != mine {
		t.Errorf("the link of the settings file is %q, %v", to, err)
	}
	if b, _ := os.ReadFile(mine); string(b) != "schema = 1\n" {
		t.Errorf("the linked file holds %q", b)
	}
}

// A set stopped at a file that cannot be put at its place goes on once it
// can, and what was put back before stays, a side file of the database too.
func TestPuttingBackStopsAndGoesOn(t *testing.T) {
	lay := converted(t)
	set := lay.BackupSet(setID)
	list := strings.Replace(string(sample(t, "manifest.json")), `"path": "config/host.toml",
      "stored": "files/config/host.toml"`, `"path": "state/nestbox.db-wal",
      "stored": "files/config/host.toml"`, 1)
	write(t, filepath.Join(set, ListName), list)
	_ = os.Remove(lay.ExtensionRecord("notes"))
	write(t, filepath.Join(lay.ExtensionRecord("notes"), "in the way"), "")
	if err := PutBack(lay, setID); err == nil {
		t.Fatal("a file was put over a folder")
	}
	if _, err := ReadSet(lay, setID); err != nil {
		t.Fatalf("the set that stopped: %v", err)
	}
	if err := os.RemoveAll(lay.ExtensionRecord("notes")); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(lay.DB() + "-wal"); string(b) != "schema = 1\n" {
		t.Errorf("the side file that was put back holds %q", b)
	}
	if b, _ := os.ReadFile(lay.ExtensionRecord("notes")); string(b) != "old record" {
		t.Errorf("the record holds %q", b)
	}
}

// What cannot be deleted of a set does no harm once its list is gone, and
// keeps nobody from going on: the data is back.
func TestWhatCannotBeDeletedOfASetIsLeft(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root deletes from a folder without write permission")
	}
	lay := converted(t)
	locked := filepath.Join(lay.BackupSet(setID), "locked")
	write(t, filepath.Join(locked, "left"), "x")
	if err := os.Chmod(locked, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(locked, 0o700) })
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSet(lay, setID); !errors.Is(err, ErrNoList) {
		t.Errorf("the set deleted in part: %v", err)
	}
	if b, _ := os.ReadFile(lay.DB()); string(b) != "old database" {
		t.Errorf("the database holds %q", b)
	}
	if err := DeleteSet(lay, setID); err != nil {
		t.Errorf("once more: %v", err)
	}
}

// SQLite keeps the side files of a database behind a symbolic link beside the
// file itself. Those of the converted one must not be left to the one put back.
func TestTheSideFilesOfALinkedDatabaseGoToo(t *testing.T) {
	lay := converted(t)
	real := filepath.Join(t.TempDir(), "elsewhere.db")
	for _, side := range []string{"", "-wal", "-shm"} {
		b, err := os.ReadFile(lay.DB() + side)
		if err != nil {
			t.Fatal(err)
		}
		write(t, real+side, string(b))
		if err := os.Remove(lay.DB() + side); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(real, lay.DB()); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if _, err := os.Lstat(real + side); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there (%v)", real+side, err)
		}
	}
	if b, _ := os.ReadFile(real); string(b) != "old database" {
		t.Errorf("the database holds %q", b)
	}
}

// A host with nothing to save has a set without files; what the conversion
// made goes all the same, a database with its side files too.
func TestASetWithoutFilesTakesAwayWhatWasNotThere(t *testing.T) {
	lay := converted(t)
	write(t, filepath.Join(lay.BackupSet(setID), ListName),
		`{"schema":1,"id":"`+setID+`","files":[],"absent":["config/rules.toml","state/nestbox.db"]}`)
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{lay.RulesSettings(), lay.DB(), lay.DB() + "-wal", lay.DB() + "-shm", lay.BackupSet(setID)} {
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there (%v)", path, err)
		}
	}
	if b, _ := os.ReadFile(lay.HostSettings()); string(b) != "schema = 2\n" {
		t.Errorf("a file the list does not name was changed to %q", b)
	}
}

func TestALinkIntoAFolderThatIsGoneIsPutBackAtItsTarget(t *testing.T) {
	lay := converted(t)
	mine := filepath.Join(t.TempDir(), "gone", "nestbox", "host.toml")
	if err := os.Remove(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, setID); err != nil {
		t.Fatal(err)
	}
	checkBack(t, lay)
	if b, err := os.ReadFile(mine); string(b) != "schema = 1\n" {
		t.Errorf("the link's target holds %q, %v", b, err)
	}
	if to, err := os.Readlink(lay.HostSettings()); to != mine {
		t.Errorf("the link names %q, %v", to, err)
	}
}

func TestDeletingASetTwiceIsNoError(t *testing.T) {
	lay := converted(t)
	if err := DeleteSet(lay, setID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lay.BackupSet(setID)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the set is still there (%v)", err)
	}
	if b, _ := os.ReadFile(lay.DB()); string(b) != "new database" {
		t.Errorf("the data was changed to %q", b)
	}
	if err := DeleteSet(lay, setID); err != nil {
		t.Errorf("deleting it again: %v", err)
	}
	if err := DeleteSet(layout.Layout{Data: t.TempDir()}, setID); err != nil {
		t.Errorf("deleting one where no backups are: %v", err)
	}
}

func TestTheLockIsWaitedFor(t *testing.T) {
	lay, clk := layout.Layout{Data: t.TempDir()}, clocktest.New(time.Date(2027, 3, 2, 14, 0, 0, 0, time.UTC))
	first, err := Lock(context.Background(), clock.Real(), lay)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		release, err := Lock(ctx, clk, lay)
		if err == nil {
			release()
		}
		got <- err
	}()
	clk.BlockUntil(1)
	select {
	case err := <-got:
		t.Fatalf("the lock was taken while it was held (%v)", err)
	default:
	}
	first()
	clk.Advance(lockLook)
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	cancel()
}
