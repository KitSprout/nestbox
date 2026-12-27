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
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/store"
	"nestbox/internal/switching"
)

// cutOff leaves a switch in the host's data at stage, driven by driver.
func (m *host) cutOff(stage string, driver *switching.Driver) *switching.Journal {
	m.t.Helper()
	j := &switching.Journal{ID: "sw-1", Caller: switching.CallerUpdate, Kind: switching.KindConversion, From: "1.0.0", To: "1.1.0", Driver: driver}
	j.Begin(stage, m.clk.Now())
	m.writeSwitch(j)
	return j
}

func (m *host) writeSwitch(j *switching.Journal) {
	m.t.Helper()
	if err := os.MkdirAll(filepath.Dir(m.lay.SwitchJournal()), 0o700); err != nil {
		m.t.Fatal(err)
	}
	if err := switching.Write(m.lay.SwitchJournal(), j); err != nil {
		m.t.Fatal(err)
	}
}

// settle runs SettleForInstall and returns what it printed too.
func (m *host) settle() (settled bool, runs, out string, err error) {
	m.t.Helper()
	m.out.Reset()
	m.warn.Reset()
	settled, runs, err = SettleForInstall(context.Background(), m.cfg)
	return settled, runs, m.out.String() + m.warn.String(), err
}

func (m *host) calls() []string {
	m.sh.mu.Lock()
	defer m.sh.mu.Unlock()
	return slices.Clone(m.sh.calls)
}

// binNames makes bin/nestbox name the version v.
func (m *host) binNames(v string) {
	m.t.Helper()
	_ = os.Remove(m.lay.Bin())
	if err := errors.Join(os.MkdirAll(filepath.Dir(m.lay.Bin()), 0o755), os.Symlink(m.lay.NestboxExe(v), m.lay.Bin())); err != nil {
		m.t.Fatal(err)
	}
}

const settling = "Settling the switch to 1.1.0 that was cut off.\n"

// With the system service stopped, a switch that nothing drives is settled by
// the keeper that install has started, by the definition that is there. The
// database is not opened for it.
func TestASwitchThatNothingDrivesIsSettledByTheKeeper(t *testing.T) {
	t.Parallel()
	gone := &switching.Driver{PID: 812, Run: "a"}
	for name, c := range map[string]struct {
		env     layout.Env
		driver  *switching.Driver
		defined bool
		start   string
	}{
		"systemd":                  {layout.Linux, gone, true, "systemctl --user start nestbox.service"},
		"launchd":                  {layout.MacOS, gone, true, "launchctl bootstrap user/501"},
		"no driver":                {layout.Linux, nil, true, "systemctl --user start nestbox.service"},
		"no definition any more":   {layout.Linux, gone, false, "systemctl --user enable --now nestbox.service"},
		"the pid is another's now": {layout.Linux, &switching.Driver{PID: 900, Run: "a"}, true, "systemctl --user start nestbox.service"},
	} {
		m := newHost(t, c.env)
		procs := coretest.NewFakeProc()
		procs.Add(proc.Info{PID: 900, UID: 1, Run: "b"})
		m.cfg.Procs = procs
		if c.defined {
			if err := m.svc.Install(context.Background(), (&state{cfg: m.cfg}).systemServiceSpec()); err != nil {
				t.Fatal(err)
			}
			m.sh.loaded = false
		}
		before := len(m.calls())
		j := m.cutOff(switching.StageConvert, c.driver)
		m.binNames("1.0.0")
		m.sh.onLoad = func() {
			j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
			m.writeSwitch(j)
		}
		settled, runs, out, err := m.settle()
		if !settled || runs != "" || err != nil || out != settling {
			t.Errorf("%s: settled %v, %q runs, %v, printed %q", name, settled, runs, err, out)
		}
		if calls := m.calls()[before:]; !slices.ContainsFunc(calls, func(s string) bool { return strings.HasPrefix(s, c.start) }) {
			t.Errorf("%s: no %q in %q", name, c.start, calls)
		}
		if _, err := os.Stat(m.lay.DB()); err == nil {
			t.Errorf("%s: the database was opened", name)
		}
	}
}

