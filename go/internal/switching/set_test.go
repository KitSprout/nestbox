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

func TestDeletingASetTakesItsListFirst(t *testing.T) {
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
