package store_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/decl"
	"nestbox/internal/store"
)

// itemsForm2 is the module after a conversion: a column more, then the old one
// gone, then a table more.
var itemsForm2 = store.Module{Name: "items", Migrations: append(slices.Clone(items.Migrations),
	decl.Migration{Version: 2, SQL: "ALTER TABLE items_list ADD COLUMN title TEXT NOT NULL DEFAULT ''"},
	decl.Migration{Version: 3, MinReader: 2, SQL: `CREATE TABLE items_new (title TEXT PRIMARY KEY);
		INSERT INTO items_new SELECT title FROM items_list; DROP TABLE items_list; ALTER TABLE items_new RENAME TO items_list`},
	decl.Migration{Version: 4, SQL: "CREATE TABLE items_more (x)"})}

// ofForm1 is a data location with a database of form 1 that holds one item.
func ofForm1(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	d := e.open(t, 1, "0.4.1")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('a')")
	d.Close()
	return e
}

func upper(tx *sql.Tx, from int) error {
	_, err := tx.Exec("UPDATE items_list SET title = upper(name)")
	return err
}

func file(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestADatabaseOfAnEarlierFormIsLeftAsItIsAtAStart(t *testing.T) {
	t.Parallel()
	e := ofForm1(t)
	before := file(t, e.lay.DB())
	e.clk.Advance(48 * time.Hour)

	_, err := store.Open(e.lay, e.opts(2, "0.5.0"))
	var older *store.OlderError
	if !errors.As(err, &older) || older.WrittenBy != "0.4.1" || older.Form != 1 || older.Reader != 2 {
		t.Fatalf("error %v", err)
	}
	if !strings.Contains(err.Error(), "0.4.1") || !strings.Contains(err.Error(), "'nestbox install'") || strings.Contains(err.Error(), "purge") {
		t.Errorf("the error does not say what to do: %v", err)
	}
	r, err := store.OpenReadOnly(e.lay.DB(), 2)
	if err != nil {
		t.Fatalf("reading it as it is: %v", err)
	}
	if got := query(t, r, "SELECT name FROM items_list"); !slices.Equal(got, []string{"a"}) {
		t.Errorf("rows %v", got)
	}
	r.Close()
	o := e.opts(2, "0.5.0")
	o.AcceptOlder = true
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(itemsForm2); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if !bytes.Equal(before, file(t, e.lay.DB())) || len(backups(t, e)) != 0 {
		t.Error("the database was changed, or a copy was written")
	}
}

func TestAConversionCarriesTheDataOverBetweenWhatIsAddedAndWhatGoes(t *testing.T) {
	t.Parallel()
	e := ofForm1(t)
	var steps []int
	from, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Version: "0.5.0", Modules: []store.Module{itemsForm2},
		Step: func(tx *sql.Tx, from int) error { steps = append(steps, from); return upper(tx, from) }})
	if err != nil || from != 1 || !slices.Equal(steps, []int{1}) {
		t.Fatalf("from %d, steps %v: %v", from, steps, err)
	}
	d := e.open(t, 2, "0.5.0")
	if err := d.Migrate(itemsForm2); err != nil {
		t.Fatal(err)
	}
	if got := query(t, d, "SELECT title FROM items_list"); !slices.Equal(got, []string{"A"}) {
		t.Errorf("rows %v", got)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 4 2 0.5.0", "store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
	d.Close()
	if _, err := store.Open(e.lay, e.opts(1, "0.4.1")); !errors.As(err, new(*store.NewerError)) {
		t.Errorf("the version before opens it: %v", err)
	}
	// Once more: nothing is left to do.
	if from, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Step: func(*sql.Tx, int) error { return errors.New("converted twice") }}); err != nil || from != 2 {
		t.Errorf("again: from %d, %v", from, err)
	}
}

