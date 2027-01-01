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
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

var ctx = context.Background()

// drivers are the driver's ends of pipes that must not close.
var drivers []*os.File

// asBefore says that the stored data is byte for byte what it was. What a
// conversion adds outside the copy, a database copy and the log, may be there.
func asBefore(t *testing.T, lay layout.Layout, before map[string]string, when string) {
	t.Helper()
	after := filesOf(t, lay)
	for p := range after {
		_, was := before[p]
		if !was && (p == "logs/switch.jsonl" || strings.HasPrefix(p, "state/backups/conversion-")) {
			delete(after, p)
		}
	}
	for p := range maps.Keys(before) {
		if after[p] != before[p] {
			t.Errorf("%s: %s is not as it was", when, p)
		}
	}
	for p := range after {
		if _, was := before[p]; !was {
			t.Errorf("%s: %s is left behind", when, p)
		}
	}
	if fi, err := os.Stat(lay.HostSettings()); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("%s: the mode of host.toml: %v %v", when, fi.Mode(), err)
	}
}

func TestTheCopyHoldsAllThatAConversionCanChange(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	for _, n := range []string{"data.copy", "data.swap", "data.prev.new", "data.prev.old"} { // of a change that was cut off
		putFile(t, filepath.Join(lay.Extension("notes"), n, "x"), "x")
	}
	before := filesOf(t, lay)
	s := newSwitching(lay)
	j := save(t, s)
	l, err := switchlog.ReadList(lay.BackupSet(j.Set))
	if err != nil || l == nil {
		t.Fatalf("list %v: %v", l, err)
	}
	asBefore(t, lay, before, "after the copy")

	var paths []string
	for _, f := range l.Files {
		paths = append(paths, f.Path)
		b, err := os.ReadFile(filepath.Join(lay.BackupSet(j.Set), f.Stored))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(b)
		if string(b) != before[f.Path] || f.SHA256 != hex.EncodeToString(sum[:]) || f.Size != int64(len(b)) {
			t.Errorf("%s: %d bytes, listed %+v", f.Path, len(b), f)
		}
		if want := map[string]string{"config/host.toml": "0640"}[f.Path]; f.Mode != want && (want != "" || f.Mode != "0600") {
			t.Errorf("%s: mode %s", f.Path, f.Mode)
		}
	}
	if want := []string{"state/nestbox.db", "config/folders.toml", "config/host.toml", "config/rejected/20270101T000000Z-x-host.toml",
		"config/removed/old.toml", "config/rules.toml", "extensions/notes/failure.json", "extensions/notes/record.json",
		"extensions/notes/report.json", "state/confirmed/folders.toml", "state/confirmed/host.toml",
		"state/confirmed/rules.toml"}; !slices.Equal(paths, want) {
		t.Errorf("files %q", paths)
	}
	kept := "config/rejected/" + strings.TrimPrefix(j.Set, "set-") + "-unreadable-"
	if want := []string{kept + "folders.toml", kept + "host.toml", kept + "rules.toml", "state/confirmed/folders.toml.form-1",
		"state/confirmed/host.toml.form-1", "state/confirmed/rules.toml.form-1"}; !slices.Equal(l.Absent, want) {
		t.Errorf("absent %q", l.Absent)
	}
	if l.ID != j.Set || l.WrittenBy != "0.5.0" || l.At != switchlog.At(switchTime) || l.Schema != 1 ||
		!maps.Equal(l.Formats, map[string]int{"database": 1, "settings": 1}) {
		t.Errorf("list %+v", l)
	}
	if v := l.Versions; v.Nestbox != "0.4.1" || v.ClaudeCode != "2.1.340" || !maps.Equal(v.Extensions, map[string]string{"notes": "1.2.0"}) {
		t.Errorf("versions %+v", v)
	}
}

// The copy of either form names the Claude Code in use, which is kept for as long as
// the copy is: the way back needs it.
func TestACopyOfEitherFormNamesItsClaudeCode(t *testing.T) {
	t.Parallel()
	lay := releaseLocation(t, "0.4.1")
	s := newSwitching(lay)
	named := func(j *switchlog.Journal) string {
		t.Helper()
		l, err := switchlog.ReadList(lay.BackupSet(j.Set))
		if err != nil {
			t.Fatal(err)
		}
		kept, err := switchlog.KeptVersions(lay)
		if err != nil || !kept.ClaudeCode[l.Versions.ClaudeCode] {
			t.Errorf("%q is not among the versions kept: %+v, %v", l.Versions.ClaudeCode, kept, err)
		}
		return l.Versions.ClaudeCode
	}
	if v := named(convertData(t, s)); v != "2.1.330" {
		t.Errorf("of the release's data: %q", v)
	}
	execRaw(t, lay, `UPDATE versions_checks SET in_use = '2.1.331' WHERE kind = 'claude'`)
	if v := named(save(t, s)); v != "2.1.331" {
		t.Errorf("of this version's: %q", v)
	}
	execRaw(t, lay, `UPDATE extensions_installed SET version = '7.7.7' WHERE name = 'mail'`)
	if l, err := switchlog.ReadList(lay.BackupSet(save(t, s).Set)); err != nil || l.Versions.Extensions["mail"] != "7.7.7" {
		t.Errorf("of the extensions: %+v, %v", l, err)
	}
}

func TestAHostWithLittleDataIsSavedAndConverted(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	putFile(t, lay.HostSettings(), "schema = 1\nhost_name = \"studio\"\n")
	putFile(t, lay.Bin(), "placed")
	s := newSwitching(lay)
	j := save(t, s)
	l, err := switchlog.ReadList(lay.BackupSet(j.Set))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"state/nestbox.db", "config/folders.toml", "state/confirmed/host.toml"} {
		if !slices.Contains(l.Absent, p) {
			t.Errorf("%s is not named as absent: %q", p, l.Absent)
		}
	}
	if len(l.Files) != 1 || l.Versions.ClaudeCode != "" || len(l.Formats) != 1 {
		t.Errorf("list %+v", l)
	}
	atStage(t, lay, j, switchlog.StageConvert)
	if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(lay.DB()); err == nil {
		t.Error("a database was made")
	}
}

func TestAnUnfinishedCopyIsMadeAnew(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	set := lay.BackupSet(switchlog.NewSet(switchTime, "0.4.1"))
	putFile(t, filepath.Join(set, "files", "config", "gone.toml"), "of an earlier try")
	save(t, newSwitching(lay))
	if _, err := os.Stat(filepath.Join(set, "files", "config", "gone.toml")); err == nil {
		t.Error("what an earlier try copied is still there")
	}
}

