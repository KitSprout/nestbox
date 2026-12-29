package store

import (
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

// readSchema reads the schema rows; a database without the table has none.
func readSchema(s *sql.DB) (map[string]schemaRow, error) {
	rows := map[string]schemaRow{}
	var n int
	if err := s.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'schema'`).Scan(&n); err != nil {
		return nil, err
	}
	if n == 0 {
		return rows, nil
	}
	q, err := s.Query(`SELECT module, version, min_reader, written_by FROM schema`)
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
// declares, one migration per transaction, in order; a new module's up to its
// last one of a conversion are one transaction. A module whose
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
	for _, m := range all {
		from := rows[m.Name].version
		todo := m.Migrations[min(from, len(m.Migrations)):]
		if from == 0 {
			// A start that ended between them would leave tables for which no
			// later one runs the migrations of a conversion.
			n := lastOfConversion(m) + 1
			if err := d.step(m.Name, todo[:n]...); err != nil {
				return err
			}
			todo = todo[n:]
		}
		for _, mg := range todo {
			if err := d.step(m.Name, mg); err != nil {
				return err
			}
		}
		if len(m.Migrations) > from {
			d.opts.Log.Info("store.migrate", "a module's tables were changed", "module", m.Name,
				"from", from, "to", len(m.Migrations))
		}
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

// lastOfConversion is the index of the last of m's migrations that belongs to a
// conversion; -1 for none.
func lastOfConversion(m Module) int {
	last := -1
	for i, mg := range m.Migrations {
		if mg.MinReader > 0 {
			last = i
		}
	}
	return last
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

// step runs migrations of module in one transaction.
func (d *DB) step(module string, mgs ...decl.Migration) error {
	if len(mgs) == 0 {
		return nil
	}
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	for _, mg := range mgs {
		if err := runMigration(tx, module, mg, d.form, d.opts.Version); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

// runMigration runs one migration in tx and notes it in the module's row,
// which keeps the database at form. The row comes first: SQLite waits for another
// program's write only where a transaction begins with a write, and refuses one
// that has read before. The store's own first migration makes the table of the rows.
func runMigration(tx *sql.Tx, module string, mg decl.Migration, form int, version string) error {
	note := func() error {
		_, err := tx.Exec(`INSERT INTO schema (module, version, min_reader, written_by) VALUES (?, ?, ?, ?)
			ON CONFLICT (module) DO UPDATE SET version = excluded.version, min_reader = excluded.min_reader,
			written_by = excluded.written_by`, module, mg.Version, form, version)
		return err
	}
	run := func() error { _, err := tx.Exec(mg.SQL); return err }
	first, then := note, run
	if module == storeModule {
		first, then = run, note
	}
	err := first()
	if err == nil {
		err = then()
	}
	if err != nil {
		return fmt.Errorf("module %s, migration %d: %w", module, mg.Version, err)
	}
	return nil
}
