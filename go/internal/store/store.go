// Package store is nestbox's database: one SQLite file, state/nestbox.db,
// opened through a pure-Go driver in WAL mode. Only the warden writes; the
// hook and tool programs open it read-only while the warden is down. Each
// module declares its own tables and forward-only migrations; the store runs
// them and keeps one row per module in its own schema table, with the oldest
// reader version allowed to use the file and the version that wrote it. A
// program whose reader version is below a row's oldest reader neither reads
// nor writes the database.
//
// The highest oldest reader of the rows is the database's form. What only adds
// to the tables leaves it and is made when the warden opens the database. A
// database of an earlier form is not touched at a start: a switch of versions
// saves it (Snapshot) and converts it (Convert).
//
// The store also writes the daily copies and the copy before its tables grow,
// and recovers from a missing or damaged file using the newest copy it can
// read. It creates no table of any feature.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite" // registers the "sqlite" driver

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// Options are what the warden opens the database with.
type Options struct {
	// Reader is this program's reader version, which is also the form of the
	// databases it makes. A database of a newer form is refused with a
	// *NewerError, one of an earlier form with an *OlderError.
	Reader int
	// Version is this program's version, recorded as the writer of the
	// forms it creates.
	Version string
	Clock   clock.Clock  // nil: the real clock
	Log     *logx.Logger // nil: no records
	// AcceptOlder opens a database of an earlier form, to be read as it is
	// (uninstall reads what install wrote); nothing of it is converted and no
	// table is added. Without it such a database is an *OlderError.
	AcceptOlder bool
	// SettingsMayPrecede: settings files alone are no sign of an earlier
	// start, so a missing database is a loss only when copies exist. Install
	// opens the database before nestbox ever ran there, and a person may
	// have written host.toml first (to set the host's name).
	SettingsMayPrecede bool
	// OwnTables: a test that is about the migrations has them make the tables of
	// a new database in a test binary too, where a copy of one made before else
	// takes their place. One that opens the same new database from two sides at
	// once needs it too, since the copy replaces the file. Built programs always
	// run them.
	OwnTables bool
}

// Module is one module's migrations, as its declarations list them.
type Module struct {
	Name       string
	Migrations []decl.Migration
}

// DB is an open database.
type DB struct {
	sql      *sql.DB
	path     string
	backups  string
	opts     Options
	readOnly bool
	rec      Recovery
	form     int  // the database's form
	existed  bool // the file held data when it was opened
	copied   bool // the copy before the tables grow is written for this opening
	older    bool // of an earlier form; opened with AcceptOlder
}

// ErrMissing: the database file does not exist.
var ErrMissing = errors.New("the database does not exist")

// NewerError says the database was written for a newer reader than this
// program: nothing of it is read or written.
type NewerError struct {
	Module    string // the module whose form needs the newer reader
	WrittenBy string // the nestbox version that wrote that form
	MinReader int    // the oldest reader version allowed
	Reader    int    // this program's reader version
}

func (e *NewerError) Error() string {
	return fmt.Sprintf("the database was written by nestbox %s for reader version %d or later, and this nestbox is reader version %d",
		e.WrittenBy, e.MinReader, e.Reader)
}

// OlderError says the stored data is of an earlier form than this program's:
// the database, or, where that is missing or damaged, its newest whole copy, or
// the settings files.
// Nothing of it is read, written or started anew until a switch of versions has
// converted it. Its text is the one line a person is shown.
//
// It also stands for a lost database whose copies cannot be read, so that their
// form is not known: Copies is their folder then, and the rest is empty.
type OlderError struct {
	Copies string
	// WrittenBy is the nestbox version that last wrote the store's own form;
	// "" where only the settings are of an earlier form, which do not say.
	WrittenBy string
	// Form is the data's form; 0 for that of an earlier build that used other
	// names, which no release converts.
	Form   int
	Reader int    // this program's reader version
	Data   string // the data location
}

func (e *OlderError) Error() string {
	if e.Copies != "" {
		return fmt.Sprintf("the database is missing or damaged, and its copies in %s cannot be read; %s, then start again",
			e.Copies, e.AllowCopies())
	}
	if e.Form < firstReader {
		return fmt.Sprintf("the data location was written by nestbox %s, which used other names; no release converts this data, "+
			"and it stays as it is. To begin anew, move %s away and run 'nestbox install'", e.WrittenBy, e.Data)
	}
	if e.WrittenBy == "" {
		return fmt.Sprintf("the stored data is in form %d, and this nestbox uses form %d; run 'nestbox install' to convert it", e.Form, e.Reader)
	}
	return fmt.Sprintf("the database was written by nestbox %s in form %d, and this nestbox uses form %d; "+
		"run 'nestbox install' to convert it", e.WrittenBy, e.Form, e.Reader)
}

