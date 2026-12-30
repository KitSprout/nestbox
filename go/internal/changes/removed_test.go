package changes_test

import (
	"fmt"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/store"
)

// kept is what the tables of the start options' watch and fall-back have, by folder.
func (w *world) kept() string {
	w.T.Helper()
	var out string
	for _, table := range []string{"changes_applies", "changes_fallen"} {
		if err := w.o.c.Tx(func(tx *store.Tx) error {
			var of string
			if err := tx.QueryRow(`SELECT COALESCE(GROUP_CONCAT(folder, ' '), '') FROM (SELECT folder FROM ` + table + ` ORDER BY folder)`).Scan(&of); err != nil {
				return err
			}
			out += fmt.Sprintf("[%s]", of)
			return nil
		}); err != nil {
			w.T.Fatal(err)
		}
	}
	return out
}

// remove takes web off the list and tells of it, as the folders module does.
func (w *world) remove() {
	w.RemoveFolder("web")
	w.o.c.Notify(core.NotifyFolderRemoved, core.FolderRemoved{Short: "web", Path: w.web})
	w.Settle()
}

// inStatus says whether the status has a row of the folder.
func (w *world) inStatus(folder string) bool {
	_, ok := w.o.c.Status().Folders[folder]
	return ok
}

// A folder that is removed while its start options are watched, or have fallen back, leaves
// nothing of that, in the status nor for the next warden; nor does the end of its service,
// which comes after the removal.
func TestARemovedFolderLeavesNothingOfItsStartOptions(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		wait time.Duration
		kept string
	}{
		"watched":     {time.Minute, "[web][]"},
		"fallen back": {3*time.Minute + time.Second, "[][web]"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newWorldWith(t, "", &others{spec: true})
			w.Settle()
			w.confirmCapacity()
			w.Advance(c.wait)
			if got := w.kept(); got != c.kept {
				t.Fatalf("before the removal %s, want %s", got, c.kept)
			}
			w.remove()
			for range 3 {
				w.Keeper.Exit("web", 1)
				w.Settle()
			}
			w.Advance(time.Hour)
			if w.inStatus("web") {
				t.Errorf("the status has it: %+v", w.o.c.Status().Folders["web"])
			}
			if got := w.kept(); got != "[][]" {
				t.Errorf("kept: %s", got)
			}
		})
	}
}

// What an earlier version kept of a folder that was removed goes at the start; what is kept
// of one that is only not in the list, which may not have been read, stays.
func TestAStartDropsWhatWasKeptOfRemovedFolders(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	if err := w.o.c.Tx(func(tx *store.Tx) error {
		for _, f := range []string{"gone", "unread"} {
			if _, err := tx.Exec(`INSERT INTO changes_fallen (folder, at) VALUES (?, '2026-12-01T09:00:00Z')`, f); err != nil {
				return err
			}
			if _, err := tx.Exec(`INSERT INTO changes_applies (folder, change_id, previous, restarted_at, tries) VALUES (?, 'chg-1', '{"folder.capacity":""}', '2026-12-01T09:00:00Z', 0)`, f); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.o.known = []records.KnownFolder{{Short: "gone", Path: "/srv/gone", Retired: true}, {Short: "unread", Path: "/srv/unread"}, {Short: "web", Path: w.web}}
	w.Restart()
	w.Settle()
	if got := w.kept(); got != "[unread][unread]" {
		t.Errorf("kept: %s", got)
	}
	if w.inStatus("gone") {
		t.Errorf("the status has it: %+v", w.o.c.Status().Folders["gone"])
	}
}
