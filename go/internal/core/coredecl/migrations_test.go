package coredecl

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// A change made at a terminal by an earlier build was recorded as from "the
// terminal"; after the migrations every such change is from "terminal", the
// one form the list shows.
func TestAChangeRecordedFromTheTerminalByAnEarlierBuildIsFromTerminal(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, m := range migrations[:2] {
		if _, err := db.Exec(m.SQL); err != nil {
			t.Fatal(err)
		}
	}
	for id, source := range map[string]string{"chg-A": "the terminal", "chg-B": "terminal", "chg-C": "studio/entry/1"} {
		if _, err := db.Exec(`INSERT INTO changes (id, kind, target, lock, content, description, description_hash,
			source, asked_by, needs_confirm, state, created_at) VALUES (?, 'k', 't', 'l', '', 'd', 'h', ?, '', 0, 'applied', 0)`,
			id, source); err != nil {
			t.Fatal(err)
		}
	}
	for _, m := range migrations[2:] {
		if _, err := db.Exec(m.SQL); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"chg-A": "terminal", "chg-B": "terminal", "chg-C": "studio/entry/1"} {
		var got string
		if err := db.QueryRow(`SELECT source FROM changes WHERE id = ?`, id).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q (%v), want %q", id, got, err, want)
		}
	}
}
