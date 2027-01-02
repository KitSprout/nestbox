package formone

import (
	"database/sql"
	"fmt"
	"strings"

	"nestbox/internal/decl"
	"nestbox/internal/store"
	"nestbox/internal/versions/items"
)

// Gone are the modules of that release which this program has no more, with their
// tables: the versions of Claude Code and those of nestbox had one each.
func Gone() []store.Module {
	c, n := decl.New("claudever"), decl.New("selfupdate")
	c.Table("claudever_versions", "claudever_state")
	c.Migration(claudeMigrations...)
	n.Table("selfupdate_versions", "selfupdate_state")
	n.Migration(nestboxMigrations...)
	return []store.Module{{Name: c.Module(), Migrations: c.Migrations()}, {Name: n.Module(), Migrations: n.Migrations()}}
}

var (
	claudeMigrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE claudever_versions (
	version TEXT PRIMARY KEY,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	verified_at INTEGER NOT NULL DEFAULT 0,
	ran_here INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE claudever_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	channel TEXT NOT NULL DEFAULT '',
	active TEXT NOT NULL DEFAULT '',
	previous TEXT NOT NULL DEFAULT '',
	rollout TEXT NOT NULL DEFAULT ''
);`}, {Version: 2, SQL: `
ALTER TABLE claudever_versions ADD COLUMN held_by TEXT NOT NULL DEFAULT '';
ALTER TABLE claudever_state ADD COLUMN last_check_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_state ADD COLUMN last_outcome TEXT NOT NULL DEFAULT '';
ALTER TABLE claudever_state ADD COLUMN last_success_at INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_state ADD COLUMN failing_since INTEGER NOT NULL DEFAULT 0;`}, {Version: 3, SQL: `
ALTER TABLE claudever_versions ADD COLUMN asked INTEGER NOT NULL DEFAULT 0;
ALTER TABLE claudever_versions ADD COLUMN asked_now INTEGER NOT NULL DEFAULT 0;`}, {Version: 4, SQL: `
ALTER TABLE claudever_state ADD COLUMN last_found TEXT NOT NULL DEFAULT '';`}}

	nestboxMigrations = []decl.Migration{{Version: 1, SQL: `
CREATE TABLE selfupdate_versions (
	version TEXT PRIMARY KEY,
	state TEXT NOT NULL,
	reason TEXT NOT NULL DEFAULT '',
	sha256 TEXT NOT NULL DEFAULT '',
	placed_at INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE selfupdate_state (
	id INTEGER PRIMARY KEY CHECK (id = 1),
	last_check_at INTEGER NOT NULL DEFAULT 0,
	last_outcome TEXT NOT NULL DEFAULT '',
	last_success_at INTEGER NOT NULL DEFAULT 0,
	failing_since INTEGER NOT NULL DEFAULT 0,
	warden_version TEXT NOT NULL DEFAULT '',
	updated_at INTEGER NOT NULL DEFAULT 0,
	prev_warden TEXT NOT NULL DEFAULT '',
	keeper_wait_since INTEGER NOT NULL DEFAULT 0,
	previous_bin TEXT NOT NULL DEFAULT '',
	forced TEXT NOT NULL DEFAULT ''
);`}, {Version: 2, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN forced_now INTEGER NOT NULL DEFAULT 0;
ALTER TABLE selfupdate_state ADD COLUMN forced_no_trial INTEGER NOT NULL DEFAULT 0;`}, {Version: 3, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN last_found TEXT NOT NULL DEFAULT '';`}, {Version: 4, SQL: `
ALTER TABLE selfupdate_state ADD COLUMN waiting TEXT NOT NULL DEFAULT '';
ALTER TABLE selfupdate_state ADD COLUMN forced_by TEXT NOT NULL DEFAULT '';
ALTER TABLE selfupdate_state ADD COLUMN switch_told TEXT NOT NULL DEFAULT '';`}}
)

// versionsWere fills these tables from the rows of this program's, of which a
// request that stands, a rollout and the last switch are left out.
const versionsWere = `
INSERT OR REPLACE INTO claudever_versions (version, state, reason, sha256, verified_at, ran_here, held_by)
	SELECT version, CASE state WHEN 'in_use' THEN 'active' WHEN 'trial' THEN 'canary' ELSE state END, reason, sha256, verified_at, ran_here, held_by
	FROM versions_items WHERE kind = 'claude' AND state NOT IN ('available', 'refused');
INSERT OR REPLACE INTO claudever_state (id, channel, active, previous, last_check_at, last_outcome, last_success_at, failing_since, last_found)
	SELECT 1, channel, in_use, previous, last_check_at, CASE last_outcome WHEN 'check_failed' THEN 'failed'
	WHEN 'refused' THEN CASE last_reason WHEN 'below_minimum' THEN 'below_minimum' ELSE 'up_to_date' END WHEN 'bad' THEN 'up_to_date'
	WHEN 'held' THEN 'up_to_date' WHEN 'not_checked' THEN '' ELSE last_outcome END, last_success_at, failing_since, last_found FROM versions_checks WHERE kind = 'claude';
INSERT OR REPLACE INTO selfupdate_versions (version, state, reason, sha256, placed_at)
	SELECT version, CASE state WHEN 'in_use' THEN 'placed' WHEN 'verified' THEN 'placed' ELSE state END, reason, sha256, placed_at / 1000
	FROM versions_items WHERE kind = 'nestbox' AND state != 'available';
INSERT OR REPLACE INTO selfupdate_state (id, last_check_at, last_outcome, last_success_at, failing_since, warden_version, updated_at, previous_bin,
	last_found, waiting)
	SELECT 1, last_check_at / 1000, CASE last_outcome WHEN 'up_to_date' THEN 'current' WHEN 'new_version' THEN 'new' WHEN 'check_failed' THEN 'failed'
	WHEN 'waiting' THEN CASE last_reason WHEN 'extension' THEN 'clash' ELSE 'waiting' END WHEN 'not_checked' THEN 'no_key' ELSE last_outcome END,
	last_success_at / 1000, failing_since / 1000, in_use, in_use_since / 1000, previous, last_found,
	CASE waits WHEN '' THEN '' ELSE trim(json_extract(waits, '$.version') || ' ' || coalesce(json_extract(waits, '$.minimum'), '') || ' ' ||
	coalesce(json_extract(waits, '$.first'), '')) END FROM versions_checks WHERE kind = 'nestbox';
UPDATE holds SET module = 'claudever' WHERE module = 'versions';`

// versionsWereMade makes the tables too, in a database that this program wrote.
func versionsWereMade() string {
	var b strings.Builder
	for _, m := range Gone() {
		for _, mg := range m.Migrations {
			b.WriteString(mg.SQL)
		}
		fmt.Fprintf(&b, "INSERT INTO schema (module, version, min_reader, written_by) VALUES ('%s', %d, 1, '%s');", m.Name, Migrations[m.Name], Version)
	}
	return b.String() + versionsWere
}

// copyVersions does the same in db, with the rows of the database from.
func copyVersions(tx *store.Tx, from *sql.DB) error {
	d := decl.New(items.Module)
	items.Declare(d)
	if _, err := tx.Exec(strings.ReplaceAll(d.Migrations()[0].SQL, "CREATE TABLE", "CREATE TEMP TABLE")); err != nil {
		return err
	}
	for _, table := range []string{"versions_items", "versions_checks"} {
		cols, err := texts(from, `SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			return err
		}
		if err := copyTable(tx, from, table, cols, nil); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	_, err := tx.Exec(versionsWere + "DROP TABLE temp.versions_items; DROP TABLE temp.versions_checks;")
	return err
}
