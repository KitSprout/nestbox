package switching

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// sample is a file of testdata, the same byte for byte in every version that
// reads or writes it.
func sample(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func sameJSON(t *testing.T, got, want []byte) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatalf("%v in %s", err, got)
	}
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestTheJournalIsReadAndWrittenInItsForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "switch.json")
	if err := os.WriteFile(path, sample(t, "switch.json"), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 3, 2, 14, 10, 7, 0, time.UTC)
	made := &Journal{ID: NewID(at, "0.5.0"), Caller: CallerUpdate, Kind: KindConversion, From: "0.4.1", To: "0.5.0",
		OnFailure: OnFailureReturn, Set: SetName(at, "0.4.1"),
		Extensions: []Extension{{Name: "notes", Version: "1.2.0", Problems: []string{"interface 1 is not served by this version"}}},
		AskedBy:    &AskedBy{Type: AskedSession, Folder: "web", Session: "6f0c1f0e-6f5b-4a57-9d0e-2f1f5d1c7a10", Address: "mini/web/2"},
		Driver:     &Driver{PID: 812, Run: "0b7e6c1e-52a4-4f0a-9a53-6c1f7c1c9a44:2291"}}
	made.Begin(StageBackup, at)
	made.Begin(StageConvert, at.Add(5*time.Second+300*time.Millisecond))
	made.Begin(StageKeeper, at.Add(8*time.Second))
	for what, one := range map[string]*Journal{"read": j, "made here": made} {
		if err := Write(path, one); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(what)
		sameJSON(t, b, sample(t, "switch.json"))
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, %v", fi.Mode(), err)
	}
	if !j.Under() || j.Ended() {
		t.Error("a journal without a result is a switch under way")
	}
}

func TestWhatAnotherVersionWroteStaysInTheJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "switch.json")
	const in = `{"schema":1,"new_first":[1,2],"id":"sw-1","caller":"update","kind":"rolling","from":"0.5.0","to":"0.6.0",
		"stage":"warden","since":{"warden":"2027-03-02T14:10:07Z"},"asked_by":{"type":"terminal","tty":"ttys001"},
		"trial":{"seconds":600,"attempts":1,"ends_at":"2027-03-02T14:20:07Z","more":true},"driver":{"pid":7,"run":"a:1","host":"x"},
		"new_last":{"a":null}}`
	if err := os.WriteFile(path, []byte(in), 0o600); err != nil {
		t.Fatal(err)
	}
	j, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	j.Begin(StageKeeper, time.Date(2027, 3, 2, 14, 30, 0, 0, time.UTC))
	j.Driver = &Driver{PID: 9, Run: "a:2"}
	if err := Write(path, j); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(path)
	sameJSON(t, b, []byte(`{"schema":1,"id":"sw-1","caller":"update","kind":"rolling","from":"0.5.0","to":"0.6.0",
		"stage":"keeper","since":{"warden":"2027-03-02T14:10:07Z","keeper":"2027-03-02T14:30:00Z"},
		"asked_by":{"type":"terminal","tty":"ttys001"},
		"trial":{"seconds":600,"attempts":1,"ends_at":"2027-03-02T14:20:07Z","more":true},"driver":{"pid":9,"run":"a:2"},
		"new_first":[1,2],"new_last":{"a":null}}`))
	j.Driver = nil
	j.End(OutcomeReturned, CodeCutOff, "it stopped", time.Date(2027, 3, 2, 14, 31, 0, 0, time.UTC))
	if err := Write(path, j); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(path)
	if bytes.Contains(b, []byte("driver")) || !bytes.Contains(b, []byte(`"stage": "keeper",
    "code": "cut_off",`)) {
		t.Errorf("%s", b)
	}
	if again, err := Read(path); err != nil || again.Under() || again.Result.Outcome != OutcomeReturned {
		t.Errorf("%+v, %v", again, err)
	}
}