func TestWhatIsConvertedAndHowItIsRecorded(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	broken := "schema = 1\nlimits = [\n"
	putFile(t, lay.RulesSettings(), broken)
	j := convertData(t, newSwitching(lay))
	files := filesOf(t, lay)
	to2 := func(s string) string { return strings.Replace(s, "schema = 1", "schema = 2", 1) }
	kept := "config/rejected/20270302T141007Z-0.4.1-unreadable-rules.toml"
	for p, want := range map[string]string{
		"config/host.toml":                    to2(hostForm1),
		"state/confirmed/host.toml":           to2(hostForm1),
		"state/confirmed/host.toml.form-1":    hostForm1,
		"config/folders.toml":                 to2(foldersEdit), // still an edit that waits
		"state/confirmed/folders.toml":        to2(foldersForm1),
		"state/confirmed/folders.toml.form-1": foldersForm1,
		"config/rules.toml":                   "schema = 2\n",
		kept:                                  broken,
	} {
		if files[p] != want {
			t.Errorf("%s:\n%s\nwant\n%s", p, files[p], want)
		}
	}
	if fi, err := os.Stat(lay.HostSettings()); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("the mode of host.toml: %v %v", fi.Mode(), err)
	}

	db := openRaw(t, lay.DB())
	if got := queryAll(t, db, `SELECT DISTINCT min_reader || ' ' || written_by FROM schema`); !slices.Equal(got, []string{"2 0.5.0"}) {
		t.Errorf("schema rows %q", got)
	}
	var dc struct{ File, Content, Hash string }
	if err := json.Unmarshal([]byte(queryAll(t, db, `SELECT content FROM changes WHERE id = ?`, editID)[0]), &dc); err != nil {
		t.Fatal(err)
	}
	if dc.File != "folders.toml" || dc.Content != files["config/folders.toml"] || dc.Hash != hashText(dc.Content) {
		t.Errorf("the edit that waits is not that of the file: %+v", dc)
	}
	if got := queryAll(t, db, `SELECT content FROM changes_snapshots ORDER BY rowid`); !slices.Equal(got, []string{to2(hostForm1), "update = ["}) {
		t.Errorf("snapshots %q", got)
	}

	// A copy of the new form, which a start can use.
	copied := filepath.Join(lay.DBBackups(), "conversion-20270302-141007.db")
	if r, err := store.OpenReadOnly(copied, readerVersion); err != nil {
		t.Errorf("no copy of the new form: %v", err)
	} else {
		r.Close()
	}

	lines, err := switchlog.ReadRecord(lay, j.ID)
	if err != nil {
		t.Fatal(err)
	}
	counted := map[string]int{}
	for _, l := range lines {
		if l.Version != "0.5.0" {
			t.Errorf("line %+v", l)
		}
		if l.Text == "" {
			counted[l.What] = l.Entries
		}
	}
	if want := map[string]int{"changes": 3, "events": 1, "changes_snapshots": 2, "changes_applies": 1, "holds": 1, "inbox_messages": 1, "inbox_history": 1, "inbox_progress": 1, "inbox_subscriptions": 1, "waits": 1, "launch_files": 1, "extensions/*/record.json": 1, "usage_reads": 1, "sessions": 1, "sessions_history": 1, "claudever_versions": 1, "claudever_state": 1, "selfupdate_versions": 1, "selfupdate_state": 1, "config/host.toml": 2, "config/folders.toml": 4, "config/rules.toml": 0,
		"state/confirmed/host.toml": 2, "state/confirmed/folders.toml": 3, "state/confirmed/rules.toml": 0}; !maps.Equal(counted, want) {
		t.Errorf("counted %v", counted)
	}
	i := slices.IndexFunc(lines, func(l switchlog.Line) bool { return l.What == "changes_snapshots.content" })
	if i < 0 || lines[i].Entry != "2" || lines[i].Tell {
		t.Errorf("the text that does not read has no line of its own: %+v", lines)
	}
	told := switchlog.Told(lines)
	if len(told) != 2 || told[0].Text != updateActs || told[1].What != "config/rules.toml" || !strings.HasPrefix(told[1].Text, "rules.toml could not be read (not valid TOML: ") ||
		!strings.HasSuffix(told[1].Text, "). The settings in force took its place; the file is kept as "+filepath.Join(lay.Data, kept)+".") {
		t.Errorf("told %+v", told)
	}
	if other, err := switchlog.ReadRecord(lay, "sw-another"); err != nil || len(other) != 0 {
		t.Errorf("another switch: %+v %v", other, err)
	}

	// Once more there is nothing to do, as in a release by way that changes
	// no form.
	after := filesOf(t, lay)
	if err := newSwitching(lay).run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
		t.Fatal(err)
	}
	if again := filesOf(t, lay); !maps.Equal(after, again) {
		t.Error("a second conversion changed something")
	}
}

// The files as somebody can have left them. want is what the settings file and
// its confirmed copy hold afterwards.
func TestASettingsFileThatDoesNotReadGivesWayToTheCopyInForce(t *testing.T) {
	t.Parallel()
	const good = "schema = 1\nhost_name = \"studio\"\n"
	for name, c := range map[string]struct {
		file, copy         string // "" for none
		wantFile, wantCopy string
		rejected, told     bool
	}{
		"a refused value":              {"schema = 1\nhost_name = 3\n", good, "schema = 2\nhost_name = \"studio\"\n", "schema = 2\nhost_name = \"studio\"\n", true, true},
		"a refused value in force too": {"schema = 1\nhost_name = 3\n", "schema = 1\nhost_name = 3\n", "schema = 2\nhost_name = 3\n", "schema = 2\nhost_name = 3\n", false, false},
		"no copy":                      {"schema = 1\nhost_name = 3\n", "", "schema = 2\nhost_name = 3\n", "", false, false},
		"no copy and no TOML":          {"update = [\n", "", "update = [\n", "", false, true},
		"a copy that is no TOML":       {good, "update = [\n", "schema = 2\nhost_name = \"studio\"\n", "update = [\n", false, true},
		"no form stated":               {"host_name = \"studio\"\n", good, "schema = 2\nhost_name = \"studio\"\n", "schema = 2\nhost_name = \"studio\"\n", false, false},
		"written in the new form":      {"schema = 2\nhost_name = \"b\"\n", good, "schema = 2\nhost_name = \"b\"\n", "schema = 2\nhost_name = \"studio\"\n", false, false},
		"a form nobody knows":          {"schema = 7\n", good, "schema = 2\nhost_name = \"studio\"\n", "schema = 2\nhost_name = \"studio\"\n", true, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
			putFile(t, lay.FolderSettings(), "schema = 1\n")
			putFile(t, filepath.Join(lay.Confirmed(), "folders.toml"), "schema = 1\n")
			putFile(t, lay.HostSettings(), c.file)
			if c.copy != "" {
				putFile(t, filepath.Join(lay.Confirmed(), "host.toml"), c.copy)
			}
			before := filesOf(t, lay)
			j := convertData(t, newSwitching(lay))
			files := filesOf(t, lay)
			if files["config/host.toml"] != c.wantFile || files["state/confirmed/host.toml"] != c.wantCopy {
				t.Errorf("file %q, copy %q", files["config/host.toml"], files["state/confirmed/host.toml"])
			}
			kept, has := files["config/rejected/20270302T141007Z-0.4.1-unreadable-host.toml"]
			if has != c.rejected || has && kept != c.file {
				t.Errorf("kept %v %q", has, kept)
			}
			lines, _ := switchlog.ReadRecord(lay, j.ID)
			if name == "a refused value" && !strings.HasPrefix(switchlog.Told(lines)[0].Text, "host.toml could not be read (host_name: ") {
				t.Errorf("told %+v", lines)
			}
			if got := len(switchlog.Told(lines)) > 0; got != c.told {
				t.Errorf("told %+v", lines)
			}
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			after := filesOf(t, lay)
			delete(after, "logs/switch.jsonl")
			if !maps.Equal(before, after) {
				t.Errorf("put back: %q, was %q", after, before)
			}
		})
	}
}

