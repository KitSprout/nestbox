package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

// killed is a host on which an install of 1.1.0 that drove the switch was
// killed in stage: the system service is stopped, and the journal names a
// process that no longer runs. Later stages left what the earlier ones did.
func killed(t *testing.T, stage string, change func(m *host, j *switchlog.Journal)) *host {
	t.Helper()
	m := placed(t, layout.Linux)
	m.sh.loaded = false
	m.converts(targetOK)
	b, _ := os.ReadFile(m.self)
	if err := fsx.EnsureDir(m.lay.NestboxDir("1.1.0")); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.NestboxExe("1.1.0"), string(b))
	j := &switchlog.Journal{ID: "sw-20261212T080000Z-1.1.0", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion,
		From: "1.0.0", To: "1.1.0", OnFailure: switchlog.OnFailureReport, Set: "set-20261212T080000Z-1.0.0",
		Driver: &switchlog.Driver{PID: 1 << 30, Run: "gone"}}
	j.Begin(stage, m.clk.Now().Add(-time.Hour))
	if change != nil {
		change(m, j)
	}
	if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	return m
}

// saved writes the copy of the stored data that the switch j made, complete or
// not, and converted the conversion that followed it.
func (m *host) saved(j *switchlog.Journal, complete bool) {
	m.t.Helper()
	dir := m.lay.BackupSet(j.Set)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		m.t.Fatal(err)
	}
	m.write(filepath.Join(dir, "host.toml"), dataBefore)
	if !complete {
		return
	}
	if err := switchlog.WriteList(dir, &switchlog.List{ID: j.Set, Files: []switchlog.File{{Path: "config/host.toml", Stored: "host.toml",
		Mode: "0600"}}, Absent: []string{addedFile}}); err != nil {
		m.t.Fatal(err)
	}
}

func (m *host) converted() {
	m.write(m.lay.HostSettings(), dataConverted)
	m.write(filepath.Join(m.lay.Data, addedFile), "")
}

// Whatever stage an install that drove the switch was killed in, the next one
// finds the stored data whole and brings the host to its version.
//
//gate:slow installs in every case, each recording its steps
func TestTheNextInstallSettlesASwitchThatWasCutOffInAnyStage(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stage  string
		change func(m *host, j *switchlog.Journal)
		says   string // what install says of it, "" for nothing
		goesOn bool   // the switch goes on under its own name
	}{
		"check":                  {stage: switchlog.StageCheck},
		"backup, nothing copied": {stage: switchlog.StageBackup},
		"backup, half copied": {stage: switchlog.StageBackup, change: func(m *host, j *switchlog.Journal) { m.saved(j, false) },
			says: "the stored data is as it was before it"},
		"convert": {stage: switchlog.StageConvert, change: func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() },
			says: "the stored data is as it was before it"},
		"keeper, the link not moved": {stage: switchlog.StageKeeper, change: func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() },
			says: "the stored data is as it was before it"},
		"keeper, the link moved": {stage: switchlog.StageKeeper, goesOn: true,
			change: func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted(); m.point("1.1.0") }},
		"keeper, handed on": {stage: switchlog.StageKeeper, goesOn: true,
			change: func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted(); m.point("1.1.0"); j.Driver = nil }},
		"keeper, nothing converted": {stage: switchlog.StageKeeper,
			change: func(m *host, j *switchlog.Journal) { j.Kind, j.Set = switchlog.KindRolling, "" }},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := killed(t, c.stage, c.change)
			st, ended, err := m.changing(context.Background())
			if ended || err != nil {
				t.Fatal(ended, err)
			}
			if c.goesOn {
				// A rerun: the step of the system service starts the keeper.
				if st.Pending != "sw-20261212T080000Z-1.1.0" || m.journal().Driver != nil || m.journal().Result != nil {
					t.Fatalf("pending %q, the journal %+v", st.Pending, m.journal())
				}
				_ = m.keeperTakes()
				if err := afterSystemService(context.Background(), st); err != nil {
					t.Fatal(err)
				}
			} else if id := m.journal().ID; id != "sw-20261212T090000Z-1.1.0" {
				t.Errorf("the journal is that of %s", id)
			}
			m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
			m.wantLink("1.1.0")
			m.wantData(dataConverted)
			if c.says == "" && strings.Contains(m.warn.String(), "cut off") || !strings.Contains(m.warn.String(), c.says) {
				t.Errorf("install says\n%s", m.warn)
			}
		})
	}
}

