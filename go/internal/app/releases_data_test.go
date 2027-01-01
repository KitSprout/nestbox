package app

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"nestbox/internal/core/confirm"
	"nestbox/internal/layout"
	"nestbox/internal/switchlog"
)

// The data location that a release left (testdata/releases/<version>/data) is
// saved, converted and put back. Beside it stands what was written down of the
// conversion, expect.json:
//
//	tables  for each table the number of rows before and after, and one row
//	        chosen by a condition: its columns before as quote() shows them, and
//	        the columns that hold something else after, with what they hold;
//	        where a column went, the condition and the columns of after;
//	        also has more such rows; a table can be added or removed as a whole
//	changes for each recorded change its kind, what it writes, its folder and
//	        its content after, with its details where they change; the content of a
//	        hand edit is its text in the new form
//	files   for each settings file the values after the conversion, key by key
//	new     the files that the conversion adds
//	dropped the files whose content is in the database after it; no other goes
//	copies  files that it adds with the content that a file had before
//
// A form that a converter changes is changed in its table's entry alone: its
// "becomes" says what the converter makes of it. A table that no converter
// takes becomes what it was. Nothing is made from what the conversion gave.
type expectation struct {
	Note   string                 `json:"note"`
	Tables map[string]tableExpect `json:"tables"`
	// Changes are written by hand, from what the specification says of each kind.
	Changes map[string]changeExpect `json:"changes,omitempty"`
	Files   map[string]fileExpect   `json:"files"`
	New     []string                `json:"new,omitempty"`
	Dropped []string                `json:"dropped,omitempty"`
	Copies  map[string]string       `json:"copies,omitempty"` // a pattern for the new file: the file whose content it has
}

type tableExpect struct {
	Added   bool `json:"added,omitempty"`   // the conversion makes the table: there is none before
	Removed bool `json:"removed,omitempty"` // the conversion takes it away: there is none after
	Before  int  `json:"before"`
	After   int  `json:"after"`
	rowExpect
	Also []rowExpect `json:"also,omitempty"`
}

type rowExpect struct {
	Where   string            `json:"where,omitempty"` // the chosen row; none for a table with no rows
	Row     map[string]string `json:"row,omitempty"`
	Becomes map[string]string `json:"becomes,omitempty"`
	// WhereAfter chooses the row after the conversion, where what Where goes by
	// went or changed; Gone are the columns that went.
	WhereAfter string   `json:"where_after,omitempty"`
	Gone       []string `json:"gone,omitempty"`
}

type changeExpect struct {
	Kind    string `json:"kind"`
	Folder  string `json:"folder"`
	Targets any    `json:"targets"`
	Content any    `json:"content,omitempty"`
	Details any    `json:"details,omitempty"`
	What    string `json:"what"`
	// Shown says that it waits for the yes to the text that a session was given
	// (description), which stays its one text; else that of a terminal (statement) does.
	Shown bool `json:"shown,omitempty"`
}

type fileExpect struct {
	Values map[string]any `json:"values"`
}

func readExpectation(t *testing.T, version string) expectation {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(releasesDir, version, "expect.json"))
	if err != nil {
		t.Fatal(err)
	}
	var want expectation
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatalf("%s: %v", version, err)
	}
	return want
}

// releaseLocation is a copy of what a release left, in a folder of the test.
func releaseLocation(t *testing.T, version string) layout.Layout {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	if err := os.CopyFS(lay.Data, os.DirFS(filepath.Join(releasesDir, version, "data"))); err != nil {
		t.Fatal(err)
	}
	// A folder of git has no mode of its own, a file only whether it runs: the
	// modes that a release gives its data are put back.
	err := filepath.WalkDir(lay.Data, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		mode := fs.FileMode(0o600)
		if e.IsDir() {
			mode = 0o700
		}
		return os.Chmod(p, mode)
	})
	if err != nil {
		t.Fatal(err)
	}
	return lay
}