// Every point at which a step can fail, and every write that a full disk can
// stop: the data is what it was, once the copy is put back or, being
// unfinished, deleted; and the step can be done again.
func TestAStepThatFailsAnywhereLeavesTheDataAsItWas(t *testing.T) {
	t.Parallel()
	type failing struct {
		name string
		set  func(*switching)
	}
	points := func(names ...string) []failing {
		var out []failing
		for _, n := range names {
			out = append(out, failing{n, func(s *switching) {
				s.at = func(p string) error {
					if p == n {
						return errors.New("failed " + n)
					}
					return nil
				}
			}})
		}
		return out
	}
	full := func(n int) failing {
		return failing{fmt.Sprintf("a full disk at write %d", n), func(s *switching) {
			i := 0
			s.write = func(path string, data []byte, mode fs.FileMode) error {
				if i++; i == n {
					return &fs.PathError{Op: "write", Path: path, Err: syscall.ENOSPC}
				}
				return writeFast(path, data, mode)
			}
		}}
	}
	for stage, cases := range map[string][]failing{
		switchlog.StageBackup:  append(points("copying the database", "copying the files", "writing the list"), full(1), full(5), full(12)),
		switchlog.StageConvert: append(points("converting database", "in the database", "converting settings", "copying the database", "recording"), full(1), full(2), full(9)),
	} {
		for _, c := range cases {
			t.Run(stage+" "+c.name, func(t *testing.T) {
				t.Parallel()
				lay := form1Location(t)
				before := filesOf(t, lay)
				s := newSwitching(lay)
				var j *switchlog.Journal
				if stage == switchlog.StageConvert {
					j = save(t, s)
					atStage(t, lay, j, stage)
				} else {
					j = beginSwitch(t, lay)
				}
				c.set(s)
				err := s.run(ctx, stage, lay.SwitchJournal())
				if err == nil || strings.Contains(c.name, "full") != errors.Is(err, syscall.ENOSPC) {
					t.Fatalf("error %v", err)
				}
				if l, err := switchlog.ReadList(lay.BackupSet(j.Set)); err != nil || (l != nil) != (stage == switchlog.StageConvert) {
					t.Errorf("the copy counts as complete: %v %v", l != nil, err)
				}
				if err := switchlog.PutBack(lay, j.Set); err != nil {
					t.Fatal(err)
				}
				asBefore(t, lay, before, "put back")
				if _, err := os.Stat(lay.BackupSet(j.Set)); err == nil {
					t.Error("the copy is still there")
				}
				if lines, _ := switchlog.ReadRecord(lay, j.ID); len(lines) != 0 {
					t.Errorf("a conversion that failed is recorded: %+v", lines)
				}
				if c.name == "a full disk at write 1" {
					convertData(t, newSwitching(lay)) // it can be done again
				}
			})
		}
	}
}

func TestPuttingTheCopyBackAfterAConversionGivesTheDataOfBefore(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	putFile(t, lay.RulesSettings(), "schema = 1\nlimits = [\n")
	before := filesOf(t, lay)
	j := convertData(t, newSwitching(lay))
	if maps.Equal(before, filesOf(t, lay)) {
		t.Fatal("nothing was converted")
	}
	if err := switchlog.PutBack(lay, j.Set); err != nil {
		t.Fatal(err)
	}
	asBefore(t, lay, before, "put back")
	db, err := store.Open(lay, store.Options{Reader: 1, Version: "0.4.1", Clock: clocktest.New(switchTime)})
	if err != nil {
		t.Fatalf("the version before does not open it: %v", err)
	}
	db.Close()
}

// lostDatabases are the ways a database can be gone when a switch comes.
var lostDatabases = map[string]func(*testing.T, layout.Layout){
	"no database at all": func(t *testing.T, lay layout.Layout) {
		putFile(t, lay.DB(), strings.Repeat("garbage!", 512))
		putFile(t, lay.DB()+"-wal", "a log")
		putFile(t, lay.DB()+"-shm", "its index")
	},
	"damaged inside": func(t *testing.T, lay layout.Layout) {
		b := bytes.Clone(form1DB.bytes)
		for i := len(b) / 4; i < len(b)*3/4; i++ {
			b[i] = 0x5a
		}
		putFile(t, lay.DB(), string(b))
	},
	"empty": func(t *testing.T, lay layout.Layout) { putFile(t, lay.DB(), "") },
	"missing, its log left": func(t *testing.T, lay layout.Layout) {
		if err := os.Remove(lay.DB()); err != nil {
			t.Fatal(err)
		}
		putFile(t, lay.DB()+"-wal", "a log")
	},
}

//gate:slow its cases each convert the data of a release
func TestALostDatabaseIsSavedAsItIsAndItsNewestCopyIsConverted(t *testing.T) {
	t.Parallel()
	for name, lose := range lostDatabases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			putFile(t, filepath.Join(lay.DBBackups(), "daily-20270228-000000.db"), string(form1DB.bytes)) // the newer one is not whole
			lose(t, lay)
			before := filesOf(t, lay)
			s := newSwitching(lay)
			j := save(t, s)
			l, err := switchlog.ReadList(lay.BackupSet(j.Set))
			if err != nil || l.Versions.ClaudeCode != "2.1.340" || l.Formats["database"] != 1 {
				t.Errorf("list %+v: %v", l, err)
			}
			atStage(t, lay, j, switchlog.StageConvert)
			if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err != nil {
				t.Fatal(err)
			}
			db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime)})
			if err != nil {
				t.Fatal(err)
			}
			if db.Recovery().Kind != store.NotRecovered {
				t.Errorf("recovery %+v", db.Recovery())
			}
			db.Close()
			if got := queryAll(t, openRaw(t, lay.DB()), `SELECT in_use FROM versions_checks WHERE kind = 'claude'`); !slices.Equal(got, []string{"2.1.340"}) {
				t.Errorf("rows %q", got)
			}
			lines, _ := switchlog.ReadRecord(lay, j.ID)
			told := switchlog.Told(lines)
			if len(told) != 2 || told[0].Text != updateActs || told[1].What != databasePath || !strings.Contains(told[1].Text, "daily-20270228-000000.db") {
				t.Errorf("told %+v", told)
			}
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			asBefore(t, lay, before, "put back")
		})
	}
}

func TestADamagedDatabaseWithoutACopyStopsNoConversion(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	if err := os.RemoveAll(lay.Extensions()); err != nil { // no file is carried into it
		t.Fatal(err)
	}
	lostDatabases["no database at all"](t, lay)
	was := filesOf(t, lay)
	convertData(t, newSwitching(lay))
	if now := filesOf(t, lay); now[databasePath] != was[databasePath] || now[databasePath+"-wal"] != was[databasePath+"-wal"] || now[databasePath+"-shm"] != was[databasePath+"-shm"] {
		t.Error("the damaged database was changed")
	}
	if got := filesOf(t, lay)["config/host.toml"]; !strings.HasPrefix(got, "schema = 2\n") {
		t.Errorf("host.toml %q", got)
	}
	db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime)})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if db.Recovery().Kind != store.StartedEmpty {
		t.Errorf("recovery %+v", db.Recovery())
	}
}