func TestAConversionThatFailsLeavesTheDatabaseAsItWas(t *testing.T) {
	t.Parallel()
	failed := errors.New("the disk is full")
	for name, c := range map[string]store.Conversion{
		"in the converter": {Modules: []store.Module{itemsForm2}, Step: func(tx *sql.Tx, from int) error {
			return errors.Join(upper(tx, from), failed)
		}},
		"in what goes": {Modules: []store.Module{{Name: "items", Migrations: append(slices.Clone(items.Migrations),
			decl.Migration{Version: 2, MinReader: 2, SQL: "DROP TABLE items_list; DROP TABLE nothing"})}}, Step: func(*sql.Tx, int) error { return nil }},
		"in a key that names nothing": {Modules: []store.Module{{Name: "items", Migrations: append(slices.Clone(items.Migrations),
			decl.Migration{Version: 2, SQL: "CREATE TABLE items_of (name TEXT REFERENCES items_list (name))"})}},
			Step: func(tx *sql.Tx, _ int) error { _, err := tx.Exec("INSERT INTO items_of VALUES ('gone')"); return err }},
	} {
		e := ofForm1(t)
		before := file(t, e.lay.DB())
		c.Reader, c.Version = 2, "0.5.0"
		if from, err := store.Convert(ctx, e.lay.DB(), c); err == nil || from != 1 {
			t.Errorf("%s: from %d, no error", name, from)
		}
		if !bytes.Equal(before, file(t, e.lay.DB())) {
			t.Errorf("%s: the database was changed", name)
		}
	}
}

// The tables of a module are further than this program's list, whose migration
// of the conversion stands at a number that is taken: it would never run.
func TestAModuleAheadOfAMigrationOfTheConversionIsRefused(t *testing.T) {
	t.Parallel()
	for _, at := range []int{3, 7} {
		e := ofForm1(t)
		d := e.open(t, 1, "0.4.1")
		exec(t, d, fmt.Sprintf("UPDATE schema SET version = %d WHERE module = 'items'", at))
		d.Close()
		before := file(t, e.lay.DB())
		_, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Version: "0.5.0", Modules: []store.Module{itemsForm2}, Step: upper})
		if err == nil || !strings.Contains(err.Error(), "module items") {
			t.Errorf("at %d: %v", at, err)
		}
		if !bytes.Equal(before, file(t, e.lay.DB())) {
			t.Errorf("at %d: the database was changed", at)
		}
	}
}

func TestOnlyFormsThisProgramConvertsAreConverted(t *testing.T) {
	t.Parallel()
	never := func(*sql.Tx, int) error { return errors.New("converted") }
	e := newEnv(t)
	if from, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Step: never}); err != nil || from != 0 {
		t.Errorf("no database: from %d, %v", from, err)
	}
	if _, err := os.Stat(e.lay.DB()); err == nil {
		t.Error("a database was made")
	}
	e = newEnv(t)
	olderBuildDB(t, e)
	if _, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Step: never}); !errors.As(err, new(*store.OlderError)) {
		t.Errorf("an earlier build's database: %v", err)
	}
	e = newEnv(t)
	e.open(t, 3, "0.6.0").Close()
	if _, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Step: never}); !errors.As(err, new(*store.NewerError)) {
		t.Errorf("a newer database: %v", err)
	}
}