// The command that a person types is the version before's: it takes the switch
// to its end instead of undoing it.
func TestARerunOfTheVersionBeforeGoesOnWithACutOffSwitchThatConvertsNothing(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageKeeper, func(_ *host, j *switchlog.Journal) { j.Kind, j.Set = switchlog.KindRolling, "" })
	m.cfg.Version, m.cfg.Self = "1.0.0", m.lay.NestboxExe("1.0.0")
	st, ended, err := m.changing(context.Background())
	if !ended || err != nil {
		t.Fatal(ended, err)
	}
	m.wantLink("1.1.0")
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if st.Report.Version != "1.1.0" || m.out.String() != "nestbox 1.1.0 is installed.\n" {
		t.Errorf("%+v\n%s", st.Report, m.out)
	}
}

func TestASwitchCutOffAtItsEndIsEnded(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageDone, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() })
	m.cfg.Version = "1.1.0"
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	m.wantLink("1.1.0")
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	m.wantData(dataConverted)
}

// self is this test process as another process sees it.
func runningDriver(t *testing.T) (*switchlog.Driver, func()) {
	t.Helper()
	cmd := exec.Command("sleep", "60")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	stop := func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }
	t.Cleanup(stop)
	return &switchlog.Driver{PID: cmd.Process.Pid}, stop
}

func TestAnInstallIsRefusedWhileAnotherSwitchRuns(t *testing.T) {
	t.Parallel()
	d, _ := runningDriver(t)
	m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted(); j.Driver = d })
	_, err := m.change()
	if e := switchError(t, err); e.Code != switchlog.CodeRunning || e.Reason != "a switch to nestbox 1.1.0 is under way (convert)" {
		t.Errorf("the error is %+v", e)
	}
	m.wantData(dataConverted)
}

// An update of the warden's that is still fetched, or waits in its check for a job, has
// changed nothing: an install takes its place. One of another install does not give way.
func TestAnInstallTakesThePlaceOfAnUpdateThatHasChangedNothing(t *testing.T) {
	t.Parallel()
	for _, stage := range []string{switchlog.StageFetch, switchlog.StageCheck} {
		for _, caller := range []string{switchlog.CallerAutomatic, switchlog.CallerUpdate, switchlog.CallerInstall} {
			m := placed(t, layout.Linux)
			j := &switchlog.Journal{ID: "sw-warden", Caller: caller, Kind: switchlog.KindRolling, From: "1.0.0", To: "1.0.5",
				OnFailure: switchlog.OnFailureReturn, Driver: keeperDriver()}
			j.Begin(stage, m.clk.Now())
			if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
				t.Fatal(err)
			}
			m.keeperWorks()
			_, err := m.change()
			got, _ := switchlog.Read(m.lay.SwitchJournal())
			if caller == switchlog.CallerInstall {
				if e := switchError(t, err); e.Code != switchlog.CodeRunning || got.ID != j.ID {
					t.Errorf("beside another install at %s: %+v, the journal of %s", stage, e, got.ID)
				}
				continue
			}
			if err != nil || got == nil || got.ID == j.ID || got.Result == nil || got.Result.Outcome != switchlog.OutcomeDone {
				t.Errorf("beside one %s at %s: %v, the journal %+v", caller, stage, err, got)
			}
		}
	}
}

// handsOver writes to where install tells its steps, and does something once it puts the
// program in its place.
type handsOver struct{ do func() }

func (h *handsOver) Write(b []byte) (int, error) {
	if h.do != nil && strings.HasPrefix(string(b), "Placing") {
		h.do()
		h.do = nil
	}
	return len(b), nil
}

// The warden hands its update to the keeper while an install puts its program in place:
// from then on the journal is the keeper's, and the install is refused.
func TestAnInstallThatMeetsTheHandOverOfAnUpdateIsRefused(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	j := &switchlog.Journal{ID: "sw-warden", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.0.5",
		Set: "set-20261212T080000Z-1.0.0", OnFailure: switchlog.OnFailureReturn, Driver: keeperDriver()}
	j.Begin(switchlog.StageCheck, m.clk.Now())
	m.putJournal(j)
	m.keeperWorks()
	h := &handsOver{do: func() {
		n := j.Clone()
		n.Begin(switchlog.StageConvert, m.clk.Now())
		m.putJournal(n)
	}}
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: h, Report: outcome.Report{Version: m.cfg.Version}}}
	defer st.Program().DropOwn()
	_, err := st.ChangeVersion(context.Background())
	if e := switchError(t, err); h.do != nil || e.Code != switchlog.CodeRunning {
		t.Fatalf("the hand-over came: %v; %+v", h.do == nil, e)
	}
	if got, _ := switchlog.Read(m.lay.SwitchJournal()); got == nil || got.ID != j.ID || got.Stage != switchlog.StageConvert || got.Result != nil {
		t.Errorf("the journal is %+v", got)
	}
}