// What other files hold is to become a part of the database: where it is lost without a
// copy, an empty one of the former form takes its place first, and the start tells of
// it. A copy that a try before left, in the form of now, is not taken for one.
//
//gate:slow its cases each convert the data of a release
func TestALostDatabaseWithoutACopyStillTakesWhatOtherFilesHold(t *testing.T) {
	t.Parallel()
	for name, lose := range lostDatabases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			lose(t, lay)
			before := filesOf(t, lay)
			s := newSwitching(lay)
			d := decl.New("probe")
			d.Converter(decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"extensions/*/record.json"}, Run: func(c decl.Conversion) error {
				_, err := c.Tx().Exec(`INSERT INTO setup_steps (name, value, at) VALUES ('probe', 'carried', 1)`)
				return err
			}})
			s.decls = append(s.decls, d)
			var j *switchlog.Journal
			for try := range 2 {
				j = convertData(t, s)
				if got := queryAll(t, openRaw(t, lay.DB()), `SELECT value FROM setup_steps WHERE name = 'probe'`); !slices.Equal(got, []string{"carried"}) {
					t.Fatalf("try %d: carried %q", try, got)
				}
				if try > 0 {
					break
				}
				if err := switchlog.PutBack(lay, j.Set); err != nil {
					t.Fatal(err)
				}
				asBefore(t, lay, before, "put back")
			}
			lines, _ := switchlog.ReadRecord(lay, j.ID)
			told := switchlog.Told(lines) // both tries have one id here, and it is told once
			if len(told) != 1 || told[0].What != databasePath || !strings.Contains(told[0].Text, "has no copy, so an empty one took its place") ||
				strings.Contains(told[0].Text, "damaged") != (name == "no database at all" || name == "damaged inside") {
				t.Errorf("told %+v", told)
			}
			for start := range 2 { // and only the first start tells of it
				w := startCore(t, lay)
				open, err := w.Events().List(ctx, true)
				if err != nil {
					t.Fatal(err)
				}
				n := 0
				for _, e := range open {
					if e.Code == "state_restored" {
						n++
					}
				}
				if n != 1 {
					t.Errorf("start %d: %d events of it", start, n)
				}
				w.Close()
			}
		})
	}
}

// startCore starts the warden's core with all the program's modules on lay.
func startCore(t *testing.T, lay layout.Layout) *core.Warden {
	t.Helper()
	return startCoreAt(t, lay, switchTime)
}

func startCoreAt(t *testing.T, lay layout.Layout, at time.Time) *core.Warden {
	t.Helper()
	w, err := core.New(core.Options{Layout: lay, Version: "0.5.0", Reader: readerVersion, Host: "box", Clock: clocktest.New(at),
		Settings: loadSettings(lay, nil, nil)}, offlineModules()...)
	if err != nil {
		t.Fatal(err)
	}
	closeAtEnd(t, w)
	if err := w.Start(ctx); err != nil {
		t.Fatal(err)
	}
	return w
}

// closeAtEnd closes w with the test, once its workers have ended: they write
// files, and the test's folder is cleared away after it.
func closeAtEnd(t *testing.T, w *core.Warden) {
	t.Helper()
	t.Cleanup(func() {
		quiet(t, w)
		w.Close()
	})
}

func TestSettingsOfAnEarlierFormWithoutADatabaseWaitForInstall(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"no database at all", "missing, its log left"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			lostDatabases[name](t, lay)
			before := filesOf(t, lay)
			if h := hostForms(lay); !h.NeedConversion() {
				t.Errorf("install converts nothing: %+v", h)
			}
			startCore(t, lay).Close()
			if after := filesOf(t, lay); !maps.Equal(before, after) {
				t.Error("the start changed something")
			}
			convertData(t, newSwitching(lay))
			w := startCore(t, lay)
			open, err := w.Events().List(ctx, true)
			if err != nil {
				t.Fatal(err)
			}
			var codes []string
			for _, e := range open {
				codes = append(codes, e.Code)
			}
			if !slices.Contains(codes, "state_restored") || slices.Contains(codes, "config_invalid") {
				t.Errorf("events %q", codes)
			}
		})
	}
}

func TestSettingsWrittenByHandBeforeTheFirstInstallApply(t *testing.T) {
	t.Parallel()
	for _, first := range []string{"schema = 1\n", "", "schema = 2\n"} {
		t.Run(first, func(t *testing.T) {
			t.Parallel()
			lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
			putFile(t, lay.HostSettings(), first+"# mine\nhost_name = \"studio\"\n")
			for _, f := range hostForms(lay) {
				if f.Present {
					t.Errorf("%q: counts as data of before: %+v", first, f)
				}
			}
			db, err := store.Open(lay, store.Options{Reader: readerVersion, Version: "0.5.0", Clock: clocktest.New(switchTime), SettingsMayPrecede: true})
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			putFile(t, lay.Bin(), "placed")
			if h := hostForms(lay); h.NeedConversion() {
				t.Errorf("%q: a rerun of install converts: %+v", first, h)
			}
			w := startCore(t, lay)
			if got := queryAll(t, openRaw(t, lay.DB()), `SELECT name FROM folders_host_names WHERE current = 1`); !slices.Equal(got, []string{"studio"}) {
				t.Errorf("%q: the host is named %q", first, got)
			}
			if evs, err := w.Events().List(ctx, true); err != nil || slices.ContainsFunc(evs, func(e events.Event) bool { return e.Code == "config_invalid" }) {
				t.Errorf("%q: events %+v %v", first, evs, err)
			}
			if got := filesOf(t, lay)["config/host.toml"]; !strings.HasSuffix(got, "# mine\nhost_name = \"studio\"\n") || strings.Contains(got, "schema = 1") {
				t.Errorf("%q: host.toml is %q", first, got)
			}
		})
	}
}

func TestAStepIsRefusedWithoutASwitchThatNamesIt(t *testing.T) {
	t.Parallel()
	journal := func(change func(*switchlog.Journal)) func(*testing.T, layout.Layout) {
		return func(t *testing.T, lay layout.Layout) {
			j := beginSwitch(t, lay)
			change(j)
			if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
				t.Fatal(err)
			}
		}
	}
	for name, c := range map[string]struct {
		stage string
		make  func(*testing.T, layout.Layout)
		want  string
	}{
		"no journal":       {switchlog.StageBackup, func(*testing.T, layout.Layout) {}, "is not the journal"},
		"another stage":    {switchlog.StageConvert, journal(func(*switchlog.Journal) {}), "names no switch at the stage convert"},
		"ended":            {switchlog.StageBackup, journal(func(j *switchlog.Journal) { j.End(switchlog.OutcomeDone, "", "", switchTime) }), "names no switch"},
		"another kind":     {switchlog.StageBackup, journal(func(j *switchlog.Journal) { j.Kind = switchlog.KindRestore }), "names no switch"},
		"no name of a set": {switchlog.StageBackup, journal(func(j *switchlog.Journal) { j.Set = "" }), "names no switch"},
		"a newer form": {switchlog.StageBackup, func(t *testing.T, lay layout.Layout) {
			putFile(t, lay.SwitchJournal(), `{"schema": 2}`)
		}, "newer form"},
		"no complete copy": {switchlog.StageConvert, func(t *testing.T, lay layout.Layout) {
			atStage(t, lay, beginSwitch(t, lay), switchlog.StageConvert)
		}, "is not complete"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			c.make(t, lay)
			before := filesOf(t, lay)
			err := newSwitching(lay).run(ctx, c.stage, lay.SwitchJournal())
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v, want %q", err, c.want)
			}
			asBefore(t, lay, before, name)
		})
	}

	lay := form1Location(t)
	beginSwitch(t, lay)
	s := newSwitching(lay)
	s.driverGone = func() bool { return true }
	if err := s.run(ctx, switchlog.StageBackup, lay.SwitchJournal()); err == nil || !strings.Contains(err.Error(), "has ended") {
		t.Errorf("without its driver: %v", err)
	}
}

