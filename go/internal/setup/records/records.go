// Package records holds what install recorded: the setup_steps table, its
// declarations and the reading and writing of its rows.
package records

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/store"
)

// Name is the name of the module that owns the setup_steps table.
const Name = "setup"

// tableSteps holds what install recorded: one row per finished step, per
// answer given and per start-at-boot file written. A row is a name, a value
// (text; JSON when it has parts) and the time it was written.
const tableSteps = entryplace.StepsTable

var migrations = []decl.Migration{
	{Version: 1, SQL: `CREATE TABLE setup_steps (
		name  TEXT PRIMARY KEY,
		value TEXT NOT NULL,
		at    INTEGER NOT NULL
	)`},
}

// Declare adds the setup module's declarations to d, which is named Name: its
// table and the migration that creates it. The program's list of declarations
// includes it (see the app package), and the warden's database opening runs
// its migration, so a warden that starts before install ever ran finds the
// table.
func Declare(d *decl.Decl) {
	d.Table(tableSteps)
	d.Migration(migrations...)
}

// Module is the migrations as the store runs them.
func Module() store.Module { return store.Module{Name: Name, Migrations: migrations} }

// Table is the setup_steps table of an open database; without one nothing is
// recorded.
type Table struct {
	DB  *store.DB
	Clk clock.Clock
}

// Get reads a row; ok is false when there is none.
func (r Table) Get(ctx context.Context, name string) (value string, ok bool, err error) {
	if r.DB == nil {
		return "", false, nil
	}
	err = r.DB.Tx(ctx, func(tx *store.Tx) error {
		e := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, name).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	return value, ok, err
}

// Put writes a row, replacing one of the same name.
func (r Table) Put(ctx context.Context, name, value string) error {
	return r.DB.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO setup_steps (name, value, at) VALUES (?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET value = excluded.value, at = excluded.at`,
			name, value, r.Clk.Now().Unix())
		return err
	})
}

// List reads the rows whose names start with prefix, name to value.
func (r Table) List(ctx context.Context, prefix string) (map[string]string, error) {
	out := map[string]string{}
	if r.DB == nil {
		return out, nil
	}
	err := r.DB.Tx(ctx, func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT name, value FROM setup_steps WHERE substr(name, 1, ?) = ?`, len(prefix), prefix)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var n, v string
			if err := rows.Scan(&n, &v); err != nil {
				return err
			}
			out[strings.TrimPrefix(n, prefix)] = v
		}
		return rows.Err()
	})
	return out, err
}

// Delete removes the row of each name; a name with no row is fine.
func (r Table) Delete(ctx context.Context, names ...string) error {
	if r.DB == nil {
		return nil
	}
	return r.DB.Tx(ctx, func(tx *store.Tx) error {
		for _, n := range names {
			if _, err := tx.Exec(`DELETE FROM setup_steps WHERE name = ?`, n); err != nil {
				return err
			}
		}
		return nil
	})
}

// ClaudeInUse is the version of Claude Code that the warden recorded as the one in use,
// in a table of its own; "" for none.
func (r Table) ClaudeInUse(ctx context.Context) (version string, err error) {
	if r.DB == nil {
		return "", nil
	}
	err = r.DB.Tx(ctx, func(tx *store.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'versions_checks'`).Scan(&n); err != nil || n == 0 {
			return err
		}
		err := tx.QueryRow(`SELECT in_use FROM versions_checks WHERE kind = 'claude'`).Scan(&version)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	return version, err
}