// A keeper looks for a switch only when it starts: where the system service
// runs and leaves one that was handed on alone, it is started again, once. One
// that takes it up meanwhile, or that was only just started, is not disturbed,
// nor is the one that this command runs inside.
//
//gate:slow waits on the real clock for a keeper to take the switch up
func TestASwitchThatARunningKeeperLeavesAloneIsSettledByItsRestart(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		loaded, taken, inside, settles bool
		restarts                       int
	}{
		"left alone":        {loaded: true, settles: true, restarts: 1},
		"left alone again":  {loaded: true, restarts: 1},
		"taken up":          {loaded: true, taken: true, settles: true},
		"only just started": {},
		"inside of it":      {loaded: true, inside: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			procs := coretest.NewFakeProc()
			procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
			m.cfg.Procs = procs
			if c.inside {
				m.cfg.Environ = append(m.cfg.Environ, "NESTBOX_ROLE=folder")
			}
			if err := m.svc.Install(context.Background(), (&state{cfg: m.cfg}).systemServiceSpec()); err != nil {
				t.Fatal(err)
			}
			m.sh.loaded = c.loaded
			before := len(m.calls())
			j := m.cutOff(switching.StageBackup, nil)
			m.binNames("1.0.0")
			end := func() {
				j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
				m.writeSwitch(j)
			}
			m.cfg.SettleWait = 1200 * time.Millisecond // 50 ms for a keeper that runs
			switch {
			case c.taken:
				m.cfg.SettleWait = 12 * time.Second // 0.5 s
				clock.Real().AfterFunc(50*time.Millisecond, func() {
					m.cutOff(switching.StageBackup, &switching.Driver{PID: 700, Run: "k"})
					clock.Real().AfterFunc(700*time.Millisecond, end)
				})
			case c.settles:
				m.sh.onLoad = end
			}
			_, runs, out, err := m.settle()
			restarts := 0
			for _, s := range m.calls()[before:] {
				if strings.HasPrefix(s, "systemctl --user restart nestbox.service") {
					restarts++
				}
			}
			if runs != "" || (err == nil) != c.settles || out != settling || restarts != c.restarts {
				t.Errorf("%q runs, %v, %d restarts, printed %q", runs, err, restarts, out)
			}
		})
	}
}

// A keeper has a limited time to take the switch up; one that drives it is
// waited for, however long it takes.
//
//gate:slow waits past its own limit twice on the real clock
func TestTheKeeperThatSettlesASwitchIsWaitedForWhileItDrives(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.SettleWait = 150 * time.Millisecond
	procs := coretest.NewFakeProc()
	m.cfg.Procs = procs
	m.cutOff(switching.StageBackup, nil)
	settled, _, out, err := m.settle()
	want := "the switch was not settled (to 1.1.0, backup): no keeper took it up within 150ms; nestbox's system service runs now; see ~/.local/share/nestbox/logs/keeper.jsonl"
	if settled || !errors.Is(err, ErrNotSettled) || err.Error() != want || out != settling {
		t.Errorf("settled %v, %v, printed %q", settled, err, out)
	}
	m.sh.fail["systemctl --user start"] = errors.New("no bus")
	if _, _, _, err := m.settle(); !errors.Is(err, ErrNotSettled) || !strings.Contains(err.Error(), "no bus") {
		t.Errorf("a system service that does not start: %v", err)
	}
	delete(m.sh.fail, "systemctl --user start")

	m.sh.onLoad = func() { // the keeper takes it up and ends it well past the limit
		procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
		j := m.cutOff(switching.StageConvert, &switching.Driver{PID: 700, Run: "k"})
		clock.Real().AfterFunc(450*time.Millisecond, func() {
			j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
			m.writeSwitch(j)
		})
	}
	if settled, _, _, err := m.settle(); !settled || err != nil {
		t.Errorf("while a keeper drives it: settled %v, %v", settled, err)
	}
}

