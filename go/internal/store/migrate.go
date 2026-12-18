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

// firstReader is the oldest reader version a new module's form allows until
// a migration raises it.
const firstReader = 1

// Declare adds the store's own table and migrations to its declarations.
func Declare(d *decl.Decl) {
	d.Table("schema")
	d.Migration(storeMigrations...)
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

// guard refuses a database any of whose rows needs a newer reader, the
// row asking for the newest reader named, and then one an earlier build
// wrote under other names.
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
	if r, ok := rows[storeModule]; ok && r.version < namesForm {
		return &OlderError{WrittenBy: r.writtenBy}
	}
	return nil
}

// Migrate brings each module's tables to the newest version its list
// declares, one migration per transaction, in order. A module whose
// recorded version is already at or past its list (a newer program added a
// form) is left as it is. Before the first conversion of a database that
// held data when it was opened, one copy of it is written in its old form.
// A migration may raise the oldest reader allowed; it may not raise it past
// this program's own reader version. The store's own module always runs
// first.
func (d *DB) Migrate(mods ...Module) error {
	if d.readOnly {
		return errors.New("the database is open read-only")
	}
	if d.older {
		return nil // an earlier build's database is read as it is, never converted
	}
	all := append([]Module{{Name: storeModule, Migrations: storeMigrations}}, mods...)
	for _, m := range all {
		if err := d.checkModule(m); err != nil {
			return err
		}
	}
	rows, err := readSchema(d.sql)
	if err != nil {
		return err
	}
	pending := false
	for _, m := range all {
		pending = pending || len(m.Migrations) > rows[m.Name].version
	}
	if !pending {
		return nil
	}
	if d.existed && !d.copied {
		if err := d.conversionCopy(); err != nil {
			return fmt.Errorf("the copy before a conversion: %w", err)
		}
		d.copied = true
	}
	for _, m := range all {
		row, had := rows[m.Name]
		if !had {
			row.minReader = firstReader
		}
		from := row.version
		for _, mg := range m.Migrations[min(row.version, len(m.Migrations)):] {
			if mg.MinReader > 0 {
				row.minReader = mg.MinReader
			}
			if err := d.step(m.Name, mg, row.minReader); err != nil {
				return fmt.Errorf("module %s, migration %d: %w", m.Name, mg.Version, err)
			}
			row.version = mg.Version
		}
		if row.version != from {
			d.opts.Log.Info("store.migrate", "a module's tables were converted", "module", m.Name,
				"from", from, "to", row.version)
		}
	}
	return nil
}

func (d *DB) checkModule(m Module) error {
	if m.Name == "" {
		return errors.New("a module's migrations need its name")
	}
	for i, mg := range m.Migrations {
		if mg.Version != i+1 {
			return fmt.Errorf("module %s: migration versions must rise from 1 by one", m.Name)
		}
		if mg.MinReader > d.opts.Reader {
			return fmt.Errorf("module %s, migration %d: it needs reader version %d, and this program is %d",
				m.Name, mg.Version, mg.MinReader, d.opts.Reader)
		}
	}
	return nil
}

func (d *DB) step(module string, mg decl.Migration, minReader int) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(mg.SQL); err != nil {
		_ = tx.Rollback()
		return err
	}
	if _, err := tx.Exec(`INSERT INTO schema (module, version, min_reader, written_by) VALUES (?, ?, ?, ?)
		ON CONFLICT (module) DO UPDATE SET version = excluded.version, min_reader = excluded.min_reader,
		written_by = excluded.written_by`, module, mg.Version, minReader, d.opts.Version); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}
