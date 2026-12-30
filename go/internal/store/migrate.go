package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"nestbox/internal/decl"
)

// The store's own module: its schema table, one row per module.
const storeModule = "store"

// namesForm is the store's own form that marks a database written since
// sessions, hosts and services got their present names; it changes no
// table. A database whose store row is older was written by an earlier
// build under other names and is not read (OlderError).
const namesForm = 2

var storeMigrations = []decl.Migration{
	{Version: 1, SQL: `CREATE TABLE schema (
		module     TEXT PRIMARY KEY,
		version    INTEGER NOT NULL,
		min_reader INTEGER NOT NULL,
		written_by TEXT NOT NULL
	)`},
	{Version: namesForm, SQL: `SELECT 1`},
}

// firstReader is the first form of a database, from which on it is converted.
const firstReader = 1

// FormatName is the name of the database among the long-kept formats.
const FormatName = "database"

// Form is the form of the databases this program makes, and the newest it
// reads.
const Form = 2

// Declare adds the store's own table, its migrations and the database's form
// to its declarations.
func Declare(d *decl.Decl) {
	d.Table("schema")
	d.Migration(storeMigrations...)
	d.Format(decl.Format{Name: FormatName, Label: "the database", Where: "state/nestbox.db", Writes: Form, Reads: Form, Copied: true,
		Steps: []decl.Step{{From: 1, Version: "0.4.1"}}, Look: look})
}

type schemaRow struct {
	version, minReader int
	writtenBy          string
}

// conn is a database, one connection to it or a transaction.
type conn interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// readSchema reads the schema rows; a database without the table has none.
func readSchema(s conn) (map[string]schemaRow, error) {
	ctx := context.Background()
	rows := map[string]schemaRow{}
	var n int
	if err := s.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return rows, nil
	}
	q, err := s.QueryContext(ctx, `SELECT module, version, min_reader, written_by FROM schema`)
	if err != nil {
		return nil, err
	}
	defer q.Close()
	for q.Next() {
		var m string
		var r schemaRow
		if err := q.Scan(&m, &r.version, &r.minReader, &r.writtenBy); err != nil {
			return nil, err
		}
		rows[m] = r
	}
	return rows, q.Err()
}

// formOf is the form of a database: the newest reader any of its rows asks
// for, or 0 for one an earlier build wrote under other names, or without rows.
func formOf(rows map[string]schemaRow) int {
	form := 0
	for _, r := range rows {
		form = max(form, r.minReader)
	}
	if r, ok := rows[storeModule]; ok && r.version < namesForm {
		return 0
	}
	return form
}

// guard refuses a database of a newer form than reader, the row asking for
// the newest reader named, and one of an earlier form.
func guard(rows map[string]schemaRow, reader int) error {
	var worst *NewerError
	for m, r := range rows {
		if r.minReader > reader && (worst == nil || r.minReader > worst.MinReader ||
			r.minReader == worst.MinReader && m < worst.Module) {
			worst = &NewerError{Module: m, WrittenBy: r.writtenBy, MinReader: r.minReader, Reader: reader}
		}
	}
	if worst != nil {
		return worst
	}
	if form := formOf(rows); len(rows) > 0 && form < reader {
		return &OlderError{WrittenBy: rows[storeModule].writtenBy, Form: form, Reader: reader}
	}
	return nil
}