func TestDataOfAnotherRangeIsNotConverted(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct{ sql, want string }{
		"newer":                        {"UPDATE schema SET min_reader = 3 WHERE module = 'events'", "nestbox 0.5.0 reads the database up to form 2, and form 3 is on this host"},
		"older than what is converted": {"UPDATE schema SET version = 1 WHERE module = 'store'", "no release converts this data"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			execRaw(t, lay, c.sql)
			s := newSwitching(lay)
			j := save(t, s)
			atStage(t, lay, j, switchlog.StageConvert)
			before := filesOf(t, lay)
			if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("%v", err)
			}
			asBefore(t, lay, before, name)
		})
	}
}

// A converter that writes what the copy does not hold is a fault of the
// program: it would not come back.
func TestAConverterChangesOnlyWhatTheCopyHolds(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	for name, run := range map[string]func(decl.Conversion) error{
		"write":  func(c decl.Conversion) error { return c.Write("state/s6-keeper.env", nil) },
		"remove": func(c decl.Conversion) error { return c.Remove("extensions/notes/data/notes.txt") },
	} {
		s := newSwitching(lay)
		d := decl.New("fault")
		d.Converter(decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"holds"}, Run: run})
		j := save(t, s)
		s.decls = append(s.decls, d)
		atStage(t, lay, j, switchlog.StageConvert)
		if err := s.run(ctx, switchlog.StageConvert, lay.SwitchJournal()); err == nil || !strings.Contains(err.Error(), "not in the copy") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// A refusal names the data in words, not by the names of the formats.
func TestARefusedFormIsNamedInWords(t *testing.T) {
	t.Parallel()
	for name, want := range map[string]string{"settings": "reads the settings files up to form 2", "backup_set": "reads the lists of the saved data up to form 1",
		"spool": "reads the signals left by sessions up to form 1", "switch": "reads the record of the last switch of versions up to form 1"} {
		s := newSwitching(layout.Layout{Data: t.TempDir()})
		forms := hostForms(s.lay)
		i := slices.IndexFunc(forms, hostFormNamed(name))
		forms[i].Found = decl.Found{Present: true, Form: 9}
		if err := s.canConvert(forms); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", name, err)
		}
		forms[i].Found, forms[i].Problem = decl.Found{}, "why"
		if err := s.canConvert(forms); name == "settings" && (err == nil || !strings.Contains(err.Error(), "the form of the settings files cannot be read: why")) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAConverterFindsFilesByAPattern(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	putFile(t, lay.ExtensionRecord("jobs"), "{}")
	s := newSwitching(lay)
	d := decl.New("probe")
	var got []string
	d.Converter(decl.Converter{Format: store.FormatName, From: 1, Converts: []string{"extensions/*/record.json"}, Run: func(c decl.Conversion) (err error) {
		got, err = c.Files("extensions/*/record.json")
		return err
	}})
	s.decls = append(s.decls, d)
	convertData(t, s)
	if !slices.Equal(got, []string{"extensions/jobs/record.json", "extensions/notes/record.json"}) {
		t.Errorf("files %q", got)
	}
}

func TestAStepWaitsForACommandThatChangesTheExtensions(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		lock func(layout.Layout) string
		says string
	}{
		"one extension": {func(l layout.Layout) string { return l.ExtensionLock("notes") }, "holds the extension notes"},
		"all":           {layout.Layout.ExtensionsLock, "changing the extensions"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			release, err := fsx.TryLock(c.lock(lay))
			if err != nil {
				t.Fatal(err)
			}
			beginSwitch(t, lay)
			s := newSwitching(lay)
			clk, said := clocktest.New(switchTime), &bytes.Buffer{}
			s.clk, s.errOut = clk, said
			done := make(chan error, 1)
			go func() { done <- s.run(ctx, switchlog.StageBackup, lay.SwitchJournal()) }()
			for range 3 { // each try waits for the clock
				clk.BlockUntil(1)
				clk.Advance(extensionsLockTry)
			}
			clk.BlockUntil(1)
			select {
			case err := <-done:
				t.Fatalf("did not wait: %v", err)
			default:
			}
			release()
			clk.Advance(extensionsLockTry)
			if err := <-done; err != nil {
				t.Errorf("%v", err)
			}
			if got := said.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, c.says) {
				t.Errorf("said %q", got)
			}
		})
	}
}

// childEnv makes this test binary the role itself: the data location, a comma
// and the point of the work at which it stops until it is ended.
const childEnv = "NESTBOX_TEST_SWITCH_CHILD"

func TestSwitchChild(t *testing.T) {
	data, point, ok := strings.Cut(os.Getenv(childEnv), ",")
	if !ok {
		t.Skip("only as the child of TestAStepEndsWithItsDriver")
	}
	switchPoint = func(p string) error {
		if p == point {
			fmt.Println("at " + p)
			select {}
		}
		return nil
	}
	lay := layout.Layout{Data: data}
	stage := os.Getenv(childEnv + "_STAGE")
	os.Exit(Switch([]string{stage, "--journal", lay.SwitchJournal()}, os.Stdin, os.Stderr, testEnv{lay}))
}

// cutAt runs a step in a process of its own, closes its driver's pipe once it is
// at the point, and waits for its end.
func cutAt(t *testing.T, lay layout.Layout, stage, point string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestSwitchChild$")
	cmd.Env = append(os.Environ(), childEnv+"="+lay.Data+","+point, childEnv+"_STAGE="+stage)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	said := make([]byte, len("at "+point))
	if _, err := out.Read(said); err != nil || string(said) != "at "+point {
		t.Fatalf("the child said %q: %v, %s", said, err, errOut.String())
	}
	if _, err := fsx.TryLock(lay.SwitchLock()); !errors.Is(err, fsx.ErrLocked) {
		t.Fatalf("the child holds no lock: %v", err)
	}
	in.Close()
	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 1 {
		t.Errorf("exit %v", cmd.ProcessState)
	}
}

// The driver ends in the middle of a step: the step ends at once, wherever it
// is, and lets the lock go; the data is what it was.
func TestAStepEndsWithItsDriver(t *testing.T) {
	t.Parallel()
	for stage, points := range map[string][]string{
		"backup":  {"copying the files", "writing the list"},
		"convert": {"in the database", "converting settings", "recording"},
	} {
		for _, point := range points {
			t.Run(stage+" "+point, func(t *testing.T) {
				t.Parallel()
				lay := form1Location(t)
				before := filesOf(t, lay)
				j := beginSwitch(t, lay)
				if stage == "convert" {
					save(t, newSwitching(lay))
					atStage(t, lay, j, stage)
				}
				cutAt(t, lay, stage, point)
				release, err := fsx.TryLock(lay.SwitchLock())
				if err != nil {
					t.Fatalf("the lock is still held: %v", err)
				}
				defer release()
				if err := switchlog.PutBack(lay, j.Set); err != nil {
					t.Fatal(err)
				}
				asBefore(t, lay, before, "put back")
			})
		}
	}
}

// bigCopy is a copy of a form 1 database larger than what SQLite keeps of it in
// memory, so that a transaction that changes all of it writes to the disk before
// it is done. Like every copy it is not in the mode with a write-ahead log.
var bigCopy struct {
	sync.Once
	bytes []byte
}

const bigRows = 60