// A switch that was handed on can end at the later version.
func TestASwitchThatEndsAtTheLaterVersionLeavesNothingToInstallOrUninstall(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	finish := func() {
		j := m.cutOff(switching.StageDone, nil)
		j.End(switching.OutcomeDone, "", "", m.clk.Now())
		m.writeSwitch(j)
		m.binNames("1.1.0")
	}
	m.sh.onLoad = finish
	m.cutOff(switching.StageBackup, nil)
	if _, runs, _, err := m.settle(); runs != "1.1.0" || err != nil {
		t.Errorf("install: %q runs, %v", runs, err)
	}
	for _, purge := range []bool{false, true} {
		m.sh.loaded = false
		m.cutOff(switching.StageBackup, nil)
		before := len(m.calls())
		out, err := m.uninstall(UninstallOptions{Purge: purge}, "y")
		again := "nestbox uninstall"
		if purge {
			again += " --purge"
		}
		if err == nil || err.Error() != "nestbox 1.1.0 runs now. Run '"+again+"' again to uninstall it" || !strings.HasSuffix(out, settling) {
			t.Errorf("%v\n%s", err, out)
		}
		if n := m.sh.count("systemctl --user disable"); n != 0 || !fileExists(m.lay.Data) {
			t.Errorf("something was removed: %q", m.calls()[before:])
		}
	}
}

// The question of an uninstall reads the records from the copy the switch made
// where the database is another version's by now.
func TestTheRecordsAreReadFromTheCopyWhereTheDatabaseIsConverted(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	place := filepath.Join(m.home, "mine")
	if err := os.Mkdir(place, 0o755); err != nil {
		t.Fatal(err)
	}
	m.cfg.Entry = place
	m.mustRun()
	m.sh.loaded = false
	db, err := os.ReadFile(m.lay.DB())
	if err != nil {
		t.Fatal(err)
	}
	j := m.cutOff(switching.StageConvert, nil)
	j.Set = "set-20261212T090000Z-1.0.0"
	m.writeSwitch(j)
	set := m.lay.BackupSet(j.Set)
	list := `{"schema":1,"id":"` + j.Set + `","files":[{"path":"state/nestbox.db","stored":"files/nestbox.db","mode":"0600"}],"absent":[]}`
	if err := errors.Join(os.MkdirAll(filepath.Join(set, "files"), 0o700), os.WriteFile(filepath.Join(set, "files", "nestbox.db"), db, 0o600),
		os.WriteFile(filepath.Join(set, switching.ListName), []byte(list), 0o600), os.WriteFile(m.lay.DB(), []byte("another version's"), 0o600)); err != nil {
		t.Fatal(err)
	}
	out, err := m.uninstall(UninstallOptions{Purge: true}, "n")
	if err != nil || !strings.Contains(out, "Kept: the entry folder ~/mine (not created by nestbox)") {
		t.Errorf("%v\n%s", err, out)
	}
	if left, _ := os.ReadDir(set); len(left) != 2 {
		t.Errorf("the copy now holds %v", left)
	}
}

