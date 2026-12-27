package setup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/coretest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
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
		if next, armed := m.clk.Next(); !armed || next.Sub(m.clk.Now()) > followPoll {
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

// The wait has an end, and then nothing is removed: 20 minutes in one stage, and
// 2 minutes for a keeper that does not take the switch up.
//
//gate:slow installs twice, each recording its steps
func TestUninstallRemovesNothingWhereASwitchIsNotSettled(t *testing.T) {
	t.Parallel()
	const log = "; see ~/.local/share/nestbox/logs/keeper.jsonl"
	m := switching(t, layout.Linux, switchlog.StageBackup, keeperDriver())
	_, waited, err := m.waiting(UninstallOptions{}, func(waited time.Duration) {
		if waited == 5*time.Minute { // each stage has its own time
			m.goesTo(switchlog.StageConvert, keeperDriver())
		}
	}, "y")
	if want := "the switch was not settled (to 1.1.0, convert): it did not get on within 20 minutes" + log; !errors.Is(err, ErrNotSettled) || err.Error() != want ||
		waited < 25*time.Minute || waited > 26*time.Minute {
		t.Errorf("a stage without an end: %v after %s", err, waited)
	}
	m.wantRemoved(false)

	m = switching(t, layout.Linux, switchlog.StageBackup, keeperDriver())
	m.goesTo(switchlog.StageConvert, nil)
	out, waited, err := m.waiting(UninstallOptions{}, nil, "y")
	if want := "the switch was not settled (to 1.1.0, convert): no keeper took it up within 2 minutes" + log; !errors.Is(err, ErrNotSettled) || err.Error() != want ||
		waited != 2*time.Minute || strings.Count(out, saysWaiting) != 1 {
		t.Errorf("a keeper that does not take it: %v after %s\n%s", err, waited, out)
	}
	m.wantRemoved(false)
	if j := m.journal(); j.Result != nil || !m.sh.loaded {
		t.Errorf("the journal is %+v, the system service runs: %v", j, m.sh.loaded)
	}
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
	out, err := m.uninstall(UninstallOptions{}, "y")
	if !errors.Is(err, ErrNotSettled) || !strings.Contains(err.Error(), "putting the stored data back") {
		t.Errorf("%v\n%s", err, out)
	}
	m.wantRemoved(false)
	if !m.sh.loaded || m.sh.count("systemctl --user stop") != 1 {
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
		for _, want := range []string{"Continue?", saysWaiting, "warning: the switch was not settled (to 1.1.0, convert): it did not end within 2 minutes; see ",
			"; nestbox is stopped and its data deleted all the same\n", "warning: the records of what install wrote cannot be read", "nestbox and its data are deleted.\n"} {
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
// while, then settles it itself.
func TestInstallSettlesASwitchThatTheKeeperDoesNotTake(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageBackup, func(_ *host, j *switchlog.Journal) { j.Driver = nil })
	release, err := fsx.TryLock(m.lay.KeeperLock())
	if err != nil {
		t.Fatal(err)
	}
	m.sh.loaded = true
	m.sh.onStop = func() { release() }
	waited := m.goesOn(func() { _, err = m.change() }, nil)
	if err != nil || waited != 2*time.Minute {
		t.Errorf("%v after %s", err, waited)
	}
	contains(t, m.warn.String(), "Waiting for the switch to nestbox 1.1.0 to end (backup).\n")
	m.wantLink("1.1.0")
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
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
