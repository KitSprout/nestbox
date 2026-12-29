package tables

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// The versions of the extensions that a backup set is to name are read from their rows,
// of which a database of the form before has none.
func TestTheExtensionsInUseAreReadFromTheirRows(t *testing.T) {
	t.Parallel()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(t.TempDir(), "x.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	inUse := func() map[string]string {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		v, err := InUse(tx)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if v := inUse(); len(v) != 0 {
		t.Errorf("of the form before: %v", v)
	}
	for _, q := range []string{`CREATE TABLE extensions_installed (name TEXT PRIMARY KEY, version TEXT NOT NULL)`,
		`INSERT INTO extensions_installed VALUES ('notes', '1.2.0'), ('jobs', '')`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if v := inUse(); len(v) != 1 || v["notes"] != "1.2.0" {
		t.Errorf("%v", v)
	}
}
