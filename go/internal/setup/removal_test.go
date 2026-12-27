package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/setup/purging"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// keeperPID is the process of a keeper that drives a switch.
const keeperPID = 700

func keeperDriver() *switchlog.Driver { return &switchlog.Driver{PID: keeperPID, Run: "k"} }

// switching is a host on which install set 1.0.0 up, with a switch to 1.1.0 at
// stage that driver drives. A driver with the pid of the keeper runs, holds the
// keeper's lock and ends when the system service is stopped; without one the
// system service is stopped too.
func switching(t *testing.T, env layout.Env, stage string, driver *switchlog.Driver) *host {
	t.Helper()
	m := newHost(t, env)
	m.cfg.EntryText = []byte("what the entry is\n")
	m.mustRun()
	m.sh.onLoad = nil
	if err := fsx.EnsureDir(m.lay.NestboxDir("1.1.0")); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.NestboxExe("1.1.0"), "nestbox program of 1.1.0")
	m.goesTo(stage, driver)
	m.sh.loaded = false
	if driver != nil && driver.PID == keeperPID {
		m.keeperWorks()
	} else {
		m.cfg.Procs = coretest.NewFakeProc()
	}
	return m
}

// goesTo writes the journal of a switch from 1.0.0 to 1.1.0 at stage.
func (m *host) goesTo(stage string, driver *switchlog.Driver) *switchlog.Journal {
	m.t.Helper()
	j := &switchlog.Journal{ID: "sw-20261212T080000Z-1.1.0", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.1.0",
		Set: "set-20261212T080000Z-1.0.0", Driver: driver}
	j.Begin(stage, m.clk.Now())
	m.putJournal(j)
	return j
}

func (m *host) putJournal(j *switchlog.Journal) {
	m.t.Helper()
	if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
		m.t.Error(err)
	}
}

// ends writes the result of the switch in the journal.
func (m *host) ends(outcome, code string) {
	m.t.Helper()
	j := m.journal()
	j.End(outcome, code, "", m.clk.Now())
	m.putJournal(j)
}

// keeperWorks has a keeper run under the system service.
func (m *host) keeperWorks() {
	m.t.Helper()
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: keeperPID, UID: 1, Run: "k"})
	release, err := fsx.TryLock(m.lay.KeeperLock())
	if err != nil {
		m.t.Fatal(err)
	}
	m.cfg.Procs, m.sh.loaded = procs, true
	m.sh.onStop = func() { procs.Remove(keeperPID); release() }
}

// converting makes the database another version's, and keeps the copy that the
// switch made of it where copied says so.
func (m *host) converting(copied bool) {
	m.t.Helper()
	if copied {
		set := "set-20261212T080000Z-1.0.0"
		dir := m.lay.BackupSet(set)
		b, err := os.ReadFile(m.lay.DB())
		if err := errors.Join(err, os.MkdirAll(dir, 0o700), os.WriteFile(filepath.Join(dir, "nestbox.db"), b, 0o600)); err != nil {
			m.t.Fatal(err)
		}
		if err := switchlog.WriteList(dir, &switchlog.List{ID: set, Files: []switchlog.File{{Path: "state/nestbox.db", Stored: "nestbox.db", Mode: "0600"}}}); err != nil {
			m.t.Fatal(err)
		}
	}
	m.write(m.lay.DB(), "another version's")
}

// waiting runs uninstall while the clock goes on, and calls at with the time
// that has passed whenever it waits. It returns that time at the end.
func (m *host) waiting(opt UninstallOptions, at func(waited time.Duration), lines ...string) (out string, waited time.Duration, err error) {
	m.t.Helper()
	waited = m.goesOn(func() { out, err = m.uninstall(opt, lines...) }, at)
	return out, waited, err
}

// goesOn runs run while the clock goes on: by ten seconds each time that run
// sleeps until its next look, and not while it works. The deadline of a wait
// that it has set is no sleep: it stands also while run works.
func (m *host) goesOn(run func(), at func(waited time.Duration)) (waited time.Duration) {
	m.t.Helper()
	began := m.clk.Now()
	ended := make(chan struct{})
	go func() { defer close(ended); run() }()
	for {
		select {
		case <-ended:
			return m.clk.Now().Sub(began)
		default:
		}
		if next, armed := m.clk.Next(); !armed || next.Sub(m.clk.Now()) > entryPollInterval {
			_ = clock.Sleep(context.Background(), clock.Real(), 100*time.Microsecond)
			continue
		}
		if at != nil {
			at(m.clk.Now().Sub(began))
		}
		m.clk.Advance(10 * time.Second)
	}
}

func (m *host) wantRemoved(removed bool) {
	m.t.Helper()
	if got := m.sh.count("systemctl --user disable --now") > 0; got != removed {
		m.t.Errorf("the system service was removed: %v, want %v", got, removed)
	}
	if _, err := os.Lstat(m.lay.Shortcut()); (err != nil) != removed {
		m.t.Errorf("the link is gone: %v, want %v", err != nil, removed)
	}
}

const saysWaiting = "Waiting for the switch to nestbox 1.1.0 to end (convert).\n"

// uninstall asks first and settles a switch that was cut off only after a yes.
// What it asks is read from the copy where the switch has changed the records
// already; what stays is of one version.
//
//gate:slow installs twice, each recording its steps
func TestUninstallSettlesASwitchAfterItsQuestion(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, nil)
	m.converting(true)
	if out, err := m.uninstall(UninstallOptions{}, "n"); err != nil || !strings.HasSuffix(out, "Continue? [y/N] Not uninstalled.\n") {
		t.Fatalf("after a no: %v\n%s", err, out)
	}
	if b, _ := os.ReadFile(m.lay.DB()); string(b) != "another version's" || m.journal().Result != nil {
		t.Error("the switch was settled after a no")
	}
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err != nil || strings.Count(out, "Continue?") != 1 || !strings.Contains(out, "nestbox is uninstalled.") ||
		!strings.Contains(out, "A switch to nestbox 1.1.0 was cut off; the stored data is as it was before it.\n") {
		t.Errorf("after a yes: %v\n%s", err, out)
	}
	m.wantRemoved(true)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	if rows := m.rows(""); len(rows) == 0 || rows[stepSystemService] != "" {
		t.Errorf("the records that stay are %v", rows)
	}

	// One that runs is waited for as long as it gets on.
	m = switching(t, layout.Linux, switchlog.StageBackup, keeperDriver())
	out, waited, err := m.waiting(UninstallOptions{}, func(waited time.Duration) {
		switch waited {
		case 19 * time.Minute:
			m.goesTo(switchlog.StageConvert, keeperDriver())
		case 38 * time.Minute:
			m.wantRemoved(false)
			m.ends(switchlog.OutcomeReturned, switchlog.CodeConvertFailed)
		}
	}, "y")
	if err != nil || waited < 38*time.Minute || !strings.Contains(out, "Waiting for the switch to nestbox 1.1.0 to end (backup).\n") {
		t.Errorf("one that runs: %v after %s\n%s", err, waited, out)
	}
	m.wantRemoved(true)
}

// Uninstall waits for a switch that another install drives, and settles it when
// that is killed, so that the data that stays is of one version.
func TestUninstallSettlesASwitchFirst(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, nil)
	m.goesTo(switchlog.StageConvert, &switchlog.Driver{PID: 812, Run: "a"})
	m.converting(true)
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
	m.cfg.Procs = procs
	out, waited, err := m.waiting(UninstallOptions{}, func(waited time.Duration) {
		if waited == time.Minute {
			m.wantRemoved(false)
			procs.Remove(812)
		}
	}, "y")
	if err != nil || waited < time.Minute || waited > 2*time.Minute || strings.Count(out, saysWaiting) != 1 {
		t.Errorf("%v after %s\n%s", err, waited, out)
	}
	m.wantRemoved(true)
	m.wantLink("1.0.0")
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
}

