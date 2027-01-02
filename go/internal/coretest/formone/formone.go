// Package formone makes the stored data of a host as the last release of its
// first form left it, for the tests of the conversion and of a switch from that
// release. This program writes the second form only, so what it cannot be made
// to write is made here.
package formone

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// Version is the last release of form 1.
const Version = "0.4.1"

// Migrations is how far each module's tables were in that release.
var Migrations = map[string]int{"events": 3, "core": 3, "changes": 2, "folders": 1, "sessions": 4, "claudever": 4,
	"launch": 1, "selfupdate": 4, "online": 6, "login": 2, "usage": 2, "backup": 1, "blocked": 1, "inbox": 2, "reports": 1, "setup": 1}

// Back is the SQL that calls a database in use one of form 1, with the tables of
// then in the place of those that a conversion rebuilds, their rows included; what
// the modules only added stays. It is for a host whose warden goes on answering,
// which Rewrite needs ended.
var Back = `BEGIN IMMEDIATE;
CREATE TABLE holds_was (folder TEXT NOT NULL, module TEXT NOT NULL, reason TEXT NOT NULL, since INTEGER NOT NULL,
	PRIMARY KEY (folder, module, reason));
INSERT INTO holds_was SELECT service_name, module, reason, since FROM holds;
DROP TABLE holds;
ALTER TABLE holds_was RENAME TO holds;
CREATE TABLE waits_was (folder TEXT NOT NULL, kind TEXT NOT NULL, module TEXT NOT NULL, name TEXT NOT NULL,
	reason TEXT NOT NULL, data TEXT NOT NULL DEFAULT '', since INTEGER NOT NULL, PRIMARY KEY (folder, kind, module, name));
INSERT INTO waits_was SELECT service_name, kind, module, name, reason, data, since FROM waits;
DROP TABLE waits;
DROP TABLE services;
ALTER TABLE waits_was RENAME TO waits;
DROP TABLE launch_sessions;
CREATE TABLE launch_files_was (folder TEXT PRIMARY KEY, content BLOB NOT NULL);
INSERT INTO launch_files_was SELECT service_name, content FROM launch_files;
DROP TABLE launch_files;
ALTER TABLE launch_files_was RENAME TO launch_files;
ALTER TABLE changes DROP COLUMN asked_session;
ALTER TABLE changes DROP COLUMN diff;
ALTER TABLE changes DROP COLUMN folder;
ALTER TABLE changes RENAME COLUMN what TO description;
ALTER TABLE changes RENAME COLUMN statement_hash TO description_hash;
UPDATE changes SET description = 'Change ' || id || char(10) || 'Change: ' || description || char(10);
DROP INDEX events_due;
ALTER TABLE events ADD COLUMN shown INTEGER NOT NULL DEFAULT 0;
UPDATE events SET state = 'resolved' WHERE state IN ('closed', 'record');
UPDATE sessions SET kind = 'manual' WHERE kind = 'by_hand';
UPDATE sessions SET activity = 'turn', track = json_set(track, '$.Activity', 'turn') WHERE activity = 'working';
UPDATE sessions_history SET activity = 'turn' WHERE activity = 'working';
ALTER TABLE usage_reads DROP COLUMN login;
ALTER TABLE usage_reads RENAME COLUMN account TO login;
ALTER TABLE usage_reads ADD COLUMN cached_at INTEGER NOT NULL DEFAULT 0;
DROP INDEX inbox_history_request;
DROP INDEX inbox_messages_own;
ALTER TABLE inbox_history DROP COLUMN request;
ALTER TABLE inbox_history ADD COLUMN claimed_by TEXT NOT NULL DEFAULT '';
ALTER TABLE inbox_history ADD COLUMN claimed_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE inbox_history ADD COLUMN read_by TEXT NOT NULL DEFAULT '';
UPDATE inbox_history SET read_by = json_array(session) WHERE session != '';
DROP TRIGGER inbox_progress_gone;
CREATE TABLE inbox_subscriptions (session TEXT NOT NULL, pos INTEGER NOT NULL, item TEXT NOT NULL, PRIMARY KEY (session, pos));
CREATE TABLE inbox_progress_was (msg_id TEXT NOT NULL REFERENCES inbox_messages (id) ON DELETE CASCADE, receiver TEXT NOT NULL,
	kind TEXT NOT NULL, tries INTEGER NOT NULL DEFAULT 0, faults INTEGER NOT NULL DEFAULT 0, last_at INTEGER NOT NULL DEFAULT 0,
	next_at INTEGER NOT NULL DEFAULT 0, result TEXT NOT NULL DEFAULT '', PRIMARY KEY (msg_id, receiver));
INSERT INTO inbox_progress_was SELECT msg_id, receiver, kind, tries, faults, last_at, next_at, result FROM inbox_progress WHERE kind != 'delivery';
DROP TABLE inbox_progress;
ALTER TABLE inbox_progress_was RENAME TO inbox_progress;
ALTER TABLE inbox_messages DROP COLUMN title;
ALTER TABLE inbox_messages DROP COLUMN target_via;
DROP INDEX inbox_history_untold;
ALTER TABLE inbox_history DROP COLUMN told;
UPDATE inbox_messages SET kind = 'status' WHERE kind = 'state';
DROP TABLE versions_online;
UPDATE schema SET min_reader = 1, version = CASE module WHEN 'core' THEN 3 WHEN 'launch' THEN 1 WHEN 'events' THEN 4 WHEN 'usage' THEN 2 WHEN 'sessions' THEN 5 WHEN 'inbox' THEN 3 WHEN 'versions' THEN 1 ELSE version END;
` + versionsWereMade() + `
COMMIT;`

