package switchlog

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func newLayout(t *testing.T) layout.Layout {
	t.Helper()
	return layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
}

func put(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

func text(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "(none)"
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// compact is JSON without its spaces and line ends.
func compact(t *testing.T, b []byte) string {
	t.Helper()
	var out bytes.Buffer
	if err := json.Compact(&out, b); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

// The two files that the versions before and after a switch both read come out
// with the same fields in the same order as they went in.
func TestTheSharedFilesAreReadAndWrittenAsTheyAre(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "switch.json")
	put(t, path, string(sample(t, "switch.json")))
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if j.Kind != KindConversion || j.Stage != StageKeeper || j.Driver.PID != 812 || j.AskedBy.Address != "mini/web/2" ||
		j.Extensions[0].Problems[0] != "interface 1 is not served by this version" || !j.UnderWay() || !j.Converts() {
		t.Fatalf("read %+v", j)
	}
	if err := Write(path, j); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); compact(t, []byte(got)) != compact(t, sample(t, "switch.json")) {
		t.Errorf("the journal was written as\n%s", got)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
		t.Errorf("the journal has mode %v", fi.Mode())
	}
	dir = filepath.Join(dir, "set-20270302T141007Z-0.4.1")
	put(t, filepath.Join(dir, listName), string(sample(t, "manifest.json")))
	l, err := ReadList(dir)
	if err != nil {
		t.Fatal(err)
	}
	if l.Files[0].Path != "state/nestbox.db" || l.Versions.Extensions["notes"] != "1.2.0" || l.Formats["database"] != 1 {
		t.Fatalf("read %+v", l)
	}
	if err := WriteList(dir, l); err != nil {
		t.Fatal(err)
	}
	if got := text(t, filepath.Join(dir, listName)); compact(t, []byte(got)) != compact(t, sample(t, "manifest.json")) {
		t.Errorf("the list was written as\n%s", got)
	}
}

// The record of a switch of Claude Code alone, as its warden writes it: no switch of
// nestbox is under way by it, whether or not it has ended.
func TestTheRecordOfASwitchOfClaudeCodeIsNoSwitchOfNestbox(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "switch.json")
	put(t, path, string(sample(t, "switch-claude.json")))
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := Write(path, j); err != nil {
		t.Fatal(err)
	}
	if got := text(t, path); compact(t, []byte(got)) != compact(t, sample(t, "switch-claude.json")) {
		t.Errorf("the journal was written as\n%s", got)
	}
	for range 2 {
		if j.Kind != KindClaude || j.Claude.To != "2.1.360" || j.UnderWay() || j.Begun() || j.Stands() || j.AtRisk() || j.Undriven() || j.WaitsIdle() {
			t.Errorf("read as a switch under way: %+v", j)
		}
		j.Result = nil
	}
}

// Fields a later version added stay in the file, in the inner objects too,
// while a field this program takes away goes.
func TestUnknownFieldsAreKept(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "switch.json")
	put(t, path, `{"schema":1,"id":"x","caller":"update","kind":"rolling","stage":"keeper","since":{},"later":[1,2],
		"driver":{"pid":7,"run":"r","host":"h"},"trial":{"attempts":1,"mood":"calm","failures":[{"stage":"start","at":"2027-03-02T14:10:07.9+02:00","code":"c","more":true}]}}`)
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	j.Driver = nil
	j.Trial.Attempts = 2
	if err := Write(path, j); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(strings.Fields(text(t, path)), "")
	for _, want := range []string{`"later":[1,2]`, `"mood":"calm"`, `"attempts":2`, `"more":true`, `"at":"2027-03-02T12:10:07Z"`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in %s", want, got)
		}
	}
	if strings.Contains(got, "driver") {
		t.Errorf("the driver is still there: %s", got)
	}
}

func TestAJournalThatCannotBeUsedIsRefused(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "switch.json")
	if j, err := Read(path); j != nil || err != nil {
		t.Fatalf("a missing journal: %v, %v", j, err)
	}
	for name, body := range map[string]string{
		"not JSON": `{`, "no form": `{"id":"x"}`, "empty": ``, "form 0": `{"schema":0}`,
	} {
		put(t, path, body)
		if _, err := Read(path); err == nil {
			t.Errorf("%s was read", name)
		}
	}
	put(t, path, `{"schema":2}`)
	if _, err := Read(path); !errors.Is(err, ErrNewer) {
		t.Errorf("a newer form gave %v", err)
	}
}