func makeBigCopy(t *testing.T) []byte {
	t.Helper()
	lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
	form1Database(t, lay)
	db := openRaw(t, lay.DB())
	text := "schema = 1\n# " + strings.Repeat("a long remark ", 4000) + "\n"
	for range bigRows {
		if _, err := db.Exec(`INSERT INTO changes_snapshots VALUES ('host.toml', '2027-01-01T00:00:00Z', 'big', ?)`, text); err != nil {
			t.Fatal(err)
		}
	}
	to := filepath.Join(t.TempDir(), "copy.db")
	if _, err := db.Exec(`VACUUM INTO ?`, to); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(to)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The conversion is cut in the middle of its transaction, on a copy that took
// the place of a lost database: nothing it left behind may reach the database
// that is put back.
//
//gate:slow its cases each convert the data of a release
func TestATransactionThatIsCutLeavesNothingBesideWhatIsPutBack(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"no database at all", "missing, its log left"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			bigCopy.Do(func() { bigCopy.bytes = makeBigCopy(t) })
			putFile(t, filepath.Join(lay.DBBackups(), "daily-20270228-000000.db"), string(bigCopy.bytes))
			lostDatabases[name](t, lay)
			before := filesOf(t, lay)
			j := save(t, newSwitching(lay))
			atStage(t, lay, j, switchlog.StageConvert)
			cutAt(t, lay, "convert", "in the database")
			left, err := filepath.Glob(lay.DB() + "*")
			if err != nil {
				t.Fatal(err)
			}
			for _, p := range left {
				if _, was := before["state/"+filepath.Base(p)]; !was && !slices.Contains([]string{"nestbox.db", "nestbox.db-wal", "nestbox.db-shm"}, filepath.Base(p)) {
					t.Errorf("left beside the database: %s", filepath.Base(p))
				}
			}
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			asBefore(t, lay, before, "put back")
			db, err := store.Open(lay, store.Options{Reader: 1, Version: "0.4.1", Clock: clocktest.New(switchTime)})
			if err != nil {
				t.Fatal(err)
			}
			db.Close()
			if got := queryAll(t, openRaw(t, lay.DB()), `SELECT count(*) FROM changes_snapshots WHERE change_id = 'big' AND content LIKE 'schema = 1%'`); got[0] != fmt.Sprint(bigRows) {
				t.Errorf("the version before finds %s rows as they were", got[0])
			}
		})
	}
}

// What cannot be copied stops the copy and is named with what to do; nothing is
// taken for absent that is only out of reach.
func TestAFileThatCannotBeCopiedStopsTheCopyByName(t *testing.T) {
	t.Parallel()
	link := func(t *testing.T, target, at string) {
		t.Helper()
		if err := os.RemoveAll(at); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, at); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]struct {
		make func(*testing.T, layout.Layout)
		want []string
	}{
		"a link to a volume that is away": {func(t *testing.T, lay layout.Layout) {
			link(t, "/Volumes/away/host.toml", lay.HostSettings())
		}, []string{"host.toml is a link to /Volumes/away/host.toml", "not there", "again"}},
		"a folder that is such a link": {func(t *testing.T, lay layout.Layout) {
			link(t, "/Volumes/away/config", filepath.Dir(lay.HostSettings()))
		}, []string{"config is a link to /Volumes/away/config", "not there"}},
		"a database that is such a link": {func(t *testing.T, lay layout.Layout) {
			link(t, "/Volumes/away/nestbox.db", lay.DB())
		}, []string{"nestbox.db is a link to /Volumes/away/nestbox.db"}},
		"no permission": {func(t *testing.T, lay layout.Layout) {
			if err := os.Chmod(lay.RulesSettings(), 0); err != nil {
				t.Fatal(err)
			}
		}, []string{"rules.toml", "may not be read", "chmod u+r"}},
		"no permission, and a quote in the name": {func(t *testing.T, lay layout.Layout) {
			if err := os.WriteFile(filepath.Join(lay.Removed(), "it's.toml"), nil, 0); err != nil {
				t.Fatal(err)
			}
		}, []string{`/config/removed/it'\''s.toml')`}},
		"a folder in its place": {func(t *testing.T, lay layout.Layout) {
			if err := os.Remove(lay.RulesSettings()); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(lay.RulesSettings(), 0o700); err != nil {
				t.Fatal(err)
			}
		}, []string{"rules.toml is a folder", "move it away"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if strings.HasPrefix(name, "no permission") && os.Getuid() == 0 {
				t.Skip("root reads every file")
			}
			lay := form1Location(t)
			c.make(t, lay)
			j := beginSwitch(t, lay)
			err := newSwitching(lay).run(ctx, switchlog.StageBackup, lay.SwitchJournal())
			if err == nil {
				t.Fatal("no error")
			}
			for _, w := range c.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("%q does not say %q", err, w)
				}
			}
			if l, err := switchlog.ReadList(lay.BackupSet(j.Set)); err != nil || l != nil {
				t.Errorf("the copy counts as complete: %v %v", l, err)
			}
		})
	}
}

// A folder that is a link to one elsewhere is copied like any other, and what
// is put back is put back there.
func TestASettingsFolderThatIsALinkIsCopied(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	config, elsewhere := filepath.Dir(lay.HostSettings()), filepath.Join(t.TempDir(), "config")
	if err := os.Rename(config, elsewhere); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, config); err != nil {
		t.Fatal(err)
	}
	j := convertData(t, newSwitching(lay))
	host := filepath.Join(elsewhere, "host.toml")
	if b, err := os.ReadFile(host); err != nil || !strings.HasPrefix(string(b), "schema = 2\n") {
		t.Errorf("converted: %q %v", b, err)
	}
	if err := switchlog.PutBack(lay, j.Set); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(host); err != nil || string(b) != hostForm1 {
		t.Errorf("put back: %q %v", b, err)
	}
	if to, err := os.Readlink(config); err != nil || to != elsewhere {
		t.Errorf("the link: %s %v", to, err)
	}
}

// What a write that was cut left behind is no stored data: it is not copied, and
// what nestbox left goes.
func TestTheRestOfACutWriteIsNotCopied(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	before := filesOf(t, lay)
	mine := []string{"config/.host.toml.tmp-1", "state/confirmed/.rules.toml.tmp-22", "state/confirmed/.host.toml.form-1.tmp-3", "logs/.switch.jsonl.tmp-4",
		"state/.nestbox.db.tmp-5", "state/backups/daily-20270301-000000.db.tmp", "state/backups/conversion-20270301-000000.db.tmp-journal"}
	others := "config/.mine.toml.tmp-6"
	for _, p := range append(mine, others) {
		putFile(t, filepath.Join(lay.Data, p), "half")
	}
	j := save(t, newSwitching(lay))
	l, err := switchlog.ReadList(lay.BackupSet(j.Set))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range l.Files {
		if strings.Contains(f.Path, ".tmp-") {
			t.Errorf("copied: %s", f.Path)
		}
	}
	after := filesOf(t, lay)
	if after[others] != "half" {
		t.Error("a file of somebody else's is gone")
	}
	delete(after, others)
	if !maps.Equal(before, after) {
		t.Errorf("left: %q", slices.Sorted(maps.Keys(after)))
	}
}

