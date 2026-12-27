package resources

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/sysinfo"
)

// The log of a database behind a link lies beside the file that it leads to.
func TestTheFiguresOfALinkedDatabase(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: t.TempDir()}
	to := filepath.Join(t.TempDir(), "own.db")
	if err := errors.Join(os.MkdirAll(filepath.Dir(lay.DB()), 0o700), os.WriteFile(to, make([]byte, 30), 0o600),
		os.WriteFile(to+"-wal", make([]byte, 7), 0o600), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	got := ownFigures(sweepIn{Layout: lay, Sys: &sysinfo.Fixed{}})
	for name, want := range map[string]int64{"db_bytes": 30, "wal_bytes": 7} {
		if i := slices.Index(got, any(name)); i < 0 || got[i+1] != any(want) {
			t.Errorf("%s: want %d in %v", name, want, got)
		}
	}
}
