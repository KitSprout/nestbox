package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/changes"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/coretest/formone"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// What another version stored is found under testdata/releases:
//
//	keeps.txt         the stored forms that a conversion leaves as they are
//	<version>/data/   the data location that version itself left, whole
//
// keeps.txt has a line for each table, "table: column, column", and for each
// file or folder by its path in the data location, where "*" stands for one
// name and "/**" at the end for all below.
const releasesDir = "testdata/releases"

var switchTime = time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)

const (
	hostForm1    = "schema = 1\n# my host\nhost_name = \"studio\"   # as on the door\n\n[usage]\ninterval = \"20m\"\n"
	foldersForm1 = "schema = 1\n\n[[folder]]\nshort = \"notes\"\npath = \"/work/notes\"\nstart_mode = \"plan\" # mine\n"
	foldersEdit  = foldersForm1 + "capacity = 3\n"
	editID       = "chg-20270301-090000-0001"
)

// form1Location makes a small data location as a release of form 1 leaves it:
// a row in every table, settings with comments, a hand edit that waits, an
// extension, and a file at each place that holds something.
func form1Location(t *testing.T) layout.Layout {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	form1Database(t, lay)
	for p, text := range map[string]string{
		"config/host.toml":                               hostForm1,
		"config/folders.toml":                            foldersEdit,
		"config/rules.toml":                              "schema = 1\n",
		"config/rejected/20270101T000000Z-x-host.toml":   "schema = 1\nhost_name = \"x\"\n",
		"config/removed/old.toml":                        "short = \"old\"\n",
		"state/confirmed/host.toml":                      hostForm1,
		"state/confirmed/folders.toml":                   foldersForm1,
		"state/confirmed/rules.toml":                     "schema = 1\n",
		"state/backups/daily-20270301-000000.db":         "a daily copy",
		"state/claude-links/2.1.340":                     "claude",
		"state/s6-keeper.env":                            "A=1\n",
		"state/switch.json.unreadable":                   "{",
		"secrets/extensions/notes/.credential":           "made up",
		"extensions/notes/record.json":                   `{"v":1,"source":{"kind":"git","address":"https://example.com/notes"},"version":"1.2.0"}`,
		"extensions/notes/failure.json":                  "{}",
		"extensions/notes/report.json":                   "{}",
		"extensions/notes/lock":                          "",
		"extensions/notes/versions/1.2.0/extension.json": "{}",
		"extensions/notes/data/notes.txt":                "mine",
		"extensions/.lock":                               "",
		"extensions/.shared/cache/wheel":                 "a tool", "extensions/.shared/data/tool": "a tool",
		"extensions/notes/data.prev/notes.txt":        "mine, before",
		"state/backups/conversion-20270101-000000.db": "a copy before the tables grew",
		"state/nestbox.db.corrupt-20270101-000000":    "damaged once",
		"secrets/blocked/blk-1.json":                  "made up",
		"run/keeper.lock":                             "", "run/renew.lock": "", "run/status.json": "{}", "run/tmp/x": "x", "run/usage/x": "x",
		"run/nests/notes/settings.next.json": "{}", "run/nests/notes/settings.prev.json": "{}",
		"logs/keeper.jsonl": "{}\n", "logs/install.jsonl": "{}\n", "logs/hooks/hooks-20270301.jsonl": "{}\n",
		"logs/hooks/tools-20270301.jsonl": "{}\n", "logs/nests/notes/debug.log": "x", "logs/nests/notes/service.log": "x",
		"logs/nests/notes/bridge-transcript-1.jsonl": "{}\n",
		"run/keeper-state.json":                      `{"schema":1}`,
		"run/logdebug.json":                          "{}",
		"run/spool/sig-1.json":                       `{"v":1,"event":"Stop"}`,
		"run/nests/notes/settings.json":              "{}",
		"versions/nestbox/0.4.1/nestbox":             "program",
		"versions/claude/2.1.340/claude":             "program",
		"logs/warden.jsonl":                          "{}\n",
	} {
		putFile(t, filepath.Join(lay.Data, filepath.FromSlash(p)), text)
	}
	if err := os.Chmod(lay.HostSettings(), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(lay.Data, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(lay.NestboxExe("0.4.1"), lay.Bin()); err != nil {
		t.Fatal(err)
	}
	return lay
}

// aheadLocation is form1Location with a module whose tables are further than
// this program lists, as a later release of the same form leaves them.
func aheadLocation(t *testing.T) layout.Layout {
	t.Helper()
	lay := form1Location(t)
	execRaw(t, lay, `UPDATE schema SET version = 99 WHERE module = 'backup'`)
	return lay
}

// form1DB is the database of form1Location, made once.
var form1DB struct {
	sync.Once
	bytes []byte
}

func form1Database(t *testing.T, lay layout.Layout) {
	t.Helper()
	form1DB.Do(func() { form1DB.bytes = makeForm1DB(t) })
	putFile(t, lay.DB(), string(form1DB.bytes))
}

func makeForm1DB(t *testing.T) []byte {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	db := formone.Open(t, lay, clocktest.New(switchTime), programDecls())
	edit := directEdit(t, foldersEdit)
	err := db.Tx(context.Background(), func(tx *store.Tx) error {
		if _, err := tx.Exec(`PRAGMA defer_foreign_keys = 1`); err != nil { // the tables come in no order
			return err
		}
		for table, cols := range columnsOf(t, tx.Tx) {
			if table == "schema" {
				continue
			}
			vals := make([]string, len(cols))
			for i, c := range cols {
				vals[i] = "'one'"
				if c.number {
					vals[i] = "1"
				}
			}
			if _, err := tx.Exec(fmt.Sprintf(`INSERT INTO %s VALUES (%s)`, table, strings.Join(vals, ", "))); err != nil {
				return fmt.Errorf("%s: %w", table, err)
			}
		}
		for _, q := range []struct {
			q    string
			args []any
		}{
			{`UPDATE claudever_state SET active = '2.1.340'`, nil},
			{`UPDATE changes_snapshots SET file = 'host.toml', content = ?`, []any{hostForm1}},
			{`INSERT INTO changes_snapshots VALUES ('host.toml', '2027-01-01T00:00:00Z', '', 'update = [')`, nil},
			{`INSERT INTO changes (id, kind, target, lock, content, description, description_hash, source, asked_by, needs_confirm, state, created_at)
				VALUES (?, ?, 'x', 'x', ?, 'x', 'x', 'x', 'x', 1, 'pending', 5)`, []any{editID, changes.KindDirectEdit, edit}},
			{`INSERT INTO changes (id, kind, target, lock, content, description, description_hash, source, asked_by, needs_confirm, state, created_at)
				VALUES ('revert', ?, 'x', 'x', '{"file":"host.toml","content":"","hash":"","revert":{"keys":[],"list":{}}}', 'x', 'x', 'x', 'x', 1, 'applied', 5)`,
				[]any{changes.KindDirectEdit}},
		} {
			if _, err := tx.Exec(q.q, q.args...); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// directEdit is the stored content of a hand edit of folders.toml that made it
// text.
func directEdit(t *testing.T, text string) string {
	t.Helper()
	b, err := json.Marshal(struct {
		File    string `json:"file"`
		Content string `json:"content"`
		Hash    string `json:"hash"`
	}{"folders.toml", text, hashText(text)})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func putFile(t *testing.T, p, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

type column struct {
	name   string
	number bool
}

type querier interface {
	Query(string, ...any) (*sql.Rows, error)
}

// columnsOf are the columns of every table.
func columnsOf(t *testing.T, q querier) map[string][]column {
	t.Helper()
	rows, err := q.Query(`SELECT m.name, c.name, c.type FROM sqlite_master m, pragma_table_info(m.name) c
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' ORDER BY m.name, c.cid`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string][]column{}
	for rows.Next() {
		var table, name, typ string
		if err := rows.Scan(&table, &name, &typ); err != nil {
			t.Fatal(err)
		}
		out[table] = append(out[table], column{name, typ == "INTEGER" || typ == "REAL"})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// execRaw changes the database of lay as nothing of nestbox does, and closes it.
func execRaw(t *testing.T, lay layout.Layout, statements ...string) {
	t.Helper()
	db, err := sql.Open("sqlite", rawAddress(lay.DB()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range statements {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
}

// rawAddress is SQLite's address of the file at path. A test's folder has the
// test's name in it, which can have what means something there.
func rawAddress(path string) string {
	return "file:" + strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23").Replace(path)
}

func openRaw(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", rawAddress(path))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// filesOf are the files of a data location by their paths, links as what they
// name, those SQLite keeps beside the database included, without what belongs to
// a switch itself.
func filesOf(t *testing.T, lay layout.Layout) map[string]string {
	t.Helper()
	out := map[string]string{}
	run := filepath.Join(lay.Data, "run") + string(filepath.Separator)
	err := filepath.WalkDir(lay.Data, func(at string, e fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(at, run) {
			return nil // a warden that runs took it away meanwhile
		}
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(lay.Data, at)
		rel = filepath.ToSlash(rel)
		if e.IsDir() {
			if strings.HasPrefix(rel, "state/backups/set-") {
				return fs.SkipDir
			}
			return nil
		}
		if slices.Contains([]string{"state/switch.json", "state/switch.lock"}, rel) {
			return nil
		}
		if e.Type()&fs.ModeSymlink != 0 {
			out[rel], err = os.Readlink(at)
			return err
		}
		b, err := os.ReadFile(at)
		if errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(at, run) {
			return nil
		}
		out[rel] = string(b)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// keeps is what keeps.txt lists.
type keeps struct {
	columns map[string]bool // "table.column"
	files   []string
}

func readKeeps(t *testing.T) keeps {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(releasesDir, "keeps.txt"))
	if err != nil {
		t.Fatal(err)
	}
	k := keeps{columns: map[string]bool{}}
	for _, l := range strings.Split(string(b), "\n") {
		table, cols, isTable := strings.Cut(l, ": ")
		switch {
		case l == "" || strings.HasPrefix(l, "#"):
		case isTable:
			for _, c := range strings.Split(cols, ", ") {
				k.columns[table+"."+c] = true
			}
		default:
			k.files = append(k.files, l)
		}
	}
	return k
}

func fileNamed(patterns []string, p string) bool {
	return slices.ContainsFunc(patterns, func(pat string) bool {
		if dir, all := strings.CutSuffix(pat, "/**"); all {
			parts := strings.Split(p, "/")
			n := strings.Count(dir, "/") + 1
			ok, _ := path.Match(dir, strings.Join(parts[:min(n, len(parts))], "/"))
			return ok && len(parts) > n
		}
		ok, _ := path.Match(pat, p)
		return ok
	})
}

// converted are the names of what the converters take, with the numbers of the
// forms themselves, which every conversion of the database raises.
func converted(decls []*decl.Decl) map[string]bool {
	out := map[string]bool{"schema": true, databasePath: true}
	for _, d := range decls {
		for _, c := range d.Converters() {
			for _, n := range c.Converts {
				out[n] = true
			}
		}
	}
	return out
}

// unnamed are the tables, columns and files of a data location that neither a
// converter nor keeps.txt names.
func unnamed(t *testing.T, lay layout.Layout, decls []*decl.Decl, k keeps) []string {
	t.Helper()
	conv, files := converted(decls), filesOf(t, lay)
	var out []string
	for table, cols := range columnsOf(t, openRaw(t, lay.DB())) {
		for _, c := range cols {
			if name := table + "." + c.name; !conv[table] && !conv[name] && !k.columns[name] {
				out = append(out, name)
			}
		}
	}
	patterns := append(slices.Collect(maps.Keys(conv)), k.files...)
	for p := range files {
		if !fileNamed(patterns, p) {
			out = append(out, p)
		}
	}
	slices.Sort(out)
	return out
}

// keptRows are the rows of every table, of the columns that a conversion
// leaves as they are. had takes the columns looked at when it is empty, and
// else says them: a column that the conversion adds is none that it keeps.
func keptRows(t *testing.T, lay layout.Layout, decls []*decl.Decl, k keeps, had map[string]bool) map[string][]string {
	t.Helper()
	conv, first := converted(decls), len(had) == 0
	db := openRaw(t, lay.DB())
	out := map[string][]string{}
	for table, cols := range columnsOf(t, db) {
		var names []string
		for _, c := range cols {
			if name := table + "." + c.name; !conv[table] && !conv[name] && k.columns[name] && (first || had[name]) {
				had[name] = true
				names = append(names, "quote("+c.name+")")
			}
		}
		if len(names) > 0 {
			out[table] = queryAll(t, db, fmt.Sprintf(`SELECT %s FROM %s`, strings.Join(names, " || ',' || "), table))
			slices.Sort(out[table])
		}
	}
	return out
}

func queryAll(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

// beginSwitch writes the journal of a switch of lay at its first stage.
func beginSwitch(t *testing.T, lay layout.Layout) *switchlog.Journal {
	t.Helper()
	j := &switchlog.Journal{ID: switchlog.NewID(switchTime, "0.5.0"), Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion,
		From: "0.4.1", To: "0.5.0", OnFailure: switchlog.OnFailureReturn, Set: switchlog.NewSet(switchTime, "0.4.1"), Schema: switchlog.JournalSchema}
	atStage(t, lay, j, switchlog.StageBackup)
	return j
}

func atStage(t *testing.T, lay layout.Layout, j *switchlog.Journal, stage string) {
	t.Helper()
	j.Begin(stage, switchTime)
	b, err := json.Marshal(j)
	if err != nil {
		t.Fatal(err)
	}
	putFile(t, lay.SwitchJournal(), string(b))
}

func newSwitching(lay layout.Layout) *switching {
	return &switching{lay: lay, clk: clocktest.New(switchTime), version: "0.5.0", decls: programDecls(), errOut: &bytes.Buffer{},
		driverGone: func() bool { return false }, write: writeFast}
}

// writeFast is fsx.WriteFile without its wait for the disk.
func writeFast(path string, data []byte, mode fs.FileMode) error {
	if err := os.WriteFile(path, data, mode); err != nil {
		return err
	}
	return os.Chmod(path, mode)
}

// save and convertData run the two steps as the driver does.
func save(t *testing.T, s *switching) *switchlog.Journal {
	t.Helper()
	j := beginSwitch(t, s.lay)
	if err := s.run(context.Background(), switchlog.StageBackup, s.lay.SwitchJournal()); err != nil {
		t.Fatalf("backup: %v", err)
	}
	return j
}

func convertData(t *testing.T, s *switching) *switchlog.Journal {
	t.Helper()
	j := save(t, s)
	atStage(t, s.lay, j, switchlog.StageConvert)
	if err := s.run(context.Background(), switchlog.StageConvert, s.lay.SwitchJournal()); err != nil {
		t.Fatalf("convert: %v", err)
	}
	return j
}

// staleKeeps are the lines of keeps.txt that name nothing that any of the
// locations holds, and the names that a converter has taken since.
func staleKeeps(t *testing.T, k keeps, decls []*decl.Decl, locations ...layout.Layout) []string {
	t.Helper()
	conv := converted(decls)
	columns, files := map[string]bool{}, map[string]bool{}
	for _, lay := range locations {
		for p := range filesOf(t, lay) {
			files[p] = true
		}
		for table, cols := range columnsOf(t, openRaw(t, lay.DB())) {
			for _, c := range cols {
				columns[table+"."+c.name] = true
			}
		}
	}
	var out []string
	for name := range k.columns {
		table, _, _ := strings.Cut(name, ".")
		if !columns[name] || conv[name] || conv[table] {
			out = append(out, name)
		}
	}
	for _, pattern := range k.files {
		used := false
		for p := range files {
			used = used || fileNamed([]string{pattern}, p)
		}
		if !used || conv[pattern] {
			out = append(out, pattern)
		}
	}
	slices.Sort(out)
	return out
}

func TestEveryLineOfTheKeptFormsStillHolds(t *testing.T) {
	t.Parallel()
	k, lay := readKeeps(t), aheadLocation(t)
	if got := staleKeeps(t, k, programDecls(), lay, releaseLocation(t, "0.4.1")); len(got) > 0 {
		t.Errorf("stale lines of keeps.txt:\n%s", strings.Join(got, "\n"))
	}
	k.columns["events.gone"] = true
	k.files = append(k.files, "run/gone.json")
	d := decl.New("later")
	d.Converter(decl.Converter{Converts: []string{"sessions_seq", "changes.state", "extensions/*/lock"}})
	got := staleKeeps(t, k, append(programDecls(), d), lay)
	for _, want := range []string{"events.gone", "run/gone.json", "sessions_seq.next", "changes.state", "extensions/*/lock"} {
		if !slices.Contains(got, want) {
			t.Errorf("%s is not found stale: %q", want, got)
		}
	}
	if slices.Contains(got, "changes.id") {
		t.Error("a column beside a converted one is found stale")
	}
}

// The data of each release: everything in it is named, what is kept comes out
// of the conversion as it went in, and a program of this version starts on it.
func TestEveryFormAReleaseStoredIsConvertedOrKept(t *testing.T) {
	locations := map[string]func(*testing.T) layout.Layout{"made here": form1Location, "made here, a module ahead": aheadLocation}
	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() {
			locations[e.Name()] = func(t *testing.T) layout.Layout {
				lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
				if err := os.CopyFS(lay.Data, os.DirFS(filepath.Join(releasesDir, e.Name(), "data"))); err != nil {
					t.Fatal(err)
				}
				return lay
			}
		}
	}
	k, decls := readKeeps(t), programDecls()
	for name, location := range locations {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := location(t)
			if out := unnamed(t, lay, decls, k); len(out) > 0 {
				t.Fatalf("no converter and no line of keeps.txt names:\n%s", strings.Join(out, "\n"))
			}
			had := map[string]bool{}
			files, rows := filesOf(t, lay), keptRows(t, lay, decls, k, had)
			convertData(t, newSwitching(lay))

			if got := keptRows(t, lay, decls, k, had); !maps.EqualFunc(rows, got, slices.Equal[[]string]) {
				for table := range rows {
					if !slices.Equal(rows[table], got[table]) {
						t.Errorf("%s:\n%q\nbecame\n%q", table, rows[table], got[table])
					}
				}
			}
			after := filesOf(t, lay)
			for p, was := range files {
				if now, ok := after[p]; fileNamed(k.files, p) && (!ok || now != was) {
					t.Errorf("%s was not kept", p)
				}
			}
			for _, f := range hostForms(lay) {
				if f.Problem != "" || f.Present && f.Form != f.Writes {
					t.Errorf("after the conversion: %+v", f)
				}
			}
			db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime)})
			if err != nil {
				t.Fatalf("a start: %v", err)
			}
			defer db.Close()
			if db.Recovery().Kind != store.NotRecovered {
				t.Errorf("a start: %+v", db.Recovery())
			}
			reg, err := programRegistry()
			if err != nil {
				t.Fatal(err)
			}
			if set, rep, err := loadConfirmed(reg, lay); set == nil || err != nil {
				t.Errorf("the settings in force: %v %v", rep.Problems, err)
			}
		})
	}
}

// moreOfARelease are rows that the data of the release does not hold, each looked at by
// one test: they are converted together, once.
var moreOfARelease = struct {
	sync.Once
	by   string // the test that converted them
	rows []string
	data saved
}{rows: []string{
	// services waited for and held
	`INSERT INTO holds VALUES ('entry', 'login', 'login_invalid', 7)`,
	`INSERT INTO waits VALUES ('web', 'apply', 'claudever', 'switch', 'version_switch', '', 1), ('entry', 'restart', 'selfupdate', '', 'nestbox_update', '', 2),
		('entry', 'restart', 'login', '', 'renewal', '', 1798387226335), ('web', 'restart', 'online', '', 'requested', '{"by":"terminal"}', 3)`,
	// a session with a state that does not read
	`UPDATE sessions SET track = 'not JSON' WHERE address = 'studio/lab/1'`,
	// an event that was acknowledged
	`UPDATE events SET state = 'acknowledged', marked_by = 'terminal' WHERE id = 5`,
}}

func convertedWithMore(t *testing.T) layout.Layout {
	t.Helper()
	m := &moreOfARelease
	m.Do(func() {
		m.by = t.Name() // first: the next line may end this test
		m.data = convertedWith(t, m.rows...)
	})
	if len(m.data.entries) == 0 {
		t.Fatalf("the data was not converted: %s did it for all, and says why", m.by)
	}
	return m.data.copy(t)
}

// The holds, the waiting actions and the recorded settings files name their
// services by kind and name. A restart that waited for a new version is dropped and
// recorded; whatever else waited stays, in its order.
func TestTheConversionNamesServicesByKindAndDropsTheVersionsRestarts(t *testing.T) {
	t.Parallel()
	before := queryAll(t, openRaw(t, releaseLocation(t, "0.4.1").DB()), `SELECT folder || ' ' || hex(content) FROM launch_files ORDER BY folder`)
	lay := convertedWithMore(t)
	db := openRaw(t, lay.DB())
	for q, want := range map[string][]string{
		`SELECT service_kind || ' ' || service_name || ' ' || module || ' ' || reason || ' ' || since FROM holds ORDER BY rowid`: {
			"folder infra versions claude_unavailable 1798387228567", "entry entry login login_invalid 7"},
		`SELECT service_kind || ' ' || service_name || ' ' || kind || ' ' || module || ' ' || data FROM waits ORDER BY since, rowid`: {
			`folder web restart online {"by":"terminal"}`, `folder web apply changes {"change":"chg-NFKE","previous":{"folder.service.extra_flags":"[]"}}`,
			"entry entry restart login "},
		`SELECT module || ' ' || on_purpose FROM waits ORDER BY since, rowid`:                {"online 1", "changes 1", "login 0"},
		`SELECT service_kind FROM launch_files WHERE service_name = 'entry'`:                 {"entry"},
		`SELECT DISTINCT service_kind FROM launch_files WHERE service_name != 'entry'`:       {"folder"},
		`SELECT service_name || ' ' || hex(content) FROM launch_files ORDER BY service_name`: before,
	} {
		if got := queryAll(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s\n got  %q\n want %q", q, got, want)
		}
	}
	record := filesOf(t, lay)["logs/switch.jsonl"]
	if n := strings.Count(record, "A waiting move to another version is dropped"); n != 2 {
		t.Errorf("%d dropped restarts are recorded:\n%s", n, record)
	}
}

// A module that is ahead stays where it is, one that is behind is brought up in
// the conversion; both get the number of the new form.
func TestTheConversionBringsEachModulesTablesUpAndLeavesOneAhead(t *testing.T) {
	t.Parallel()
	lay := aheadLocation(t)
	const q = `SELECT module || ' ' || version || ' ' || min_reader FROM schema WHERE module IN ('backup', 'inbox') ORDER BY module`
	if got := queryAll(t, openRaw(t, lay.DB()), q); !slices.Equal(got, []string{"backup 99 1", "inbox 2 1"}) {
		t.Fatalf("before: %q", got)
	}
	convertData(t, newSwitching(lay))
	if got := queryAll(t, openRaw(t, lay.DB()), q); !slices.Equal(got, []string{"backup 99 2", "inbox 4 2"}) {
		t.Errorf("after: %q", got)
	}
}

// A warden that starts on data of form 1 adds nothing to it, whatever its
// modules list.
func TestAStartAddsNothingToDataOfAnEarlierForm(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	before := filesOf(t, lay)
	w, err := core.New(core.Options{Layout: lay, Version: "0.5.0", Reader: readerVersion, Host: "studio", Clock: clocktest.New(switchTime)},
		offlineModules()...)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	quiet(t, w)
	w.Close()
	after := filesOf(t, lay)
	for p := range before {
		if now, there := after[p]; !there || now != before[p] {
			t.Errorf("the start changed %s, or it is gone", p)
		}
	}
	for p := range after {
		if _, was := before[p]; !was {
			t.Errorf("the start made %s", p)
		}
	}
}

// The version before had a notice open that this one waits, and an update to it
// asked for that a stop cut short, beside one of the version before itself. The
// first start here closes the notice, and nothing is asked for any more.
func TestTheFirstStartAfterAReleaseEndsWhatWaitedForThisVersion(t *testing.T) {
	t.Parallel()
	const waits = `SELECT state FROM events WHERE code = 'nestbox_update_waiting'`
	const stands = `SELECT waits || '|' || last_outcome || '|' || last_reason || '|' || in_use FROM versions_checks WHERE kind = 'nestbox'`
	const asked = `SELECT version FROM versions_items WHERE asked != '' OR state = 'available'`
	if got := queryAll(t, openRaw(t, releaseLocation(t, "0.4.1").DB()), waits); !slices.Equal(got, []string{"open"}) {
		t.Fatalf("the notice before: %q", got)
	}
	lay, j := convertedRelease(t)
	j.Begin(switchlog.StageDone, switchTime)
	j.End(switchlog.OutcomeDone, "", "", switchTime)
	if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	w, err := core.New(core.Options{Layout: lay, Version: "0.5.0", Reader: readerVersion, Host: "studio", Clock: clocktest.New(switchTime)},
		offlineModules()...)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	w.RunPending()
	quiet(t, w)
	w.Close()
	db := openRaw(t, lay.DB())
	if got := queryAll(t, db, waits); !slices.Equal(got, []string{"closed"}) {
		t.Errorf("the notice after the first start: %q", got)
	}
	if got := queryAll(t, db, stands); !slices.Equal(got, []string{"|up_to_date||0.5.0"}) {
		t.Errorf("how the updates stand after the first start: %q", got)
	}
	if got := queryAll(t, db, asked); len(got) != 0 {
		t.Errorf("asked for or waiting after the first start: %q", got)
	}
}

// The words of the sessions are those of this version after the conversion, in every place
// that holds one, so none stays busy, or by hand, by a word that nobody reads. What a row
// holds that is no JSON stays as it is, and the conversion goes on.
func TestTheConversionLeavesNoFormerWordOfASession(t *testing.T) {
	t.Parallel()
	lay := convertedWithMore(t)
	db := openRaw(t, lay.DB())
	for q, want := range map[string][]string{
		`SELECT DISTINCT kind FROM sessions ORDER BY 1`:             {"by_hand", "service"},
		`SELECT DISTINCT activity FROM sessions ORDER BY 1`:         {"idle", "working"},
		`SELECT DISTINCT activity FROM sessions_history ORDER BY 1`: {"idle", "working"},
		`SELECT count(*) FROM sessions WHERE CASE WHEN json_valid(track) THEN json_extract(track, '$.Activity') ELSE activity END != activity`: {"0"},
		`SELECT track FROM sessions WHERE address = 'studio/lab/1'`:                                                                            {"not JSON"},
	} {
		if got := queryAll(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s\n got  %q\n want %q", q, got, want)
		}
	}
}

// After the conversion an event is the one that was there: a matter that goes on
// opens no second one, whether it is open or acknowledged, one that ended opens a
// new one, and the copy of an event inside a message has the word of now too.
func TestAnEventOfAReleaseIsNeitherOpenedAgainNorForgotten(t *testing.T) {
	t.Parallel()
	lay := convertedWithMore(t)
	db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var codes []decl.Code
	byName := map[string]*events.Code{}
	for _, d := range programDecls() {
		for _, c := range d.Codes() {
			codes = append(codes, c)
			if x, ok := c.(*events.Code); ok {
				byName[c.Name()] = x
			}
		}
	}
	s, err := events.New(db, events.Options{Host: "studio", Codes: codes, Clock: clocktest.New(switchTime)})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	all, err := s.List(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	states := map[int64]events.State{}
	for _, e := range all {
		states[e.ID] = e.State
	}
	want := map[int64]events.State{1: events.Closed, 2: events.Open, 3: events.Recorded, 4: events.Recorded, 5: events.Acknowledged, 6: events.Open,
		7: events.Open, 8: events.Acknowledged, 9: events.Recorded, 10: events.Open, 11: events.Recorded, 12: events.Open, 13: events.Open, 14: events.Open}
	if !maps.Equal(states, want) {
		t.Errorf("states %v, want %v", states, want)
	}
	for _, x := range []struct {
		code, folder, key string
		id                int64
	}{{"hook_broken", "web", "", 8}, {"disk_low", "", "", 12}, {"nestbox_damaged", "", "0.4.1", 15}} {
		id, err := s.Emit(ctx, byName[x.code], events.Occurrence{Folder: x.folder, Key: x.key, What: "again"})
		if err != nil || id != x.id {
			t.Errorf("%s again: event %d (%v), want %d", x.code, id, err, x.id)
		}
	}
	const q = `SELECT opening_handed_out || end_handed_out FROM events WHERE id IN (5, 8) ORDER BY id`
	if got := queryAll(t, openRaw(t, lay.DB()), q); !slices.Equal(got, []string{"11", "10"}) {
		t.Errorf("handed out: an acknowledged event whose cause cleared, one whose cause lasts: %q", got)
	}
	if got := queryAll(t, openRaw(t, lay.DB()), `SELECT event FROM inbox_messages WHERE event != ''`); len(got) != 1 || !strings.Contains(got[0], `"state":"closed"`) {
		t.Errorf("the event inside a message: %q", got)
	}
}

func TestAStoredFormThatNothingNamesIsFound(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	execRaw(t, lay, `CREATE TABLE surprise (x)`, `ALTER TABLE online_states ADD COLUMN more TEXT`)
	putFile(t, filepath.Join(lay.Data, "extensions", "notes", "new.json"), "{}")
	putFile(t, filepath.Join(lay.Data, "state", "new.json"), "{}")
	want := []string{"extensions/notes/new.json", "online_states.more", "state/new.json", "surprise.x"}
	if got := unnamed(t, lay, programDecls(), readKeeps(t)); !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}

// hashText is a text's hash as a direct edit holds it.
func hashText(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:8])
}