func TestTheRoleTellsItsDriverHowItEnded(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	run := func(stdin *os.File, args ...string) (int, string) {
		var errOut bytes.Buffer
		return Switch(args, stdin, &errOut, testEnv{lay}), errOut.String()
	}
	// The writing end stays open to the end of the test binary: the role ends
	// its process when it closes.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	drivers = append(drivers, w)
	path := lay.SwitchJournal()
	for _, args := range [][]string{{}, {"backup"}, {"backup", "--journal"}, {"backup", "--journal", "state/switch.json"}, {"restore", "--journal", path},
		{"backup", "--journal", path, "more"}, {"--help"}} {
		if code, said := run(r, args...); code != 2 || !strings.Contains(said, "nestbox runs 'nestbox switch' itself") {
			t.Errorf("%q: exit %d, %q", args, code, said)
		}
	}
	code, said := run(r, "backup", "--journal", path)
	if code != 1 || strings.Count(said, "\n") != 1 || !strings.Contains(said, "is not the journal") {
		t.Errorf("without a journal: exit %d, %q", code, said)
	}
	beginSwitch(t, lay)
	null, err := os.Open(os.DevNull)
	if err != nil {
		t.Fatal(err)
	}
	defer null.Close()
	if code, said := run(null, "backup", "--journal", path); code != 1 || !strings.Contains(said, "itself") {
		t.Errorf("without a driver: exit %d, %q", code, said)
	}
	if code, said := run(r, "backup", "--journal="+path); code != 0 || said != "" {
		t.Errorf("backup: exit %d, %q", code, said)
	}
	if sets, err := switchlog.Sets(lay); err != nil || len(sets) != 1 {
		t.Errorf("sets %v %v", sets, err)
	}
}

func TestAPipeIsLookedAtWithoutWaiting(t *testing.T) {
	t.Parallel()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	in, err := driverPipe(r)
	if err != nil {
		t.Fatal(err)
	}
	if pipeClosed(in) {
		t.Error("an open pipe counts as closed")
	}
	w.Close()
	if !pipeClosed(in) {
		t.Error("a closed pipe counts as open")
	}
}

func TestTheRoleIsNoCommandOfTheHelp(t *testing.T) {
	withoutNestbox(t)
	var out, errOut bytes.Buffer
	if code := Main([]string{"help", "all"}, &out, &errOut); code != 0 || strings.Contains(out.String(), "\n  switch") {
		t.Errorf("exit %d, %s", code, out.String())
	}
	if code := Main([]string{"switch"}, &out, &errOut); code != 2 || !strings.Contains(errOut.String(), "'nestbox update'") {
		t.Errorf("exit %d, %q", code, errOut.String())
	}
}