// Code is the reason as programs read it.
func (e *OlderError) Code() string {
	if e.Copies != "" {
		return "copies_unreadable"
	}
	if e.Form < firstReader {
		return "data_too_old"
	}
	return "database_older"
}

// RecoveryKind is what Open did about a missing or damaged file.
type RecoveryKind int

const (
	NotRecovered RecoveryKind = iota // the file was fine, or this is the first start
	Restored                         // the newest copy it could read was put in place
	StartedEmpty                     // no copy could be read: a new, empty database
)

// Cause is why Open recovered.
type Cause int

const (
	Corrupt Cause = iota + 1 // not a database, reported damaged, or its integrity check failed
	Missing                  // gone, or an empty file, while copies or nestbox's settings files exist
)

// Recovery reports what Open did. The warden records it as an event; the
// store cannot, being below the events package.
type Recovery struct {
	Kind   RecoveryKind
	Cause  Cause
	From   string // the copy's file name, when restored
	Reason string // what was wrong with a damaged file
}

// Open opens the database of lay for writing, as the warden does at start.
// A damaged file is set aside and replaced by the newest whole copy
// (one of a later form is skipped), or by an empty database where there is none; a
// missing or empty file likewise when copies or nestbox's settings files show
// this is not a first start. Where that copy or the settings are of an
// earlier form, nothing is set aside or started anew.
//
// Data of an earlier form is an *OlderError and is left untouched, the settings'
// too where the database is of the present one (SettingsForm); a database of a
// newer form is a *NewerError, and no copy is used in its place. Any other fault
// (no permission, a full disk, a busy file) is an error and nothing is moved. A
// whole database is opened though its copies cannot be read or their folder is
// away; a lost one is not begun anew then.
// The store's own table is made before Open returns.
func Open(lay layout.Layout, o Options) (*DB, error) {
	if o.Clock == nil {
		o.Clock = clock.Real()
	}
	backups := lay.DBBackups()
	refuse := func(err error) (*DB, error) { return nil, o.refused(err, lay.Data) }
	if err := fsx.EnsureDir(filepath.Dir(lay.DB())); err != nil {
		return nil, err
	}
	noCopies := fsx.EnsureDir(backups) // counts only where the database is lost
	// Where the database is a link, SQLite keeps its files beside the one it
	// leads to; that one is set aside and replaced, and the link stays.
	path, err := fsx.Resolve(lay.DB())
	if err != nil {
		return nil, err
	}
	var rec Recovery
	// Where the settings are of an earlier form and no whole copy is left,
	// uninstall gets a new database of that form, which the version before still
	// opens.
	c, found := newestCopy(backups, o.Reader)
	if unread := copiesUnread(backups, found); unread != nil {
		noCopies = unread
	} else if _, err := os.Stat(backups); err == nil {
		noCopies = nil // what is there can be read, though its mode could not be set
	}
	older := o.earlierSettings(lay, decl.Found{Present: found, Form: formOf(c.rows)})
	lost := func(cause Cause, side map[string]string) (err error) {
		if noCopies != nil { // the copy that is to take its place can be there
			putSideLinksBack(path, side, cause)
			return noCopies
		}
		if older != nil && o.AcceptOlder {
			if !found {
				o.Reader = older.Form
			}
			older = nil
		}
		rec, err = restore(path, backups, o, cause, side, older)
		return err
	}
	fi, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist), err == nil && fi.Size() == 0: // SQLite takes an empty file for a new database
		if older != nil || noCopies != nil || notFirstStart(lay, o.SettingsMayPrecede) {
			if err := lost(Missing, nil); err != nil {
				return refuse(err)
			}
		}
	case err != nil:
		return nil, err
	case fi.IsDir() && path != lay.DB():
		return nil, fmt.Errorf("%s is a link to the folder %s, where the database's file has to be; make it a link to that file, or remove it, then start again",
			lay.DB(), path)
	case fi.IsDir():
		return nil, fmt.Errorf("%s is a folder, where nestbox keeps the database's file; move it away, then start again", path)
	default:
		// SQLite consumes a damaged file's -wal and -shm while it opens and
		// closes it, so they are linked aside first, to be kept beside the
		// damaged copy.
		side := linkSideFiles(path)
		var d *sql.DB
		err := beginsAsOne(path)
		if err == nil {
			d, err = openWriter(path)
		}
		if err == nil {
			if err = quickCheck(d); err != nil {
				d.Close()
			}
		}
		if err == nil {
			dropSideLinks(side)
			return finish(d, path, lay, o, rec)
		}
		if !damaged(err) {
			dropSideLinks(side)
			return nil, fmt.Errorf("database %s: %w", path, err)
		}
		if err := lost(Corrupt, side); err != nil {
			return refuse(err)
		}
	}
	d, err := openWriter(path)
	if err != nil {
		return nil, fmt.Errorf("database %s: %w", path, err)
	}
	return finish(d, path, lay, o, rec)
}

