package store_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

var ctx = context.Background()

var t0 = time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)

type env struct {
	lay  layout.Layout
	clk  *clocktest.Fake
	sink *logtest.Sink
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	lay, err := layout.New(layout.Linux, dir, func(k string) string {
		if k == "XDG_DATA_HOME" {
			return filepath.Join(dir, "share")
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return &env{lay: lay, clk: clocktest.New(t0), sink: &logtest.Sink{}}
}

// opts has the migrations make the tables, which is what this package tests: it takes
// no ready database but in the tests of those.
func (e *env) opts(reader int, version string) store.Options {
	return store.Options{Reader: reader, Version: version, Clock: e.clk, OwnTables: true,
		Log: logx.New(e.sink, e.clk, nil, "store")}
}

func (e *env) open(t *testing.T, reader int, version string) *store.DB {
	t.Helper()
	d, err := store.Open(e.lay, e.opts(reader, version))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

var items = store.Module{Name: "items", Migrations: []decl.Migration{
	{Version: 1, SQL: "CREATE TABLE items_list (name TEXT PRIMARY KEY)"},
}}

var itemsV2 = store.Module{Name: "items", Migrations: append(slices.Clone(items.Migrations),
	decl.Migration{Version: 2, SQL: "ALTER TABLE items_list ADD COLUMN note TEXT NOT NULL DEFAULT ''"})}

func query(t *testing.T, d *store.DB, q string, args ...any) []string {
	t.Helper()
	var out []string
	err := d.Tx(ctx, func(tx *store.Tx) error {
		rows, err := tx.Query(q, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return out
}

func exec(t *testing.T, d *store.DB, q string, args ...any) {
	t.Helper()
	if err := d.Tx(ctx, func(tx *store.Tx) error { _, err := tx.Exec(q, args...); return err }); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
}

func schemaRows(t *testing.T, d *store.DB) []string {
	return query(t, d, `SELECT module || ' ' || version || ' ' || min_reader || ' ' || written_by FROM schema ORDER BY module`)
}

func tables(t *testing.T, d *store.DB) []string {
	return query(t, d, `SELECT name FROM sqlite_master WHERE type = 'table' ORDER BY name`)
}

func TestANewDatabaseHoldsOnlyTheStoresOwnTable(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if got := tables(t, d); !slices.Equal(got, []string{"schema"}) {
		t.Errorf("tables %v", got)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"store 2 1 0.9.1"}) {
		t.Errorf("schema rows %v", got)
	}
	if got := query(t, d, "PRAGMA journal_mode"); !slices.Equal(got, []string{"wal"}) {
		t.Errorf("journal mode %v", got)
	}
	for _, f := range []string{e.lay.DB(), e.lay.DB() + "-wal", e.lay.DB() + "-shm"} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", filepath.Base(f), fi.Mode(), err)
		}
	}
	if d.Recovery().Kind != store.NotRecovered {
		t.Errorf("a first start recovered: %+v", d.Recovery())
	}
	if m, _ := filepath.Glob(filepath.Join(e.lay.DBBackups(), "*")); len(m) != 0 {
		t.Errorf("copies of a new database: %v", m)
	}
	dd := decl.New("store")
	store.Declare(dd)
	if !slices.Equal(dd.Tables(), []string{"schema"}) || len(dd.Migrations()) != 2 || len(decl.Check(dd)) != 0 {
		t.Errorf("the store's own declarations: %v %v %v", dd.Tables(), dd.Migrations(), decl.Check(dd))
	}
}

func TestMigrationsRunInOrderAndOnce(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(itemsV2); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name, note) VALUES ('a', 'x')")
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 2 1 0.9.1", "store 2 1 0.9.1"}) {
		t.Errorf("schema rows %v", got)
	}
	d.Close()
	d = e.open(t, 1, "0.9.2")
	if err := d.Migrate(itemsV2); err != nil {
		t.Fatalf("a second run: %v", err)
	}
	if got := query(t, d, "SELECT name || note FROM items_list"); !slices.Equal(got, []string{"ax"}) {
		t.Errorf("rows %v", got)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 2 1 0.9.1", "store 2 1 0.9.1"}) {
		t.Errorf("a run with nothing to do wrote the schema rows: %v", got)
	}
	n := 0
	for _, r := range e.sink.Find("store", "store.migrate", "", "") {
		if r.Attr("module") == "items" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("migration records of the module: %d", n)
	}
}

func TestAFailedMigrationLeavesTheModuleAtItsLastVersion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	bad := store.Module{Name: "items", Migrations: append(slices.Clone(items.Migrations),
		decl.Migration{Version: 2, SQL: "CREATE TABLE items_more (x INTEGER); ALTER TABLE nowhere ADD COLUMN y"})}
	if err := d.Migrate(bad); err == nil || !strings.Contains(err.Error(), "items") {
		t.Fatalf("error %v", err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 1 1 0.9.1", "store 2 1 0.9.1"}) {
		t.Errorf("schema rows %v", got)
	}
	if slices.Contains(tables(t, d), "items_more") {
		t.Error("a failed step left a table behind")
	}
	for _, m := range []store.Module{
		{Name: "", Migrations: items.Migrations},
		{Name: "gaps", Migrations: []decl.Migration{{Version: 2, SQL: "SELECT 1"}}},
		{Name: "newer", Migrations: []decl.Migration{{Version: 1, SQL: "SELECT 1", MinReader: 2}}},
	} {
		if err := d.Migrate(m); err == nil {
			t.Errorf("module %q accepted", m.Name)
		}
	}
}

func backups(t *testing.T, e *env) []string {
	t.Helper()
	m, err := filepath.Glob(filepath.Join(e.lay.DBBackups(), "*.db"))
	if err != nil {
		t.Fatal(err)
	}
	for i := range m {
		m[i] = filepath.Base(m[i])
	}
	return m
}

func TestACopyIsWrittenBeforeAConversion(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('kept')")
	d.Close()
	if got := backups(t, e); len(got) != 0 {
		t.Fatalf("copies before any conversion: %v", got)
	}

	e.clk.Advance(time.Hour)
	d = e.open(t, 1, "0.9.2")
	other := store.Module{Name: "other", Migrations: []decl.Migration{{Version: 1, SQL: "CREATE TABLE other_x (a)"}}}
	if err := d.Migrate(itemsV2); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(other); err != nil {
		t.Fatal(err)
	}
	got := backups(t, e)
	if !slices.Equal(got, []string{"conversion-20261212-090000.db"}) {
		t.Fatalf("copies %v", got)
	}
	cp, err := store.OpenReadOnly(filepath.Join(e.lay.DBBackups(), got[0]), 1)
	if err != nil {
		t.Fatal(err)
	}
	if rows := schemaRows(t, cp); !slices.Equal(rows, []string{"items 1 1 0.9.1", "store 2 1 0.9.1"}) {
		t.Errorf("the copy is not in the old format: %v", rows)
	}
	if rows := query(t, cp, "SELECT name FROM items_list"); !slices.Equal(rows, []string{"kept"}) {
		t.Errorf("the copy's rows %v", rows)
	}
	cp.Close()
	d.Close()

	e.clk.Advance(time.Hour)
	d = e.open(t, 1, "0.9.3")
	if err := d.Migrate(store.Module{Name: "items", Migrations: append(slices.Clone(itemsV2.Migrations),
		decl.Migration{Version: 3, SQL: "CREATE INDEX items_note ON items_list (note)"})}); err != nil {
		t.Fatal(err)
	}
	if got := backups(t, e); !slices.Equal(got, []string{"conversion-20261212-100000.db"}) {
		t.Errorf("only the newest copy before a conversion is kept: %v", got)
	}
}

func TestADatabaseWrittenForANewerReaderIsNeitherReadNorWritten(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 2, "0.10.0")
	if err := d.Migrate(store.Module{Name: "items", Migrations: append(slices.Clone(items.Migrations),
		decl.Migration{Version: 2, SQL: "ALTER TABLE items_list RENAME COLUMN name TO title", MinReader: 2})}); err != nil {
		t.Fatal(err)
	}
	if err := d.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	before, _ := os.ReadFile(e.lay.DB())
	copiesBefore := backups(t, e)

	e.clk.Advance(48 * time.Hour)
	_, err := store.Open(e.lay, e.opts(1, "0.9.1"))
	var newer *store.NewerError
	if !errors.As(err, &newer) {
		t.Fatalf("error %v", err)
	}
	if newer.WrittenBy != "0.10.0" || newer.MinReader != 2 || newer.Reader != 1 || newer.Module != "items" {
		t.Errorf("newer %+v", newer)
	}
	for _, s := range []string{"0.10.0", "2", "1"} {
		if !strings.Contains(err.Error(), s) {
			t.Errorf("the error does not say %s: %v", s, err)
		}
	}
	after, _ := os.ReadFile(e.lay.DB())
	if !bytes.Equal(before, after) || !slices.Equal(backups(t, e), copiesBefore) {
		t.Error("the newer database was changed, or a copy was used or written")
	}
	if recs := e.sink.Find("store", "store.open", "db_newer_reader", ""); len(recs) != 1 {
		t.Errorf("records %d", len(recs))
	}
	if _, err := store.OpenReadOnly(e.lay.DB(), 1); !errors.As(err, &newer) {
		t.Errorf("read-only open: %v", err)
	}
	d = e.open(t, 2, "0.10.0")
	if d.Recovery().Kind != store.NotRecovered {
		t.Error("the newer reader recovered")
	}
}

func TestAnAddedFormKeepsOlderReaders(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.10.0")
	if err := d.Migrate(itemsV2); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name, note) VALUES ('a', 'b')")
	d.Close()
	d = e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatalf("an older reader on an added form: %v", err)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"a"}) {
		t.Errorf("rows %v", got)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 2 1 0.10.0", "store 2 1 0.10.0"}) {
		t.Errorf("the older reader changed the schema rows: %v", got)
	}
}