func TestNothingIsStartedWhereNoSwitchIsToBeSettled(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
	m.cfg.Procs = procs
	check := func(what string) {
		t.Helper()
		if settled, _, out, err := m.settle(); settled || out != "" || err != nil || len(m.calls()) != 0 {
			t.Errorf("%s: settled %v, %v, %q, %q", what, settled, err, out, m.calls())
		}
	}
	check("no journal")
	m.cutOff(switching.StageCheck, nil)
	check("nothing was changed yet")
	m.cutOff(switching.StageConvert, &switching.Driver{PID: 700, Run: "k"})
	if _, _, out, err := m.settle(); !errors.Is(err, ErrNotSettled) || err.Error() != "nestbox is updating to 1.1.0 (convert)" || out != "" || len(m.calls()) != 0 {
		t.Errorf("it is driven: %v, %q, %q", err, out, m.calls())
	}
	j := m.cutOff(switching.StageConvert, nil)
	j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
	m.writeSwitch(j)
	check("it has ended")
	if err := os.WriteFile(m.lay.SwitchJournal(), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("a damaged journal, which the keeper sets aside")
	m.cutOff(switching.StageConvert, nil)
	m.heldByOther("/home/other/.config/systemd/user/nestbox.service")
	if _, _, _, err := m.settle(); err == nil || m.sh.count("systemctl --user start") != 0 {
		t.Errorf("another install's system service: %v, %q", err, m.calls())
	}
}

// uninstall asks first and starts the system service only after a yes. What it
// asks is read from the copy made of the records where the switch has changed
// them already.
//
//gate:slow installs three times, and waits past a limit on the real clock
func TestUninstallSettlesASwitchAfterItsQuestion(t *testing.T) {
	t.Parallel()
	installed := func() (m *host, settled *bool) {
		m = newHost(t, layout.Linux)
		m.mustRun()
		m.sh.loaded = false
		j := m.cutOff(switching.StageConvert, nil)
		db, err := os.ReadFile(m.lay.DB())
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m.lay.DB(), []byte("another version's"), 0o600); err != nil {
			t.Fatal(err)
		}
		settled = new(bool)
		m.sh.onLoad = func() {
			*settled = true
			j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
			if err := os.WriteFile(m.lay.DB(), db, 0o600); err != nil {
				t.Error(err)
			}
			m.writeSwitch(j)
		}
		return m, settled
	}
	m, settled := installed()
	if out, err := m.uninstall(UninstallOptions{}, "n"); err != nil || *settled || !strings.HasSuffix(out, "Not uninstalled.\n") {
		t.Fatalf("after a no: %v, settled %v\n%s", err, *settled, out)
	}
	out, err := m.uninstall(UninstallOptions{}, "y")
	if err != nil || !*settled || strings.Count(out, "Continue?") != 1 || !strings.Contains(out, "nestbox is uninstalled.") || !strings.Contains(out, settling) {
		t.Errorf("after a yes: %v, settled %v\n%s", err, *settled, out)
	}
	if m.sh.count("systemctl --user disable --now") == 0 {
		t.Errorf("the system service was not removed: %q", m.calls())
	}

	m, _ = installed()
	m.sh.onLoad, m.cfg.SettleWait = nil, 100*time.Millisecond
	if _, err := m.uninstall(UninstallOptions{}, "y"); !errors.Is(err, ErrNotSettled) || !fileExists(m.lay.Data) {
		t.Errorf("no keeper settles it: %v", err)
	}
	out, err = m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil || fileExists(m.lay.Data) || !strings.Contains(out, "warning: the switch was not settled") || !strings.Contains(out, "; nestbox is stopped and its data deleted all the same\n") {
		t.Errorf("--purge: %v\n%s", err, out)
	}
}

// unreadable is a host with the switch stage under way, whose records nothing
// can read: neither the database nor a copy of it.
func unreadable(t *testing.T, env layout.Env, driver *switching.Driver) *host {
	t.Helper()
	m := newHost(t, env)
	m.cfg.EntryText = []byte("what the entry is\n")
	m.mustRun()
	m.sh.loaded = false
	m.cutOff(switching.StageConvert, driver)
	if err := os.WriteFile(m.lay.DB(), []byte("another version's"), 0o600); err != nil {
		t.Fatal(err)
	}
	return m
}