// finish checks the forms of the database at path and of the settings, then
// makes the store's own table and reports the recovery.
func finish(s *sql.DB, path string, lay layout.Layout, o Options, rec Recovery) (*DB, error) {
	d := &DB{sql: s, path: path, backups: lay.DBBackups(), opts: o, rec: rec}
	rows, err := readSchema(s)
	if err != nil {
		s.Close()
		return nil, err
	}
	var older *OlderError
	if err := guard(rows, o.Reader); errors.As(err, &older) && o.AcceptOlder {
		d.older = true
	} else if err != nil {
		s.Close()
		return nil, o.refused(err, lay.Data)
	}
	if !o.AcceptOlder && len(rows) > 0 {
		if e := o.earlierSettings(lay, decl.Found{Present: true, Form: formOf(rows)}); e != nil {
			s.Close()
			return nil, o.refused(e, lay.Data)
		}
	}
	if d.rec.Kind == NotRecovered && !d.older {
		if d.rec, err = anew(s); err != nil {
			s.Close()
			return nil, err
		}
		rec = d.rec
	}
	d.existed = len(rows) > 0
	if d.form = formOf(rows); !d.existed {
		d.form = o.Reader
	}
	if err := d.Migrate(); err != nil {
		s.Close()
		return nil, err
	}
	// SQLite creates the file and its -wal and -shm with the process's
	// umask; nestbox's files are for its user only.
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		_ = os.Chmod(f, layout.FileMode)
	}
	// Asked of the connection, not of what it was opened with.
	var sync int
	if err := s.QueryRow("PRAGMA synchronous").Scan(&sync); err != nil {
		s.Close()
		return nil, err
	}
	o.Log.Info("store.open", "the database is open for writing", "synchronous", sync)
	switch rec.Kind {
	case Restored:
		o.Log.Warn("store.open", "db_restored", "the database was replaced by the newest copy that could be read",
			"cause", rec.Cause.String(), "from", rec.From, "reason", rec.Reason)
	case StartedEmpty:
		o.Log.Warn("store.open", "db_started_empty", "no copy of the database could be read; it starts empty",
			"cause", rec.Cause.String(), "reason", rec.Reason)
	}
	return d, nil
}

// refused logs the form for which the data location data is left as it is, and
// gives err with that place in it; any other error as it is.
func (o Options) refused(err error, data string) error {
	var older *OlderError
	if errors.As(err, &older) && older.Copies == "" {
		older.Data = data
		o.Log.Warn("store.open", "db_older_form", "the stored data is of an earlier form; it is left as it is",
			"written_by", older.WrittenBy, "form", older.Form, "reader", older.Reader)
	}
	var ne *NewerError
	if errors.As(err, &ne) {
		o.Log.Warn("store.open", "db_newer_reader", "the database was written for a newer nestbox; it is left as it is",
			"module", ne.Module, "written_by", ne.WrittenBy, "min_reader", ne.MinReader, "reader", ne.Reader)
	}
	return err
}