func TestTheFormsOnAHost(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	form := func(name string) decl.HostForm {
		forms := hostForms(lay)
		i := slices.IndexFunc(forms, hostFormNamed(name))
		if i < 0 {
			t.Fatalf("no format %s", name)
		}
		return forms[i]
	}
	if h := hostForms(lay); !h.NeedConversion() || len(h.TooNew())+len(h.TooOld()) != 0 {
		t.Errorf("form 1: %+v", h)
	}
	if f := form("database"); f.WrittenBy != "0.4.1" || f.Form != 1 || f.Reads != 2 || f.ConvertsFrom != 1 {
		t.Errorf("database %+v", f)
	}
	if f := form("session_backup"); f.Present {
		t.Errorf("session_backup %+v", f)
	}
	putFile(t, lay.SwitchJournal(), `{"schema": 4}`)
	putFile(t, filepath.Join(lay.BackupSet("set-a"), "manifest.json"), `{"schema": 1}`)
	putFile(t, filepath.Join(lay.BackupSet("set-b"), "manifest.json"), `{"schema": 3}`)
	putFile(t, filepath.Join(lay.Spool(), "sig-2.json"), `{"v": 5}`)
	var newer []string
	for _, f := range hostForms(lay).TooNew() {
		newer = append(newer, fmt.Sprint(f.Name, " ", f.Form))
	}
	if !slices.Equal(newer, []string{"switch 4", "backup_set 3", "spool 5"}) || hostForms(lay).NeedConversion() {
		t.Errorf("newer %q", newer)
	}

	// The settings: the confirmed copies say the form, then the files, then
	// the database.
	if err := os.RemoveAll(lay.Confirmed()); err != nil {
		t.Fatal(err)
	}
	putFile(t, lay.HostSettings(), "schema = 2\n")
	if f := form("settings"); f.Form != 2 {
		t.Errorf("by the files: %+v", f)
	}
	for _, p := range []string{lay.HostSettings(), lay.FolderSettings(), lay.RulesSettings()} {
		putFile(t, p, "# nothing stated\n")
	}
	if f := form("settings"); f.Form != 1 {
		t.Errorf("by the database: %+v", f)
	}
	if err := os.Remove(lay.DB()); err != nil {
		t.Fatal(err)
	}
	if f := form("settings"); f.Form != 2 {
		t.Errorf("by nothing: %+v", f)
	}
	putFile(t, filepath.Join(lay.Confirmed(), "host.toml"), "schema = 1\n")
	if f := form("settings"); f.Form != 1 {
		t.Errorf("by a copy: %+v", f)
	}
	lay = layout.Layout{Data: t.TempDir()}
	for _, f := range hostForms(lay) {
		if f.Present || f.Problem != "" {
			t.Errorf("an empty data location: %+v", f)
		}
	}
	putFile(t, lay.DB(), strings.Repeat("garbage!", 512))
	if f := form("database"); f.Problem != "" || f.Present {
		t.Errorf("a damaged database without a copy: %+v", f)
	}
	form1Database(t, lay)
	if err := os.MkdirAll(lay.DBBackups(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(lay.DB(), filepath.Join(lay.DBBackups(), "daily-20270301-000000.db")); err != nil {
		t.Fatal(err)
	}
	if h := hostForms(lay); !h.NeedConversion() || form("database").WrittenBy != "0.4.1" {
		t.Errorf("a copy of form 1 alone: %+v", h)
	}
}

func TestWhatAReleaseSaysOfItsForms(t *testing.T) {
	t.Parallel()
	// Each stored format with the form this program reads, and the oldest
	// version that comes to this one with its services running, as far as that
	// form decides: the first that wrote it. A format's first form asks for none.
	// Who raises a form writes its own minimum here, and the release's is then
	// another.
	want, minimum := map[string]int{}, ""
	for _, f := range []struct {
		name    string
		form    int
		minimum string
	}{
		{"database", 2, "0.5.0"},
		{"settings", 2, "0.5.0"},
		{"switch", 1, ""},
		{"backup_set", 1, ""},
		{"spool", 1, ""},
		{"session_backup", 1, ""},
	} {
		want[f.name] = f.form
		if (f.form > 1) != (f.minimum != "") {
			t.Errorf("%s: the form %d with the minimum %q", f.name, f.form, f.minimum)
		}
		if minimum == "" || f.minimum != "" && releases.Compare(f.minimum, minimum) > 0 {
			minimum = f.minimum
		}
	}
	if got := Reads(); !maps.Equal(got, want) {
		t.Errorf("reads %v, listed %v", got, want)
	}
	if got := releases.Declared("9.9.9", "").MinimumCompatible; got != minimum {
		t.Errorf("release.json gives the minimum %s, the forms ask for %s", got, minimum)
	}
	if got := ConvertsFrom(); got != "0.4.1" {
		t.Errorf("converts from %s", got)
	}
	// The release.json is written without the modules' declarations.
	if i := releases.Declared("9.9.9", ""); !maps.Equal(i.Reads, Reads()) || i.ConvertsFrom != ConvertsFrom() {
		t.Errorf("release.json says it reads %v and converts from %s, the program %v and %s", i.Reads, i.ConvertsFrom, Reads(), ConvertsFrom())
	}
	if errs := decl.Check(programDecls()...); len(errs) != 0 {
		t.Errorf("declarations: %v", errs)
	}
	// The hook writes the signals of the spool in the form declared here.
	lay := tempLayout(t)
	putFile(t, filepath.Join(lay.Data, "run", "x"), "")
	Hook([]string{"Stop"}, strings.NewReader(`{"session_id":"s","hook_event_name":"Stop"}`), &bytes.Buffer{}, io.Discard, testEnv{lay})
	if f, err := lookSpool(lay.Data); err != nil || !f.Present || f.Form != Reads()["spool"] {
		t.Errorf("a signal of the hook: %+v %v", f, err)
	}
	for _, d := range programDecls() {
		for _, m := range d.Migrations() {
			if m.MinReader > store.Form {
				t.Errorf("%s, migration %d: of form %d", d.Module(), m.Version, m.MinReader)
			}
		}
	}
}

// logged changes the database of lay by statements that only its write-ahead log
// holds, as a program leaves it that was killed: the log beside the file that a
// link leads to.
func logged(t *testing.T, lay layout.Layout, statements ...string) {
	t.Helper()
	at, err := filepath.EvalSymlinks(lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", rawAddress(lay.DB())+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range statements {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string][]byte{}
	for _, p := range []string{at, at + "-wal", at + "-shm"} {
		if files[p], err = os.ReadFile(p); err != nil || len(files[p]) == 0 {
			t.Fatalf("%s: %d bytes, %v", p, len(files[p]), err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	for p, b := range files {
		putFile(t, p, string(b))
	}
}

// Where the database, or its folder, is a link, SQLite keeps its log beside the
// file that the link leads to. The copy has what that log holds, and the log of
// the converted database does not reach the one that is put back.
func TestTheLogOfADatabaseBehindALink(t *testing.T) {
	t.Parallel()
	database := func(lay layout.Layout) string { return lay.DB() }
	for name, c := range map[string]struct {
		linked func(layout.Layout) string
		to     string // the folder it leads into
	}{
		"the database": {database, "elsewhere"},
		"its folder":   {func(lay layout.Layout) string { return filepath.Dir(lay.DB()) }, "elsewhere"},
		// What means something in SQLite's address of a file: each of the four leads
		// elsewhere where it is taken for that.
		"into a name with all that an address has": {database, "a b 100%41 #1 what?"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := form1Location(t)
			link := c.linked(lay)
			to := filepath.Join(t.TempDir(), c.to, "moved")
			if err := errors.Join(os.Mkdir(filepath.Dir(to), 0o700), os.Rename(link, to), os.Symlink(to, link)); err != nil {
				t.Fatal(err)
			}
			logged(t, lay, `UPDATE claudever_state SET active = 'in the log'`)
			j := convertData(t, newSwitching(lay))
			if got := queryAll(t, openRaw(t, lay.DB()), `SELECT in_use FROM versions_checks WHERE kind = 'claude'`); !slices.Equal(got, []string{"in the log"}) {
				t.Errorf("converted: %q", got)
			}
			logged(t, lay, `UPDATE versions_checks SET in_use = 'after the conversion'`, `CREATE TABLE later (x)`)
			if err := switchlog.PutBack(lay, j.Set); err != nil {
				t.Fatal(err)
			}
			if now, err := os.Readlink(link); err != nil || now != to {
				t.Errorf("the link: %s, %v", now, err)
			}
			db, err := store.Open(lay, store.Options{Reader: 1, Version: "0.4.1", Clock: clocktest.New(switchTime)})
			if err != nil {
				t.Fatal(err)
			}
			if r := db.Recovery(); r.Kind != store.NotRecovered {
				t.Errorf("recovery %+v", r)
			}
			db.Close()
			raw := openRaw(t, lay.DB())
			if got := queryAll(t, raw, `SELECT active FROM claudever_state`); !slices.Equal(got, []string{"in the log"}) {
				t.Errorf("put back: %q", got)
			}
			if got := queryAll(t, raw, `SELECT name FROM sqlite_master WHERE name = 'later'`); len(got) != 0 {
				t.Error("the log of the converted database is in the one put back")
			}
		})
	}
}

// A damaged database behind a link is saved with its log and put back with it,
// each where it was; neither reaches the copy that was converted meanwhile.
func TestADamagedDatabaseBehindALinkGoesBackAsItWas(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	putFile(t, filepath.Join(lay.DBBackups(), "daily-20270228-000000.db"), string(form1DB.bytes))
	to := filepath.Join(t.TempDir(), "elsewhere.db")
	if err := errors.Join(os.Remove(lay.DB()), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	was := map[string]string{to: strings.Repeat("garbage!", 512), to + "-wal": "a log", to + "-shm": "its index"}
	for p, b := range was {
		putFile(t, p, b)
	}
	j := convertData(t, newSwitching(lay))
	if got := queryAll(t, openRaw(t, lay.DB()), `SELECT in_use FROM versions_checks WHERE kind = 'claude'`); !slices.Equal(got, []string{"2.1.340"}) {
		t.Errorf("converted: %q", got)
	}
	if err := switchlog.PutBack(lay, j.Set); err != nil {
		t.Fatal(err)
	}
	for p, b := range was {
		if got, err := os.ReadFile(p); err != nil || string(got) != b {
			t.Errorf("%s holds %d bytes, %v", filepath.Base(p), len(got), err)
		}
	}
	if now, err := os.Readlink(lay.DB()); err != nil || now != to {
		t.Errorf("the link: %s, %v", now, err)
	}
}

// What a cut write of the database left lies beside the file that its link leads
// to, and goes from there; a file of another name stays.
func TestTheRestOfACutWriteOfALinkedDatabaseGoes(t *testing.T) {
	t.Parallel()
	lay := form1Location(t)
	to := filepath.Join(t.TempDir(), "own.db")
	if err := errors.Join(os.Rename(lay.DB(), to), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(to)
	for _, name := range []string{".own.db.tmp-5", ".other.db.tmp-5", ".nestbox.db.tmp-5"} {
		putFile(t, filepath.Join(dir, name), "half")
	}
	save(t, newSwitching(lay))
	var left []string
	entries, err := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if err != nil || !slices.Equal(left, []string{".nestbox.db.tmp-5", ".other.db.tmp-5", "own.db"}) {
		t.Errorf("left: %q, %v", left, err)
	}
}

// Every file is found in a data location whose name means something in a pattern.
func TestADataLocationWithBracketsIsSavedWhole(t *testing.T) {
	t.Parallel()
	plain, odd := form1Location(t), form1Location(t)
	to := filepath.Join(t.TempDir(), "Disk [1]")
	if err := os.Rename(odd.Data, to); err != nil {
		t.Fatal(err)
	}
	odd.Data = to
	half := filepath.Join(odd.DBBackups(), "daily-20270301-000000.db.tmp")
	putFile(t, half, "half")
	var paths [2][]string
	for i, lay := range []layout.Layout{plain, odd} {
		j := save(t, newSwitching(lay))
		l, err := switchlog.ReadList(lay.BackupSet(j.Set))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range l.Files {
			paths[i] = append(paths[i], f.Path)
		}
	}
	if _, err := os.Stat(half); err == nil {
		t.Error("what a cut write left is still there")
	}
	if !slices.Equal(paths[0], paths[1]) {
		t.Errorf("saved %q, in a plain place %q", paths[1], paths[0])
	}
	if got, err := newSwitching(odd).matching("extensions/*/record.json"); err != nil || !slices.Equal(got, []string{"extensions/notes/record.json"}) {
		t.Errorf("the records of extensions: %q, %v", got, err)
	}
}

// updateActs is told with every conversion from a version whose nestbox update only looked.
const updateActs = "'nestbox update' now updates at once. To see the versions, use 'nestbox version'."
