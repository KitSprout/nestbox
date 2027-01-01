package store

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sync"
	"testing"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// ready holds the first new database that a test binary made for each list of
// modules, as the bytes of its file. Most tests begin with a warden and a new
// database, whose tables, all alike, took a large part of their time; the next
// one gets a copy. No built program has any: see useReady.
var ready sync.Map // readyKey to []byte

// readyKey is what a new database is made from: the modules with their
// migrations, and what the rows of schema say of the form and the writer.
type readyKey [sha256.Size]byte

func (d *DB) readyKey(mods []Module) readyKey {
	h := sha256.New()
	fmt.Fprintf(h, "%d %q\n", d.form, d.opts.Version)
	for _, m := range mods {
		fmt.Fprintf(h, "%q %d\n", m.Name, len(m.Migrations))
		for _, mg := range m.Migrations {
			fmt.Fprintf(h, "%d %d %d\n%s", mg.Version, mg.MinReader, len(mg.SQL), mg.SQL)
		}
	}
	return readyKey(h.Sum(nil))
}

// useReady says whether the tables of mods may come from a ready database: only
// in a test binary, unless the test is about the migrations (Options.OwnTables),
// and only while the database holds nothing but the store's own table.
func (d *DB) useReady(rows map[string]schemaRow, mods []Module) (bool, error) {
	if !testing.Testing() || d.opts.OwnTables || d.existed || len(mods) == 0 {
		return false, nil
	}
	if own, ok := rows[storeModule]; !ok || len(rows) != 1 || own.version != len(storeMigrations) {
		return false, nil
	}
	var others int
	err := d.sql.QueryRow(`SELECT count(*) FROM sqlite_master WHERE tbl_name != 'schema'`).Scan(&others)
	return others == 0, err
}

// takeReady puts the ready database of key in the place of this one, which is
// empty, and reports whether it did: there may be none, or another connection may
// have this one open. One that opens it in the moment of the change is not seen, so
// a test that does that needs Options.OwnTables.
func (d *DB) takeReady(key readyKey) (bool, error) {
	b, ok := ready.Load(key)
	if !ok {
		return false, nil
	}
	if err := d.sql.Close(); err != nil {
		return false, err
	}
	// The last connection that closes takes the write-ahead log with it.
	_, err := os.Lstat(d.path + "-wal")
	alone := errors.Is(err, fs.ErrNotExist)
	if alone {
		if err := fsx.WriteFile(d.path, b.([]byte), layout.FileMode); err != nil {
			return false, err
		}
	}
	s, err := openWriter(d.path)
	if err != nil {
		return false, fmt.Errorf("database %s: %w", d.path, err)
	}
	d.sql = s
	return alone, nil
}

// keepReady keeps this database, just made by its migrations, as the ready one
// of key.
func (d *DB) keepReady(key readyKey) error {
	b, err := serialize(context.Background(), d.sql)
	if err != nil {
		return err
	}
	ready.LoadOrStore(key, b)
	return nil
}

// serialize is the database s as the bytes of one file, with what its write-ahead
// log holds.
func serialize(ctx context.Context, s *sql.DB) ([]byte, error) {
	c, err := s.Conn(ctx)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	var out []byte
	err = c.Raw(func(dc any) error {
		sc, ok := dc.(interface{ Serialize() ([]byte, error) })
		if !ok {
			return errors.New("the database driver gives no copy")
		}
		out, err = sc.Serialize()
		return err
	})
	return out, err
}
