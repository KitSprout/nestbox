package store_test

import (
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"nestbox/internal/store"
)

// A folder whose mode cannot be set, as another account's or one on some volumes,
// keeps no copy back that can be read in it.
func TestACopyIsTakenFromAFolderWhoseModeCannotBeSet(t *testing.T) {
	t.Parallel()
	const immutable = 0x2 // UF_IMMUTABLE
	e := newEnv(t)
	writeCopy(t, e, "daily-20261210-080000.db", 1, "from the copy")
	if err := os.MkdirAll(filepath.Dir(e.lay.DB()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Chflags(e.lay.DBBackups(), immutable); err != nil {
		t.Skip("the file system has no flags: ", err)
	}
	t.Cleanup(func() { _ = syscall.Chflags(e.lay.DBBackups(), 0) })
	if err := os.Chmod(e.lay.DBBackups(), 0o700); err == nil {
		t.Fatal("the mode can be set")
	}
	d := e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.Restored {
		t.Errorf("%+v", rec)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"from the copy"}) {
		t.Errorf("rows %q", got)
	}
}