// The wait for a switch that runs has an end, and then nothing is removed: 20
// minutes in one stage, and in a conversion 15 more for each release on the way.
//
//gate:slow installs twice, each recording its steps
func TestUninstallRemovesNothingWhereASwitchIsNotSettled(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		byWay []string
		limit time.Duration
		says  string
	}{{nil, 20 * time.Minute, "20 minutes"}, {[]string{"1.0.5", "1.0.6"}, 50 * time.Minute, "50 minutes"}} {
		m := switching(t, layout.Linux, switchlog.StageBackup, keeperDriver())
		_, waited, err := m.waiting(UninstallOptions{}, func(waited time.Duration) {
			if waited == 5*time.Minute { // each stage has its own time
				j := m.goesTo(switchlog.StageConvert, keeperDriver())
				j.ByWay = c.byWay
				m.putJournal(j)
			}
		}, "y")
		want := "the switch was not settled (to 1.1.0, convert): it did not get on within " + c.says + "; see ~/.local/share/nestbox/logs/keeper.jsonl"
		if !errors.Is(err, ErrNotSettled) || err.Error() != want || waited < 5*time.Minute+c.limit || waited > 6*time.Minute+c.limit {
			t.Errorf("%v after %s", err, waited)
		}
		m.wantRemoved(false)
	}
}

// A keeper that runs and does not take a switch up has two minutes for it. Then
// uninstall stops it and settles the switch itself; the system service runs
// again until it is removed.
//
//gate:slow installs twice, each recording its steps
func TestUninstallSettlesASwitchThatTheKeeperDoesNotTake(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	m.goesTo(switchlog.StageConvert, nil)
	m.converting(true)
	var starts int
	m.sh.onLoad = func() {
		starts++
		if j := m.journal(); j.Result == nil {
			t.Errorf("the keeper that starts finds %+v", j)
		}
	}
	out, waited, err := m.waiting(UninstallOptions{}, nil, "y")
	if err != nil || waited != 2*time.Minute || strings.Count(out, saysWaiting) != 1 || strings.Count(out, "Continue?") != 1 || starts != 1 {
		t.Errorf("%v after %s, started %d times\n%s", err, waited, starts, out)
	}
	m.wantRemoved(true)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	if m.sh.count("systemctl --user stop") == 0 {
		t.Errorf("the keeper was not stopped before the data was put back: %q", m.sh.calls)
	}

	// Data that cannot be put back: nothing is removed, and it runs again.
	m = switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	m.goesTo(switchlog.StageConvert, nil)
	m.converting(true)
	if err := errors.Join(os.Remove(m.lay.DB()), os.MkdirAll(filepath.Join(m.lay.DB(), "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.waiting(UninstallOptions{}, nil, "y"); !errors.Is(err, ErrNotSettled) || !m.sh.loaded {
		t.Errorf("%v, runs %v", err, m.sh.loaded)
	}
	m.wantRemoved(false)
}

// Stored data that cannot be put back: nothing is removed, and what was stopped
// for it runs again.
func TestAnUninstallThatCannotSettleASwitchLeavesNestboxRunning(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, nil)
	m.converting(true)
	m.sh.loaded = true // the keeper has just ended and is started again by its manager
	if err := errors.Join(os.Remove(m.lay.DB()), os.MkdirAll(filepath.Join(m.lay.DB(), "x"), 0o700)); err != nil {
		t.Fatal(err)
	}
	out, _, err := m.waiting(UninstallOptions{}, nil, "y")
	if !errors.Is(err, ErrNotSettled) || !strings.Contains(err.Error(), "putting the stored data back") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(false)
	if !m.sh.loaded || m.sh.count("systemctl --user stop") == 0 {
		t.Errorf("nestbox runs: %v; %q", m.sh.loaded, m.sh.calls)
	}
}

// A switch that waits for idle folders ends with the services: it is not waited
// for.
func TestUninstallDoesNotWaitForASwitchThatWaitsForIdleFolders(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		m := switching(t, layout.Linux, switchlog.StageServices, keeperDriver())
		j := m.goesTo(switchlog.StageServices, keeperDriver())
		j.Kind, j.Set, j.WaitingFor = switchlog.KindRolling, "", &switchlog.Waiting{What: switchlog.WaitIdle, Folders: []string{"web"}}
		m.putJournal(j)
		out, waited, err := m.waiting(UninstallOptions{Purge: purge}, nil, "y")
		if err != nil || waited != 0 || strings.Contains(out, "Waiting") {
			t.Errorf("--purge %v: %v after %s\n%s", purge, err, waited, out)
		}
		m.wantRemoved(true)
	}
}

// uninstall --purge is the way out where a keeper tries for ever: it waits for
// a while, says so and removes everything.
//
//gate:slow installs three times, each recording its steps
func TestPurgeIsNotRefusedForASwitchThatNeverEnds(t *testing.T) {
	t.Parallel()
	for name, driver := range map[string]*switchlog.Driver{"driven": keeperDriver(), "not taken up": nil} {
		m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
		m.goesTo(switchlog.StageConvert, driver)
		m.converting(false)
		out, waited, err := m.waiting(UninstallOptions{Purge: true}, func(time.Duration) { m.wantRemoved(false) }, "y")
		if err != nil || waited != 2*time.Minute || fileExists(m.lay.Data) {
			t.Errorf("%s: %v after %s\n%s", name, err, waited, out)
		}
		m.wantRemoved(true)
		for _, want := range []string{"Continue?", saysWaiting, "warning: the switch was not settled (to 1.1.0, convert): it did not end within 2 minutes; nestbox is stopped and its data deleted all the same\n", "warning: the records of what install wrote cannot be read", "nestbox and its data are deleted.\n"} {
			if strings.Count(out, want) != 1 {
				t.Errorf("%s: not once %q in\n%s", name, want, out)
			}
		}
		if m.sh.count("systemctl --user start") != 0 {
			t.Errorf("%s: the system service was started beside the switch", name)
		}
	}

	// A keeper that ends and starts for ever does not begin the wait anew.
	m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	m.converting(true)
	procs := m.cfg.Procs.(*coretest.FakeProc)
	stop, off := m.sh.onStop, false
	m.sh.onStop = func() {}
	out, waited, err := m.waiting(UninstallOptions{Purge: true}, func(waited time.Duration) {
		if off = !off; off {
			m.goesTo(switchlog.StageConvert, nil)
			procs.Remove(keeperPID)
		} else {
			m.goesTo(switchlog.StageConvert, keeperDriver())
			procs.Add(proc.Info{PID: keeperPID, UID: 1, Run: "k"})
		}
		if waited >= 110*time.Second {
			m.sh.onStop = stop
		}
	}, "y")
	if err != nil || waited > 2*time.Minute || fileExists(m.lay.Data) {
		t.Errorf("a keeper that comes and goes: %v after %s\n%s", err, waited, out)
	}
}

// asked is a service manager that is asked at the moment of Ctrl+C: press ends the
// command, and the question, cut off, ends with err.
type asked struct {
	Platform
	press   func()
	err     error
	removes int
}

func (p *asked) Running(context.Context) (bool, error) { p.press(); return false, p.err }

func (p *asked) Remove(ctx context.Context) error { p.removes++; return p.Platform.Remove(ctx) }

// Ctrl+C while uninstall asks the service manager whether a keeper will take a
// switch up ends uninstall: it is no answer, and nothing is removed.
//
//gate:slow installs four times, each recording its steps
func TestCtrlCAtTheLookForASwitchEndsUninstall(t *testing.T) {
	t.Parallel()
	for _, purge := range []bool{false, true} {
		for says, cut := range map[string]error{"told as cut off": context.Canceled, "taken for a no": nil} {
			m := switching(t, layout.Linux, switchlog.StageConvert, nil)
			m.converting(true)
			ctx, press := context.WithCancel(context.Background())
			p := &asked{Platform: m.cfg.Platform, press: press, err: cut}
			m.cfg.Platform = p
			out, err := m.uninstallIn(ctx, UninstallOptions{Purge: purge}, "y")
			if !errors.Is(err, context.Canceled) || errors.Is(err, ErrNotSettled) || strings.Contains(out, "warning:") {
				t.Errorf("purge %v, %s: %v\n%s", purge, says, err, out)
			}
			if m.wantRemoved(false); p.removes != 0 || !fileExists(m.lay.DB()) {
				t.Errorf("purge %v, %s: it went on", purge, says)
			}
		}
	}
}