// A keeper that works at one stage without an end is not waited for for ever;
// each new stage has its own time.
//
//gate:slow waits past its own limits on the real clock
func TestADriverThatDoesNotGetOnIsNotWaitedForWithoutEnd(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.StageWait, m.cfg.SettleWait = time.Second, 100*time.Millisecond
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
	m.cfg.Procs = procs
	keeper := &switching.Driver{PID: 700, Run: "k"}
	m.sh.onLoad = func() {
		m.cutOff(switching.StageBackup, keeper)
		clock.Real().AfterFunc(200*time.Millisecond, func() { m.cutOff(switching.StageConvert, keeper) })
	}
	m.cutOff(switching.StageBackup, nil)
	began := clock.Real().Now()
	_, _, _, err := m.settle()
	want := "the switch was not settled (to 1.1.0, convert): it did not get on within 1 second; nestbox's system service runs now; see ~/.local/share/nestbox/logs/keeper.jsonl"
	if !errors.Is(err, ErrNotSettled) || err.Error() != want {
		t.Errorf("%v", err)
	}
	if took := clock.Real().Now().Sub(began); took < 1150*time.Millisecond {
		t.Errorf("given up after %v, in the time of the first stage", took)
	}
}

// uninstall --purge is the way out where a keeper tries for ever: it waits for
// a while, says so and removes everything.
//
//gate:slow installs twice, and waits past a limit on the real clock
func TestPurgeIsNotRefusedForASwitchThatNeverEnds(t *testing.T) {
	t.Parallel()
	keeper := &switching.Driver{PID: 700, Run: "k"}
	run := func(opt UninstallOptions) (*host, string, error) {
		m := unreadable(t, layout.Linux, keeper)
		procs := coretest.NewFakeProc()
		procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
		m.cfg.Procs, m.cfg.SettleWait = procs, 100*time.Millisecond
		m.sh.loaded = true
		m.sh.onStop = func() { procs.Remove(700) }
		out, err := m.uninstall(opt, "y")
		return m, out, err
	}
	m, out, err := run(UninstallOptions{})
	if err == nil || err.Error() != "nestbox is updating to 1.1.0 (convert)" || out != "" || !errors.Is(err, ErrNotSettled) {
		t.Errorf("without --purge: %v\n%s", err, out)
	}
	m, out, err = run(UninstallOptions{Purge: true})
	if err != nil || fileExists(m.lay.Data) || m.sh.count("systemctl --user disable --now") == 0 {
		t.Errorf("--purge: %v\n%s", err, out)
	}
	for _, want := range []string{"Continue?", "Waiting for the switch to 1.1.0 to end.\n",
		"warning: the switch was not settled (to 1.1.0, convert): it did not end within 100ms; see", "warning: the records of what install wrote cannot be read"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if m.sh.count("systemctl --user start") != 0 {
		t.Error("the system service was started beside the driver")
	}
}

// Without records a purge says what may remain, finds start at boot by its
// file, and deletes the entry's folder only where it shows that it is
// nestbox's.
//
//gate:slow installs three times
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
		m := unreadable(t, layout.MacOS, nil)
		m.cfg.SettleWait = 100 * time.Millisecond
		boot := ""
		for _, f := range m.svc.Files((&state{cfg: m.cfg}).systemServiceSpec()) {
			if !f.Restorable {
				boot = f.Path
			}
		}
		if err := os.MkdirAll(m.lay.Entry, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(m.lay.Entry, "CLAUDE.md"), []byte(c.text), 0o600); err != nil {
			t.Fatal(err)
		}
		if c.boot {
			if err := os.WriteFile(boot, []byte("x"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
		if err != nil || fileExists(m.lay.Data) || fileExists(m.lay.Entry) != c.stays || fileExists(boot) {
			t.Errorf("%s: %v, the entry stays %v, start at boot stays %v\n%s", name, err, fileExists(m.lay.Entry), fileExists(boot), out)
		}
		if strings.Contains(out, "turns off start at boot") != c.boot || strings.Contains(out, "nestbox-entry (nothing says that nestbox created it)") != c.stays ||
			!strings.Contains(out, ": the Remote Control consent and the entry folder's trust\n") {
			t.Errorf("%s: it says\n%s", name, out)
		}
	}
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

// A switch can begin while the question stands. The records are then not those
// that the question was asked by, and what they say now is asked again where it
// differs.
//
//gate:slow installs three times
func TestUninstallLooksForASwitchAgainAfterItsQuestion(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	var said bytes.Buffer
	cfg := m.cfg
	cfg.Terminal, cfg.Out, cfg.Err = true, &said, &said
	cfg.In = &onQuestion{strings.NewReader("y\nn\n"), func() { // cut off at once; settled with another entry in the records
		m.sh.loaded = false
		j := m.cutOff(switching.StageConvert, nil)
		m.sh.onLoad = func() {
			j.End(switching.OutcomeReturned, switching.CodeCutOff, "", m.clk.Now())
			m.record(rowEntryDir, `{"path":"`+filepath.Join(m.home, "mine")+`","created":false}`)
			m.writeSwitch(j)
		}
	}}
	err := Uninstall(context.Background(), cfg, UninstallOptions{Purge: true})
	out := said.String()
	if err != nil || strings.Count(out, "Continue?") != 2 || !strings.Contains(out, settling) || !strings.Contains(out, "~/mine (not created by nestbox)") ||
		!strings.HasSuffix(out, "Not uninstalled.\n") || !fileExists(m.lay.Data) {
		t.Errorf("settled: %v\n%s", err, out)
	}

	m = newHost(t, layout.Linux)
	m.mustRun()
	procs := coretest.NewFakeProc()
	procs.Add(proc.Info{PID: 700, UID: 1, Run: "k"})
	m.cfg.Procs = procs
	cfg = m.cfg
	cfg.Terminal = true
	cfg.In = &onQuestion{strings.NewReader("y\n"), func() { m.cutOff(switching.StageBackup, &switching.Driver{PID: 700, Run: "k"}) }}
	before := m.sh.count("systemctl --user disable")
	if err := Uninstall(context.Background(), cfg, UninstallOptions{}); err == nil || err.Error() != "nestbox is updating to 1.1.0 (backup)" {
		t.Errorf("driven: %v", err)
	}
	if m.sh.count("systemctl --user disable") != before {
		t.Error("the system service was removed during a switch")
	}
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

// interrupted is a system service manager whose command is ended by a Ctrl+C.
type interrupted struct {
	Platform
	cancel  context.CancelFunc
	restart bool // the second start, of one that runs
}

func (i interrupted) Start(ctx context.Context) error {
	if i.restart {
		return nil
	}
	i.cancel()
	return errors.New("signal: killed")
}

func (i interrupted) Restart(context.Context) error {
	i.cancel()
	return errors.New("signal: killed")
}

// Ctrl+C while the system service is started for a cut-off switch ends the
// command: a purge does not take it for a switch that never ends.
//
//gate:slow installs twice
func TestCtrlCWhileASwitchIsSettledEndsAPurge(t *testing.T) {
	t.Parallel()
	for name, restart := range map[string]bool{"at the start": false, "at the start again": true} {
		m := unreadable(t, layout.Linux, nil)
		m.sh.loaded = true
		ctx, cancel := context.WithCancel(context.Background())
		var out bytes.Buffer
		cfg := m.cfg
		cfg.Terminal, cfg.In, cfg.Out, cfg.Err = true, strings.NewReader("y\n"), &out, &out
		cfg.Platform, cfg.SettleWait = interrupted{cfg.Platform, cancel, restart}, 480*time.Millisecond
		err := Uninstall(ctx, cfg, UninstallOptions{Purge: true})
		if !errors.Is(err, context.Canceled) || strings.Contains(out.String(), "all the same") || !fileExists(m.lay.Data) || !fileExists(m.lay.Bin()) {
			t.Errorf("%s: %v\n%s", name, err, out.String())
		}
		if m.sh.count("systemctl --user disable --now") != 0 {
			t.Errorf("%s: the system service was removed", name)
		}
	}
}