// Open makes the empty database of that release in lay, which has none, with
// the tables that decls declare. The caller closes it. The migrations make them each
// time (store.Options.OwnTables): what a conversion begins with is no copy.
func Open(t testing.TB, lay layout.Layout, clk clock.Clock, decls []*decl.Decl) *store.DB {
	t.Helper()
	db, err := store.Open(lay, store.Options{Reader: 1, Version: Version, Clock: clk, SettingsMayPrecede: true, OwnTables: true})
	if err != nil {
		t.Fatal(err)
	}
	var mods []store.Module
	for _, d := range decls {
		if n := Migrations[d.Module()]; n > 0 {
			mods = append(mods, store.Module{Name: d.Module(), Migrations: d.Migrations()[:n]})
		}
	}
	mods = append(mods, Gone()...)
	if len(mods) != len(Migrations) {
		t.Fatalf("%d modules with tables, of %d", len(mods), len(Migrations))
	}
	if err := db.Migrate(mods...); err != nil {
		t.Fatal(err)
	}
	return db
}

// Rewrite brings the stored data of lay, which no process has open, back to
// form 1: the rows of the database in the tables of then, and the settings
// files with their confirmed copies.
func Rewrite(t testing.TB, lay layout.Layout, clk clock.Clock, decls []*decl.Decl) {
	t.Helper()
	aside := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	old := Open(t, aside, clk, decls)
	if err := copyRows(old, lay.DB()); err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(aside.DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"-wal", "-shm"} {
		if err := os.Remove(lay.DB() + side); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(lay.DB(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Dir(lay.HostSettings()), lay.Confirmed()} {
		files, err := filepath.Glob(filepath.Join(dir, "*.toml"))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, bytes.Replace(b, []byte("schema = 2"), []byte("schema = 1"), 1), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// copyRows copies every row of the database at path into db, of each table the
// columns that both have.
func copyRows(db *store.DB, path string) error {
	from, err := sql.Open("sqlite", "file:"+path)
	if err != nil {
		return err
	}
	defer from.Close()
	return db.Tx(context.Background(), func(tx *store.Tx) error {
		if _, err := tx.Exec(`PRAGMA defer_foreign_keys = 1`); err != nil { // the tables come in no order
			return err
		}
		tables, err := texts(tx.Tx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' AND name != 'schema'`)
		if err != nil {
			return err
		}
		for _, table := range tables {
			if slices.ContainsFunc(Gone(), func(m store.Module) bool { return strings.HasPrefix(table, m.Name+"_") }) {
				continue // made of the tables of now, below
			}
			to, err := texts(tx.Tx, `SELECT name FROM pragma_table_info(?)`, table)
			if err != nil {
				return err
			}
			has, err := texts(from, `SELECT name FROM pragma_table_info(?)`, table)
			if err != nil {
				return err
			}
			if len(has) == 0 {
				continue // it went with that form
			}
			// A service was named by its folder; there was no other.
			if slices.Contains(to, "folder") && slices.Contains(has, "service_name") {
				if err := copyTable(tx, from, table, shared(to, append(has, "folder")), map[string]string{"folder": "service_name"}); err != nil {
					return fmt.Errorf("%s: %w", table, err)
				}
				continue
			}
			// A change had a text in lines with labels beside its statement.
			if table == "changes" && slices.Contains(has, "what") {
				if err := copyTable(tx, from, table, shared(to, append(has, "description", "description_hash")), map[string]string{
					"description": "'Change ' || id || char(10) || 'Change: ' || what || char(10)", "description_hash": "statement_hash"}); err != nil {
					return fmt.Errorf("%s: %w", table, err)
				}
				continue
			}
			// A reading had its account's id for its login.
			var now map[string]string
			if table == "usage_reads" && slices.Contains(has, "account") {
				now = map[string]string{"login": "account"}
			}
			if err := copyTable(tx, from, table, shared(to, has), now); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		if _, err := tx.Exec(`UPDATE events SET state = 'resolved' WHERE state IN ('closed', 'record')`); err != nil {
			return err
		}
		for _, words := range []string{`UPDATE sessions SET kind = 'manual' WHERE kind = 'by_hand'`, `UPDATE sessions_history SET activity = 'turn' WHERE activity = 'working'`,
			`UPDATE sessions SET activity = 'turn', track = json_set(track, '$.Activity', 'turn') WHERE activity = 'working'`} {
			if _, err := tx.Exec(words); err != nil {
				return err
			}
		}
		if err := copyVersions(tx, from); err != nil {
			return err
		}
		_, err = tx.Exec(`UPDATE changes_snapshots SET content = replace(content, 'schema = 2', 'schema = 1')`)
		return err
	})
}

// shared are the columns of to that has holds too.
func shared(to, has []string) []string {
	return slices.DeleteFunc(slices.Clone(to), func(c string) bool { return !slices.Contains(has, c) })
}

// copyTable copies the rows of table; now is what a column is called there, or made of.
func copyTable(tx *store.Tx, from *sql.DB, table string, cols []string, now map[string]string) error {
	there := slices.Clone(cols)
	for i, c := range cols {
		if n := now[c]; n != "" {
			there[i] = n
		}
	}
	rows, err := from.Query(`SELECT ` + strings.Join(there, ", ") + ` FROM ` + table)
	if err != nil {
		return err
	}
	defer rows.Close()
	insert := fmt.Sprintf(`INSERT INTO %s (%s) VALUES (%s)`, table, strings.Join(cols, ", "),
		strings.TrimSuffix(strings.Repeat("?, ", len(cols)), ", "))
	vals, at := make([]any, len(cols)), make([]any, len(cols))
	for i := range vals {
		at[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(at...); err != nil {
			return err
		}
		if _, err := tx.Exec(insert, vals...); err != nil {
			return err
		}
	}
	return rows.Err()
}

func texts(q interface {
	Query(string, ...any) (*sql.Rows, error)
}, query string, args ...any) ([]string, error) {
	rows, err := q.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