func TestWhatASwitchDoesToTheData(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		kind, stage string
		converts    bool
	}{
		{KindRolling, StageKeeper, false}, {KindRestore, StageConvert, false}, {KindConversion, StageBackup, true},
		{KindClaude, "canary", false}, {"later", StageKeeper, true}, {KindRolling, "later", true},
	} {
		if got := (&Journal{Kind: c.kind, Stage: c.stage}).Converts(); got != c.converts {
			t.Errorf("%s at %s: %v", c.kind, c.stage, got)
		}
	}
}

func TestBeginAndEnd(t *testing.T) {
	t.Parallel()
	now := time.Date(2027, 3, 2, 14, 10, 7, 5e8, time.UTC)
	j := &Journal{ID: NewID(now, "0.5.0"), Set: NewSet(now, "0.4.1"), Driver: &Driver{PID: 3}, WaitingFor: &Waiting{What: "backup"}}
	j.Begin(StageBackup, now)
	if j.ID != "sw-20270302T141007Z-0.5.0" || j.Set != "set-20270302T141007Z-0.4.1" || j.WaitingFor != nil ||
		!j.Since[StageBackup].Equal(now.Truncate(time.Second)) {
		t.Fatalf("%+v", j)
	}
	c := j.Clone()
	j.End(OutcomeReturned, CodeCutOff, "", now)
	if j.UnderWay() || j.Driver != nil || j.Result.Stage != StageBackup {
		t.Fatalf("%+v", j)
	}
	if !c.UnderWay() || c.Driver == nil {
		t.Fatalf("the copy changed with it: %+v", c)
	}
	same := *j
	same.Begin(StageConvert, now)
	if len(j.Since) != 1 || len(same.Since) != 2 {
		t.Errorf("a stage begun in a copy: %v, %v", j.Since, same.Since)
	}
}

type table map[int]proc.Info

func (p table) Get(pid int) (proc.Info, error) {
	if i, ok := p[pid]; ok {
		return i, nil
	}
	if pid == 99 || pid < 0 { // as macOS answers for the latter
		return proc.Info{}, errors.New("not to be told now")
	}
	return proc.Info{}, proc.ErrNotFound
}
func (p table) List() ([]proc.Info, error)          { return nil, nil }
func (p table) Signal(int, syscall.Signal) error    { return nil }
func (p table) KillGroup(int, syscall.Signal) error { return nil }

func TestWhoDrives(t *testing.T) {
	t.Parallel()
	procs := table{10: {PID: 10, Run: "a"}, 11: {PID: 11, Run: "b"}, 12: {PID: 12}, 14: {PID: 14, Run: "e", Ended: true}}
	self := Driver{PID: 10, Run: "a"}
	for name, c := range map[string]struct {
		d    *Driver
		want Holder
	}{
		"handed on":                       {nil, HandedOn},
		"this process":                    {&Driver{PID: 10, Run: "a"}, Own},
		"this process, no start noted":    {&Driver{PID: 10}, Own},
		"this pid at an earlier start":    {&Driver{PID: 10, Run: "z"}, Gone},
		"another that runs":               {&Driver{PID: 11, Run: "b"}, Running},
		"a pid another process has now":   {&Driver{PID: 11, Run: "z"}, Gone},
		"one whose start cannot be read":  {&Driver{PID: 12, Run: "z"}, Running},
		"one with no start noted, living": {&Driver{PID: 11}, Running},
		"one that ended":                  {&Driver{PID: 13, Run: "b"}, Gone},
		"one that ended and is not noted": {&Driver{PID: 14, Run: "e"}, Gone},
		"no process":                      {&Driver{}, Gone},
		"a pid below 0":                   {&Driver{PID: -7, Run: "b"}, Gone},
		"one that cannot be looked up":    {&Driver{PID: 99, Run: "b"}, Running},
	} {
		if got := (&Journal{Driver: c.d}).DrivenBy(procs, self); got != c.want {
			t.Errorf("%s: %v, want %v", name, got, c.want)
		}
	}
	if me := Self(proc.System()); me.PID != os.Getpid() || me.Run == "" {
		t.Errorf("this process is %+v", me)
	}
}