// A set that cannot be put back whole: no warden is started on the half of it,
// and the journal has no result, so that a later start tries again.
func TestDataThatCannotBePutBackWholeStartsNothingOfAVersionThatDoesNotReadTheJournal(t *testing.T) {
	t.Parallel()
	for from, starts := range map[string]bool{"0.4.0": false, "1.0.0": true} {
		m := placed(t, layout.Linux)
		m.sh.onLoad = nil
		j := &switchlog.Journal{ID: "sw-1", Kind: switchlog.KindConversion, From: from, To: "1.1.0", Set: "set-1"}
		j.Begin(switchlog.StageConvert, m.clk.Now())
		m.saved(j, true)
		// A folder that is not empty stands where the file goes.
		if err := errors.Join(os.Remove(m.lay.HostSettings()), os.MkdirAll(filepath.Join(m.lay.HostSettings(), "x"), 0o700)); err != nil {
			t.Fatal(err)
		}
		m.sh.loaded = false
		st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: m.warn, WasUp: true}}
		err := st.GoBack(context.Background(), j, switchlog.CodeConvertFailed, errors.New("it failed"))
		if e := switchError(t, err); !e.Half || e.InPlace {
			t.Errorf("%s: the error is %+v", from, e)
		}
		if j.Result != nil || m.sh.loaded != starts {
			t.Errorf("%s: result %v, started %v", from, j.Result, m.sh.loaded)
		}
	}
}

// installEnv makes this test binary an install of its own, killed by a test:
// the JSON of its layout and the program it installs.
const installEnv = "NBSET_INSTALL"

type killedInstall struct {
	Layout layout.Layout
	Self   string
}

func runInstallIfAsked() {
	b := os.Getenv(installEnv)
	if b == "" {
		return
	}
	var k killedInstall
	if err := json.Unmarshal([]byte(b), &k); err != nil {
		panic(err)
	}
	st := &state{Change: hostswitch.Change{Out: os.Stdout, Warn: os.Stderr, Cfg: config.Config{Layout: k.Layout, Self: k.Self, Version: "1.1.0", Clock: clock.Real(),
		Platform: fakePlatform{&sysservice.Fake{}}, Forms: func(context.Context) (config.DataForms, error) { return config.DataForms{State: config.DataOlder}, nil }}}}
	_, err := st.ChangeVersion(context.Background())
	panic(err)
}

// An install killed while the new version's program converts: the program ends
// with it, and the next install puts the stored data back and goes on.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAKilledInstallTakesItsConvertingProgramWithIt(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.sh.loaded = false
	m.converts(targetHangs)
	b, _ := json.Marshal(killedInstall{m.lay, m.self})
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe)
	cmd.Env = append(os.Environ(), installEnv+"="+string(b))
	var said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &said, &said
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if !m.untilConverted() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("the install did not come to its conversion:\n%s", said.String())
	}
	if _, err := fsx.TryLock(m.lay.SwitchLock()); !errors.Is(err, fsx.ErrLocked) {
		t.Errorf("the converting program does not hold the lock: %v", err)
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	// The next install waits for the lock on its own clock.
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				m.clk.Advance(time.Millisecond)
				_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
			}
		}
	}()
	m.converts(targetOK)
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	contains(t, m.warn.String(), "A switch to nestbox 1.1.0 was cut off; the stored data is as it was before it.")
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	if b, _ := os.ReadFile(filepath.Join(m.lay.BackupSet(m.journal().Set), "files", "config", "host.toml")); string(b) != dataBefore {
		t.Errorf("the copy was made of %q", b)
	}
}

// A journal that cannot be read for the moment says nothing of the data: install
// changes nothing, and the journal stays.
func TestAJournalThatCannotBeReadForTheMomentStopsInstall(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true) })
	path := m.lay.SwitchJournal()
	if err := errors.Join(os.Remove(path), os.Symlink(path, path)); err != nil {
		t.Fatal(err)
	}
	if _, err := m.change(); err == nil || !strings.Contains(err.Error(), "nothing was changed: the journal of the last switch of versions cannot be read for now: ") {
		t.Fatalf("install: %v", err)
	}
	m.wantLink("1.0.0")
	if to, err := os.Readlink(path); err != nil || to != path {
		t.Errorf("the journal is moved: %q, %v", to, err)
	}
}

// A journal that cannot be read, damaged or of a later version, keeps no
// install from its work: it is moved aside, and the copies stay.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAJournalThatCannotBeReadIsMovedAside(t *testing.T) {
	t.Parallel()
	for _, text := range []string{`{"schema":1,`, `{"schema":2,"stage":"convert"}`} {
		m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true) })
		m.write(m.lay.SwitchJournal(), text)
		if _, err := m.change(); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
		m.wantLink("1.1.0")
		if b, err := os.ReadFile(m.lay.SwitchJournal() + ".unreadable"); string(b) != text {
			t.Errorf("%s is kept as %q, %v", text, b, err)
		}
		if !hostswitch.FileExists(m.lay.BackupSet("set-20261212T080000Z-1.0.0")) {
			t.Errorf("%s: the copy is gone", text)
		}
	}
}