func TestAJournalThatCannotBeReadOrWrittenSaysSo(t *testing.T) {
	dir := t.TempDir()
	if j, err := Read(filepath.Join(dir, "none.json")); j != nil || err != nil || j.Under() {
		t.Errorf("no journal: %v, %v", j, err)
	}
	for _, text := range []string{`{}`, `null`, `{"schema":2,"id":"sw-1","stage":"convert"}`} {
		other := filepath.Join(dir, "other.json")
		if err := os.WriteFile(other, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if j, err := Read(other); logx.CodeOf(err) != CodeNotRecorded || j != nil {
			t.Errorf("%s is read as %+v, %v", text, j, err)
		}
	}
	bad := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(bad, []byte(`{"id": `), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(bad); logx.CodeOf(err) != CodeNotRecorded || !errors.Is(err, ErrDamaged) {
		t.Errorf("a broken journal: %v", err)
	}
	later := filepath.Join(dir, "later.json")
	if err := os.WriteFile(later, []byte(`{"schema": 2, "id": "sw-1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(later); logx.CodeOf(err) != CodeNotRecorded || !errors.Is(err, ErrDamaged) {
		t.Errorf("a journal of a later form: %v", err)
	}
	// A folder stands for a file that cannot be read now: what it holds is
	// not known.
	if _, err := Read(dir); logx.CodeOf(err) != CodeNotRecorded || errors.Is(err, ErrDamaged) {
		t.Errorf("a journal that is not read: %v", err)
	}
	if err := Write(filepath.Join(bad, "switch.json"), &Journal{}); logx.CodeOf(err) != CodeNotRecorded {
		t.Errorf("a journal under a file: %v", err)
	}
}

func TestAnExtensionWithoutProblemsAndANullTimeAreRead(t *testing.T) {
	b, err := json.Marshal(Extension{Name: "a", Version: "1.0.0"})
	if err != nil || string(b) != `{"name":"a","version":"1.0.0","problems":[]}` {
		t.Errorf("%s, %v", b, err)
	}
	var j Journal
	if err := json.Unmarshal([]byte(`{"schema":1,"stage":"backup","since":{"backup":null}}`), &j); err != nil || j.Stage != StageBackup {
		t.Errorf("%+v, %v", j, err)
	}
}

func TestASwitchOfClaudeCodeAloneIsNoneOfNestbox(t *testing.T) {
	if (&Journal{Kind: KindClaude, Stage: "canary"}).Under() {
		t.Error("a switch of Claude Code alone counts as one of nestbox")
	}
}

type table map[int]proc.Info

func (p table) Get(pid int) (proc.Info, error) {
	if i, ok := p[pid]; ok {
		return i, nil
	}
	if pid == 99 {
		return proc.Info{}, errors.New("too many open files")
	}
	if pid <= 0 { // as macOS answers for them
		return proc.Info{}, errors.New("invalid argument")
	}
	return proc.Info{}, proc.ErrNotFound
}
func (p table) List() ([]proc.Info, error)          { return nil, nil }
func (p table) Signal(int, syscall.Signal) error    { return nil }
func (p table) KillGroup(int, syscall.Signal) error { return nil }

func TestADriverIsNamedByItsPidAndItsStart(t *testing.T) {
	me := os.Getpid()
	p := table{me: {PID: me, Run: "b:5"}, 7: {PID: 7, Run: "b:9"}, 8: {PID: 8}, 5: {PID: 5, Run: "b:3", Ended: true}}
	for what, c := range map[string]struct {
		d    *Driver
		want DriverState
	}{
		"handed on":                          {nil, DriverNone},
		"this process":                       {&Driver{PID: me, Run: "b:5"}, DriverSelf},
		"this pid at an earlier boot":        {&Driver{PID: me, Run: "a:5"}, DriverEnded},
		"another that runs":                  {&Driver{PID: 7, Run: "b:9"}, DriverRuns},
		"a pid another process has now":      {&Driver{PID: 7, Run: "b:8"}, DriverEnded},
		"ended, its parent has not noted it": {&Driver{PID: 5, Run: "b:3"}, DriverEnded},
		"no pid":                             {&Driver{Run: "b:3"}, DriverEnded},
		"a pid below 0":                      {&Driver{PID: -7, Run: "b:9"}, DriverEnded},
		"one that cannot be looked up now":   {&Driver{PID: 99, Run: "b:3"}, DriverRuns},
		"gone":                               {&Driver{PID: 6, Run: "b:9"}, DriverEnded},
		"without its start, one that lives":  {&Driver{PID: 7}, DriverRuns},
		"a process whose start is not known": {&Driver{PID: 8, Run: "b:1"}, DriverRuns},
	} {
		if got := DriverOf(p, c.d); got != c.want {
			t.Errorf("%s: %v, want %v", what, got, c.want)
		}
	}
	self, err := Self(proc.System())
	if err != nil || self.PID != me || !strings.ContainsAny(self.Run, ":.") {
		t.Errorf("this process: %+v, %v", self, err)
	}
	if got := DriverOf(proc.System(), &self); got != DriverSelf {
		t.Errorf("this process by the system's table: %v", got)
	}
}

// Before its check has ended a switch has changed nothing: without a process
// that drives it, it stands in nothing's way.
func TestAJournalOfTheCheckStandsOnlyWhileItsDriverRuns(t *testing.T) {
	procs := table{812: {PID: 812, Run: "a"}}
	runs, gone, other := &Driver{PID: 812, Run: "a"}, &Driver{PID: 813, Run: "a"}, &Driver{PID: 812, Run: "b"}
	for _, stage := range []string{StageFetch, StageCheck, StageBackup, StageKeeper, StageDone, "later"} {
		early := stage == StageFetch || stage == StageCheck
		for _, d := range []*Driver{runs, gone, other, nil} {
			j := &Journal{Kind: KindConversion, To: "0.5.0", Stage: stage, Driver: d}
			if got, want := j.Stands(procs), d == runs || !early; got != want {
				t.Errorf("at %s, driven by %+v: %v", stage, d, got)
			}
			if got, want := j.Undriven(procs), d != runs && !early; got != want {
				t.Errorf("at %s, driven by %+v: undriven %v", stage, d, got)
			}
			j.End(OutcomeReturned, "", "", time.Unix(0, 0))
			if j.Stands(procs) || j.Undriven(procs) {
				t.Errorf("at %s, driven by %+v: it stands though it has ended", stage, d)
			}
		}
	}
	if j := (*Journal)(nil); j.Stands(procs) || j.Undriven(procs) {
		t.Error("no journal stands")
	}
}
