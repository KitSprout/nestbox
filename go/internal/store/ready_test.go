package store_test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// readyOpts are opts for a database whose tables may come from a ready one.
func (e *env) readyOpts(reader int, version string) store.Options {
	o := e.opts(reader, version)
	o.OwnTables = false
	return o
}

// made is a new database with the tables of mods, opened with o.
func made(t *testing.T, e *env, o store.Options, mods ...store.Module) *store.DB {
	t.Helper()
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	if err := d.Migrate(mods...); err != nil {
		t.Fatal(err)
	}
	return d
}

// contents are the schema of a database and every row of it, in their order.
func contents(t *testing.T, d *store.DB) []string {
	t.Helper()
	out := query(t, d, `SELECT type || ' ' || name || ' ' || tbl_name || ' ' || rootpage || ' ' || coalesce(sql, '') FROM sqlite_master ORDER BY rowid`)
	for _, p := range []string{"user_version", "application_id", "page_size", "auto_vacuum", "encoding", "journal_mode", "synchronous", "foreign_keys", "busy_timeout"} {
		out = append(out, p+" "+query(t, d, "PRAGMA "+p)[0])
	}
	for _, table := range tables(t, d) {
		cols := query(t, d, `SELECT group_concat('quote("' || name || '")', ' || '','' || ') FROM pragma_table_info(?)`, table)
		out = append(out, query(t, d, `SELECT '`+table+` ' || `+cols[0]+` FROM "`+table+`" ORDER BY rowid`)...)
	}
	return out
}

// runs counts what aVersion gave.
var runs atomic.Int64

// aVersion is a version that no other test and no other round of one uses, so that
// no ready database is there at its start.
func aVersion() string { return fmt.Sprintf("0.9.%d", 1000+runs.Add(1)) }

func migrated(e *env) (out []string) {
	for _, r := range e.sink.Find("store", "store.migrate", "", "") {
		out = append(out, r.Attr("module"))
	}
	return out
}

// seeded is a module whose migrations leave rows, an index and a trigger.
func seeded(name string) store.Module {
	return store.Module{Name: name, Migrations: []decl.Migration{
		{Version: 1, SQL: `CREATE TABLE ` + name + ` (id INTEGER PRIMARY KEY AUTOINCREMENT, text TEXT NOT NULL);
			INSERT INTO ` + name + ` (text) VALUES ('first'), ('second')`},
		{Version: 2, MinReader: 2, SQL: `DELETE FROM ` + name + ` WHERE text = 'first'; CREATE INDEX ` + name + `_text ON ` + name + ` (text)`},
		{Version: 3, SQL: `CREATE TRIGGER ` + name + `_gone AFTER DELETE ON ` + name + ` BEGIN SELECT 1; END`},
	}}
}

// The second new database is a copy of the first one's file, and nothing in it or in
// the log tells the two from one whose tables the migrations made.
func TestAReadyDatabaseIsTheOneThatTheMigrationsMake(t *testing.T) {
	t.Parallel()
	v := aVersion()
	mods := []store.Module{seeded("ready_a"), items}
	own, first, second := newEnv(t), newEnv(t), newEnv(t)
	want := contents(t, made(t, own, own.opts(2, v), mods...))
	if store.HasReady(2, v, mods...) {
		t.Error("a database of a test about the migrations was kept as a ready one")
	}
	a := made(t, first, first.readyOpts(2, v), mods...)
	if !store.HasReady(2, v, mods...) {
		t.Fatal("the first new database was not kept")
	}
	exec(t, a, "INSERT INTO items_list (name) VALUES ('of the first')")
	b := made(t, second, second.readyOpts(2, v), mods...)
	if got := contents(t, b); !slices.Equal(got, want) {
		t.Errorf("a copy holds\n%q\nthe migrations make\n%q", got, want)
	}
	for _, e := range []*env{own, first, second} {
		if got := migrated(e); !slices.Equal(got, []string{"store", "ready_a", "items"}) {
			t.Errorf("logged %v", got)
		}
	}
	for _, f := range []string{second.lay.DB(), second.lay.DB() + "-wal", second.lay.DB() + "-shm"} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", f, fi, err)
		}
	}
	// It goes on as any other: more tables are added, and it is opened again.
	if err := b.Migrate(append(mods, seeded("ready_more"))...); err != nil {
		t.Fatal(err)
	}
	exec(t, b, "INSERT INTO items_list (name) VALUES ('of the second')")
	b.Close()
	b = made(t, second, second.readyOpts(2, v), mods...)
	if got := query(t, b, "SELECT name FROM items_list"); !slices.Equal(got, []string{"of the second"}) {
		t.Errorf("rows %v", got)
	}
}

