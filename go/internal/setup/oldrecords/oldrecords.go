// Package oldrecords reads what install recorded while a switch of versions is
// under way: the database may by then be in the form of another version, or
// half way there.
package oldrecords

import (
	"os"
	"path/filepath"

	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// Open opens the records only for reading: the database where this program
// reads it, else the copy of it in the backup set, "" for none. It returns nil
// where neither can be read. done closes them.
func Open(lay layout.Layout, reader int, set string) (db *store.DB, done func()) {
	none := func() {}
	if db, err := store.OpenReadOnly(lay.DB(), reader); err == nil {
		return db, func() { db.Close() }
	}
	if switchlog.CheckSet(set) != nil {
		return nil, none
	}
	list, err := switchlog.ReadList(lay.BackupSet(set))
	if err != nil || list == nil {
		return nil, none
	}
	for _, f := range list.Files {
		if filepath.Join(lay.Data, filepath.FromSlash(f.Path)) != lay.DB() {
			continue
		}
		// Read apart from the set: a reader leaves files of its own.
		dir, err := os.MkdirTemp("", "nestbox-records-")
		if err != nil {
			break
		}
		gone := func() { os.RemoveAll(dir) }
		copied := filepath.Join(dir, "nestbox.db")
		b, err := os.ReadFile(filepath.Join(lay.BackupSet(set), filepath.FromSlash(f.Stored)))
		if err == nil {
			err = os.WriteFile(copied, b, layout.FileMode)
		}
		if err == nil {
			db, err = store.OpenReadOnly(copied, reader)
		}
		if err != nil {
			gone()
			break
		}
		return db, func() { db.Close(); gone() }
	}
	return nil, none
}