// Before its check has ended a switch has changed nothing: without a process
// that drives it, it stands in nothing's way.
func TestAJournalOfTheCheckStandsOnlyWhileItsDriverRuns(t *testing.T) {
	t.Parallel()
	self := Self(proc.System())
	runs, gone := &self, &Driver{PID: self.PID, Run: "another start"}
	path := newLayout(t).SwitchJournal()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	stands := func(j *Journal) bool {
		if err := Write(path, j); err != nil {
			t.Fatal(err)
		}
		return Current(path) != nil
	}
	for _, stage := range []string{StageFetch, StageCheck, StageBackup, StageKeeper, StageDone, "later"} {
		early := stage == StageFetch || stage == StageCheck
		for _, d := range []*Driver{runs, gone, nil} {
			j := &Journal{Kind: KindConversion, To: "0.5.0", Stage: stage, Driver: d}
			if got, want := stands(j), d == runs || !early; got != want {
				t.Errorf("at %s, driven by %+v: %v", stage, d, got)
			}
			if got, want := j.Undriven(), d != runs && !early; got != want {
				t.Errorf("at %s, driven by %+v: undriven %v", stage, d, got)
			}
			j.End(OutcomeReturned, "", "", time.Unix(0, 0))
			if stands(j) || j.Undriven() {
				t.Errorf("at %s, driven by %+v: it stands though it has ended", stage, d)
			}
		}
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if Current(path) != nil || (*Journal)(nil).Undriven() {
		t.Error("no journal stands")
	}
}

// aSet makes a data location as after a conversion, with the set of before.
func aSet(t *testing.T) (layout.Layout, string) {
	t.Helper()
	lay := newLayout(t)
	name := "set-20270302T141007Z-0.4.1"
	dir := lay.BackupSet(name)
	put(t, lay.DB(), "new db")
	put(t, lay.DB()+"-wal", "log")
	put(t, lay.DB()+"-shm", "index")
	put(t, lay.HostSettings(), "new host")
	put(t, lay.RulesSettings(), "new rules")
	put(t, lay.FolderSettings(), "not in the list")
	put(t, filepath.Join(dir, "files/state/nestbox.db"), "old db")
	put(t, filepath.Join(dir, "files/config/host.toml"), "old host")
	err := WriteList(dir, &List{ID: name, Files: []File{
		{Path: "state/nestbox.db", Stored: "files/state/nestbox.db", Mode: "0600"},
		{Path: "config/host.toml", Stored: "files/config/host.toml", Mode: "0640"},
	}, Absent: []string{"config/rules.toml", "never/there"}})
	if err != nil {
		t.Fatal(err)
	}
	return lay, name
}

func wantBefore(t *testing.T, lay layout.Layout, name string) {
	t.Helper()
	for path, want := range map[string]string{
		lay.DB(): "old db", lay.DB() + "-wal": "(none)", lay.DB() + "-shm": "(none)", lay.HostSettings(): "old host",
		lay.RulesSettings(): "(none)", lay.FolderSettings(): "not in the list",
	} {
		if got := text(t, path); got != want {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
	}
	if fi, err := os.Stat(lay.HostSettings()); err != nil || fi.Mode().Perm() != 0o640 {
		t.Errorf("host.toml: %v, %v", fi, err)
	}
	if _, err := os.Stat(lay.BackupSet(name)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the set is still there: %v", err)
	}
}

func TestPutBack(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
	if err := PutBack(lay, name); err != nil { // cut off before the result was written
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
}

// A set on a volume that is away is no set without a list: nothing is taken for put
// back.
func TestPutBackWithoutTheVolumeOfTheSet(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	volume := filepath.Join(t.TempDir(), "backups")
	if err := errors.Join(os.Rename(lay.DBBackups(), volume+".away"), os.Symlink(volume, lay.DBBackups())); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err == nil || !strings.Contains(err.Error(), lay.DBBackups()+" is a link to "+volume+", which is not there") {
		t.Errorf("%v", err)
	}
	if err := os.Rename(volume+".away", volume); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
}

// Cut off after a file was moved, it goes on with the rest.
func TestPutBackGoesOnWhereItStopped(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	stored := filepath.Join(lay.BackupSet(name), "files/state/nestbox.db")
	if err := os.Rename(stored, lay.DB()); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(lay.DB() + "-wal")
	_ = os.Remove(lay.DB() + "-shm")
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
}

// A file that cannot be moved leaves the list, so that it is tried again.
func TestPutBackThatFailsCanBeTriedAgain(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	if err := os.Remove(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(lay.HostSettings(), "in the way"), "")
	if err := PutBack(lay, name); err == nil {
		t.Fatal("a folder in the place of a file was no error")
	}
	if l, err := ReadList(lay.BackupSet(name)); l == nil || err != nil {
		t.Fatalf("the list is gone: %v", err)
	}
	if err := os.RemoveAll(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
}

func TestAnUnfinishedSetIsDeletedAndChangesNothing(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	if err := os.Remove(filepath.Join(lay.BackupSet(name), listName)); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	if text(t, lay.DB()) != "new db" || text(t, lay.DB()+"-wal") != "log" || text(t, lay.RulesSettings()) != "new rules" {
		t.Error("an unfinished set changed the data")
	}
	if _, err := os.Stat(lay.BackupSet(name)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("it is still there: %v", err)
	}
}

// A list that cannot be read, is of a later form or says nothing of files is
// no whole list; one that says there are no files is that of a host with nothing
// to save.
func TestAListThatIsNotWholeMovesNothing(t *testing.T) {
	t.Parallel()
	for list, usable := range map[string]bool{
		`{`:    false,
		`{}`:   false,
		`null`: false,
		`{"schema":2,"id":"SET","files":[],"absent":["config/rules.toml"]}`:   false,
		`{"schema":1,"id":"SET","absent":["config/rules.toml"]}`:              false,
		`{"schema":1,"id":"SET","files":null,"absent":["config/rules.toml"]}`: false,
		`{"schema":1,"id":"SET","files":[],"absent":["config/rules.toml"]}`:   true,
	} {
		lay, name := aSet(t)
		put(t, filepath.Join(lay.BackupSet(name), listName), strings.Replace(list, "SET", name, 1))
		if err := PutBack(lay, name); (err == nil) != usable {
			t.Errorf("%s: %v", list, err)
		}
		if _, err := os.Stat(lay.RulesSettings()); (err != nil) != usable {
			t.Errorf("%s: what was not there before: %v", list, err)
		}
		if _, err := os.Stat(lay.BackupSet(name)); (err != nil) != usable {
			t.Errorf("%s: the set: %v", list, err)
		}
	}
}

// One unusable entry makes the whole list unusable: nothing is moved.
func TestAListThatLeavesTheDataLocationMovesNothing(t *testing.T) {
	t.Parallel()
	for _, bad := range []string{`"/etc/x"`, `"../x"`, `"config/../../x"`, `""`, `"."`, `"./x"`} {
		for _, body := range []string{
			`{"schema":1,"id":"set-20270302T141007Z-0.4.1","files":[{"path":"state/nestbox.db","stored":"files/state/nestbox.db","mode":"0600"},{"path":` + bad + `,"stored":"files/config/host.toml","mode":"0600"}]}`,
			`{"schema":1,"id":"set-20270302T141007Z-0.4.1","files":[{"path":"state/nestbox.db","stored":` + bad + `,"mode":"0600"}]}`,
			`{"schema":1,"id":"set-20270302T141007Z-0.4.1","files":[{"path":"state/nestbox.db","stored":"files/state/nestbox.db","mode":"0600"}],"absent":[` + bad + `]}`,
		} {
			lay, name := aSet(t)
			put(t, filepath.Join(lay.BackupSet(name), listName), body)
			if err := PutBack(lay, name); err == nil {
				t.Errorf("%s was accepted", body)
			}
			if text(t, lay.DB()) != "new db" || text(t, lay.DB()+"-wal") != "log" {
				t.Errorf("%s: something was moved", body)
			}
		}
	}
	if err := PutBack(newLayout(t), "../state"); err == nil {
		t.Error("a name that is no set's was accepted")
	}
}

// A list that names one place twice, takes away what it puts back, or touches
// that by which it is put back, is refused when it is read and when it is
// written, before anything is moved.
func TestAListAgainstItselfMovesNothing(t *testing.T) {
	t.Parallel()
	db := File{Path: "state/nestbox.db", Stored: "files/state/nestbox.db", Mode: "0600"}
	host := File{Path: "config/host.toml", Stored: "files/config/host.toml", Mode: "0600"}
	twice, shared, longer := host, host, host
	twice.Stored, shared.Path, longer.Path = "files/other", "config/other.toml", "config//host.toml"
	list, journal := host, host
	list.Stored, journal.Path = listName, "state/switch.json"
	above := db
	above.Path = "state"
	for name, l := range map[string]List{
		"one place twice":     {Files: []File{db, host, twice}},
		"one copy twice":      {Files: []File{db, host, shared}},
		"a longer form":       {Files: []File{db, longer}},
		"the list itself":     {Files: []File{db, list}},
		"the journal":         {Files: []File{db, journal}},
		"what holds the sets": {Files: []File{host, above}},
		"it goes again":       {Files: []File{db, host}, Absent: []string{"config/host.toml"}},
		"its folder goes":     {Files: []File{db, host}, Absent: []string{"config"}},
		"the sets go":         {Files: []File{host}, Absent: []string{"state"}},
		"the lock goes":       {Files: []File{db}, Absent: []string{"state/switch.lock"}},
		"another set's list":  {ID: "set-20200101T000000Z-0.1.0", Files: []File{db}},
		"a mode of no digits": {Files: []File{db, {Path: "x", Stored: "files/x", Mode: "rw"}}},
	} {
		lay, set := aSet(t)
		if l.ID == "" {
			l.ID = set
		}
		if err := WriteList(lay.BackupSet(set), &l); err == nil {
			t.Errorf("%s: it was written", name)
		}
		l.Schema = ListSchema
		b, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(lay.BackupSet(set), listName), string(b))
		if err := PutBack(lay, set); err == nil {
			t.Errorf("%s: it was put back", name)
		}
		if text(t, lay.DB()) != "new db" || text(t, lay.HostSettings()) != "new host" || text(t, lay.DB()+"-wal") != "log" {
			t.Errorf("%s: something was moved", name)
		}
	}
}

func TestACopyThatIsNoFileMovesNothing(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	stored := filepath.Join(lay.BackupSet(name), "files/config/host.toml")
	if err := os.Remove(stored); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", stored); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err == nil || text(t, lay.DB()) != "new db" {
		t.Errorf("%v; the database holds %q", err, text(t, lay.DB()))
	}
}

// The write-ahead log goes before anything is put back, also where the
// database itself goes, and one that the set holds stays.
func TestTheWriteAheadLogGoesFirst(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	dir := lay.BackupSet(name)
	put(t, filepath.Join(dir, "files/state/nestbox.db-wal"), "old log")
	err := WriteList(dir, &List{ID: name, Files: []File{
		{Path: "state/nestbox.db-wal", Stored: "files/state/nestbox.db-wal", Mode: "0600"},
		{Path: "state/nestbox.db", Stored: "files/state/nestbox.db", Mode: "0600"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil || text(t, lay.DB()+"-wal") != "old log" || text(t, lay.DB()+"-shm") != "(none)" {
		t.Errorf("%v; the log holds %q", err, text(t, lay.DB()+"-wal"))
	}
	lay, name = aSet(t)
	if err := WriteList(lay.BackupSet(name), &List{ID: name, Absent: []string{"state/nestbox.db"}}); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil || text(t, lay.DB()) != "(none)" || text(t, lay.DB()+"-wal") != "(none)" {
		t.Errorf("%v; the log holds %q", err, text(t, lay.DB()+"-wal"))
	}
}

// Where the database is a link, its log lies beside the file that it leads to;
// one beside the link is from before it was made. Both go.
func TestTheWriteAheadLogOfADatabaseThatIsALinkGoes(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	to := filepath.Join(t.TempDir(), "elsewhere.db")
	if err := errors.Join(os.Rename(lay.DB(), to), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	put(t, to+"-wal", "log")
	put(t, to+"-shm", "index")
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	wantBefore(t, lay, name)
	if text(t, to) != "old db" || text(t, to+"-wal") != "(none)" || text(t, to+"-shm") != "(none)" {
		t.Errorf("where it leads: %q, its log %q, its index %q", text(t, to), text(t, to+"-wal"), text(t, to+"-shm"))
	}
}

// Where the set says that there was no database, a link made since goes alone:
// the database that it leads to is not the set's, and its log stays with it.
func TestWhatALinkMadeSinceLeadsToStays(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	dir := lay.BackupSet(name)
	put(t, filepath.Join(dir, "files/state/nestbox.db-wal"), "old log")
	if err := WriteList(dir, &List{ID: name, Files: []File{{Path: "state/nestbox.db-wal", Stored: "files/state/nestbox.db-wal", Mode: "0600"}},
		Absent: []string{"state/nestbox.db"}}); err != nil {
		t.Fatal(err)
	}
	to := filepath.Join(t.TempDir(), "elsewhere.db")
	put(t, to, "another")
	put(t, to+"-wal", "its log")
	if err := errors.Join(os.Remove(lay.DB()), os.Symlink(to, lay.DB())); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	if text(t, to) != "another" || text(t, to+"-wal") != "its log" {
		t.Errorf("where the link led: %q, its log %q", text(t, to), text(t, to+"-wal"))
	}
	if _, err := os.Lstat(lay.DB()); err == nil || text(t, lay.DB()+"-wal") != "old log" {
		t.Errorf("the link: %v, the log %q", err, text(t, lay.DB()+"-wal"))
	}
}

// What is left of a set that was put back, or never finished, and cannot be
// deleted, does not count as data that is not put back.
func TestALeftoverThatCannotBeDeletedIsNoFailure(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	shut := filepath.Join(lay.BackupSet(name), "shut")
	put(t, filepath.Join(shut, "x"), "")
	if err := os.Chmod(shut, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(shut, 0o700) })
	for range 2 {
		if err := PutBack(lay, name); err != nil || text(t, lay.DB()) != "old db" {
			t.Fatalf("%v; the database holds %q", err, text(t, lay.DB()))
		}
	}
}

func TestNoSetIsDroppedWithoutOneToKeep(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	for _, keep := range []string{"", "set-20990101T000000Z-0.9.0"} {
		if err := DropSets(lay, keep); err != nil {
			t.Fatal(err)
		}
		if l, err := ReadList(lay.BackupSet(name)); l == nil || err != nil {
			t.Fatalf("keeping %q deleted the set: %v", keep, err)
		}
	}
	put(t, filepath.Join(lay.BackupSet("set-20990101T000000Z-0.9.0"), listName), "{")
	if s, err := Sets(lay); len(s) != 1 || err == nil {
		t.Errorf("a list that cannot be read is passed over without a word: %v, %v", s, err)
	}
}

func TestATimeThatIsNullIsNone(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "switch.json")
	put(t, path, `{"schema":1,"stage":"keeper","since":{"backup":null}}`)
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if j.Begin(StageStart, clock.Real().Now()); len(j.Since) != 1 {
		t.Errorf("since: %v", j.Since)
	}
}

// A settings file that is a link to a file of the user's keeps its link.
func TestPutBackThroughALink(t *testing.T) {
	t.Parallel()
	lay, name := aSet(t)
	own := filepath.Join(t.TempDir(), "mine", "host.toml") // its folder is gone
	if err := os.Remove(lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(own, lay.HostSettings()); err != nil {
		t.Fatal(err)
	}
	if err := PutBack(lay, name); err != nil {
		t.Fatal(err)
	}
	if dest, _ := os.Readlink(lay.HostSettings()); dest != own || text(t, own) != "old host" {
		t.Errorf("the link names %q, the file holds %q", dest, text(t, own))
	}
}

func TestSetsNewestFirstAndDropped(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	if s, err := Sets(lay); len(s) != 0 || err != nil {
		t.Fatalf("%v, %v", s, err)
	}
	for _, n := range []string{"set-20270102T000000Z-0.4.1", "set-20270302T000000Z-0.5.0"} {
		if err := os.MkdirAll(lay.BackupSet(n), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := WriteList(lay.BackupSet(n), &List{ID: n}); err != nil {
			t.Fatal(err)
		}
	}
	put(t, filepath.Join(lay.BackupSet("set-20270402T000000Z-0.6.0"), "files/x"), "") // unfinished
	put(t, filepath.Join(lay.DBBackups(), "nestbox-20270401.db"), "a daily copy")
	sets, err := Sets(lay)
	if err != nil || len(sets) != 2 || sets[0].Name != "set-20270302T000000Z-0.5.0" {
		t.Fatalf("%+v, %v", sets, err)
	}
	if err := DropSets(lay, sets[0].Name); err != nil {
		t.Fatal(err)
	}
	var left []string
	entries, _ := os.ReadDir(lay.DBBackups())
	for _, e := range entries {
		left = append(left, e.Name())
	}
	// The one begun later is not this switch's to delete.
	if !slices.Equal(left, []string{"nestbox-20270401.db", "set-20270302T000000Z-0.5.0", "set-20270402T000000Z-0.6.0"}) {
		t.Errorf("left: %v", left)
	}
}

// Whoever puts data back waits until the process that converted has let the
// lock go.
func TestTheLockIsWaitedFor(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	held, err := Lock(context.Background(), clock.Real(), lay)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fsx.TryLock(lay.SwitchLock()); !errors.Is(err, fsx.ErrLocked) {
		t.Fatalf("a held lock gave %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		release, err := Lock(ctx, clock.Real(), lay)
		if err == nil {
			release()
		}
		got <- err
	}()
	select {
	case err := <-got:
		t.Fatalf("the lock was not waited for: %v", err)
	case <-clock.Real().NewTimer(50 * time.Millisecond).C():
	}
	held()
	if err := <-got; err != nil {
		t.Fatal(err)
	}
	held, err = Lock(context.Background(), clock.Real(), lay)
	if err != nil {
		t.Fatal(err)
	}
	defer held()
	cancel()
	if _, err := Lock(ctx, clock.Real(), lay); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait that was given up gave %v", err)
	}
}

// A lock that is held is no reason against a switch; one that can never be taken
// is, and a full disk, on which its file cannot be made, has a code of its own.
func TestWhyTheLockCannotBeTaken(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	if err := CheckLock(lay); err != nil {
		t.Error(err)
	}
	held, err := Lock(context.Background(), clock.Real(), lay)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckLock(lay); err != nil {
		t.Errorf("held: %v", err)
	}
	held()
	if err := errors.Join(os.Remove(lay.SwitchLock()), os.Mkdir(lay.SwitchLock(), 0o700)); err != nil {
		t.Fatal(err)
	}
	if err := CheckLock(lay); logx.CodeOf(err) != CodeNotRecorded || !strings.Contains(err.Error(), lay.SwitchLock()) {
		t.Errorf("a folder in its place: %v", err)
	}
	full := &fs.PathError{Op: "open", Path: lay.SwitchLock(), Err: syscall.ENOSPC}
	if err := lockRefused(full); logx.CodeOf(err) != CodeNoSpace || !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("a full disk: %v, %s", err, logx.CodeOf(err))
	}
}

// The journal of an update without a conversion, in the two stages that only it
// has: any version that reads this form can find a host there.
func TestTheJournalOfAnUpdateThatWaitsKeepsItsForm(t *testing.T) {
	t.Parallel()
	for name, waits := range map[string]bool{"switch-warden.json": false, "switch-services.json": true} {
		path := filepath.Join(t.TempDir(), name)
		put(t, path, string(sample(t, name)))
		j, err := Read(path)
		if err != nil {
			t.Fatal(err)
		}
		if !j.Begun() || j.Converts() || j.WaitsIdle() != waits || j.Trial.Seconds != 120 || (j.Trial.EndsAt == nil) != waits {
			t.Errorf("%s is read as %+v, %+v", name, j, j.Trial)
		}
		if err := Write(path, j); err != nil {
			t.Fatal(err)
		}
		if got := text(t, path); compact(t, []byte(got)) != compact(t, sample(t, name)) {
			t.Errorf("%s was written as\n%s", name, got)
		}
	}
}

// The stages of a switch stand in the log beside what its conversion did, and
// neither what reads the conversions nor what keeps the last two is misled.
func TestTheLogOfTheSwitchesHoldsTheStages(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	clk := clocktest.New(time.Date(2027, 3, 2, 14, 10, 12, 0, time.UTC))
	step := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	run := func(id, kind string, converts bool) {
		t.Helper()
		j := &Journal{ID: id, Caller: CallerUpdate, Kind: kind, From: "0.5.0", To: "0.5.1", Trial: &Trial{Attempts: 1}}
		j.Begin(StageBackup, clk.Now())
		step(NoteStage(lay, clk, j))
		if converts {
			step(WriteRecord(lay, clk, id, "0.5.1", []Line{{What: "waits", Entries: 1}}))
		}
		step(NoteFailure(lay, clk, j, Failure{Stage: StageStart, Code: CodeStartFailed, Detail: "no hello"}))
		j.End(OutcomeReturned, CodeStartFailed, "no hello", clk.Now())
		step(NoteEnd(lay, clk, j))
	}
	run("sw-1", KindConversion, true)
	run("sw-2", KindRolling, false)
	run("sw-3", KindConversion, true)
	if id, lines, err := LastConversion(lay); id != "sw-3" || len(lines) != 1 || err != nil {
		t.Errorf("the last conversion: %s, %+v, %v", id, lines, err)
	}
	if lines, err := ReadRecord(lay, "sw-1"); len(lines) != 1 || err != nil {
		t.Errorf("the one before: %+v, %v", lines, err)
	}
	log := text(t, lay.SwitchLog())
	for _, want := range []string{`"op":"switch.stage"`, `"op":"switch.fail"`, `"op":"switch.end"`} {
		if strings.Count(log, want) != 3 {
			t.Errorf("%s stands %d times in\n%s", want, strings.Count(log, want), log)
		}
	}
	run("sw-4", KindConversion, true)
	if log = text(t, lay.SwitchLog()); strings.Contains(log, "sw-1") || strings.Contains(log, "sw-2") || strings.Count(log, "sw-3") < 4 {
		t.Errorf("after one more conversion:\n%s", log)
	}
}

func TestTheLogOfTheSwitchesHoldsTheLastTwoConversions(t *testing.T) {
	t.Parallel()
	lay := newLayout(t)
	clk := clocktest.New(time.Date(2027, 3, 2, 14, 10, 12, 0, time.UTC))
	if got, err := ReadRecord(lay, "sw-1"); err != nil || len(got) != 0 {
		t.Errorf("no log: %v %v", got, err)
	}
	write := func(id, version string, lines ...Line) {
		t.Helper()
		if err := WriteRecord(lay, clk, id, version, lines); err != nil {
			t.Fatal(err)
		}
	}
	read := func(id string) []Line {
		t.Helper()
		got, err := ReadRecord(lay, id)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	at := clk.Now()
	first := []Line{{At: at, Version: "0.5.0", What: "holds", Entries: 3},
		{At: at, Version: "0.5.0", What: "config/host.toml", Entry: "at", Text: "The time is gone.", Tell: true}}
	write("sw-1", "0.5.0", first...)
	put(t, lay.SwitchLog(), text(t, lay.SwitchLog())+"not a record\n"+`{"v":1,"op":"switch.stage","cid":"sw-1","msg":"another line of the switch"}`+"\n")
	if got := read("sw-1"); !slices.Equal(got, first) {
		t.Errorf("read %+v", got)
	}
	if told := Told(first); !slices.Equal(told, first[1:]) {
		t.Errorf("told %+v", told)
	}
	on := func(what, entry string, tell bool) Line {
		return Line{What: what, Entry: entry, Text: entry, Tell: tell}
	}
	if told := Told([]Line{on("a", "1", true), on("b", "2", false), on("b", "3", true), on(OnCommands, "update", true)}); !slices.Equal(told,
		[]Line{on(OnCommands, "update", true), on("a", "1", true), on("b", "3", true)}) {
		t.Errorf("what a command does otherwise is not told first: %+v", told)
	}

	// The conversions of one switch by way of several releases are one.
	write("sw-2", "0.6.0", Line{What: "waits", Entries: 1})
	write("sw-2", "0.7.0", Line{What: "waits", Entry: "4", Text: "Dropped."})
	if got := read("sw-1"); !slices.Equal(got, first) {
		t.Errorf("the conversion before: %+v", got)
	}
	if got := read("sw-2"); len(got) != 2 || got[0].Version != "0.6.0" || got[1].Entry != "4" {
		t.Errorf("by way: %+v", got)
	}
	if !strings.Contains(text(t, lay.SwitchLog()), "another line of the switch") {
		t.Error("another line of a kept switch is gone")
	}

	write("sw-3", "0.8.0", Line{What: "waits", Entries: 2})
	if s := text(t, lay.SwitchLog()); strings.Contains(s, "sw-1") || strings.Contains(s, "not a record") {
		t.Errorf("the oldest conversion is still there:\n%s", s)
	}
	if len(read("sw-2")) != 2 || len(read("sw-3")) != 1 {
		t.Errorf("the last two: %+v %+v", read("sw-2"), read("sw-3"))
	}

	if err := os.Remove(lay.SwitchLog()); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(lay.SwitchLog(), "x"), "a folder in its place")
	if err := WriteRecord(lay, clk, "sw-4", "0.9.0", first); err == nil {
		t.Error("a record that cannot be written passes")
	}
}