// The next new database is a copy of the kept one, not made by the migrations again:
// it has a row that only the kept one can have given it.
func TestTheNextNewDatabaseIsACopyOfTheReadyOne(t *testing.T) {
	t.Parallel()
	v := aVersion()
	first, second := newEnv(t), newEnv(t)
	a := made(t, first, first.readyOpts(2, v), items)
	exec(t, a, "INSERT INTO items_list (name) VALUES ('mark')")
	if err := store.KeepAsReady(a, items); err != nil {
		t.Fatal(err)
	}
	b := made(t, second, second.readyOpts(2, v), items)
	if got := query(t, b, "SELECT name FROM items_list"); !slices.Equal(got, []string{"mark"}) {
		t.Errorf("rows %v", got)
	}
}

// Each of what a new database is made from gives one of its own.
func TestAReadyDatabaseIsForItsOwnListAlone(t *testing.T) {
	t.Parallel()
	v := aVersion()
	mod := seeded("ready_b")
	e := newEnv(t)
	made(t, e, e.readyOpts(2, v), mod)
	other := seeded("ready_b")
	other.Migrations[2].SQL = strings.Replace(other.Migrations[2].SQL, "SELECT 1", "SELECT 2", 1) // of the same length
	reader := seeded("ready_b")
	reader.Migrations[1].MinReader = 1
	for what, there := range map[string]bool{
		"another form":      store.HasReady(3, v, mod),
		"another version":   store.HasReady(2, aVersion(), mod),
		"another statement": store.HasReady(2, v, other),
		"another reader":    store.HasReady(2, v, reader),
		"another name":      store.HasReady(2, v, store.Module{Name: "ready_x", Migrations: mod.Migrations}),
		"another module":    store.HasReady(2, v, mod, items),
		"fewer migrations":  store.HasReady(2, v, store.Module{Name: mod.Name, Migrations: mod.Migrations[:2]}),
	} {
		if there {
			t.Errorf("%s takes the same ready database", what)
		}
	}
}

// What a database holds is not replaced: tables that something else made, or one
// that another connection has open.
func TestADatabaseThatIsNotEmptyOrOpenElsewhereTakesNoReadyOne(t *testing.T) {
	t.Parallel()
	v := aVersion()
	mod := seeded("ready_c")
	begin := newEnv(t)
	made(t, begin, begin.readyOpts(2, v), mod)

	e := newEnv(t)
	d, err := store.Open(e.lay, e.readyOpts(2, v))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	exec(t, d, "CREATE TABLE of_another (x)")
	if err := d.Migrate(mod); err != nil {
		t.Fatal(err)
	}
	if got := tables(t, d); !slices.Contains(got, "of_another") || !slices.Contains(got, "ready_c") {
		t.Errorf("tables %v", got)
	}

	// With a module already that made no table.
	e = newEnv(t)
	d = made(t, e, e.readyOpts(2, v), store.Module{Name: "bare", Migrations: []decl.Migration{{Version: 1, SQL: "SELECT 1"}}})
	if err := d.Migrate(mod); err != nil {
		t.Fatal(err)
	}
	if got := schemaRows(t, d); len(got) != 3 {
		t.Errorf("schema rows %v", got)
	}

	// Begun by another version, which made no module's tables.
	e = newEnv(t)
	made(t, e, e.readyOpts(2, "0.9.0")).Close()
	d = made(t, e, e.readyOpts(2, v), mod)
	if got := schemaRows(t, d); !slices.Equal(got, []string{"ready_c 3 2 " + v, "store 2 2 0.9.0"}) {
		t.Errorf("schema rows %v", got)
	}

	e = newEnv(t)
	if d, err = store.Open(e.lay, e.readyOpts(2, v)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	beside, err := sql.Open("sqlite", "file:"+e.lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	defer beside.Close()
	if err := beside.Ping(); err != nil {
		t.Fatal(err)
	}
	if _, err := beside.Exec("SELECT * FROM schema"); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(mod); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := beside.QueryRow("SELECT count(*) FROM ready_c").Scan(&n); err != nil || n != 1 {
		t.Errorf("the connection beside it sees another file: %d rows, %v", n, err)
	}
}

// A migration that fails leaves no ready database.
func TestAFailedMigrationIsNotKept(t *testing.T) {
	t.Parallel()
	v := aVersion()
	mod := store.Module{Name: "ready_d", Migrations: []decl.Migration{{Version: 1, SQL: "CREATE TABLE ready_d (x)"}, {Version: 2, SQL: "SELECT nothing"}}}
	for range 2 {
		e := newEnv(t)
		d, err := store.Open(e.lay, e.readyOpts(2, v))
		if err != nil {
			t.Fatal(err)
		}
		if err := errors.Join(d.Migrate(mod), d.Close()); err == nil {
			t.Error("no error")
		}
		if store.HasReady(2, v, mod) {
			t.Error("it was kept")
		}
	}
}