// notFirstStart: a missing database is a loss, not a first start, when
// copies or nestbox's settings files exist; with copiesOnly, when copies do.
func notFirstStart(lay layout.Layout, copiesOnly bool) bool {
	if cs, _ := listCopies(lay.DBBackups()); len(cs) > 0 {
		return true
	}
	if copiesOnly {
		return false
	}
	for _, p := range []string{lay.HostSettings(), lay.FolderSettings(), lay.RulesSettings()} {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func openWriter(path string) (*sql.DB, error) {
	if fi, err := os.Stat(path); !fsx.Flushes() && (err != nil || fi.Size() == 0) {
		// The change of a new file to its log waits for the disk whatever synchronous says:
		// for less of it than from a journal beside the file. It has an opening of its own,
		// since a connection that is made anew runs its pragmas on what is there by then.
		s, err := openSQL(path, "_pragma=busy_timeout(5000)&_pragma=journal_mode(MEMORY)&_pragma=journal_mode(WAL)")
		if err != nil {
			return nil, err
		}
		if err := s.Close(); err != nil {
			return nil, err
		}
	}
	return openSQL(path, "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"+
		"&_pragma=foreign_keys(1)&_pragma=synchronous("+Synchronous()+")")
}

// Synchronous is how the database waits for the disk: FULL, after every
// transaction, or OFF where files do not wait either (fsx.Flushes).
func Synchronous() string {
	if fsx.Flushes() {
		return "FULL"
	}
	return "OFF"
}

// asAddress escapes what has a meaning of its own in an address.
var asAddress = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")

// openSQL opens the database file at path with options, which are the parameters
// of SQLite's address of a file. No other function makes such an address: a
// folder can have a name that ends the path in it early.
func openSQL(path, options string) (*sql.DB, error) {
	s, err := sql.Open("sqlite", "file:"+asAddress.Replace(path)+"?"+options)
	if err != nil {
		return nil, err
	}
	s.SetMaxOpenConns(1) // one connection: transactions are serialised
	if err := s.Ping(); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

// OpenReadOnly opens the database only for reading, beside a running warden or
// without one. It creates, checks, restores and converts nothing: a
// missing or empty file is ErrMissing, a database of a newer form a
// *NewerError, and the caller goes without what it wanted to read. One of an
// earlier form is opened as it is, since what is asked for without a warden,
// such as where the entry is, is asked for before a conversion too; one of an
// earlier build under other names is an *OlderError.
func OpenReadOnly(path string, reader int) (*DB, error) {
	if fi, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) || err == nil && fi.Size() == 0 {
		return nil, fmt.Errorf("%w: %s", ErrMissing, path)
	} else if err != nil {
		return nil, err
	}
	s, err := openSQL(path, "mode=ro&_pragma=busy_timeout(1000)&_pragma=query_only(1)")
	if err != nil {
		return nil, fmt.Errorf("database %s (read-only): %w", path, err)
	}
	rows, err := readSchema(s)
	if err == nil {
		err = guard(rows, reader)
	}
	if older := (*OlderError)(nil); errors.As(err, &older) {
		if older.Data = filepath.Dir(filepath.Dir(path)); older.Form >= firstReader {
			err = nil
		}
	}
	if err != nil {
		s.Close()
		return nil, err
	}
	return &DB{sql: s, path: path, readOnly: true, opts: Options{Reader: reader, Clock: clock.Real()}}, nil
}

// Recovery is what Open did about a missing or damaged file.
func (d *DB) Recovery() Recovery { return d.rec }

// Tx is one transaction of the database. Its methods are those of *sql.Tx;
// work that must happen only once the transaction is committed, such as
// handing a new event to its outputs, is added with AfterCommit.
type Tx struct {
	*sql.Tx
	after []func()
}

// AfterCommit adds f to run once the transaction has committed, after the
// work added before it; on a rollback it never runs.
func (t *Tx) AfterCommit(f func()) { t.after = append(t.after, f) }

// Tx runs fn in one transaction, committed when fn returns nil and rolled
// back otherwise, then runs the work fn added with AfterCommit. The database
// has one connection, so a second Tx started inside fn waits for this one:
// code that may run inside a transaction takes the caller's *Tx instead. On
// a read-only handle every write fails.
func (d *DB) Tx(ctx context.Context, fn func(*Tx) error) error {
	stx, err := d.sql.BeginTx(ctx, &sql.TxOptions{ReadOnly: d.readOnly})
	if err != nil {
		return err
	}
	tx := &Tx{Tx: stx}
	committed := false
	defer func() {
		if !committed {
			_ = stx.Rollback()
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	if err := stx.Commit(); err != nil {
		return err
	}
	committed = true
	for _, f := range tx.after {
		f()
	}
	return nil
}

// Close closes the database.
func (d *DB) Close() error { return d.sql.Close() }

func (c Cause) String() string {
	switch c {
	case Corrupt:
		return "corrupt"
	case Missing:
		return "missing"
	}
	return fmt.Sprintf("Cause(%d)", int(c))
}