// A purge puts no data back that goes anyway: beside a switch that was cut off
// and that no keeper takes up it waits for nothing. Without records it says what
// may remain, finds start at boot by its file, and deletes the entry's folder
// only where it shows that it is nestbox's.
//
//gate:slow installs twice, each recording its steps
func TestAPurgeWithoutRecordsDeletesOnlyWhatIsNestboxs(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		text  string // the CLAUDE.md of the default entry
		boot  bool
		stays bool
	}{
		"nestbox's own entry":         {"what the entry is\n", true, false},
		"a folder that is the user's": {"my own notes\n", false, true},
	} {
		m := switching(t, layout.MacOS, switchlog.StageConvert, nil)
		m.converting(false)
		boot := ""
		for _, f := range m.svc.Files((&state{cfg: m.cfg}).systemServiceSpec()) {
			if !f.Restorable {
				boot = f.Path
			}
		}
		if err := os.MkdirAll(m.lay.Entry, 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(filepath.Join(m.lay.Entry, "CLAUDE.md"), c.text)
		if c.boot {
			m.write(boot, "x")
		}
		out, waited, err := m.waiting(UninstallOptions{Purge: true}, nil, "y")
		if err != nil || waited != 0 || fileExists(m.lay.Data) || fileExists(m.lay.Entry) != c.stays || fileExists(boot) {
			t.Errorf("%s: %v after %s, the entry stays %v, start at boot stays %v\n%s", name, err, waited, fileExists(m.lay.Entry), fileExists(boot), out)
		}
		if strings.Contains(out, "turns off start at boot") != c.boot || strings.Contains(out, "nestbox-entry (nothing says that nestbox created it)") != c.stays ||
			!strings.Contains(out, ": the Remote Control consent and the entry folder's trust\n") {
			t.Errorf("%s: it says\n%s", name, out)
		}
	}
}

// The question of an uninstall reads the records from the copy the switch made
// where the database is another version's by now, and a purge goes by them.
//
//gate:slow installs once, recording its steps, and uninstalls twice
func TestTheRecordsAreReadFromTheCopyWhereTheDatabaseIsConverted(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	place := filepath.Join(m.home, "mine")
	if err := os.Mkdir(place, 0o755); err != nil {
		t.Fatal(err)
	}
	m.cfg.Entry, m.cfg.Procs = place, coretest.NewFakeProc()
	m.mustRun()
	m.sh.onLoad, m.sh.loaded = nil, false
	m.goesTo(switchlog.StageConvert, nil)
	m.converting(true)
	out, err := m.uninstall(UninstallOptions{Purge: true}, "n")
	if err != nil || !strings.Contains(out, "Kept: the entry folder ~/mine (not created by nestbox)") {
		t.Errorf("%v\n%s", err, out)
	}
	if left, _ := os.ReadDir(m.lay.BackupSet("set-20261212T080000Z-1.0.0")); len(left) != 2 {
		t.Errorf("the copy now holds %v", left)
	}
	if out, err = m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil || fileExists(m.lay.Data) || !fileExists(place) || strings.Contains(out, "warning") {
		t.Errorf("%v\n%s", err, out)
	}
	if _, consent := m.globalDoc()["remoteDialogSeen"]; consent {
		t.Error("the consent that install wrote is still there")
	}
}

// A switch can end at the later version, whose own program then knows the
// records.
//
//gate:slow installs four times, each recording its steps
func TestASwitchThatEndsAtTheLaterVersionLeavesNothingToInstallOrUninstall(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		purge  bool
		driver *switchlog.Driver
		says   string
	}{
		"uninstall":                     {false, keeperDriver(), "nestbox 1.1.0 runs now. Run 'nestbox uninstall' again to uninstall it"},
		"uninstall --purge":             {true, keeperDriver(), "nestbox 1.1.0 runs now. Run 'nestbox uninstall --purge' again to uninstall it"},
		"uninstall, cut off at the end": {false, nil, "nestbox 1.1.0 is in place now. Run 'nestbox uninstall' again to uninstall it"},
	} {
		m := switching(t, layout.Linux, switchlog.StageDone, c.driver)
		out, _, err := m.waiting(UninstallOptions{Purge: c.purge}, func(waited time.Duration) {
			if waited == 10*time.Second {
				m.point("1.1.0")
				m.ends(switchlog.OutcomeDone, "")
			}
		}, "y")
		if err == nil || err.Error() != c.says || errors.Is(err, ErrNotSettled) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
		m.wantLink("1.1.0")
		m.wantRemoved(false)
	}
	// Install, which a person types as the version before's, ends such a switch
	// too and does nothing else.
	m := switching(t, layout.Linux, switchlog.StageDone, nil)
	if err := m.run(); err != nil || m.out.String() != "nestbox 1.1.0 is installed.\n" {
		t.Errorf("install: %v\n%s", err, m.out)
	}
	m.wantLink("1.1.0")
}

// onQuestion is the input of a command whose question something happens at.
type onQuestion struct {
	answers *strings.Reader
	first   func()
}

func (q *onQuestion) Read(p []byte) (int, error) {
	if q.first != nil {
		q.first()
		q.first = nil
	}
	return q.answers.Read(p)
}

// record writes a row of install's records.
func (m *host) record(name, value string) {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := (records{db: db, clk: m.clk}).put(context.Background(), name, value); err != nil {
		m.t.Fatal(err)
	}
}

// A switch can begin while the question stands. The records are then not those
// that the question was asked by, and what they say now is asked again where it
// differs.
//
//gate:slow installs twice, each recording its steps
func TestUninstallLooksForASwitchAgainAfterItsQuestion(t *testing.T) {
	t.Parallel()
	ask := func(m *host, opt UninstallOptions, answers string, first func()) (string, error) {
		var said bytes.Buffer
		cfg := m.cfg
		cfg.Terminal, cfg.Out, cfg.Err, cfg.In = true, &said, &said, &onQuestion{strings.NewReader(answers), first}
		err := Uninstall(context.Background(), cfg, opt)
		return said.String(), err
	}
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.Procs = coretest.NewFakeProc()
	out, err := ask(m, UninstallOptions{}, "y\n", func() { // cut off at once
		m.sh.onLoad, m.sh.loaded = nil, false
		m.goesTo(switchlog.StageConvert, nil)
		m.converting(true)
	})
	if err != nil || strings.Count(out, "Continue?") != 1 || !strings.Contains(out, "the stored data is as it was before it.\n") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(true)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)

	m = newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.Procs = coretest.NewFakeProc()
	out, err = ask(m, UninstallOptions{Purge: true}, "y\nn\n", func() { // settled with another entry in the records
		m.keeperWorks()
		m.goesTo(switchlog.StageConvert, keeperDriver())
		go func() {
			m.clk.BlockUntil(1)
			m.record("entry_dir", `{"path":"`+filepath.Join(m.home, "mine")+`","created":false}`)
			m.ends(switchlog.OutcomeReturned, switchlog.CodeConvertFailed)
			m.clk.Advance(time.Second)
		}()
	})
	if err != nil || strings.Count(out, "Continue?") != 2 || !strings.Contains(out, "~/mine (not created by nestbox)") ||
		!strings.HasSuffix(out, "Not uninstalled.\n") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(false)
}