func TestOneCopyADayKeepsTheNewestThree(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := d.BackupIfDue(); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(6 * time.Hour)
		if err := d.BackupIfDue(); err != nil {
			t.Fatal(err)
		}
		e.clk.Advance(18 * time.Hour)
	}
	want := []string{"daily-20261214-080000.db", "daily-20261215-080000.db", "daily-20261216-080000.db"}
	if got := backups(t, e); !slices.Equal(got, want) {
		t.Errorf("copies %v", got)
	}
	for _, name := range want {
		if fi, err := os.Stat(filepath.Join(e.lay.DBBackups(), name)); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v %v", name, fi.Mode(), err)
		}
	}
}

// writeCopy puts a database file into the copies folder under name, made by
// a program of the given reader whose module needs that reader.
func writeCopy(t *testing.T, e *env, name string, reader int, row string) {
	t.Helper()
	o := newEnv(t)
	d, err := store.Open(o.lay, o.opts(reader, "0.9.9"))
	if err != nil {
		t.Fatal(err)
	}
	m := store.Module{Name: "items", Migrations: []decl.Migration{
		{Version: 1, SQL: "CREATE TABLE items_list (name TEXT PRIMARY KEY)", MinReader: reader}}}
	if err := d.Migrate(m); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES (?)", row)
	d.Close()
	b, err := os.ReadFile(o.lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.lay.DBBackups(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.lay.DBBackups(), name), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func garbage(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat("garbage!", 512)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestACorruptDatabaseIsRestoredFromTheNewestCopyItCanRead(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeCopy(t, e, "daily-20261209-080000.db", 1, "older")
	writeCopy(t, e, "daily-20261210-080000.db", 1, "good")
	garbage(t, filepath.Join(e.lay.DBBackups(), "daily-20261211-080000.db"))
	writeCopy(t, e, "conversion-20261211-090000.db", 5, "newer reader")
	garbage(t, e.lay.DB())

	d := e.open(t, 1, "0.9.1")
	rec := d.Recovery()
	if rec.Kind != store.Restored || rec.Cause != store.Corrupt || rec.From != "daily-20261210-080000.db" {
		t.Errorf("recovery %+v", rec)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"good"}) {
		t.Errorf("rows %v", got)
	}
	if m, _ := filepath.Glob(e.lay.DB() + ".corrupt-*"); len(m) != 1 {
		t.Errorf("the damaged file was not kept aside: %v", m)
	}
	if recs := e.sink.Find("store", "store.open", "db_restored", ""); len(recs) != 1 {
		t.Errorf("records %d", len(recs))
	}
}

func TestACorruptDatabaseWithoutACopyStartsEmpty(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	garbage(t, e.lay.DB())
	writeCopy(t, e, "daily-20261210-080000.db", 3, "only for a newer reader")
	d := e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.StartedEmpty || rec.Cause != store.Corrupt {
		t.Errorf("recovery %+v", rec)
	}
	if got := tables(t, d); !slices.Equal(got, []string{"schema"}) {
		t.Errorf("tables %v", got)
	}
	if recs := e.sink.Find("store", "store.open", "db_started_empty", ""); len(recs) != 1 {
		t.Errorf("records %d", len(recs))
	}
}

func TestDamagedPagesAreRestored(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('backed up')")
	if err := d.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	err := d.Tx(ctx, func(tx *store.Tx) error {
		for i := range 400 {
			if _, err := tx.Exec("INSERT INTO items_list (name) VALUES (?)", strings.Repeat("x", 200)+string(rune('a'+i%26))+strings.Repeat("y", i)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	b, err := os.ReadFile(e.lay.DB())
	if err != nil || len(b) < 8*4096 {
		t.Fatalf("database %d bytes, %v", len(b), err)
	}
	for i := 2 * 4096; i < len(b)-4096; i++ { // every page but the first and the last
		b[i] = 0xA5
	}
	if err := os.WriteFile(e.lay.DB(), b, 0o600); err != nil {
		t.Fatal(err)
	}
	d = e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.Restored || rec.Cause != store.Corrupt {
		t.Errorf("recovery %+v", rec)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"backed up"}) {
		t.Errorf("rows %v", got)
	}
}

// Of two copies of one second the daily one was made later: the other is made
// before the tables change, on a new installation while they are empty.
func TestOfTwoCopiesOfOneSecondTheDailyOneIsTheNewer(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeCopy(t, e, "conversion-20261210-080000.db", 1, "before")
	writeCopy(t, e, "daily-20261210-080000.db", 1, "after")
	if got := query(t, e.open(t, 1, "0.9.1"), "SELECT name FROM items_list"); !slices.Equal(got, []string{"after"}) {
		t.Errorf("rows %q", got)
	}
	e = newEnv(t)
	writeCopy(t, e, "daily-20261210-080000.db", 1, "before")
	writeCopy(t, e, "conversion-20261210-080001.db", 1, "after")
	if got := query(t, e.open(t, 1, "0.9.1"), "SELECT name FROM items_list"); !slices.Equal(got, []string{"after"}) {
		t.Errorf("a second later: rows %q", got)
	}
}

func TestAMissingDatabaseIsRestoredUnlessThisIsTheFirstStart(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeCopy(t, e, "daily-20261210-080000.db", 1, "from the copy")
	d := e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.Restored || rec.Cause != store.Missing {
		t.Errorf("with a copy: %+v", rec)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"from the copy"}) {
		t.Errorf("rows %v", got)
	}

	e = newEnv(t)
	if err := os.MkdirAll(filepath.Dir(e.lay.FolderSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.FolderSettings(), []byte("schema = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	d = e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.StartedEmpty || rec.Cause != store.Missing {
		t.Errorf("with settings files only: %+v", rec)
	}

	e = newEnv(t)
	d = e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.NotRecovered {
		t.Errorf("a first start: %+v", rec)
	}
}

// The copies are found, and the older ones go, in a data location whose name means
// something in a pattern.
func TestALostDatabaseComesBackInADataLocationOfAnyName(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Disk [1]", "[a", "what?", "a*b", `back\slash`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			e.lay.Data = filepath.Join(t.TempDir(), name, "nestbox")
			d := e.open(t, 1, "0.9.1")
			if err := d.Migrate(items); err != nil {
				t.Fatal(err)
			}
			for day := range 4 {
				exec(t, d, "INSERT INTO items_list (name) VALUES (?)", fmt.Sprintf("day %d", day))
				for range 2 { // the day's second one is not due
					if err := d.BackupIfDue(); err != nil {
						t.Fatal(err)
					}
					e.clk.Advance(12 * time.Hour)
				}
			}
			d.Close()
			days := map[string]bool{}
			copies, err := os.ReadDir(e.lay.DBBackups())
			for _, c := range copies {
				days[c.Name()[:len("daily-20261210")]] = true
			}
			if err != nil || len(copies) != 3 || len(days) != 3 {
				t.Errorf("copies %v, %v", copies, err)
			}
			for _, suffix := range []string{"", "-wal", "-shm"} {
				if err := os.Remove(e.lay.DB() + suffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
					t.Fatal(err)
				}
			}
			d = e.open(t, 1, "0.9.1")
			if rec := d.Recovery(); rec.Kind != store.Restored || rec.Cause != store.Missing {
				t.Errorf("%+v", rec)
			}
			if got := query(t, d, "SELECT name FROM items_list ORDER BY name"); !slices.Equal(got, []string{"day 0", "day 1", "day 2", "day 3"}) {
				t.Errorf("rows %q", got)
			}
		})
	}
}

// hidden are the ways in which the copies are there and cannot be read. Each gives
// what undoes it. The folder is one that a link leads to, so that opening the
// database cannot allow it by itself.
func hidden(t *testing.T, how string, e *env) (undo func()) {
	t.Helper()
	if os.Getuid() == 0 && how != "away" {
		t.Skip("root reads everything")
	}
	vault := filepath.Join(t.TempDir(), "vault")
	to := filepath.Join(vault, "backups")
	if err := errors.Join(os.Mkdir(vault, 0o700), os.Rename(e.lay.DBBackups(), to), os.Symlink(to, e.lay.DBBackups())); err != nil {
		t.Fatal(err)
	}
	var err error
	switch how {
	case "folder":
		err, undo = os.Chmod(vault, 0), func() { _ = os.Chmod(vault, 0o700) }
	case "files":
		copies, _ := fsx.Match(to, "*.db")
		undo = func() { _ = os.Chmod(copies[0], 0o600) }
		if err = os.Chmod(copies[0], 0); len(copies) != 1 {
			t.Fatalf("copies %q", copies)
		}
	case "away":
		err, undo = os.Rename(vault, vault+".away"), func() { _ = os.Rename(vault+".away", vault) }
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(undo)
	return undo
}

// Where the database is lost and its copies are there but cannot be read, nothing
// is begun anew, whoever opens it; once they can, the newest takes its place.
func TestALostDatabaseWaitsForCopiesThatCannotBeRead(t *testing.T) {
	t.Parallel()
	for name, lose := range map[string]func(path string) error{
		"missing": os.Remove,
		"empty":   func(path string) error { return os.Truncate(path, 0) },
		"damaged": func(path string) error { return os.WriteFile(path, []byte("no database"), 0o600) },
	} {
		for how, todo := range map[string]string{"folder": "chmod -R u+rwX '", "files": "chmod -R u+rwX '", "away": ", which that folder is a link to, or remove the link"} {
			t.Run(name+", "+how, func(t *testing.T) {
				t.Parallel()
				e := newEnv(t)
				d := e.open(t, 1, "0.9.1")
				if err := d.Migrate(items); err != nil {
					t.Fatal(err)
				}
				exec(t, d, "INSERT INTO items_list (name) VALUES ('kept')")
				if err := d.BackupIfDue(); err != nil {
					t.Fatal(err)
				}
				d.Close()
				undo := hidden(t, how, e)
				whole := e.open(t, 1, "0.9.1") // the copies matter only where it is lost
				whole.Close()
				if store.CopiesUnread(e.lay) != nil {
					t.Error("a whole database waits for its copies")
				}
				if err := lose(e.lay.DB()); err != nil {
					t.Fatal(err)
				}
				before, _ := os.ReadFile(e.lay.DB())
				for _, o := range []store.Options{{Reader: 1}, {Reader: 1, AcceptOlder: true}, {Reader: 1, SettingsMayPrecede: true}} {
					var why *store.OlderError
					if _, err := store.Open(e.lay, o); !errors.As(err, &why) || why.Copies != e.lay.DBBackups() || why.Code() != "copies_unreadable" ||
						!strings.Contains(err.Error(), e.lay.DBBackups()) || !strings.Contains(err.Error(), todo) {
						t.Errorf("%+v: %v", o, err)
					}
				}
				if _, err := store.TakeNewestCopy(e.lay, store.Form); err == nil {
					t.Error("a conversion goes on without the copies")
				}
				if store.CopiesUnread(e.lay) == nil || store.NothingLeft(e.lay) {
					t.Error("the copies count as absent")
				}
				if after, _ := os.ReadFile(e.lay.DB()); !bytes.Equal(before, after) {
					t.Errorf("the database was changed: %q", after)
				}
				undo()
				d = e.open(t, 1, "0.9.1")
				if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"kept"}) {
					t.Errorf("rows %q", got)
				}
			})
		}
	}
}

// SQLite takes an empty file for a new database, so what it held would be
// gone without a word.
func TestAnEmptyDatabaseFileIsRestoredLikeAMissingOne(t *testing.T) {
	t.Parallel()
	emptied := func(t *testing.T, e *env) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(e.lay.DB()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(e.lay.DB(), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e := newEnv(t)
	writeCopy(t, e, "daily-20261210-080000.db", 1, "from the copy")
	emptied(t, e)
	d := e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.Restored || rec.Cause != store.Missing {
		t.Errorf("with a copy: %+v", rec)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"from the copy"}) {
		t.Errorf("rows %v", got)
	}

	e = newEnv(t)
	if err := os.MkdirAll(filepath.Dir(e.lay.FolderSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.FolderSettings(), []byte("schema = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emptied(t, e)
	d = e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.StartedEmpty || rec.Cause != store.Missing {
		t.Errorf("with settings files only: %+v", rec)
	}

	// A first start that was cut off can leave an empty file: nothing is lost.
	e = newEnv(t)
	emptied(t, e)
	d = e.open(t, 1, "0.9.1")
	if rec := d.Recovery(); rec.Kind != store.NotRecovered {
		t.Errorf("a first start: %+v", rec)
	}
}

func TestAnEmptyCopyIsNotPutInPlaceAndAnEmptyFileReadsAsMissing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeCopy(t, e, "daily-20261209-080000.db", 1, "from the copy")
	if err := os.WriteFile(filepath.Join(e.lay.DBBackups(), "daily-20261210-080000.db"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if rec := e.open(t, 1, "0.9.1").Recovery(); rec.Kind != store.Restored || rec.From != "daily-20261209-080000.db" {
		t.Errorf("an empty newest copy: %+v", rec)
	}
	p := filepath.Join(t.TempDir(), "empty.db")
	if err := os.WriteFile(p, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.OpenReadOnly(p, 1); !errors.Is(err, store.ErrMissing) {
		t.Errorf("read-only: %v", err)
	}
}

func TestAFileThatCannotBeOpenedIsNotTakenForDamage(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("the superuser reads any file")
	}
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if err := os.Chmod(e.lay.DB(), 0); err != nil {
		t.Fatal(err)
	}
	if d, err := store.Open(e.lay, e.opts(1, "0.9.1")); err == nil {
		d.Close()
		t.Fatal("an unreadable database opened")
	}
	if m, _ := filepath.Glob(e.lay.DB() + ".corrupt-*"); len(m) != 0 {
		t.Errorf("moved aside on a read fault: %v", m)
	}
	if err := os.Chmod(e.lay.DB(), 0o600); err != nil {
		t.Fatal(err)
	}
	if d := e.open(t, 1, "0.9.1"); d.Recovery().Kind != store.NotRecovered {
		t.Errorf("recovery %+v", d.Recovery())
	}
}

func TestTheDamagedFilesSideFilesAreKeptBesideIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.lay.Data = filepath.Join(t.TempDir(), "Disk [1]")
	garbage(t, e.lay.DB())
	_ = os.WriteFile(e.lay.DB()+"-wal", []byte("wal"), 0o600)
	_ = os.WriteFile(e.lay.DB()+"-shm", []byte("shm"), 0o600)
	for _, stamp := range []string{"20261101-000000", "20261102-000000", "20261103-000000"} {
		for _, suffix := range []string{"", "-wal"} {
			_ = os.WriteFile(e.lay.DB()+".corrupt-"+stamp+suffix, []byte("old"), 0o600)
		}
	}
	d := e.open(t, 1, "0.9.1")
	if d.Recovery().Kind != store.StartedEmpty {
		t.Errorf("recovery %+v", d.Recovery())
	}
	kept := e.lay.DB() + ".corrupt-20261212-080000"
	for suffix, want := range map[string]string{"": strings.Repeat("garbage!", 512), "-wal": "wal"} {
		if b, err := os.ReadFile(kept + suffix); err != nil || string(b) != want {
			t.Errorf("%s: %d bytes, %v", suffix, len(b), err)
		}
	}
	// The -shm is only SQLite's index of the -wal, which SQLite rewrites in
	// place while it opens the file; it is kept, its content is not asserted.
	if _, err := os.Stat(kept + "-shm"); err != nil {
		t.Errorf("-shm not kept: %v", err)
	}
	m, _ := fsx.Match(filepath.Dir(e.lay.DB()), "nestbox.db.corrupt-*")
	var got []string
	for _, f := range m {
		got = append(got, strings.TrimPrefix(f, e.lay.DB()+".corrupt-"))
	}
	want := []string{"20261102-000000", "20261102-000000-wal", "20261103-000000", "20261103-000000-wal",
		"20261212-080000", "20261212-080000-shm", "20261212-080000-wal"}
	if !slices.Equal(got, want) {
		t.Errorf("kept %v", got)
	}
	if m, _ := fsx.Match(filepath.Dir(e.lay.DB()), "nestbox.db.open-*"); len(m) != 0 {
		t.Errorf("links left: %v", m)
	}
}

func TestReadOnlyOpening(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if _, err := store.OpenReadOnly(e.lay.DB(), 1); !errors.Is(err, store.ErrMissing) {
		t.Errorf("missing: %v", err)
	}
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('a')")
	r, err := store.OpenReadOnly(e.lay.DB(), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if got := query(t, r, "SELECT name FROM items_list"); !slices.Equal(got, []string{"a"}) {
		t.Errorf("rows %v", got)
	}
	if err := r.Tx(ctx, func(tx *store.Tx) error { _, err := tx.Exec("DELETE FROM items_list"); return err }); err == nil {
		t.Error("a read-only handle wrote")
	}
	if err := r.Migrate(itemsV2); err == nil {
		t.Error("a read-only handle migrated")
	}
	if err := r.BackupIfDue(); err == nil {
		t.Error("a read-only handle wrote a copy")
	}
}

func TestATransactionIsAllOrNothing(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	err := d.Tx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Exec("INSERT INTO items_list (name) VALUES ('a')"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("error %v", err)
	}
	if got := query(t, d, "SELECT name FROM items_list"); len(got) != 0 {
		t.Errorf("rows %v", got)
	}
}

func TestWorkAfterCommitRunsOnlyOnceTheTransactionCommits(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 1, "0.9.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	var ran []string
	err := d.Tx(ctx, func(tx *store.Tx) error {
		if _, err := tx.Exec("INSERT INTO items_list (name) VALUES ('a')"); err != nil {
			return err
		}
		tx.AfterCommit(func() {
			// The row is visible to a new transaction: the commit is done.
			ran = append(ran, "first:"+strings.Join(query(t, d, "SELECT name FROM items_list"), ","))
		})
		tx.AfterCommit(func() { ran = append(ran, "second") })
		if len(ran) != 0 {
			t.Error("work after commit ran before the commit")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ran, []string{"first:a", "second"}) {
		t.Errorf("after commit: %v", ran)
	}
	ran = nil
	err = d.Tx(ctx, func(tx *store.Tx) error {
		tx.AfterCommit(func() { ran = append(ran, "rolled back") })
		return errors.New("boom")
	})
	if err == nil || len(ran) != 0 {
		t.Errorf("a rolled-back transaction ran its work after commit: %v, %v", err, ran)
	}
}

func TestAStaleWriteAheadLogDoesNotJoinTheRestoredDatabase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d, err := store.Open(e.lay, e.opts(1, "0.9.1"))
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('backed up')")
	if err := d.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('only in the log')")
	wal, err := os.ReadFile(e.lay.DB() + "-wal")
	if err != nil || len(wal) == 0 {
		t.Fatalf("write-ahead log: %d bytes, %v", len(wal), err)
	}
	d.Close()
	// The database is lost, but the log of its last writes is left behind.
	if err := os.Remove(e.lay.DB()); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.DB()+"-wal", wal, 0o600); err != nil {
		t.Fatal(err)
	}
	r := e.open(t, 1, "0.9.1")
	if rec := r.Recovery(); rec.Kind != store.Restored {
		t.Fatalf("recovery %+v", rec)
	}
	if got := query(t, r, "SELECT name FROM items_list"); !slices.Equal(got, []string{"backed up"}) {
		t.Errorf("rows %v: a stale log joined the restored copy", got)
	}
}

// olderBuildDB writes a database as a build of the earlier names left it:
// the store's own row at its first form, and a module of that build.
func olderBuildDB(t *testing.T, e *env) {
	t.Helper()
	d := e.open(t, 1, "0.1.0")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "UPDATE schema SET version = 1 WHERE module = 'store'")
	d.Close()
}

func TestADatabaseOfAnEarlierBuildIsRefusedWithWhatToDo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	olderBuildDB(t, e)
	before, _ := os.ReadFile(e.lay.DB())

	_, err := store.Open(e.lay, e.opts(1, "0.2.0"))
	var older *store.OlderError
	if !errors.As(err, &older) || older.WrittenBy != "0.1.0" {
		t.Fatalf("error %v", err)
	}
	for _, want := range []string{"0.1.0", "no release converts", "stays as it is", "move " + e.lay.Data + " away", "'nestbox install'"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "\n") || strings.Contains(err.Error(), "purge") || older.Code() != "data_too_old" {
		t.Errorf("not one line, or it proposes to delete the data: %v (%s)", err, older.Code())
	}
	if after, _ := os.ReadFile(e.lay.DB()); !bytes.Equal(before, after) {
		t.Error("the earlier build's database was changed")
	}
	if recs := e.sink.Find("store", "store.open", "db_older_form", ""); len(recs) != 1 {
		t.Errorf("records %d", len(recs))
	}
	if _, err := store.OpenReadOnly(e.lay.DB(), 1); !errors.As(err, &older) {
		t.Errorf("read-only open: %v", err)
	}
}

func TestUninstallReadsAnEarlierBuildsDatabaseWithoutConvertingIt(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	olderBuildDB(t, e)
	o := e.opts(1, "0.2.0")
	o.AcceptOlder = true
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	if err := d.Migrate(itemsV2); err != nil {
		t.Fatal(err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 1 1 0.1.0", "store 1 1 0.1.0"}) {
		t.Errorf("the earlier build's database was converted: %v", got)
	}
}

func TestADatabaseThatIsGoneWithACopyOfAnEarlierBuildIsRefusedToo(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	o := newEnv(t)
	olderBuildDB(t, o)
	b, err := os.ReadFile(o.lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.lay.DBBackups(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(e.lay.DBBackups(), "daily-20261211-080000.db"), b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.DB(), []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	var older *store.OlderError
	if _, err := store.Open(e.lay, e.opts(1, "0.2.0")); !errors.As(err, &older) || older.Form != 0 {
		t.Errorf("error %v", err)
	}
}

func TestSettingsFilesAloneMarkNoEarlierStartWhenTheyMayPrecedeTheDatabase(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	if err := os.MkdirAll(filepath.Dir(e.lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(e.lay.HostSettings(), []byte("host_name = \"a\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	o := e.opts(1, "0.9.1")
	o.SettingsMayPrecede = true
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if rec := d.Recovery(); rec.Kind != store.NotRecovered {
		t.Errorf("a first start with a prepared settings file: %+v", rec)
	}
}

// linkedAway moves the database, which must not be open, to a folder elsewhere
// and leaves a link to it, whose target it returns.
func (e *env) linkedAway(t *testing.T) string {
	t.Helper()
	to := filepath.Join(t.TempDir(), "elsewhere.db")
	if err := errors.Join(os.Rename(e.lay.DB(), to), os.Symlink(to, e.lay.DB())); err != nil {
		t.Fatal(err)
	}
	return to
}

// Where the database is a link, SQLite keeps its files beside the one it leads
// to: a damaged one is set aside there with them, the link stays, and a log that
// was left there does not join the copy that takes the place.
func TestADatabaseThatIsALinkIsRestoredWhereItLeads(t *testing.T) {
	t.Parallel()
	for name, damaged := range map[string]bool{"damaged": true, "missing": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			d := e.open(t, 1, "0.9.1")
			if err := d.Migrate(items); err != nil {
				t.Fatal(err)
			}
			exec(t, d, "INSERT INTO items_list (name) VALUES ('backed up')")
			if err := d.BackupIfDue(); err != nil {
				t.Fatal(err)
			}
			exec(t, d, "INSERT INTO items_list (name) VALUES ('only in the log')")
			log, err := os.ReadFile(e.lay.DB() + "-wal")
			if err != nil || len(log) == 0 {
				t.Fatalf("write-ahead log: %d bytes, %v", len(log), err)
			}
			d.Close()
			to := e.linkedAway(t)
			if err := errors.Join(os.Remove(to), os.WriteFile(to+"-wal", log, 0o600)); err != nil {
				t.Fatal(err)
			}
			if damaged {
				garbage(t, to)
			}
			r := e.open(t, 1, "0.9.1")
			if rec := r.Recovery(); rec.Kind != store.Restored {
				t.Fatalf("recovery %+v", rec)
			}
			if got := query(t, r, "SELECT name FROM items_list"); !slices.Equal(got, []string{"backed up"}) {
				t.Errorf("rows %v: a stale log joined the restored copy", got)
			}
			if now, err := os.Readlink(e.lay.DB()); err != nil || now != to {
				t.Errorf("the link: %q, %v", now, err)
			}
			if damaged {
				if b, err := os.ReadFile(to + ".corrupt-20261212-080000-wal"); err != nil || !bytes.Equal(b, log) {
					t.Errorf("the log of the damaged one was not kept with it: %d bytes, %v", len(b), err)
				}
			}
		})
	}
}

func TestAFolderInThePlaceOfTheDatabaseIsNamed(t *testing.T) {
	t.Parallel()
	for _, linked := range []bool{false, true} {
		e := newEnv(t)
		e.open(t, 1, "0.9.1").Close()
		folder, want := t.TempDir(), e.lay.DB()+" is a folder, where nestbox keeps the database's file; move it away"
		err := os.Remove(e.lay.DB())
		if linked {
			want = e.lay.DB() + " is a link to the folder " + folder
			err = errors.Join(err, os.Symlink(folder, e.lay.DB()))
		} else {
			err = errors.Join(err, os.Mkdir(e.lay.DB(), 0o700))
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.Open(e.lay, e.opts(1, "0.9.1")); err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("linked %v: %v", linked, err)
		}
	}
}

// A whole database is opened though the folder of its copies cannot be used, but not
// a damaged one, whose copy may lie there.
func TestADatabaseWithoutTheFolderOfItsCopies(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	e.open(t, 1, "0.9.1").Close()
	away := filepath.Join(t.TempDir(), "away")
	if err := errors.Join(os.RemoveAll(e.lay.DBBackups()), os.Symlink(away, e.lay.DBBackups())); err != nil {
		t.Fatal(err)
	}
	e.open(t, 1, "0.9.1").Close()
	o := e.opts(1, "0.9.1")
	o.AcceptOlder = true
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatal(err)
	}
	d.Close()
	garbage(t, e.lay.DB())
	was := file(t, e.lay.DB())
	if _, err := store.Open(e.lay, o); err == nil || !strings.Contains(err.Error(), e.lay.DBBackups()) || !bytes.Equal(file(t, e.lay.DB()), was) {
		t.Errorf("a damaged one: %v", err)
	}
}
