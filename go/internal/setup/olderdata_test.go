package setup

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// asEarlierBuild marks the host's database as an earlier build under other
// names left it: the store's own row at its first form.
func (m *host) asEarlierBuild() {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE schema SET version = 1, written_by = '0.1.0' WHERE module = 'store'`)
		return err
	}); err != nil {
		m.t.Fatal(err)
	}
}

func TestInstallOverAnEarlierBuildsDataRefusesInOneLineThatSaysWhatToDo(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.asEarlierBuild()
	err := m.run()
	var older *store.OlderError
	if !errors.As(err, &older) {
		t.Fatalf("install over an earlier build's data: %v", err)
	}
	if msg := err.Error(); strings.Contains(msg, "\n") ||
		!strings.HasSuffix(msg, "run 'nestbox uninstall --purge', then 'nestbox install'") {
		t.Errorf("the error is not one line ending in what to do: %q", msg)
	}
}

func TestUninstallPurgeRemovesAnEarlierBuildsData(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.asEarlierBuild()
	key := m.entryKey()
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil {
		t.Fatalf("uninstall --purge: %v\n%s", err, out)
	}
	if fileExists(m.lay.Data) || fileExists(m.lay.Entry) {
		t.Error("the data location or the entry's folder is still there after --purge")
	}
	if doc := m.globalDoc(); doc["remoteDialogSeen"] != nil || m.trusted(key) {
		t.Errorf("the consent or the trust install wrote is still there: %v", doc)
	}
}

// tree is every file and link under the data location and the entry's folder,
// with what it holds, but for the two that a reader of the database leaves.
func (m *host) tree() map[string]string {
	m.t.Helper()
	out := map[string]string{}
	for _, root := range []string{m.lay.Data, m.lay.Entry} {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == m.lay.DB()+"-wal" || p == m.lay.DB()+"-shm" {
				return nil
			}
			var b []byte
			switch {
			case d.Type()&fs.ModeSymlink != 0:
				var to string
				to, err = os.Readlink(p)
				b = []byte(to)
			case d.Type().IsRegular():
				b, err = os.ReadFile(p)
			}
			out[p] = string(b)
			return err
		})
		if err != nil {
			m.t.Fatal(err)
		}
	}
	return out
}

func TestInstallOverALaterVersionsDataNamesTheWayBackAndChangesNothing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	db, err := store.Open(m.lay, store.Options{Reader: 2, Version: "1.1.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Migrate(store.Module{Name: "future", Migrations: []decl.Migration{
		{Version: 1, SQL: "CREATE TABLE future_things (x INTEGER)", MinReader: 2}}}), db.Close()); err != nil {
		t.Fatal(err)
	}
	const (
		refused = "the stored data is of nestbox 1.1.0, which nestbox 1.0.0 does not read; nothing was changed. "
		back    = "run 'nestbox install --version 1.0.0': "
		again   = refused + "To go back, install nestbox 1.1.0 again and " + back + "it puts back the copy from before its update."
	)
	for bin, want := range map[string]string{
		"1.1.0": refused + "To go back, " + back + "the nestbox in place puts back the copy from before its update.",
		"1.0.0": again, // the link was moved by hand
		"0.9.0": again,
		"":      again,
	} {
		_ = os.Remove(m.lay.Bin())
		if bin != "" {
			m.binNames(bin)
		}
		before, calls := m.tree(), len(m.calls())
		m.out.Reset()
		m.warn.Reset()
		if err := m.run(); err == nil || err.Error() != want {
			t.Errorf("with %q in place: %v\nwant %s", bin, err, want)
		}
		if after := m.tree(); !maps.Equal(after, before) {
			t.Errorf("with %q in place: %d files before, %d after, or one that is not as before", bin, len(before), len(after))
		}
		for _, c := range m.calls()[calls:] {
			if !strings.Contains(c, " show ") {
				t.Errorf("with %q in place: the system service manager was asked for %q", bin, c)
			}
		}
		if m.out.String()+m.warn.String() != "" {
			t.Errorf("with %q in place: printed %q", bin, m.out.String()+m.warn.String())
		}
	}
}
