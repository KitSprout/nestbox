package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// openAny opens the database at path for writing whatever its form; a missing
// or empty file is ErrMissing. The keys between tables are not enforced: a
// conversion makes tables anew, and dropping one would else empty those that
// name it.
func openAny(path string) (*sql.DB, error) {
	if fi, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || err == nil && fi.Size() == 0 {
		return nil, fmt.Errorf("%w: %s", ErrMissing, path)
	} else if err != nil {
		return nil, err
	}
	s, err := openSQL("file:" + path + "?_pragma=busy_timeout(5000)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return s, nil
}

// look finds the form of the database in the data location data.
func look(data string) (decl.Found, error) {
	s, err := openAny(layout.Layout{Data: data}.DB())
	if errors.Is(err, ErrMissing) {
		return decl.Found{}, nil
	}
	if err != nil {
		return decl.Found{}, err
	}
	defer s.Close()
	rows, err := readSchema(s)
	if err != nil {
		return decl.Found{}, err
	}
	return decl.Found{Present: len(rows) > 0, Form: formOf(rows), WrittenBy: rows[storeModule].writtenBy}, nil
}

// Snapshot is the database at path, of any form, as the bytes of one file that
// holds what its write-ahead log holds too; a missing or empty file is
// ErrMissing, a damaged one an error. Read gives the caller the database it was
// taken from, for what is to be known of it; nil: nothing.
func Snapshot(ctx context.Context, path string, read func(*sql.Tx) error) ([]byte, error) {
	s, err := openAny(path)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if err := quickCheck(s); err != nil {
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	if read != nil {
		tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
		if err != nil {
			return nil, err
		}
		err = read(tx)
		_ = tx.Rollback()
		if err != nil {
			return nil, err
		}
	}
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

// Conversion is what the database is converted with.
type Conversion struct {
	Reader  int    // the form it is converted to
	Version string // this program's version, recorded as the writer
	Modules []Module
	// Step carries the data from the form given to the next, in the one
	// transaction of the conversion.
	Step func(tx *sql.Tx, from int) error
}

// Convert converts the database at path to the form c.Reader in one
// transaction, one form after another. For each step the modules' tables first
// grow by what only adds, then c.Step carries the data over, and then the
// migrations run that take away what the earlier form had; so a converter finds
// the tables of both. It gives the form it found; a database that is there
// already, or missing, is left as it is.
func Convert(ctx context.Context, path string, c Conversion) (from int, err error) {
	s, err := openAny(path)
	if errors.Is(err, ErrMissing) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	defer s.Close()
	if err := quickCheck(s); err != nil {
		return 0, fmt.Errorf("database %s: %w", path, err)
	}
	rows, err := readSchema(s)
	if err != nil {
		return 0, err
	}
	from = formOf(rows)
	switch err := guard(rows, c.Reader); {
	case err == nil:
		return from, nil
	case from > c.Reader || from < firstReader:
		return from, err
	}
	mods := append([]Module{{Name: storeModule, Migrations: storeMigrations}}, c.Modules...)
	for _, m := range mods {
		if err := checkModule(m, c.Reader); err != nil {
			return from, err
		}
	}
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return from, err
	}
	defer tx.Rollback()
	r := running{tx: tx, version: c.Version, at: map[string]int{}}
	for m, row := range rows {
		r.at[m] = row.version
	}
	for form := from; form < c.Reader; form++ {
		if err := r.run(mods, func(mg decl.Migration) bool { return mg.MinReader <= form }, form); err != nil {
			return from, err
		}
		if err := c.Step(tx, form); err != nil {
			return from, err
		}
		if err := r.run(mods, func(mg decl.Migration) bool { return mg.MinReader <= form+1 }, form+1); err != nil {
			return from, err
		}
		if _, err := tx.Exec(`UPDATE schema SET min_reader = ?, written_by = ?`, form+1, c.Version); err != nil {
			return from, err
		}
	}
	if err := brokenKey(tx); err != nil {
		return from, err
	}
	return from, tx.Commit()
}

// running is the migrations of a conversion as they run.
type running struct {
	tx      *sql.Tx
	version string
	at      map[string]int // module -> the version of its tables
}

// run runs each module's next migrations in order, as long as they may.
func (r *running) run(mods []Module, may func(decl.Migration) bool, form int) error {
	for _, m := range mods {
		for i := min(r.at[m.Name], len(m.Migrations)); i < len(m.Migrations) && may(m.Migrations[i]); i++ {
			if err := runMigration(r.tx, m.Name, m.Migrations[i], form, r.version); err != nil {
				return err
			}
			r.at[m.Name] = m.Migrations[i].Version
		}
	}
	return nil
}

// brokenKey is the error of a row that names one of another table that is not
// there.
func brokenKey(tx *sql.Tx) error {
	rows, err := tx.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	defer rows.Close()
	if rows.Next() {
		var table, parent string
		var row, key any
		if err := rows.Scan(&table, &row, &parent, &key); err != nil {
			return err
		}
		return fmt.Errorf("the table %s names a row of %s that is not there", table, parent)
	}
	return rows.Err()
}

// CopyNow writes a copy of the database at path into the folder dir, beside
// the daily ones and named like them, and makes sure a program of reader
// version reader can start from it. Nothing is deleted.
func CopyNow(path, dir string, clk clock.Clock, reader int) (name string, err error) {
	s, err := openAny(path)
	if err != nil {
		return "", err
	}
	defer s.Close()
	d := &DB{sql: s, path: path, backups: dir, opts: Options{Reader: reader, Clock: clk}}
	if name, err = d.dailyCopy(); err != nil {
		return "", err
	}
	if !usableCopy(filepath.Join(dir, name), reader) {
		return "", fmt.Errorf("the copy %s cannot be read", name)
	}
	return name, nil
}
