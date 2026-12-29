package store

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// thereAt is ErrMissing for a database that is missing or an empty file, which
// SQLite would take for a new one.
func thereAt(path string) error {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || err == nil && fi.Size() == 0 {
		return fmt.Errorf("%w: %s", ErrMissing, path)
	}
	return err
}

// walMode are the bytes 18 and 19 of a database's file, by which it is changed
// through a write-ahead log.
var walMode = []byte{2, 2}

// throughALog makes sure that the database at path, which nobody has open, is
// changed through a write-ahead log: with a rollback journal instead, a
// transaction that is cut leaves a file that SQLite plays into whatever
// database is at the place then. A copy is not in that mode, and SQLite would
// change it by such a journal.
func throughALog(path string) error {
	if hasSide(path) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer f.Close()
	mode := make([]byte, len(walMode))
	if _, err := f.ReadAt(mode, 18); err != nil || bytes.Equal(mode, walMode) {
		return err
	}
	if _, err := f.WriteAt(walMode, 18); err != nil {
		return err
	}
	return f.Sync()
}

// openAny opens the database at path for writing whatever its form; a missing
// or empty file is ErrMissing. The keys between tables are not enforced: a
// conversion makes tables anew, and dropping one would else empty those that
// name it.
func openAny(path string) (*sql.DB, error) {
	if err := thereAt(path); err != nil {
		return nil, err
	}
	s, err := openSQL(path, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)")
	if err != nil {
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return s, nil
}

// sqliteMagic begins every file of a database.
const sqliteMagic = "SQLite format 3\x00"

// beginsAsOne finds a file that is no database, as a damage, without opening it
// as one: SQLite writes files beside even such a file.
func beginsAsOne(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(sqliteMagic))
	if _, err := io.ReadFull(f, head); err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return err // it could not be read, which says nothing of what it holds
	}
	if string(head) != sqliteMagic {
		return fmt.Errorf("database %s: %w: it is not a database", path, errIntegrity)
	}
	return nil
}