// A journal that cannot be read for the moment says nothing of the data that
// stays: uninstall changes nothing. A purge says so and goes on.
//
//gate:slow installs once, recording its steps, and uninstalls twice
func TestAJournalThatCannotBeReadForTheMomentStopsUninstallButNoPurge(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	path := m.lay.SwitchJournal()
	if err := errors.Join(os.Remove(path), os.Symlink(path, path)); err != nil {
		t.Fatal(err)
	}
	const says = "the journal of the last switch of versions cannot be read for now: "
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err == nil || !strings.HasPrefix(err.Error(), "nothing was changed: "+says) || out != "" {
		t.Errorf("uninstall: %v\n%s", err, out)
	}
	m.wantRemoved(false)
	out, waited, err := m.waiting(UninstallOptions{Purge: true}, nil, "y")
	if err != nil || waited != 0 || fileExists(m.lay.Data) || !strings.Contains(out, "warning: "+says) ||
		!strings.Contains(out, "; nestbox is stopped and its data deleted all the same\n") {
		t.Errorf("--purge: %v after %s\n%s", err, waited, out)
	}
	m.wantRemoved(true)
}

// A purge that was cut off while it deleted is run again on what it left.
//
//gate:slow installs twice, each recording its steps
func TestAPurgeThatWasCutOffIsRunAgain(t *testing.T) {
	t.Parallel()
	for name, left := range map[string]func(m *host){
		"without the records": func(m *host) { _ = os.RemoveAll(filepath.Dir(m.lay.DB())) },
		"with the journal":    func(m *host) { _ = os.Remove(m.lay.DB()); _ = os.RemoveAll(m.lay.DBBackups()) },
	} {
		m := switching(t, layout.Linux, switchlog.StageConvert, nil)
		if err := errors.Join(os.RemoveAll(m.lay.Entry), os.RemoveAll(filepath.Dir(m.lay.KeeperLock())), os.Remove(m.lay.Shortcut())); err != nil {
			t.Fatal(err)
		}
		left(m)
		if out, _, err := m.waiting(UninstallOptions{Purge: true}, nil, "y"); err != nil || fileExists(m.lay.Data) || fileExists(m.lay.Entry) {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
	}
}

// An install finds a keeper that runs and does not take a switch up, as after an
// install that was killed while it asked: it leaves it to the keeper for a
// while, then stops it and settles the switch itself.
func TestInstallSettlesASwitchThatTheKeeperDoesNotTake(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stage   string
		change  func(m *host, j *switchlog.Journal)
		version string // of the program that installs
	}{
		"not begun": {switchlog.StageBackup, func(*host, *switchlog.Journal) {}, "1.1.0"},
		"converted": {switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() }, "1.1.0"},
		"by the program in place, which goes on with it": {switchlog.StageKeeper,
			func(_ *host, j *switchlog.Journal) { j.Kind, j.Set = switchlog.KindRolling, "" }, "1.0.0"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := killed(t, c.stage, func(m *host, j *switchlog.Journal) { j.Driver, j.Caller = nil, switchlog.CallerUpdate; c.change(m, j) })
			if c.version == "1.0.0" {
				m.cfg.Version, m.cfg.Self = "1.0.0", m.lay.NestboxExe("1.0.0")
			}
			found := m.journal()
			release, err := fsx.TryLock(m.lay.KeeperLock())
			if err != nil {
				t.Fatal(err)
			}
			m.sh.loaded = true
			stops := 0
			m.sh.onStop = func() {
				if stops++; stops > 1 { // before the data is put back
					if d := m.journal().Driver; d == nil || d.PID != os.Getpid() {
						t.Errorf("the switch is settled while its driver is %+v", d)
					}
					return
				}
				if j := m.journal(); !sameState(j, found) {
					t.Errorf("the switch was settled beside the keeper: %+v", j)
				}
				release()
			}
			waited := m.goesOn(func() { _, err = m.change() }, nil)
			if err != nil || waited != 2*time.Minute || stops == 0 || !m.sh.loaded {
				t.Errorf("%v after %s, stopped %d times, runs %v", err, waited, stops, m.sh.loaded)
			}
			contains(t, m.warn.String(), "Waiting for the switch to nestbox 1.1.0 to end ("+c.stage+").\n")
			m.wantLink("1.1.0")
			m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
		})
	}
}

// Whoever holds the stored data without an end does not hold install up without
// an end.
func TestTheWaitForTheStoredDataHasAnEnd(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() })
	release, err := fsx.TryLock(m.lay.SwitchLock())
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	m.goesOn(func() { _, err = m.change() }, nil)
	if err == nil || !strings.HasSuffix(err.Error(), "another program has worked on it for 20 minutes") {
		t.Error(err)
	}
	m.wantData(dataConverted)
}