// modesOf are the modes of the files and folders of a data location.
func modesOf(t *testing.T, lay layout.Layout) map[string]fs.FileMode {
	t.Helper()
	out := map[string]fs.FileMode{}
	err := filepath.WalkDir(lay.Data, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		rel, _ := filepath.Rel(lay.Data, p)
		out[filepath.ToSlash(rel)] = info.Mode()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The data of each release is saved and converted, what the conversion made of
// it is what was written down, and putting the copy back gives the data of
// before, byte for byte.
func TestTheDataOfEachReleaseIsConvertedAsWrittenAndPutBack(t *testing.T) {
	entries, err := os.ReadDir(releasesDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if _, err := os.Stat(filepath.Join(releasesDir, e.Name(), "expect.json")); !e.IsDir() || err != nil {
			continue
		}
		version := e.Name()
		t.Run(version, func(t *testing.T) {
			t.Parallel()
			want := readExpectation(t, version)
			lay := releaseLocation(t, version)
			files, modes := filesOf(t, lay), modesOf(t, lay)
			db := openRaw(t, lay.DB())
			checkTables(t, db, want, false, "before")
			before := storedChanges(t, db, false)

			j := convertData(t, newSwitching(lay))

			checkTables(t, db, want, true, "after")
			checkFiles(t, lay, want)
			checkChanges(t, want.Changes, before, storedChanges(t, db, true))
			after := filesOf(t, lay)
			checkTexts(t, want, files, after)
			for _, p := range want.New {
				if _, ok := after[p]; !ok {
					t.Errorf("the conversion made no %s", p)
				}
			}
			var gone []string
			for _, p := range slices.Sorted(maps.Keys(files)) {
				if _, ok := after[p]; !ok {
					gone = append(gone, p)
				}
			}
			if !slices.Equal(gone, want.Dropped) {
				t.Errorf("gone after the conversion: %q, want %q", gone, want.Dropped)
			}
			for pattern, old := range want.Copies {
				var found []string
				for p, text := range after {
					if _, was := files[p]; !was && fileNamed([]string{pattern}, p) {
						found = append(found, p)
						if text != files[old] {
							t.Errorf("%s does not hold what %s held", p, old)
						}
					}
				}
				if len(found) != 1 {
					t.Errorf("%d new files are named %s: %q", len(found), pattern, found)
				}
			}

			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			back := filesOf(t, lay)
			for p := range back {
				if _, was := files[p]; !was && (p == "logs/switch.jsonl" || strings.HasPrefix(p, "state/backups/daily-") || strings.HasPrefix(p, "state/backups/conversion-")) {
					delete(back, p)
				}
			}
			for p, was := range files {
				if now, ok := back[p]; !ok || now != was {
					t.Errorf("put back: %s is not as it was", p)
				}
			}
			for p := range back {
				if _, was := files[p]; !was {
					t.Errorf("put back: %s is left behind", p)
				}
			}
			for p, mode := range modesOf(t, lay) {
				if was, ok := modes[p]; ok && was != mode {
					t.Errorf("put back: the mode of %s is %v, was %v", p, mode, was)
				}
			}
		})
	}
}

// checkTables holds each table to its counts and its chosen rows. Before the
// conversion a row is what the data holds; after, what was written down
// of it.
func checkTables(t *testing.T, db *sql.DB, want expectation, after bool, when string) {
	t.Helper()
	for _, table := range slices.Sorted(maps.Keys(want.Tables)) {
		x := want.Tables[table]
		if x.Added && !after || x.Removed && after {
			if n := queryAll(t, db, fmt.Sprintf(`SELECT count(*) FROM sqlite_master WHERE name = '%s'`, table)); n[0] != "0" {
				t.Errorf("%s is there %s", table, when)
			}
			continue
		}
		wantCount := x.Before
		if after {
			wantCount = x.After
		}
		if n := queryAll(t, db, fmt.Sprintf(`SELECT count(*) FROM %s`, table)); n[0] != fmt.Sprint(wantCount) {
			t.Errorf("%s %s: %s rows, want %d", table, when, n[0], wantCount)
		}
		for _, row := range append([]rowExpect{x.rowExpect}, x.Also...) {
			if row.Where != "" {
				checkRow(t, db, table, row, after, when)
			}
		}
	}
}

func checkRow(t *testing.T, db *sql.DB, table string, x rowExpect, after bool, when string) {
	t.Helper()
	wantRow, where := x.Row, x.Where
	if after {
		wantRow = maps.Clone(x.Row)
		maps.Copy(wantRow, x.Becomes)
		for _, c := range x.Gone {
			delete(wantRow, c)
		}
		if x.WhereAfter != "" {
			where = x.WhereAfter
		}
	}
	cols := slices.Sorted(maps.Keys(wantRow))
	rows := rowsOf(t, db, fmt.Sprintf(`SELECT %s FROM %s WHERE %s`, quoteAll(cols), table, where), cols)
	if len(rows) != 1 {
		t.Errorf("%s %s: %d rows where %s, want 1", table, when, len(rows), where)
		return
	}
	for _, c := range cols {
		if rows[0][c] != wantRow[c] {
			t.Errorf("%s.%s %s, where %s:\n got  %s\n want %s", table, c, when, where, rows[0][c], wantRow[c])
		}
	}
}

func rowsOf(t *testing.T, db *sql.DB, q string, cols []string) []map[string]string {
	t.Helper()
	rs, err := db.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rs.Close()
	var out []map[string]string
	for rs.Next() {
		vals := make([]string, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		row := map[string]string{}
		for i, c := range cols {
			row[c] = vals[i]
		}
		out = append(out, row)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// storedChanges are the rows of the changes by their ids, with the texts that the
// table has before and after the conversion.
func storedChanges(t *testing.T, db *sql.DB, converted bool) map[string]map[string]string {
	t.Helper()
	cols := []string{"id", "kind", "lock", "content", "details", "old_value", "new_value", "statement", "state", "revert_of"}
	if converted {
		cols = append(cols, "folder", "what", "statement_hash")
	} else {
		cols = append(cols, "description")
	}
	out := map[string]map[string]string{}
	for _, row := range rowsOf(t, db, `SELECT `+strings.Join(cols, ", ")+` FROM changes`, cols) {
		out[row["id"]] = row
	}
	return out
}

// checkChanges holds every change to what was written down of it. The text it was
// shown with, its state and the change it undoes stay; so do its details where
// nothing is written down of them, but for the settings of another name in them.
func checkChanges(t *testing.T, want map[string]changeExpect, before, after map[string]map[string]string) {
	t.Helper()
	read := func(text string) any {
		var v any
		if err := json.Unmarshal([]byte(text), &v); err != nil {
			t.Fatalf("%q: %v", text, err)
		}
		return v
	}
	if len(want) != len(before) || len(after) != len(before) {
		t.Errorf("%d changes, before %d, written down %d", len(after), len(before), len(want))
	}
	for id, was := range before {
		x, now := want[id], after[id]
		if now == nil {
			t.Errorf("%s is gone", id)
			continue
		}
		if x.Content == nil { // a hand edit
			edit := read(was["content"]).(map[string]any)
			text := edit["content"].(string)
			if was["state"] == "pending" { // as the file that it is an edit of
				text = inFormTwo(t, id, text)
			} else {
				text = pastInFormTwo(text)
			}
			edit["content"], edit["hash"] = text, hashText(text)
			x.Content = edit
		}
		if x.Details == nil {
			x.Details = read(asNow(was["details"]))
		}
		if now["kind"] != x.Kind || now["folder"] != x.Folder {
			t.Errorf("%s is of kind %s for %q, want %s for %q", id, now["kind"], now["folder"], x.Kind, x.Folder)
		}
		for column, x := range map[string]any{"lock": x.Targets, "content": x.Content, "details": x.Details} {
			if got := read(now[column]); !reflect.DeepEqual(got, x) {
				t.Errorf("the %s of %s %s is\n%v\nwant\n%v", column, now["kind"], id, got, x)
			}
		}
		text := was["statement"]
		if x.Shown {
			text = strings.TrimSuffix(was["description"], "\n")
		}
		if now["what"] != x.What || now["statement"] != text || now["statement_hash"] != confirm.Hash(text) {
			t.Errorf("%s is %q with the text\n%s\nwant %q and\n%s", id, now["what"], now["statement"], x.What, text)
		}
		for _, column := range []string{"state", "revert_of"} {
			if now[column] != was[column] {
				t.Errorf("the %s of %s is %q, was %q", column, id, now[column], was[column])
			}
		}
		for _, column := range []string{"old_value", "new_value"} {
			if w := asNow(was[column]); now[column] != w {
				t.Errorf("the %s of %s is %q, want %q", column, id, now[column], w)
			}
		}
	}
}

// settingsNow writes the settings of the releases' data that this version names
// or writes in another way: in the contents of changes and in the files.
var settingsNow = strings.NewReplacer(`"entry.extra_flags"`, `"entry.service.extra_flags"`, "::entry.extra_flags", "::entry.service.extra_flags",
	`["claudever", "selfupdate"`, `["versions"`, `[\"claudever\", \"selfupdate\"`, `[\"versions\"`,
	`"+3:30`, `"03:30`, "[entry]\nextra_flags = ", "[entry]\nservice.extra_flags = ",
	"::defaults.subscribe", "::defaults.deliver", "::entry.subscribe", "::entry.deliver",
	// In a file: a session's own items stand in front of its folder's list.
	"subscribe = "+formerWeb, `deliver = [{ from = "docs", kind = "message", session = "web/1", way = "ask_first" }, { way = "ask_first" }]`,
	"subscribe = "+formerAPI, `deliver = [{ session = "api/1", way = "ask_first" }, { kind = "reply", way = "ask_first" }, { way = "ask_first" }]`,
	"[entry]\nsubscribe = ", "[entry]\ndeliver = ", "[defaults]\nsubscribe = ", "[defaults]\ndeliver = ", "\nsubscribe = [\"messages\", { at", "\ndeliver = [\"messages\", { at",
	"\nwaiting_notice_after = ", "\n# waiting_notice_after = ", "\nclaim_warn_after = ", "\n# claim_warn_after = ")

// listsNow are the delivery lists of the releases' data as the specification's table
// makes them of the subscriptions, with questions about waiting messages turned on.
var listsNow = strings.NewReplacer(
	`["direct", "messages", "events", { from = "docs", kind = "message", label = "build" }]`, `[{ from = "docs", kind = "message", label = "build", way = "ask_first" }, { way = "ask_first" }]`,
	`["messages", { at = "18:00", from = "notes" }, { when = "start" }, { do = "notice" }, { code = "disk_low", kind = "event", when = "start" }]`, `[{ from = "notes", way = "ask_first" }, { way = "ask_first" }]`,
	formerWeb, `[{ way = "ask_first" }]`, formerAPI, `[{ kind = "reply", way = "ask_first" }, { way = "ask_first" }]`)

const (
	formerWeb = `["direct", { do = "deliver", when = "turn" }]`
	formerAPI = `["messages", { kind = "reply" }, { do = "notice", from = "web", when = "start" }]`
	// noticeNow is what became of the items for events: every folder had one, api by its session's {when = "start"}.
	noticeNow = "\n[events.notice]\nway = \"next_turn\"\nrepeat = \"once\"\n" +
		`folders = ["entry", "notes", "web", "docs", "api", "mobile", "infra", "data", "ops", "blog", "lab"]` + "\n"
)

// asNow writes a text of the releases' data as this version has it.
func asNow(text string) string { return listsNow.Replace(settingsNow.Replace(text)) }

// inFormTwo is a settings file of form 1 with the new number, the settings that
// changed as they are now, and nothing else changed, comments and layout
// included.
func inFormTwo(t *testing.T, name, text string) string {
	t.Helper()
	rest, ok := strings.CutPrefix(text, "schema = 1\n")
	if !ok {
		t.Fatalf("%s is not of form 1: %q", name, text)
	}
	now := "schema = 2\n" + asNow(rest)
	if strings.Contains(rest, "[entry]\n") { // host.toml
		now += noticeNow
	}
	return now
}

// pastInFormTwo is a text that a settings file had once: its lists are its own, and
// what holds for the host as it is now is not in it.
func pastInFormTwo(text string) string {
	return strings.Replace(asNow(strings.NewReplacer("subscribe = "+formerWeb, "deliver = "+formerWeb, "subscribe = "+formerAPI, "deliver = "+formerAPI).Replace(text)),
		"schema = 1\n", "schema = 2\n", 1)
}

// checkTexts holds each settings file and each confirmed copy to its text of
// before in the new form; a file that did not read has the confirmed copy's.
func checkTexts(t *testing.T, want expectation, before, after map[string]string) {
	t.Helper()
	unread := slices.Collect(maps.Values(want.Copies))
	for _, p := range slices.Sorted(maps.Keys(want.Files)) {
		from := p
		if strings.HasPrefix(p, "config/") && slices.Contains(unread, p) {
			from = "state/confirmed/" + strings.TrimPrefix(p, "config/")
		}
		if text := inFormTwo(t, from, before[from]); after[p] != text {
			t.Errorf("%s is\n%s\nwant\n%s", p, after[p], text)
		}
	}
}

// checkFiles holds each settings file to the values that were written down.
func checkFiles(t *testing.T, lay layout.Layout, want expectation) {
	t.Helper()
	for _, p := range slices.Sorted(maps.Keys(want.Files)) {
		b, err := os.ReadFile(filepath.Join(lay.Data, filepath.FromSlash(p)))
		if err != nil {
			t.Errorf("%s: %v", p, err)
			continue
		}
		var got map[string]any
		if _, err := toml.Decode(string(b), &got); err != nil {
			t.Errorf("%s does not read: %v", p, err)
			continue
		}
		gotJSON, wantJSON := valuesOf(t, got), valuesOf(t, want.Files[p].Values)
		for _, k := range slices.Sorted(maps.Keys(wantJSON)) {
			if gotJSON[k] != wantJSON[k] {
				t.Errorf("%s: %s\n got  %s\n want %s", p, k, gotJSON[k], wantJSON[k])
			}
		}
		for k := range gotJSON {
			if _, ok := wantJSON[k]; !ok {
				t.Errorf("%s: %s = %s is not written down", p, k, gotJSON[k])
			}
		}
	}
}

// valuesOf gives each top-level key with its value as JSON, so that a value
// from the file and one from expect.json compare as texts.
func valuesOf(t *testing.T, v map[string]any) map[string]string {
	t.Helper()
	out := map[string]string{}
	for k, x := range v {
		b, err := json.Marshal(x)
		if err != nil {
			t.Fatal(err)
		}
		out[k] = string(b)
	}
	return out
}

// whereOfEachTable chooses the row that expect.json holds of each table of a
// release's database, by what the row is, never by an id that was made at
// random. A table with no rows has none.
var whereOfEachTable = map[string]string{
	"backup_runs":         `trigger_kind = 'request'`,
	"blocked_entries":     `reason = 'target_unknown'`,
	"changes":             `kind = 'direct_edit' AND state = 'pending'`,
	"changes_applies":     ``,
	"changes_fallen":      ``,
	"changes_snapshots":   `rowid = (SELECT max(rowid) FROM changes_snapshots WHERE file = 'host.toml')`,
	"claudever_state":     `id = 1`,
	"claudever_versions":  `version = '2.1.332'`,
	"events":              `code = 'account_changed'`,
	"folders_host_names":  `current = 1`,
	"folders_names":       `short = 'web'`,
	"folders_trust":       `key LIKE '%/web'`,
	"holds":               `folder = 'infra'`,
	"inbox_history":       `msg_id = (SELECT id FROM inbox_messages WHERE body = 'retry')`,
	"inbox_messages":      `body = 'retry'`,
	"inbox_progress":      `receiver = 'extension:relay'`,
	"inbox_subscriptions": `session = (SELECT id FROM sessions WHERE address = 'studio/web/1') AND pos = 1`,
	"launch_files":        `folder = 'web'`,
	"login_accounts":      `email = 'sam@example.com'`,
	"login_reads":         `id = 2`,
	"online_daily":        `folder = 'web'`,
	"online_runtime":      `folder = 'web'`,
	"online_states":       `id = (SELECT min(id) FROM online_states WHERE folder = 'web')`,
	"reports_host":        `1 = 1`,
	"reports_progress":    `extension = 'relay'`,
	"schema":              `module = 'inbox'`,
	"selfupdate_state":    `id = 1`,
	"selfupdate_versions": `version = '0.4.1'`,
	"sessions":            `address = 'studio/web/1'`,
	"sessions_history":    `id = (SELECT min(id) FROM sessions_history)`,
	"sessions_seq":        `short = 'web'`,
	"sessions_signals":    `rowid = (SELECT min(rowid) FROM sessions_signals)`,
	"setup_steps":         `name = 'claude:info'`,
	"usage_quotas":        `read_id = 1`,
	"usage_reads":         `id = 1`,
	"waits":               `folder = 'web'`,
}

// alsoRows chooses more rows of a table, each of a form that a converter takes.
var alsoRows = map[string][]string{
	"changes": {`lock = 'setting:host.toml::entry.extra_flags'`, `lock = 'setting:host.toml::backup.schedule'`},
}

// TestWriteTheExpectationOfARelease writes expect.json for the data of
// RELEASES_WRITE_EXPECT, once, when that data was made: the counts and rows as
// the data holds them, and for what a converter of this version takes the
// values that its clause in the specification makes of them. The file is
// edited by hand after that, a table at a time.
func TestWriteTheExpectationOfARelease(t *testing.T) {
	version := os.Getenv("RELEASES_WRITE_EXPECT")
	if version == "" {
		t.Skip("RELEASES_WRITE_EXPECT names the release whose expect.json is written")
	}
	lay := releaseLocation(t, version)
	db := openRaw(t, lay.DB())
	want := expectation{
		Note: "Counts and rows of the data that " + version + " left, and what the converters of this version make of them. " +
			"Forms that no converter takes yet stay as they are; a later step changes the entry of its table or file.",
		Tables: map[string]tableExpect{}, Files: map[string]fileExpect{},
	}
	for table, cols := range columnsOf(t, db) {
		where, ok := whereOfEachTable[table]
		if !ok {
			t.Fatalf("no row is chosen for %s", table)
		}
		x := tableExpect{rowExpect: rowExpect{Where: where}}
		x.Before, _ = atoi(queryAll(t, db, `SELECT count(*) FROM `+table)[0])
		x.After = x.Before
		rowWhere := func(where string) map[string]string {
			names := make([]string, len(cols))
			for i, c := range cols {
				names[i] = c.name
			}
			slices.Sort(names)
			rows := rowsOf(t, db, fmt.Sprintf(`SELECT %s FROM %s WHERE %s`, quoteAll(names), table, where), names)
			if len(rows) != 1 {
				t.Fatalf("%s: %d rows where %s", table, len(rows), where)
			}
			return rows[0]
		}
		if where != "" {
			x.Row = rowWhere(where)
		}
		for _, where := range alsoRows[table] {
			row := rowExpect{Where: where, Row: rowWhere(where), Becomes: map[string]string{}}
			for _, c := range []string{"lock", "content", "old_value", "new_value"} { // what holds the names and the values of settings
				if now := settingsNow.Replace(row.Row[c]); now != row.Row[c] {
					row.Becomes[c] = now
				}
			}
			// What the change writes is a list, and it has a column for its folder.
			key := strings.TrimPrefix(unquote(settingsNow.Replace(row.Row["lock"])), "setting:host.toml::")
			row.Becomes["lock"], row.Becomes["folder"] = sqlQuote(`[{"file":"host.toml","key":"`+key+`"}]`), "''"
			if strings.HasPrefix(key, "entry.") {
				row.Becomes["folder"] = sqlQuote("entry")
			}
			row.WhereAfter = "id = " + row.Row["id"]
			x.Also = append(x.Also, row)
		}
		want.Tables[table] = x
	}
	// What the converters of this version make: the settings texts that the
	// database holds go to form 2, a hand edit that waits with its hash made anew.
	edit := want.Tables["changes"]
	type directEdit struct {
		File    string `json:"file"`
		Content string `json:"content"`
		Hash    string `json:"hash"`
	}
	var dc directEdit
	if err := json.Unmarshal([]byte(unquote(edit.Row["content"])), &dc); err != nil {
		t.Fatal(err)
	}
	dc.Content = inFormTwo(t, "the edit", dc.Content)
	dc.Hash = hashText(dc.Content)
	b, _ := json.Marshal(dc)
	edit.Becomes = map[string]string{"content": sqlQuote(string(b)), "lock": sqlQuote(`[{"file":"folders.toml"}]`), "folder": "''"}
	want.Tables["changes"] = edit
	snap := want.Tables["changes_snapshots"]
	snap.Becomes = map[string]string{"content": sqlQuote(pastInFormTwo(unquote(snap.Row["content"])))}
	want.Tables["changes_snapshots"] = snap
	// A service is named by its kind and its name; each of these rows is a folder's.
	for _, table := range []string{"holds", "launch_files", "waits"} {
		x := want.Tables[table]
		x.Becomes = map[string]string{"service_kind": sqlQuote("folder"), "service_name": x.Row["folder"]}
		x.WhereAfter = strings.Replace(x.Where, "folder =", "service_kind = 'folder' AND service_name =", 1)
		x.Gone = []string{"folder"}
		want.Tables[table] = x
	}
	want.Tables["holds"].Becomes["module"] = sqlQuote("versions")
	// The tables of the versions go; those that take their place are written by hand.
	for _, table := range []string{"claudever_state", "claudever_versions", "selfupdate_state", "selfupdate_versions"} {
		x := want.Tables[table]
		x.Removed, x.After = true, 0
		want.Tables[table] = x
	}
	// The tables that the modules of this version bring up.
	inbox := want.Tables["schema"]
	inbox.Becomes = map[string]string{"version": "4", "min_reader": "2", "written_by": sqlQuote("0.5.0")}
	want.Tables["schema"] = inbox

	for _, p := range []string{"config/host.toml", "config/folders.toml", "config/rules.toml", "state/confirmed/host.toml",
		"state/confirmed/folders.toml", "state/confirmed/rules.toml"} {
		b, err := os.ReadFile(filepath.Join(lay.Data, filepath.FromSlash(p)))
		if err != nil {
			t.Fatal(err)
		}
		var v map[string]any
		if _, err := toml.Decode(string(b), &v); err != nil {
			// a file that does not read becomes the confirmed copy
			b, err = os.ReadFile(filepath.Join(lay.Data, "state", "confirmed", filepath.Base(p)))
			if err != nil {
				t.Fatal(err)
			}
		}
		v = nil
		if _, err := toml.Decode(inFormTwo(t, p, string(b)), &v); err != nil {
			t.Fatal(err)
		}
		want.Files[p] = fileExpect{Values: v}
	}
	want.New = []string{"logs/switch.jsonl"}
	want.Copies = map[string]string{"config/rejected/*-unreadable-rules.toml": "config/rules.toml"}
	for _, name := range []string{"host", "folders", "rules"} {
		want.Copies["state/confirmed/"+name+".toml.form-1"] = "state/confirmed/" + name + ".toml"
	}
	if _, err := os.Stat(filepath.Join(releasesDir, version, "expect.json")); err == nil {
		was := readExpectation(t, version) // written by hand
		want.Changes, want.Dropped = was.Changes, was.Dropped
	}
	out, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(releasesDir, version, "expect.json"), append(out, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

func atoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscan(s, &n)
	return n, err
}

func quoteAll(names []string) string {
	q := make([]string, len(names))
	for i, c := range names {
		q[i] = fmt.Sprintf(`quote(%s) AS %s`, c, c)
	}
	return strings.Join(q, ", ")
}

// sqlQuote is a text as quote() shows it.
func sqlQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func unquote(s string) string {
	return strings.ReplaceAll(strings.TrimSuffix(strings.TrimPrefix(s, "'"), "'"), "''", "'")
}