// A module that comes later finds a database of the present form without its
// tables: all its migrations run, those of a conversion too, and nothing is to
// be converted. One whose tables are there gets no such migration at a start.
func TestAStartRunsMigrationsOfAConversionOnlyForANewModule(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 2, "0.5.0")
	d.Close()
	d = e.open(t, 2, "0.5.0")
	if err := d.Migrate(itemsForm2); err != nil {
		t.Fatal(err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 4 2 0.5.0", "store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
	d.Close()

	e = newEnv(t)
	d = e.open(t, 2, "0.5.0")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	if err := d.Migrate(itemsForm2); err == nil || !strings.Contains(err.Error(), "migration 3") {
		t.Errorf("a migration of a conversion ran at a start: %v", err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 1 2 0.5.0", "store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
}

// A start that ends between the migrations of a new module leaves nothing of it,
// so that the next one makes its tables: with some of them there, the module's
// migration of a conversion would never run.
func TestAStartThatIsCutOffInANewModuleIsMadeUpForByTheNext(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 2, "0.5.0")
	cut := store.Module{Name: "items", Migrations: slices.Clone(itemsForm2.Migrations)}
	cut.Migrations[2].SQL = "SELECT x FROM nowhere"
	if err := d.Migrate(cut); err == nil || !strings.Contains(err.Error(), "migration 3") {
		t.Fatalf("error %v", err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
	d.Close()
	d = e.open(t, 2, "0.5.0")
	if err := d.Migrate(itemsForm2); err != nil {
		t.Fatalf("the next start: %v", err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 4 2 0.5.0", "store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
}

// Install notes its steps while the warden that it has started makes its tables: a
// migration waits for the other's write, also one that reads first.
func TestAMigrationWaitsForAnotherProgramsWrite(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d, other := e.open(t, 2, "0.5.0"), e.open(t, 2, "0.5.0")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	reads := store.Module{Name: "items", Migrations: append(slices.Clone(items.Migrations),
		decl.Migration{Version: 2, SQL: "DROP TABLE IF EXISTS earlier; DELETE FROM items_list"})}
	writes, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- other.Tx(ctx, func(tx *store.Tx) error {
			_, err := tx.Exec("INSERT INTO items_list (name) VALUES ('a')")
			close(writes)
			return errors.Join(err, clock.Sleep(ctx, clock.Real(), 100*time.Millisecond))
		})
	}()
	<-writes
	if err := d.Migrate(reads); err != nil {
		t.Errorf("while another writes: %v", err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got := query(t, d, "SELECT name FROM items_list"); len(got) != 0 {
		t.Errorf("rows %v", got)
	}
}

// Of two programs that make the tables of a module at the same time the second
// finds them made.
func TestAMigrationThatAnotherProgramRanMeanwhileIsNotRunAgain(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d, other := e.open(t, 2, "0.5.0"), e.open(t, 2, "0.5.0")
	writes, done := make(chan struct{}), make(chan error, 1)
	go func() {
		done <- other.Tx(ctx, func(tx *store.Tx) error {
			_, err := tx.Exec("INSERT INTO schema (module, version, min_reader, written_by) VALUES ('items', 1, 2, 'the other'); " + items.Migrations[0].SQL)
			close(writes)
			return errors.Join(err, clock.Sleep(ctx, clock.Real(), 100*time.Millisecond))
		})
	}()
	<-writes
	if err := d.Migrate(items); err != nil {
		t.Error(err)
	}
	if err := <-done; err != nil {
		t.Error(err)
	}
	if got := schemaRows(t, d); !slices.Equal(got, []string{"items 1 2 the other", "store 2 2 0.5.0"}) {
		t.Errorf("schema rows %v", got)
	}
}

func TestASnapshotIsTheWholeDatabaseInOneFile(t *testing.T) {
	t.Parallel()
	e := ofForm1(t)
	closed := file(t, e.lay.DB())
	got, err := store.Snapshot(ctx, e.lay.DB(), nil)
	if err != nil || !bytes.Equal(got, closed) {
		t.Fatalf("not byte for byte the closed file: %d bytes and %d: %v", len(got), len(closed), err)
	}
	if !bytes.Equal(closed, file(t, e.lay.DB())) {
		t.Error("taking it changed the database")
	}

	// What only the write-ahead log holds is in it.
	d := e.open(t, 1, "0.4.1")
	exec(t, d, "INSERT INTO items_list (name) VALUES ('in the log')")
	if fi, err := os.Stat(e.lay.DB() + "-wal"); err != nil || fi.Size() == 0 {
		t.Fatalf("the log is empty: %v", err)
	}
	var seen string
	got, err = store.Snapshot(ctx, e.lay.DB(), func(tx *sql.Tx) error {
		return tx.QueryRow("SELECT max(name) FROM items_list").Scan(&seen)
	})
	if err != nil || seen != "in the log" {
		t.Fatalf("seen %q: %v", seen, err)
	}
	d.Close()
	if want := file(t, e.lay.DB()); sha256.Sum256(got) != sha256.Sum256(want) {
		t.Error("it is not the database as it is once the log is in it")
	}

	if _, err := store.Snapshot(ctx, filepath.Join(t.TempDir(), "none.db"), nil); !errors.Is(err, store.ErrMissing) {
		t.Errorf("a missing database: %v", err)
	}
	garbage(t, e.lay.DB())
	if _, err := store.Snapshot(ctx, e.lay.DB(), nil); err == nil {
		t.Error("a damaged database was copied")
	}
}

func TestACopyAtOnceIsOneAStartCanUseAndSetsAreNoCopies(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	d := e.open(t, 2, "0.5.0")
	if err := d.Migrate(items); err != nil {
		t.Fatal(err)
	}
	exec(t, d, "INSERT INTO items_list (name) VALUES ('new form')")
	d.Close()
	for _, n := range []string{"daily-20261209-080000.db", "daily-20261210-080000.db", "daily-20261211-080000.db"} {
		writeCopy(t, e, n, 1, "old form")
	}
	set := filepath.Join(e.lay.BackupSet("set-20261211T090000Z-0.4.1"), "files", "state")
	if err := os.MkdirAll(set, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(set, "nestbox.db"), []byte("the set's"), 0o600); err != nil {
		t.Fatal(err)
	}
	name, err := store.CopyNow(e.lay.DB(), e.lay.DBBackups(), e.clk, 2)
	if err != nil || name != "conversion-20261212-080000.db" || len(backups(t, e)) != 4 {
		t.Fatalf("%s: %v, copies %v", name, err, backups(t, e))
	}
	// The version before, when it is gone back to, still writes its own copy of
	// the day beside it, and keeps the new one out of the count of its own.
	b := newEnv(t)
	o := b.open(t, 1, "0.4.1")
	if err := os.WriteFile(filepath.Join(b.lay.DBBackups(), name), []byte("of the new form"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := o.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	if got := backups(t, b); !slices.Equal(got, []string{name, "daily-20261212-080000.db"}) {
		t.Errorf("the version before: copies %v", got)
	}
	if _, err := store.CopyNow(e.lay.DB(), e.lay.DBBackups(), e.clk, 3); err == nil {
		t.Error("a copy of another form passed")
	}
	garbage(t, e.lay.DB())
	e.clk.Advance(24 * time.Hour)
	d = e.open(t, 2, "0.5.0")
	if rec := d.Recovery(); rec.From != name {
		t.Errorf("recovery %+v", rec)
	}
	if err := d.BackupIfDue(); err != nil {
		t.Fatal(err)
	}
	if got := backups(t, e); !slices.Equal(got, []string{name, "daily-20261210-080000.db", "daily-20261211-080000.db", "daily-20261213-080000.db"}) {
		t.Errorf("copies %v", got)
	}
	if string(file(t, filepath.Join(set, "nestbox.db"))) != "the set's" {
		t.Error("the clean-up of the copies touched a set")
	}
}

func TestTheDeclaredFormIsLookedUpInTheDatabase(t *testing.T) {
	t.Parallel()
	d := decl.New("store")
	store.Declare(d)
	look := d.Formats()[0].Look
	e := newEnv(t)
	if f, err := look(e.lay.Data); err != nil || f.Present {
		t.Errorf("no database: %+v %v", f, err)
	}
	if f, err := look(ofForm1(t).lay.Data); err != nil || f != (decl.Found{Present: true, Form: 1, WrittenBy: "0.4.1"}) {
		t.Errorf("form 1: %+v %v", f, err)
	}
	olderBuildDB(t, e)
	if f, err := look(e.lay.Data); err != nil || f != (decl.Found{Present: true, WrittenBy: "0.1.0"}) {
		t.Errorf("an earlier build's: %+v %v", f, err)
	}
	garbage(t, e.lay.DB())
	if f, err := look(e.lay.Data); err != nil || f.Present {
		t.Errorf("a damaged database without a copy: %+v %v", f, err)
	}
}

// stateFiles are the files beside the database and its copies, by their paths.
func stateFiles(t *testing.T, e *env) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(filepath.Dir(e.lay.DB()), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		out[p] = string(file(t, p))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The ways a database can be gone.
var gone = map[string]func(*testing.T, *env){
	"missing": func(t *testing.T, e *env) {
		if err := os.MkdirAll(e.lay.DBBackups(), 0o700); err != nil {
			t.Fatal(err)
		}
	},
	"empty": func(t *testing.T, e *env) {
		garbage(t, e.lay.DB())
		if err := os.Truncate(e.lay.DB(), 0); err != nil {
			t.Fatal(err)
		}
	},
	"damaged": func(t *testing.T, e *env) {
		garbage(t, e.lay.DB())
		garbage(t, e.lay.DB()+"-wal")
	},
}

func TestADatabaseThatIsGoneIsNotStartedAnewWhereItsNewestCopyIsOfAnEarlierForm(t *testing.T) {
	t.Parallel()
	for name, lose := range gone {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			writeCopy(t, e, "daily-20261207-080000.db", 2, "of this form, from before")
			writeCopy(t, e, "daily-20261209-080000.db", 1, "the newest whole one")
			garbage(t, filepath.Join(e.lay.DBBackups(), "daily-20261210-080000.db"))
			writeCopy(t, e, "daily-20261211-080000.db", 3, "of a later form")
			lose(t, e)
			before := stateFiles(t, e)

			_, err := store.Open(e.lay, e.opts(2, "0.5.0"))
			var older *store.OlderError
			if !errors.As(err, &older) || older.Form != 1 || older.WrittenBy != "0.9.9" || older.Reader != 2 {
				t.Fatalf("error %v", err)
			}
			if after := stateFiles(t, e); !maps.Equal(before, after) {
				t.Errorf("the start changed what was there: %q, was %q", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
			}
			if recs := e.sink.Find("store", "store.open", "db_older_form", ""); len(recs) != 1 {
				t.Errorf("records %d", len(recs))
			}
		})
	}
}

// What uninstall reads is the copy, put in place as it is.
func TestUninstallReadsTheNewestCopyOfAnEarlierForm(t *testing.T) {
	t.Parallel()
	e := newEnv(t)
	writeCopy(t, e, "daily-20261209-080000.db", 1, "whole")
	o := e.opts(2, "0.5.0")
	o.AcceptOlder = true
	d, err := store.Open(e.lay, o)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.Migrate(itemsForm2); err != nil {
		t.Fatal(err)
	}
	if got := query(t, d, "SELECT name FROM items_list"); !slices.Equal(got, []string{"whole"}) || d.Recovery().Kind != store.Restored {
		t.Errorf("rows %v, recovery %+v", got, d.Recovery())
	}
}

func TestTheFormOfADatabaseThatIsGoneIsThatOfItsNewestCopy(t *testing.T) {
	t.Parallel()
	dd := decl.New("store")
	store.Declare(dd)
	look := dd.Formats()[0].Look
	for name, lose := range gone {
		e := newEnv(t)
		lose(t, e)
		if f, err := look(e.lay.Data); err != nil || f.Present {
			t.Errorf("%s, no copy: %+v %v", name, f, err)
		}
		writeCopy(t, e, "daily-20261209-080000.db", 1, "whole")
		writeCopy(t, e, "daily-20261211-080000.db", 3, "of a later form")
		before := stateFiles(t, e)
		if f, err := look(e.lay.Data); err != nil || f != (decl.Found{Present: true, Form: 1, WrittenBy: "0.9.9"}) {
			t.Errorf("%s: %+v %v", name, f, err)
		}
		if !maps.Equal(before, stateFiles(t, e)) {
			t.Errorf("%s: looking changed something", name)
		}
	}
}

func TestTheNewestCopyTakesThePlaceOfADatabaseThatIsGone(t *testing.T) {
	t.Parallel()
	for name, lose := range gone {
		e := newEnv(t)
		lose(t, e)
		if c, err := store.TakeNewestCopy(e.lay, store.Form); err != nil || c.Name != "" {
			t.Errorf("%s, no copy: %+v %v", name, c, err)
		}
		writeCopy(t, e, "daily-20261209-080000.db", 1, "whole")
		c, err := store.TakeNewestCopy(e.lay, store.Form)
		if err != nil || c.Name != "daily-20261209-080000.db" || !c.At.Equal(time.Date(2026, 12, 9, 8, 0, 0, 0, time.UTC)) || c.Damaged != (name == "damaged") {
			t.Errorf("%s: %+v %v", name, c, err)
		}
		r, err := store.OpenReadOnly(e.lay.DB(), 2)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := query(t, r, "SELECT name FROM items_list"); !slices.Equal(got, []string{"whole"}) {
			t.Errorf("%s: rows %v", name, got)
		}
		r.Close()
		if c, err := store.TakeNewestCopy(e.lay, store.Form); err != nil || c.Name != "" {
			t.Errorf("%s, a whole database: %+v %v", name, c, err)
		}
	}
}

// After a crash the log is there without its index: a snapshot has what it
// holds, and changes neither the file nor the log.
func TestASnapshotAfterACrashHoldsTheLogAndLeavesIt(t *testing.T) {
	t.Parallel()
	e, crashed := ofForm1(t), newEnv(t)
	d := e.open(t, 1, "0.4.1")
	exec(t, d, "INSERT INTO items_list (name) VALUES ('in the log')")
	if err := os.MkdirAll(filepath.Dir(crashed.lay.DB()), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, side := range []string{"", "-wal"} {
		if err := os.WriteFile(crashed.lay.DB()+side, file(t, e.lay.DB()+side), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	main, wal := file(t, crashed.lay.DB()), file(t, crashed.lay.DB()+"-wal")
	got, err := store.Snapshot(ctx, crashed.lay.DB(), nil)
	if err != nil || !bytes.Equal(got, file(t, e.lay.DB())) {
		t.Errorf("the snapshot has not what the log holds: %v", err)
	}
	if !bytes.Equal(main, file(t, crashed.lay.DB())) || !bytes.Equal(wal, file(t, crashed.lay.DB()+"-wal")) {
		t.Error("it changed the database or its log")
	}
}

// put writes a file of the data location, as a person or another version left
// it.
func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func placed(t *testing.T, e *env) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(e.lay.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.lay.NestboxExe("0.4.1"), e.lay.Bin()); err != nil {
		t.Fatal(err)
	}
}

// Settings of an earlier form are data like the database: without it, or
// beside one of the present form, a start makes nothing until they are
// converted.
func TestSettingsOfAnEarlierFormStopAStart(t *testing.T) {
	t.Parallel()
	confirmed := func(t *testing.T, e *env) {
		put(t, filepath.Join(e.lay.Confirmed(), "host.toml"), "schema = 2\n")
		put(t, filepath.Join(e.lay.Confirmed(), "rules.toml"), "schema = 1\n")
	}
	filesAlone := func(t *testing.T, e *env) {
		put(t, e.lay.FolderSettings(), "schema = 1\n")
		put(t, e.lay.HostSettings(), "# none\n")
		placed(t, e)
	}
	whole := func(t *testing.T, e *env) { e.open(t, 2, "0.5.0").Close() }
	for name, c := range map[string]struct{ settings, database func(*testing.T, *env) }{
		"copies, missing":     {confirmed, gone["missing"]},
		"copies, empty":       {confirmed, gone["empty"]},
		"copies, damaged":     {confirmed, gone["damaged"]},
		"copies, a whole one": {confirmed, whole},
		"copies, one of the database": {confirmed, func(t *testing.T, e *env) {
			writeCopy(t, e, "daily-20261211-080000.db", 2, "of this form")
		}},
		"files alone, missing": {filesAlone, gone["missing"]},
		"files alone, damaged": {filesAlone, gone["damaged"]},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newEnv(t)
			c.database(t, e)
			c.settings(t, e)
			before := stateFiles(t, e)
			for _, precede := range []bool{false, true} {
				o := e.opts(2, "0.5.0")
				o.SettingsMayPrecede = precede
				_, err := store.Open(e.lay, o)
				var older *store.OlderError
				if !errors.As(err, &older) || older.Form != 1 || older.WrittenBy != "" || older.Reader != 2 || older.Code() != "database_older" {
					t.Fatalf("error %v", err)
				}
				if s := err.Error(); strings.Contains(s, "written by") || !strings.Contains(s, "form 1") || !strings.Contains(s, "'nestbox install'") {
					t.Errorf("text %q", s)
				}
			}
			if after := stateFiles(t, e); !maps.Equal(before, after) {
				t.Errorf("the start changed what was there: %q", slices.Sorted(maps.Keys(after)))
			}
			// Uninstall works on a database of the form of the settings, which
			// the version before still opens.
			o := e.opts(2, "0.5.0")
			o.AcceptOlder = true
			d, err := store.Open(e.lay, o)
			if err != nil {
				t.Fatal(err)
			}
			if err := d.Migrate(items); err != nil {
				t.Fatal(err)
			}
			d.Close()
			if !strings.Contains(name, "whole") && !strings.Contains(name, "of the database") {
				e.open(t, 1, "0.4.1").Close()
			}
		})
	}
}

// Settings that somebody wrote before the first install are no earlier data,
// at that install and at the start after it.
func TestSettingsWrittenBeforeTheFirstInstallStopNothing(t *testing.T) {
	t.Parallel()
	for _, text := range []string{"schema = 1\nhost_name = \"a\"\n", "host_name = \"a\"\n", "schema = 2\nhost_name = \"a\"\n"} {
		e := newEnv(t)
		put(t, e.lay.HostSettings(), text)
		o := e.opts(2, "0.5.0")
		o.SettingsMayPrecede = true
		d, err := store.Open(e.lay, o)
		if err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		d.Close()
		placed(t, e)
		d, err = store.Open(e.lay, e.opts(2, "0.5.0"))
		if err != nil || d.Recovery().Kind != store.NotRecovered {
			t.Fatalf("%q, the start after it: %v", text, err)
		}
		d.Close()
	}
}

// A folder may have a name that means something in SQLite's address of a file, or
// in a pattern of names: the data location, or the one that the database's link
// leads to.
func TestAFolderOfAnyNameHoldsTheDatabase(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"Disk #1", "what?", "100%41", "a b", "Disk [1]"} {
		for _, linked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, linked %v", name, linked), func(t *testing.T) {
				t.Parallel()
				e := ofForm1(t)
				dir := filepath.Join(t.TempDir(), name)
				if err := os.Mkdir(dir, 0o700); err != nil {
					t.Fatal(err)
				}
				at := filepath.Join(dir, "own.db")
				if linked {
					if err := errors.Join(os.Rename(e.lay.DB(), at), os.Symlink(at, e.lay.DB())); err != nil {
						t.Fatal(err)
					}
				} else {
					to := filepath.Join(dir, "nestbox")
					if err := os.Rename(e.lay.Data, to); err != nil {
						t.Fatal(err)
					}
					e.lay.Data = to
					at = e.lay.DB()
				}
				d := e.open(t, 1, "0.4.1")
				if r := d.Recovery(); r.Kind != store.NotRecovered {
					t.Errorf("recovery %+v", r)
				}
				exec(t, d, "INSERT INTO items_list (name) VALUES ('written')")
				if err := d.BackupIfDue(); err != nil {
					t.Fatal(err)
				}
				d.Close()
				rows := func(tx *sql.Tx) error {
					var n int
					err := tx.QueryRow("SELECT count(*) FROM items_list WHERE name = 'written'").Scan(&n)
					if err == nil && n != 1 {
						err = fmt.Errorf("%d rows", n)
					}
					return err
				}
				if b, err := store.Snapshot(ctx, e.lay.DB(), rows); err != nil || !bytes.Equal(b, file(t, at)) {
					t.Errorf("a snapshot: %d bytes, %v", len(b), err)
				}
				if c := store.NewestCopy(e.lay); c == "" {
					t.Error("the daily copy is not found")
				} else if _, err := store.Snapshot(ctx, c, rows); err != nil {
					t.Errorf("the daily copy: %v", err)
				}
				if ro, err := store.OpenReadOnly(e.lay.DB(), 1); err != nil {
					t.Errorf("only for reading: %v", err)
				} else {
					ro.Close()
				}
				from, err := store.Convert(ctx, e.lay.DB(), store.Conversion{Reader: 2, Version: "0.5.0", Modules: []store.Module{itemsForm2}, Step: upper})
				if err != nil || from != 1 {
					t.Errorf("converted from %d: %v", from, err)
				}
				if name, err := store.CopyNow(e.lay.DB(), e.lay.DBBackups(), e.clk, 2); err != nil || name == "" {
					t.Errorf("a copy at once: %v", err)
				}
				left, err := os.ReadDir(filepath.Dir(dir))
				if err != nil || len(left) != 1 {
					t.Errorf("beside the folder: %v, %v", left, err)
				}
			})
		}
	}
}