// A purge goes by the records until everything they name is gone: wherever it is
// cut off, the next one deletes what the first was to delete and no more. The
// folder at the default place of the entry is the user's here.
//
//gate:slow installs six times, each recording its steps
func TestAPurgeCutOffAfterAnyStepDeletesNothingElseWhenItIsRunAgain(t *testing.T) {
	t.Parallel()
	steps := []struct {
		name string
		do   func(m *host) error
	}{
		{"the stop", func(*host) error { return nil }},
		{"the entry", func(m *host) error { return os.RemoveAll(filepath.Join(m.home, "mine")) }},
		{"the contents", func(m *host) error { return purging.Contents(m.lay, purging.Look(m.lay)) }},
		{"the database", func(m *host) error { return os.Remove(m.lay.DB()) }},
		{"the link", func(m *host) error { return os.Remove(m.lay.Shortcut()) }},
		{"the program", func(m *host) error { return os.RemoveAll(m.lay.NestboxVersions()) }},
	}
	for last := range steps {
		m := newHost(t, layout.Linux)
		m.cfg.EntryText = []byte("what the entry is\n")
		m.cfg.Entry = filepath.Join(m.home, "mine")
		m.mustRun()
		theirs := filepath.Join(m.lay.DefaultEntry(), "notes.md")
		if err := os.MkdirAll(m.lay.DefaultEntry(), 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(theirs, "the user's")
		m.sh.loaded = false
		for _, s := range steps[:last+1] {
			if err := s.do(m); err != nil {
				t.Fatal(err)
			}
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		if err != nil || fileExists(m.lay.Data) || fileExists(m.cfg.Entry) || !fileExists(theirs) {
			t.Errorf("after %s: %v, the entry is there: %v, the user's file: %v\n%s", steps[last].name, err, fileExists(m.cfg.Entry), fileExists(theirs), out)
		}
		if _, err := os.Lstat(m.lay.Shortcut()); err == nil {
			t.Errorf("after %s the link is still there", steps[last].name)
		}
	}
}

// What cannot be deleted stops a purge before its records and its command go.
//
//gate:slow installs twice, each recording its steps
func TestAPurgeThatFailsIsFinishedByTheNextOne(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root deletes where the mode forbids it")
	}
	for name, at := range map[string]func(m *host) string{
		"the entry":         func(m *host) string { return filepath.Join(m.home, "mine", "in") },
		"the data location": func(m *host) string { return filepath.Join(m.lay.Extensions(), "in") },
	} {
		m := newHost(t, layout.Linux)
		m.cfg.EntryText = []byte("what the entry is\n")
		m.cfg.Entry = filepath.Join(m.home, "mine")
		m.mustRun()
		theirs := filepath.Join(m.lay.DefaultEntry(), "notes.md")
		stuck := at(m)
		if err := errors.Join(os.MkdirAll(m.lay.DefaultEntry(), 0o700), os.MkdirAll(stuck, 0o700), os.WriteFile(filepath.Join(stuck, "f"), nil, 0o600),
			os.WriteFile(theirs, nil, 0o600), os.Chmod(stuck, 0o500)); err != nil {
			t.Fatal(err)
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		if err == nil || !strings.HasSuffix(err.Error(), "; run 'nestbox uninstall --purge' to finish it") || strings.Contains(out, "are deleted") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		if _, err := os.Lstat(m.lay.Shortcut()); err != nil || !fileExists(m.lay.DB()) || !fileExists(m.lay.Bin()) {
			t.Errorf("%s: the link, the records or the program are gone", name)
		}
		if err := os.Chmod(stuck, 0o700); err != nil {
			t.Fatal(err)
		}
		if out, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil || fileExists(m.lay.Data) || fileExists(m.cfg.Entry) || !fileExists(theirs) {
			t.Errorf("%s, again: %v, the entry is there: %v, the user's file: %v\n%s", name, err, fileExists(m.cfg.Entry), fileExists(theirs), out)
		}
	}
}

// A switch that began just before the stop is cut off by it: the data that stays
// is of one version all the same.
func TestASwitchThatTheStopOfAnUninstallCutsOffIsSettled(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.cfg.Procs = coretest.NewFakeProc()
	m.sh.onLoad = nil
	m.sh.onStop = func() {
		m.sh.onStop = nil
		m.goesTo(switchlog.StageConvert, &switchlog.Driver{PID: 812, Run: "a"})
		m.converting(true)
	}
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err != nil || !strings.HasSuffix(out, "nestbox is uninstalled. Your data is kept; run 'nestbox uninstall --purge' to delete it.\n"+
		"A switch to nestbox 1.1.0 was cut off; the stored data is as it was before it.\n") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(true)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	if rows := m.rows(""); len(rows) == 0 || rows[stepSystemService] != "" || m.sh.loaded {
		t.Errorf("the records that stay are %v, nestbox runs: %v", rows, m.sh.loaded)
	}
}

// Beside a journal that cannot be used a purge reads what it can: a database of
// a later form does not refuse it.
func TestAPurgeGoesOnBesideAJournalAndADatabaseOfALaterVersion(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	lay := m.lay
	lay.Data = filepath.Join(m.home, "later")
	db, err := store.Open(lay, store.Options{Reader: 2, Version: "2.0.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Close(), os.Rename(lay.DB(), m.lay.DB())); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.SwitchJournal(), `{"schema":2,"stage":"convert"}`)
	if out, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil || fileExists(m.lay.Data) ||
		!strings.Contains(out, "warning: the records of what install wrote cannot be read") {
		t.Errorf("%v\n%s", err, out)
	}
}

// A host whose database is gone, with no copy of it, is uninstalled all the same,
// and its data location gets no new one.
func TestUninstallOfAHostWhoseDatabaseIsGone(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	copies, _ := fsx.Match(m.lay.DBBackups(), "*.db")
	for _, p := range append(copies, m.lay.DB(), m.lay.DB()+"-wal", m.lay.DB()+"-shm") {
		_ = os.Remove(p)
	}
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err != nil || fileExists(m.lay.DB()) || !strings.Contains(out, "warning: the records of what install wrote cannot be read") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(true)
}

// Where a copy of the lost database is there, the records come from it.
func TestUninstallOfAHostWhoseDatabaseIsGoneTakesTheCopy(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	err = db.BackupIfDue()
	db.Close()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{m.lay.DB(), m.lay.DB() + "-wal", m.lay.DB() + "-shm"} {
		_ = os.Remove(p)
	}
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err != nil || strings.Contains(out, "cannot be read") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(true)
}

// A lost database whose copies may not be read is not taken for one that never was,
// neither by an uninstall nor by an install.
func TestCopiesThatMayNotBeReadStopUninstallAndInstall(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root reads every folder")
	}
	m := newHost(t, layout.Linux)
	entry := place(t, nil)
	m.withEntry(entry)
	m.mustRun()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	err = db.BackupIfDue()
	db.Close()
	vault := filepath.Join(t.TempDir(), "vault")
	to := filepath.Join(vault, "backups")
	t.Cleanup(func() { _ = os.Chmod(vault, 0o700) })
	if err := errors.Join(err, os.Mkdir(vault, 0o700), os.Rename(m.lay.DBBackups(), to), os.Symlink(to, m.lay.DBBackups()), os.Chmod(vault, 0)); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{m.lay.DB(), m.lay.DB() + "-wal", m.lay.DB() + "-shm"} {
		_ = os.Remove(p)
	}
	says := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.Contains(err.Error(), m.lay.DBBackups()+", cannot be read") || !strings.Contains(err.Error(), "chmod u+rwx") {
			t.Errorf("%s: %v", what, err)
		}
		if fileExists(m.lay.DB()) || !fileExists(m.lay.Bin()) {
			t.Errorf("%s: a new database, or the program is gone", what)
		}
	}
	for _, purge := range []bool{false, true} {
		_, err := m.uninstall(UninstallOptions{Purge: purge}, "y")
		says("uninstall", err)
	}
	m.cfg.Entry = ""
	says("install", m.run())
	if err := os.Chmod(vault, 0o700); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	if got := m.entryRecord(); got.Path != entry {
		t.Errorf("the entry is at %s", got.Path)
	}
}

// A keeper that takes a switch up and ends at once, again and again, does not
// keep uninstall waiting: it has two minutes in all.
//
//gate:slow installs once, recording its steps
func TestUninstallDoesNotWaitForAKeeperThatComesAndGoes(t *testing.T) {
	t.Parallel()
	m := switching(t, layout.Linux, switchlog.StageConvert, keeperDriver())
	m.converting(true)
	procs := m.cfg.Procs.(*coretest.FakeProc)
	on := true
	out, waited, err := m.waiting(UninstallOptions{}, func(time.Duration) {
		if on = !on; on {
			procs.Add(proc.Info{PID: keeperPID, UID: 1, Run: "k"})
		} else {
			procs.Remove(keeperPID)
		}
		if j := m.journal(); j.Result == nil {
			j.Driver.Run = map[bool]string{true: "k", false: "gone"}[on]
			m.putJournal(j)
		}
	}, "y")
	if err != nil || waited > 3*time.Minute {
		t.Errorf("%v after %s\n%s", err, waited, out)
	}
	m.wantRemoved(true)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
}

// Of two uninstalls at once the slower one finds nothing left, and makes nothing
// anew.
//
//gate:slow installs twice, each recording its steps
func TestOfTwoUninstallsAtOnceTheSecondFindsNothingLeft(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	var said bytes.Buffer
	cfg := m.cfg
	cfg.Terminal, cfg.Out, cfg.Err = true, &said, &said
	cfg.In = &onQuestion{strings.NewReader("y\n"), func() {
		if _, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil {
			t.Error(err)
		}
	}}
	if err := Uninstall(context.Background(), cfg, UninstallOptions{Purge: true}); err != nil || !strings.Contains(said.String(), "Nothing to do.") || fileExists(m.lay.Data) {
		t.Errorf("%v\n%s", err, said.String())
	}

	m = newHost(t, layout.Linux)
	m.mustRun()
	m.sh.onStop = func() { _ = os.Remove(m.lay.Shortcut()) }
	if out, err := m.uninstall(UninstallOptions{}, "y"); err != nil {
		t.Errorf("a link that is gone: %v\n%s", err, out)
	}
}

// A data location that is a link: what nestbox made where it leads goes, which here
// is all of it, and the folder stays.
func TestAPurgeOfADataLocationThatIsALink(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	volume := filepath.Join(m.home, "volume")
	if err := errors.Join(os.MkdirAll(volume, 0o700), os.MkdirAll(filepath.Dir(m.lay.Data), 0o700), os.Symlink(volume, m.lay.Data)); err != nil {
		t.Fatal(err)
	}
	m.mustRun()
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || !strings.Contains(out, "deletes ~/.local/share/nestbox (a link; what nestbox made in ~/volume goes, that folder and what else is in it stay) and the entry folder") {
		t.Errorf("%v\n%s", err, out)
	}
	if left, err := os.ReadDir(volume); err != nil || len(left) != 0 {
		t.Errorf("the folder that it leads to holds %v, %v", left, err)
	}
	if _, err := os.Lstat(m.lay.Data); err == nil {
		t.Error("the link is still there")
	}
}

// linkedDB moves the database of m into the folder volume of its home, links it
// there by the links that way makes, whose first is the database's, and puts
// beside it what nestbox leaves there and what is not nestbox's. It returns the
// database's path, what goes with it and what stays.
func (m *host) linkedDB(way func(volume, at string) error) (at string, goes, stays []string) {
	m.t.Helper()
	volume := filepath.Join(m.home, "volume")
	at = filepath.Join(volume, "nestbox.db")
	if err := errors.Join(os.MkdirAll(volume, 0o700), os.Rename(m.lay.DB(), at), way(volume, at)); err != nil {
		m.t.Fatal(err)
	}
	for _, rest := range []string{".corrupt-20261212-080000", ".corrupt-20261212-080000-wal", ".open-shm"} {
		goes = append(goes, at+rest)
	}
	goes = append(goes, filepath.Join(volume, ".nestbox.db.tmp-123"))
	for _, name := range []string{"nestbox.db.corrupt-mine", "nestbox.db.old", "nestbox.db2", "nestbox.db2-wal", "nestbox.db2.corrupt-20261212-080000", "other.db-wal", ".nestbox.db.tmp-x"} {
		stays = append(stays, filepath.Join(volume, name)) // of another install, or the user's
	}
	for _, p := range append(goes, stays...) {
		m.write(p, "x")
	}
	return at, goes, stays
}

// absolute is a link that leads straight to the database.
func (m *host) absolute(_, at string) error { return os.Symlink(at, m.lay.DB()) }

func wantFiles(t *testing.T, there bool, paths ...string) {
	t.Helper()
	for _, p := range paths {
		if _, err := os.Lstat(p); (err == nil) != there {
			t.Errorf("%s is there: %v, want %v", p, err == nil, there)
		}
	}
}

// A database that is a link is deleted where it lies, however the link leads
// there: with what is nestbox's beside it and nothing else. The question names
// the place. Of a settings file kept elsewhere only the link goes.
//
//gate:slow installs four times, each recording its steps
func TestAPurgeOfADatabaseThatIsALink(t *testing.T) {
	t.Parallel()
	for name, way := range map[string]func(m *host) func(volume, at string) error{
		"straight": func(m *host) func(string, string) error { return m.absolute },
		"relative": func(m *host) func(string, string) error {
			return func(_, at string) error {
				to, err := filepath.Rel(filepath.Dir(m.lay.DB()), at)
				return errors.Join(err, os.Symlink(to, m.lay.DB()))
			}
		},
		"by links in the data location": func(m *host) func(string, string) error {
			return func(volume, _ string) error {
				folder, second := filepath.Join(m.lay.Data, "aside"), filepath.Join(m.lay.Data, "second.db")
				return errors.Join(os.Symlink(volume, folder), os.Symlink(filepath.Join(folder, "nestbox.db"), second), os.Symlink("../second.db", m.lay.DB()))
			}
		},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		at, goes, stays := m.linkedDB(way(m))
		mine := filepath.Join(m.home, "host.toml")
		m.write(mine, "mine")
		if err := os.Symlink(mine, m.lay.HostSettings()); err != nil {
			t.Fatal(err)
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		const says = "~/volume/nestbox.db goes too, with its log and the copies set aside beside it; the folder they lie in stays) and the entry folder"
		if err != nil || strings.Count(out, "its database is a link; ") != 1 || !strings.Contains(out, says) || !strings.HasSuffix(out, "nestbox and its data are deleted. What else is in ~/volume stays.\n") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		wantFiles(t, false, append(goes, at, at+"-wal", at+"-shm", m.lay.Data)...)
		wantFiles(t, true, append(stays, mine)...)
	}

	// Beside a data location that is a link both places are named.
	m := newHost(t, layout.Linux)
	m.mustRun()
	at, _, _ := m.linkedDB(m.absolute)
	to := filepath.Join(m.home, "data")
	if err := errors.Join(os.Rename(m.lay.Data, to), os.Symlink(to, m.lay.Data)); err != nil {
		t.Fatal(err)
	}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || !strings.Contains(out, "deletes ~/.local/share/nestbox (a link; what nestbox made in ~/data goes, that folder and what else is in it stay; its database is a link; ~/volume/nestbox.db goes too,") {
		t.Errorf("two links: %v\n%s", err, out)
	}
	wantFiles(t, false, at, m.lay.Data)
}

// A link to another place in the data location is nothing of its own: the
// database goes with the rest, and as late as any.
func TestAPurgeOfADatabaseLinkedInsideTheDataLocation(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	at := filepath.Join(m.lay.Data, "db", "own.db")
	if err := errors.Join(os.Mkdir(filepath.Dir(at), 0o700), os.Rename(m.lay.DB(), at), os.Symlink("../db/own.db", m.lay.DB())); err != nil {
		t.Fatal(err)
	}
	if err := purging.Contents(m.lay, purging.Look(m.lay)); err != nil || !fileExists(m.lay.DB()) || fileExists(m.lay.Extensions()) {
		t.Errorf("the contents: %v, the database is there: %v", err, fileExists(m.lay.DB()))
	}
	if out, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil || fileExists(m.lay.Data) || strings.Contains(out, "a link") {
		t.Errorf("%v\n%s", err, out)
	}
}

// Where not even the folder is there that the link leads to, a purge says so and
// deletes the rest: a volume that never comes back does not keep nestbox on the
// host.
func TestAPurgeOfADatabaseOnAVolumeThatIsAway(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	at, _, _ := m.linkedDB(m.absolute)
	away := filepath.Join(m.home, "unmounted")
	copied := filepath.Join(m.lay.DBBackups(), "daily-20261211-080000.db")
	b, err := os.ReadFile(at)
	if err := errors.Join(err, os.MkdirAll(m.lay.DBBackups(), 0o700), os.WriteFile(copied, b, 0o600), os.Rename(filepath.Dir(at), away)); err != nil {
		t.Fatal(err)
	}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || !strings.Contains(out, "deletes ~/.local/share/nestbox (its database is a link to ~/volume/nestbox.db, which is not there now; only the link goes) and the entry folder") ||
		!strings.Contains(out, "warning: the records of what install wrote cannot be read") {
		t.Errorf("%v\n%s", err, out)
	}
	wantFiles(t, false, m.lay.Data)
	wantFiles(t, true, filepath.Join(away, "nestbox.db"))
}

// stuckAtBoot is a service manager at whose last step before the deletions the
// folder shut may no longer be changed.
type stuckAtBoot struct {
	Platform
	shut string
}

func (p stuckAtBoot) RemoveBootService(ctx context.Context) error {
	return errors.Join(p.Platform.RemoveBootService(ctx), os.Chmod(p.shut, 0o500))
}

// A database that may not be deleted where it lies stops the purge with the
// place, before the program and the link go, by which the next one finds it. So
// does a purge that is cut off once the database is gone.
//
//gate:slow installs twice, each recording its steps
func TestAPurgeOfALinkedDatabaseThatDoesNotEndIsRunAgain(t *testing.T) {
	t.Parallel()
	if os.Getuid() != 0 { // root deletes where the mode forbids it
		m := newHost(t, layout.MacOS)
		m.mustRun()
		if _, err := m.autostart(true); err != nil {
			t.Fatal(err)
		}
		at, goes, stays := m.linkedDB(m.absolute)
		volume := filepath.Dir(at)
		platform := m.cfg.Platform
		m.cfg.Platform = stuckAtBoot{platform, volume}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		m.cfg.Platform = platform
		if cerr := os.Chmod(volume, 0o700); cerr != nil {
			t.Fatal(cerr)
		}
		const says = "is still in ~/Library/Application Support/nestbox and ~/volume/nestbox.db; run '"
		if err == nil || !strings.Contains(err.Error(), says) || !strings.Contains(out, "volume/nestbox.db: permission denied") || strings.Contains(out, "are deleted") {
			t.Errorf("%v\n%s", err, out)
		}
		wantFiles(t, true, at, goes[0], goes[1], m.lay.DB(), m.lay.Bin())
		if out, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil {
			t.Errorf("again: %v\n%s", err, out)
		}
		wantFiles(t, false, append(goes, at, m.lay.Data)...)
		wantFiles(t, true, stays...)
	}

	m := newHost(t, layout.Linux)
	m.mustRun()
	at, goes, stays := m.linkedDB(m.absolute)
	if err := errors.Join(purging.Contents(m.lay, purging.Look(m.lay)), os.Remove(at)); err != nil {
		t.Fatal(err)
	}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || !strings.Contains(out, "; ~/volume/nestbox.db goes too,") {
		t.Errorf("cut off: %v\n%s", err, out)
	}
	wantFiles(t, false, append(goes, m.lay.Data)...)
	wantFiles(t, true, stays...)
}

// filesBelow are the files and links below dir, by their paths in it.
func filesBelow(t *testing.T, dir string) (out []string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			out = append(out, rel)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Where the data location or a folder in it is a link, a person's files can lie
// beside nestbox's, under the same names of folders too. Those stay, and so does
// the folder; the question names it and the result says so.
//
//gate:slow installs six times, each recording its steps
func TestAPurgeLeavesAPersonsFilesWhereALinkLeads(t *testing.T) {
	t.Parallel()
	for at, theirs := range map[string][]string{
		"":           {"photo.jpg", "logs/other.log", "state/backups/mine.db", "config/host.toml.bak", "notes/versions/nestbox/1.0.0/x"},
		"state":      {"photo.jpg", "backups/photos/a.jpg", "backups/daily.txt", "nestbox.db.old", "confirmed/readme.md"},
		"versions":   {"photo.jpg", "nestbox/mine/x", "claude/notes.txt", "1.0.0/x"},
		"logs":       {"other.log", "warden.jsonl.gz", "hooks/pre-commit", "install.sh"},
		"config":     {"zshrc", "removed/old.txt", "host.toml.bak"},
		"extensions": {"project/data/x", "project/versions/1.0.0/x", "project/lock"},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		for p, text := range map[string]string{"logs/hooks/hooks-20261212.jsonl": "{}", "logs/keeper-20261212T080000.000Z.jsonl": "{}", "extensions/notes/record.json": "{}",
			"extensions/notes/data/x": "x", "extensions/.shared/cache/x": "x", "state/backups/daily-20261211-080000.db": "x", "state/confirmed/host.toml": "",
			"config/removed/web.toml": "", "versions/claude/2.1.340/claude": "x", "state/.switch.json.tmp-12": "{", "run/tmp/x": ""} {
			f := filepath.Join(m.lay.Data, p)
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			m.write(f, text)
		}
		link, volume := filepath.Join(m.lay.Data, at), filepath.Join(m.home, "volume")
		if err := errors.Join(os.Rename(link, volume), os.Symlink(volume, link)); err != nil {
			t.Fatal(err)
		}
		for _, f := range theirs {
			f = filepath.Join(volume, f)
			if err := os.MkdirAll(filepath.Dir(f), 0o700); err != nil {
				t.Fatal(err)
			}
			m.write(f, "theirs")
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		what := at + " in it is a link"
		if at == "" {
			what = "a link"
		}
		if err != nil || !strings.Contains(out, "deletes ~/.local/share/nestbox ("+what+"; what nestbox made in ~/volume goes, that folder and what else is in it stay) and") ||
			!strings.Contains(out, "nestbox and its data are deleted. What else is in ~/volume stays.\n") {
			t.Errorf("%q: %v\n%s", at, err, out)
		}
		slices.Sort(theirs)
		if left := filesBelow(t, volume); !slices.Equal(left, theirs) {
			t.Errorf("%q: left %q, want %q", at, left, theirs)
		}
		wantFiles(t, false, m.lay.Data)
	}
}

// Links that hold nothing of nestbox's, or lead where nothing has a name of its
// own, go alone, and the question says so; one inside such a place is followed by
// the same rule.
func TestAPurgeOfLinksWithoutAnythingOfNestboxs(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	dir := func(name string) string {
		p := filepath.Join(m.home, name)
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(filepath.Join(p, "mine"), "x")
		return p
	}
	hooks, scratch, elsewhere, backups := dir("hooks"), dir("scratch"), dir("elsewhere"), dir("backups")
	lay := m.lay
	m.write(filepath.Join(backups, "daily-20261211-080000.db"), "x")
	state := filepath.Dir(lay.DB())
	volume := filepath.Join(m.home, "volume")
	if err := errors.Join(os.RemoveAll(lay.HookLogs()), os.Symlink(hooks, lay.HookLogs()), os.RemoveAll(lay.Tmp()), os.Symlink(scratch, lay.Tmp()),
		os.Symlink(elsewhere, filepath.Join(lay.Data, "aside")), os.RemoveAll(lay.DBBackups()), os.Symlink(backups, lay.DBBackups()),
		os.Rename(state, volume), os.Symlink(volume, state), os.RemoveAll(lay.Rejected()), os.Symlink(filepath.Join(m.home, "gone"), lay.Rejected())); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, filepath.Join(volume, "theirs")); err != nil {
		t.Fatal(err)
	}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	for _, want := range []string{
		"aside in it is a link to ~/elsewhere; only the link goes",
		"config/rejected in it is a link to ~/gone, which is not there now; only the link goes",
		"logs/hooks in it is a link to ~/hooks, which holds nothing of nestbox's; only the link goes",
		"run/tmp in it is a link to ~/scratch; only the link goes",
		"state/backups in it is a link; what nestbox made in ~/backups goes, that folder and what else is in it stay",
		"What else is in ~/volume and ~/backups stays.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("not said: %s", want)
		}
	}
	if err != nil || strings.Contains(out, "theirs in it") {
		t.Errorf("%v\n%s", err, out)
	}
	wantFiles(t, true, filepath.Join(hooks, "mine"), filepath.Join(scratch, "mine"), filepath.Join(elsewhere, "mine"), filepath.Join(backups, "mine"))
	if left := filesBelow(t, volume); !slices.Equal(left, []string{"theirs"}) {
		t.Errorf("left where state leads: %q", left)
	}
	wantFiles(t, false, lay.Data, filepath.Join(backups, "daily-20261211-080000.db"))
}

// What was confirmed holds: a link that leads elsewhere after the yes, or to
// something that was not there, deletes nothing and is named.
//
//gate:slow installs four times, each recording its steps
func TestAPurgeDeletesOnlyWhereItSaid(t *testing.T) {
	t.Parallel()
	other := func(m *host) string {
		p := filepath.Join(m.home, "other")
		if err := os.MkdirAll(p, 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(filepath.Join(p, "nestbox.db"), "theirs")
		m.write(filepath.Join(p, "switch.json"), "theirs")
		return p
	}
	relink := func(link, to string) error { return errors.Join(os.Remove(link), os.Symlink(to, link)) }
	for name, c := range map[string]struct {
		before, during func(m *host) error
	}{
		"the database's link": {func(m *host) error { m.linkedDB(m.absolute); return nil },
			func(m *host) error { return relink(m.lay.DB(), filepath.Join(other(m), "nestbox.db")) }},
		"a folder's link": {func(m *host) error {
			state, volume := filepath.Dir(m.lay.DB()), filepath.Join(m.home, "volume")
			return errors.Join(os.Rename(state, volume), os.Symlink(volume, state))
		}, func(m *host) error { return relink(filepath.Dir(m.lay.DB()), other(m)) }},
		"a volume that came back": {func(m *host) error { return relink(m.lay.DB(), filepath.Join(m.home, "other", "nestbox.db")) },
			func(m *host) error { other(m); return nil }},
		"a new link": {func(*host) error { return nil }, func(m *host) error {
			hooks := m.lay.HookLogs()
			return errors.Join(os.RemoveAll(hooks), os.Symlink(other(m), hooks))
		}},
	} {
		m := newHost(t, layout.Linux)
		m.mustRun()
		if err := c.before(m); err != nil {
			t.Fatal(err)
		}
		m.sh.onStop = func() {
			m.sh.onStop = nil
			if err := c.during(m); err != nil {
				t.Error(err)
			}
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		if err == nil || !strings.Contains(out, "other") || !strings.Contains(out, " now, which was not so when you were asked; nothing was deleted there") || strings.Contains(out, "are deleted") {
			t.Errorf("%s: %v\n%s", name, err, out)
		}
		wantFiles(t, true, filepath.Join(m.home, "other", "nestbox.db"), filepath.Join(m.home, "other", "switch.json"), m.lay.Bin())
	}
}

// Where a link leads to a place without the database, as a mount point whose
// volume is away, a purge begins none there and takes none from a copy.
func TestAPurgePutsNoDatabaseWhereALinkLeads(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	point := filepath.Join(m.home, "mount")
	b, err := os.ReadFile(m.lay.DB())
	if err := errors.Join(err, os.WriteFile(filepath.Join(m.lay.DBBackups(), "daily-20261211-080000.db"), b, 0o600), os.Mkdir(point, 0o700),
		os.Remove(m.lay.DB()), os.Symlink(filepath.Join(point, "nestbox.db"), m.lay.DB())); err != nil {
		t.Fatal(err)
	}
	made := false
	m.cfg.Platform = &lingering{Platform: m.svc, onPoll: func() { made = made || len(filesBelow(t, point)) > 0 }}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || made || !strings.Contains(out, "(its database is a link to ~/mount/nestbox.db, which is not there now; only the link goes)") || !strings.HasSuffix(strings.Split(out, "warning:")[0], "are deleted.\n") {
		t.Errorf("%v, made one: %v\n%s", err, made, out)
	}
	if left := filesBelow(t, point); len(left) != 0 {
		t.Errorf("left there: %q", left)
	}

	// One that leads to a folder is no database either.
	m = newHost(t, layout.Linux)
	m.mustRun()
	folder := filepath.Join(m.home, "folder")
	if err := errors.Join(os.Remove(m.lay.DB()), os.Mkdir(folder, 0o700), os.Symlink(folder, m.lay.DB())); err != nil {
		t.Fatal(err)
	}
	if out, err := m.uninstall(UninstallOptions{Purge: true}, "y"); err != nil || !strings.Contains(out, "(its database is a link to ~/folder; only the link goes)") {
		t.Errorf("a folder: %v\n%s", err, out)
	}
	wantFiles(t, true, folder)
}

// Whoever is given up on is named with why its last attempt failed, and with its
// log where that stays.
func TestASwitchThatIsGivenUpOnIsNamedWithItsReason(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
	m.cfg.Procs = procs
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, To: "1.1.0", Stage: switchlog.StageConvert, Driver: &switchlog.Driver{PID: 812, Run: "a"}}
	st := &state{cfg: m.cfg, removal: &UninstallOptions{}}
	if err := st.notSettled(j, "it failed"); err.Error() != "the switch was not settled (to 1.1.0, convert): it failed; see ~/.local/share/nestbox/logs/install.jsonl" {
		t.Error(err)
	}
	j.Trial = &switchlog.Trial{Failures: []switchlog.Failure{{Code: "start_failed"}, {Code: "start_failed", Detail: "the disk is gone."}}}
	st.removal.Purge = true
	if err := st.notSettled(j, "it failed"); err.Error() != "the switch was not settled (to 1.1.0, convert): it failed (the disk is gone)" {
		t.Error(err)
	}
}

// A purge ends an install that drives a switch in another terminal: a process of
// the system, found by the journal, that no service manager ends.
//
//gate:slow polls the processes on the real clock
func TestAPurgeEndsAnInstallAtWorkElsewhere(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	d, _ := runningDriver(t)
	i, err := proc.System().Get(d.PID)
	if err != nil || i.Run == "" {
		t.Skip("the start of a process has no name here: ", err)
	}
	d.Run = i.Run
	m.goesTo(switchlog.StageConvert, d)
	m.sh.loaded = false
	out, waited, err := m.waiting(UninstallOptions{Purge: true}, func(time.Duration) {
		if !drives(d) {
			t.Error("it was ended before its two minutes had passed")
		}
	}, "y")
	if err != nil || waited != 2*time.Minute || fileExists(m.lay.Data) || drives(d) {
		t.Errorf("%v after %s, it runs: %v\n%s", err, waited, drives(d), out)
	}
}

func drives(d *switchlog.Driver) bool {
	p := proc.System()
	return (&switchlog.Journal{Driver: d}).DrivenBy(p, switchlog.Self(p)) == switchlog.Running
}

// A purge that the administrator password holds up says that the data is still
// there, and where.
func TestAPurgeHeldUpByThePasswordSaysWhereTheDataIs(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	if _, err := m.autostart(true); err != nil {
		t.Fatal(err)
	}
	m.sh.fail["sudo rm"] = errors.New("a password is required")
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err == nil || !fileExists(m.lay.DB()) ||
		!strings.Contains(err.Error(), "; your data, or what is left of it, is still in ~/Library/Application Support/nestbox; run 'nestbox uninstall --purge' to finish it") {
		t.Errorf("%v\n%s", err, out)
	}
}

// An install that drove a switch goes on with its other steps once that has
// ended: uninstall waits for its process too, and does not end it.
//
//gate:slow installs twice, each recording its steps
func TestUninstallWaitsForAnInstallThatDroveASwitch(t *testing.T) {
	t.Parallel()
	for name, ends := range map[string]bool{"it ends": true, "it does not end": false} {
		m := switching(t, layout.Linux, switchlog.StageConvert, nil)
		m.goesTo(switchlog.StageConvert, &switchlog.Driver{PID: 812, Run: "a"})
		procs := coretest.NewFakeProc()
		procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
		m.cfg.Procs = procs
		out, waited, err := m.waiting(UninstallOptions{}, func(waited time.Duration) {
			switch {
			case waited == time.Minute:
				m.ends(switchlog.OutcomeReturned, switchlog.CodeConvertFailed)
			case waited == 3*time.Minute && ends:
				m.wantRemoved(false)
				procs.Remove(812)
			}
		}, "y")
		if ends && (err != nil || waited < 3*time.Minute || waited > 4*time.Minute) {
			t.Errorf("%s: %v after %s\n%s", name, err, waited, out)
		}
		if !ends && (!errors.Is(err, ErrNotSettled) || !strings.Contains(err.Error(), "the install that drove it (pid 812) has not ended within 20 minutes") || waited > 22*time.Minute) {
			t.Errorf("%s: %v after %s\n%s", name, err, waited, out)
		}
		m.wantRemoved(ends)
		if len(procs.Signals()) != 0 {
			t.Errorf("%s: it was sent %v", name, procs.Signals())
		}
	}
}

// A database that the later version has converted is for that one to open.
func TestADatabaseOfTheVersionInPlaceIsLeftToThat(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	lay := m.lay
	lay.Data = filepath.Join(m.home, "later")
	db, err := store.Open(lay, store.Options{Reader: 2, Version: "1.1.0", Clock: m.clk})
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(db.Close(), os.Rename(lay.DB(), m.lay.DB()), os.MkdirAll(m.lay.NestboxDir("1.1.0"), 0o700)); err != nil {
		t.Fatal(err)
	}
	m.write(m.lay.NestboxExe("1.1.0"), "nestbox program of 1.1.0")
	m.point("1.1.0")
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err == nil || err.Error() != "nestbox 1.1.0 runs now. Run 'nestbox uninstall' again to uninstall it" {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(false)
}
