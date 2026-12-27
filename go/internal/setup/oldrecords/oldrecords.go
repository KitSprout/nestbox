// Package oldrecords reads what install recorded where the records are only to be
// read: while a switch of versions is under way, when the database may be in the
// form of another version or half way there, and where a purge leaves the database
// as it is.
package oldrecords

import (
	"context"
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
	if b, err := store.Snapshot(context.Background(), lay.DB(), nil); err == nil {
		if db, done := apart(b, reader); db != nil {
			return db, done
		}
	}
	none := func() {}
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
		b, err := os.ReadFile(filepath.Join(lay.BackupSet(set), filepath.FromSlash(f.Stored)))
		if err != nil {
			break
		}
		return apart(b, reader)
	}
	return nil, none
}

// apart opens a copy of the database, which is b, in a folder of its own: a reader
// leaves files beside what it reads.
func apart(b []byte, reader int) (db *store.DB, done func()) {
	none := func() {}
	dir, err := os.MkdirTemp("", "nestbox-records-")
	if err != nil {
		return nil, none
	}
	gone := func() { os.RemoveAll(dir) }
	path := filepath.Join(dir, "nestbox.db")
	if err = os.WriteFile(path, b, layout.FileMode); err == nil {
		db, err = store.OpenReadOnly(path, reader)
	}
	if err != nil {
		gone()
		return nil, none
	}
	return db, func() { db.Close(); gone() }
}