// openWhole opens the database at path, of any form, only for reading: neither
// the file nor its write-ahead log is changed. A missing or empty file is
// ErrMissing, one that is not whole a damage (Damaged).
func openWhole(path string) (*sql.DB, error) {
	path, err := fsx.Resolve(path) // its log lies beside the file that a link leads to
	if err != nil {
		return nil, err
	}
	if err := thereAt(path); err != nil {
		return nil, err
	}
	if err := beginsAsOne(path); err != nil {
		return nil, err
	}
	// While nobody has the database open there is no log, and SQLite is told that
	// the file does not change: else it would make a log and its index, which stay.
	// A log that has appeared meanwhile says that somebody opened it.
	quiet := !hasSide(path)
	s, err := readWhole(path, quiet)
	if quiet && hasSide(path) {
		if err == nil {
			s.Close()
		}
		s, err = readWhole(path, false)
	}
	if err != nil {
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return s, nil
}

func hasSide(path string) bool {
	for _, side := range []string{"-wal", "-journal"} {
		if _, err := os.Lstat(path + side); err == nil {
			return true
		}
	}
	return false
}

func readWhole(path string, unchanging bool) (*sql.DB, error) {
	options := "mode=ro&_pragma=busy_timeout(5000)"
	if unchanging {
		options += "&immutable=1"
	}
	s, err := openSQL(path, options)
	if err != nil {
		return nil, err
	}
	if err := quickCheck(s); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// Damaged says whether err of Snapshot means that the database's file itself is
// damaged, as opposed to a fault around it.
func Damaged(err error) bool { return damaged(err) }

// isGone: there is no whole database, so its newest copy counts.
func isGone(err error) bool { return errors.Is(err, ErrMissing) || damaged(err) }

// look finds the form of the database in the data location data; where that is
// missing or damaged, the form of its newest whole copy, which takes its place.
func look(data string) (decl.Found, error) {
	lay := layout.Layout{Data: data}
	found := func(rows map[string]schemaRow) decl.Found {
		return decl.Found{Present: len(rows) > 0, Form: formOf(rows), WrittenBy: rows[storeModule].writtenBy}
	}
	s, err := openWhole(lay.DB())
	if isGone(err) {
		c, ok := newestCopy(lay.DBBackups(), Form)
		if unread := copiesUnread(lay.DBBackups(), ok); unread != nil {
			return decl.Found{}, unread
		}
		return found(c.rows), nil
	}
	if err != nil {
		return decl.Found{}, err
	}
	defer s.Close()
	rows, err := readSchema(s)
	if err != nil {
		return decl.Found{}, err
	}
	return found(rows), nil
}

// NewestCopy is the path of the newest whole copy of the database that this
// program can read or convert; "" when there is none.
func NewestCopy(lay layout.Layout) string {
	c, _ := newestCopy(lay.DBBackups(), Form)
	return c.path
}

// TakenCopy is the copy that took the place of a database; Name is "" where
// none did.
type TakenCopy struct {
	Name    string
	At      time.Time // when the copy was written
	Damaged bool      // the database was damaged, not missing
	Lost    bool      // it is gone, and there is no copy
}

// TakeNewestCopy puts the newest whole copy, of a form that reader reads, in place of a
// missing or damaged database. Nothing is set aside: the caller has saved what is there. A whole
// database stays, and so does what is there when there is no such copy (Lost).
func TakeNewestCopy(lay layout.Layout, reader int) (TakenCopy, error) {
	path, err := fsx.Resolve(lay.DB())
	if err != nil {
		return TakenCopy{}, err
	}
	s, err := openWhole(path)
	if err == nil {
		return TakenCopy{}, s.Close()
	}
	if !isGone(err) {
		return TakenCopy{}, err
	}
	hurt := damaged(err)
	c, ok := newestCopy(lay.DBBackups(), reader)
	if !ok {
		return TakenCopy{Damaged: hurt, Lost: true}, CopiesUnread(lay)
	}
	b, err := os.ReadFile(c.path)
	if err != nil {
		return TakenCopy{}, err
	}
	if err := dropSides(path); err != nil { // of the file that is replaced
		return TakenCopy{}, err
	}
	return TakenCopy{Name: filepath.Base(c.path), At: copyTime(c.path), Damaged: hurt}, fsx.WriteFile(path, b, layout.FileMode)
}

func dropSides(path string) error {
	for _, suffix := range sideSuffixes {
		if err := os.Remove(path + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// begunAnew is the number a database that MakeEmpty made carries in its header until
// it is opened for writing (user_version, which nothing else sets): 0 for any other.
var begunAnew = map[Cause]int{Missing: 1, Corrupt: 2}

// MakeEmpty puts an empty database of the earlier form in place of the one of lay that
// is lost (TakenCopy.Lost), so that a conversion has one to carry data into that other
// files hold. It is as the version version left it with nothing in it. The next Open
// says that it was begun anew.
func MakeEmpty(ctx context.Context, lay layout.Layout, form int, version string, damaged bool, mods []Module) error {
	path, err := fsx.Resolve(lay.DB())
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := errors.Join(dropSides(path), fsx.EnsureDir(filepath.Dir(path))); err != nil {
		return err
	}
	s, err := openWriter(path)
	if err != nil {
		return err
	}
	defer s.Close()
	tx, err := s.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r := running{tx: tx, version: version, at: map[string]int{}}
	mods = append([]Module{{Name: storeModule, Migrations: storeMigrations}}, mods...)
	if err := r.run(mods, func(mg decl.Migration) bool { return mg.MinReader <= form }, form); err != nil {
		return err
	}
	cause := Missing
	if damaged {
		cause = Corrupt
	}
	if _, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", begunAnew[cause])); err != nil {
		return err
	}
	return tx.Commit()
}

// anew takes note of a database that MakeEmpty made, once.
func anew(s *sql.DB) (Recovery, error) {
	var n int
	if err := s.QueryRow("PRAGMA user_version").Scan(&n); err != nil || n == 0 {
		return Recovery{}, err
	}
	for cause, of := range begunAnew {
		if n == of {
			_, err := s.Exec("PRAGMA user_version = 0")
			return Recovery{Kind: StartedEmpty, Cause: cause}, err
		}
	}
	return Recovery{}, nil
}

// Snapshot is the database at path, of any form, as the bytes of one file that
// holds what its write-ahead log holds too; a missing or empty file is
// ErrMissing, a damaged one an error (Damaged). Neither the file nor its log is
// changed. Read gives the caller the database it was
// taken from, for what is to be known of it; nil: nothing.
func Snapshot(ctx context.Context, path string, read func(*sql.Tx) error) ([]byte, error) {
	s, err := openWhole(path)
	if err != nil {
		return nil, err
	}
	defer s.Close()
	if read != nil {
		if err := inRead(ctx, s, read); err != nil {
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

// Read gives read the database at path, of any form. A missing or empty file is
// ErrMissing, a damaged one an error (Damaged). Neither the file nor its log is changed.
func Read(ctx context.Context, path string, read func(*sql.Tx) error) error {
	s, err := openWhole(path)
	if err != nil {
		return err
	}
	return errors.Join(inRead(ctx, s, read), s.Close())
}

func inRead(ctx context.Context, s *sql.DB, read func(*sql.Tx) error) error {
	tx, err := s.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	return read(tx)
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
	if path, err = fsx.Resolve(path); err != nil {
		return 0, err
	}
	if err := thereAt(path); errors.Is(err, ErrMissing) {
		return 0, nil
	} else if err != nil {
		return 0, err
	}
	if err := beginsAsOne(path); err != nil {
		return 0, err
	}
	if err := throughALog(path); err != nil {
		return 0, err
	}
	s, err := openAny(path)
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
		// A migration of the conversion at a number the tables have already would
		// be passed over, and with it what it takes away.
		at := rows[m.Name].version
		for _, mg := range m.Migrations {
			if mg.MinReader > from && mg.Version <= at {
				return from, fmt.Errorf("the tables of the module %s are at %d, where this nestbox has the migration %d of the conversion to form %d; "+
					"the data is of a version this one does not know", m.Name, at, mg.Version, mg.MinReader)
			}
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

// CopyNow writes a copy of the database at path into the folder dir, and makes
// sure a program of reader version reader can start from it. Nothing is deleted.
// It is named as one of a conversion, not as a daily one: a version that is gone
// back to would else take it for its copy of the day, and it cannot read it. The
// next such copy, written before the tables change, takes its place.
func CopyNow(path, dir string, clk clock.Clock, reader int) (name string, err error) {
	s, err := openAny(path)
	if err != nil {
		return "", err
	}
	defer s.Close()
	d := &DB{sql: s, path: path, backups: dir, opts: Options{Reader: reader, Clock: clk}}
	name = conversionPrefix + d.stamp() + copySuffix
	if err := d.vacuumInto(filepath.Join(dir, name)); err != nil {
		return "", err
	}
	if rows, ok := readCopy(filepath.Join(dir, name)); !ok || guard(rows, reader) != nil {
		return "", fmt.Errorf("the copy %s cannot be read", name)
	}
	return name, nil
}
