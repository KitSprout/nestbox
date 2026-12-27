package setup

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

// Row name forms. The rows of the start-at-boot files and of the system service Spec
// are named by the system service package, which the warden's check also reads. A
// later part of install adds its own beside these.
const (
	// rowAnswer is the prefix of the rows that hold a question's answer.
	rowAnswer = "answer:"
)

// records is the setup_steps table of an open database; without one nothing is
// recorded.
type records struct {
	db  *store.DB
	clk clock.Clock
}

// get reads a row; ok is false when there is none.
func (r records) get(ctx context.Context, name string) (value string, ok bool, err error) {
	if r.db == nil {
		return "", false, nil
	}
	err = r.db.Tx(ctx, func(tx *store.Tx) error {
		e := tx.QueryRow(`SELECT value FROM setup_steps WHERE name = ?`, name).Scan(&value)
		if errors.Is(e, sql.ErrNoRows) {
			return nil
		}
		ok = e == nil
		return e
	})
	return value, ok, err
}

// put writes a row, replacing one of the same name.
func (r records) put(ctx context.Context, name, value string) error {
	return r.db.Tx(ctx, func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT INTO setup_steps (name, value, at) VALUES (?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET value = excluded.value, at = excluded.at`,
			name, value, r.clk.Now().Unix())
		return err
	})
}

// list reads the rows whose names start with prefix, name to value.
func (r records) list(ctx context.Context, prefix string) (map[string]string, error) {
	out := map[string]string{}
	if r.db == nil {
		return out, nil
	}
	err := r.db.Tx(ctx, func(tx *store.Tx) error {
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

// deleteRows removes the row of each name; a name with no row is fine.
func (r records) deleteRows(ctx context.Context, names ...string) error {
	if r.db == nil {
		return nil
	}
	return r.db.Tx(ctx, func(tx *store.Tx) error {
		for _, n := range names {
			if _, err := tx.Exec(`DELETE FROM setup_steps WHERE name = ?`, n); err != nil {
				return err
			}
		}
		return nil
	})
}