// Migrate brings each module's tables to the newest version its list
// declares, one migration per transaction, in order, but for a new module's
// first ones (firstStep). A module whose
// recorded version is already at or past its list (a newer program added a
// form) is left as it is. Before the first change of a database that
// held data when it was opened, one copy of it is written as it was.
// It never changes the database's form: a migration that belongs to a
// conversion (decl.Migration.MinReader) runs here only for a module that has no
// tables yet, whose data therefore needs none. The store's own module always
// runs first.
func (d *DB) Migrate(mods ...Module) error {
	if d.readOnly {
		return errors.New("the database is open read-only")
	}
	if d.older {
		return nil // a database of an earlier form is read as it is
	}
	all := append([]Module{{Name: storeModule, Migrations: storeMigrations}}, mods...)
	for _, m := range all {
		if err := checkModule(m, d.opts.Reader); err != nil {
			return err
		}
	}
	rows, err := readSchema(d.sql)
	if err != nil {
		return err
	}
	pending := false
	for _, m := range all {
		v := rows[m.Name].version
		pending = pending || len(m.Migrations) > v
		if i := nextOfConversion(m, v); i >= 0 && v > 0 {
			return fmt.Errorf("module %s, migration %d: it belongs to a conversion, which only a switch of versions runs",
				m.Name, m.Migrations[i].Version)
		}
	}
	if !pending {
		return nil
	}
	if d.existed && !d.copied {
		if err := d.conversionCopy(); err != nil {
			return fmt.Errorf("the copy before the tables change: %w", err)
		}
		d.copied = true
	}
	isNew, err := d.useReady(rows, mods)
	if err != nil {
		return err
	}
	var key readyKey
	made := false
	if isNew {
		key = d.readyKey(mods)
		if made, err = d.takeReady(key); err != nil {
			return err
		}
	}
	for _, m := range all {
		from := rows[m.Name].version
		to, ran := from+1, made && len(m.Migrations) > from
		if from == 0 {
			to = firstStep(m)
		}
		for ; !made && to <= len(m.Migrations); to++ {
			did, err := d.step(m, to)
			if err != nil {
				return err
			}
			ran = ran || did
		}
		if ran {
			d.opts.Log.Info("store.migrate", "a module's tables were changed", "module", m.Name,
				"from", from, "to", len(m.Migrations))
		}
	}
	if isNew && !made {
		return d.keepReady(key)
	}
	return nil
}

// nextOfConversion is the index of the first of m's migrations after version
// that belongs to a conversion; -1 for none.
func nextOfConversion(m Module, version int) int {
	for i := min(version, len(m.Migrations)); i < len(m.Migrations); i++ {
		if m.Migrations[i].MinReader > 0 {
			return i
		}
	}
	return -1
}

// firstStep is the version up to which a new module's tables are made in one
// transaction. A start that ended before it would leave a database that every
// later start refuses: one with a migration of a conversion still to run, or, of
// the store's own, one that reads as an earlier build's.
func firstStep(m Module) int {
	if m.Name == storeModule {
		return len(m.Migrations)
	}
	to := 1
	for _, mg := range m.Migrations {
		if mg.MinReader > 0 {
			to = mg.Version
		}
	}
	return to
}

// checkModule refuses a list that this program, of reader version reader,
// cannot run.
func checkModule(m Module, reader int) error {
	if m.Name == "" {
		return errors.New("a module's migrations need its name")
	}
	for i, mg := range m.Migrations {
		if mg.Version != i+1 {
			return fmt.Errorf("module %s: migration versions must rise from 1 by one", m.Name)
		}
		if mg.MinReader > reader {
			return fmt.Errorf("module %s, migration %d: it needs reader version %d, and this program is %d",
				m.Name, mg.Version, mg.MinReader, reader)
		}
	}
	return nil
}

// step brings the module m to the version to in one transaction, and says whether
// that was still to do. Install and the warden that it starts, or two wardens, can
// make the tables at the same time. So the transaction takes the lock for writing
// as it begins, which is the one moment at which SQLite waits for another
// program's, and only then reads what is there.
func (d *DB) step(m Module, to int) (ran bool, err error) {
	ctx := context.Background()
	c, err := d.sql.Conn(ctx)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return false, fmt.Errorf("module %s: %w", m.Name, err)
	}
	defer func() {
		if err != nil {
			_, _ = c.ExecContext(ctx, "ROLLBACK")
		}
	}()
	rows, err := readSchema(c)
	if err != nil {
		return false, err
	}
	for _, mg := range m.Migrations[min(rows[m.Name].version, to):to] {
		if err := runMigration(c, m.Name, mg, d.form, d.opts.Version); err != nil {
			return false, err
		}
		ran = true
	}
	_, err = c.ExecContext(ctx, "COMMIT")
	return ran, err
}

// runMigration runs one migration in tx and notes it in the module's row,
// which keeps the database at form.
func runMigration(tx conn, module string, mg decl.Migration, form int, version string) error {
	ctx := context.Background()
	_, err := tx.ExecContext(ctx, mg.SQL)
	if err == nil {
		_, err = tx.ExecContext(ctx, `INSERT INTO schema (module, version, min_reader, written_by) VALUES (?, ?, ?, ?)
			ON CONFLICT (module) DO UPDATE SET version = excluded.version, min_reader = excluded.min_reader,
			written_by = excluded.written_by`, module, mg.Version, form, version)
	}
	if err != nil {
		return fmt.Errorf("module %s, migration %d: %w", module, mg.Version, err)
	}
	return nil
}
