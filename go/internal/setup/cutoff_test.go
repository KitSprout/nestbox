package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/switchlog"
)

// dies runs an install that a hook ends in the middle, as a kill does.
func dies(run func()) {
	ended := make(chan struct{})
	go func() { defer close(ended); run() }()
	<-ended
}

// inPlace has version placed and in place with the program that install runs
// from.
func (m *host) inPlace(version string) {
	m.t.Helper()
	b, err := os.ReadFile(m.self)
	if err != nil {
		m.t.Fatal(err)
	}
	if err := os.MkdirAll(m.lay.NestboxDir(version), 0o755); err != nil {
		m.t.Fatal(err)
	}
	m.write(m.lay.NestboxExe(version), string(b))
	m.point(version)
	m.cfg.Version = version
}

// silent leaves install to drive a switch itself.
func (m *host) silent() { m.cfg.Warden = &failingWarden{err: api.ErrNoWarden} }

func (m *host) program(version string) string {
	b, _ := os.ReadFile(m.lay.NestboxExe(version))
	return string(b)
}

// Data of an earlier form is converted also where this very program is in place
// already, as after a database was restored from a copy of before a conversion,
// or where nothing is in place.
func TestDataOfAnEarlierFormIsConvertedByTheVersionInPlaceToo(t *testing.T) {
	t.Parallel()
	for name, bare := range map[string]bool{"the same program": false, "no bin/nestbox": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.converts(targetOK)
			m.inPlace("1.0.0")
			m.silent()
			from := "1.0.0"
			if bare {
				_ = os.Remove(m.lay.Bin())
				m.sh.loaded, from = false, ""
			}
			if ended, err := m.change(); ended || err != nil {
				t.Fatal(ended, err)
			}
			m.wantData(dataConverted)
			m.wantLink("1.0.0")
			if j := m.journal(); j == nil || j.Kind != switchlog.KindConversion || j.From != from || j.To != "1.0.0" {
				t.Fatalf("the journal is %+v", j)
			}
			m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
			// Once more there is nothing to do.
			m.clearJournal()
			if ended, err := m.change(); ended || err != nil || m.journal() != nil {
				t.Errorf("a rerun: %v %v %+v", ended, err, m.journal())
			}
		})
	}
}

// A switch that had succeeded is not undone by the program of the version
// before, which is what a person types: its install starts the new version and
// ends.
func TestTheProgramBeforeDoesNotUndoASwitchThatHadSucceeded(t *testing.T) {
	t.Parallel()
	for _, runs := range []bool{false, true} {
		m := killed(t, switchlog.StageDone, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() })
		older := m.lay.BackupSet("set-20260101T080000Z-0.9.0")
		if err := os.MkdirAll(older, 0o700); err != nil {
			t.Fatal(err)
		}
		m.sh.loaded = runs
		m.cfg.Version, m.cfg.Self, m.cfg.Forms = "1.0.0", m.lay.NestboxExe("1.0.0"), nil
		var st *state
		var ended bool
		var err error
		m.goesOn(func() { st, ended, err = m.changing(context.Background()) }, nil)
		if !ended || err != nil {
			t.Fatal(ended, err)
		}
		m.wantLink("1.1.0")
		m.wantData(dataConverted)
		m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
		if j := m.journal(); j.To != "1.1.0" {
			t.Errorf("the journal is %+v", j)
		}
		if !m.sh.loaded || runs && m.sh.count("systemctl --user stop") == 0 {
			t.Errorf("the new version was not started: %v", m.sh.calls)
		}
		if st.report.Version != "1.1.0" || m.out.String() != "nestbox 1.1.0 is installed.\n" {
			t.Errorf("%+v\n%s", st.report, m.out)
		}
		if fileExists(older) || !fileExists(m.lay.BackupSet(m.journal().Set)) {
			t.Error("the older copy stays, or the newest went")
		}
	}
}

// The same for a switch that puts a copy back: the program that was left does
// not go on on the data of before.
func TestTheVersionThatWasLeftDoesNotUndoTheWayBack(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) {
		j.Kind, j.From, j.To = switchlog.KindRestore, "1.1.0", "1.0.0"
		m.saved(j, true)
		m.converted()
		m.point("1.1.0")
	})
	m.cfg.Self, m.cfg.Forms = m.lay.NestboxExe("1.1.0"), nil
	if ended, err := m.change(); !ended || err != nil {
		t.Fatal(ended, err)
	}
	m.wantLink("1.0.0")
	m.wantData(dataBefore)
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
}

func TestAnInstallOverASettledSwitchNamesTheVersionItLeft(t *testing.T) {
	t.Parallel()
	m := killed(t, switchlog.StageDone, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() })
	m.cfg.Version = "1.2.0"
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	if j := m.journal(); j.From != "1.1.0" || j.To != "1.2.0" {
		t.Errorf("the journal is %+v", j)
	}
	m.wantLink("1.2.0")
}

// Another build of the version in place that was placed and no more is no
// install yet, wherever install was killed and whichever way it is run again.
func TestAnotherBuildThatWasOnlyPlacedIsInstalledByTheNextInstall(t *testing.T) {
	t.Parallel()
	const before = "nestbox program of 1.0.0"
	for name, kill := range map[string]func(m *host){
		"before the journal": func(m *host) {
			m.cfg.WritePlugin = func(string, string, string) error { runtime.Goexit(); return nil }
		},
		"while it waited": func(m *host) {
			m.cfg.Warden = cutWarden{m.warden, func() {
				j := m.journal()
				self := switchlog.Self((&state{cfg: m.cfg}).procs())
				j.Begin(switchlog.StageCheck, m.clk.Now())
				j.Driver, j.WaitingFor = &self, &switchlog.Waiting{What: "backup"}
				if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
					t.Error(err)
				}
				runtime.Goexit()
			}}
		},
		"before anything was copied": func(m *host) {
			m.silent()
			m.cfg.Platform = stopHook{m.cfg.Platform, func() error { runtime.Goexit(); return nil }}
		},
	} {
		for _, typed := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				m := placed(t, layout.Linux)
				m.cfg.Version = "1.0.0"
				m.converts(targetOK)
				build := string(must(os.ReadFile(m.self)))
				first := m.cfg
				kill(m)
				dies(func() { _, _ = m.change() })
				if m.program("1.0.0") != build {
					t.Fatal("it was not killed after the program was placed")
				}
				m.cfg = first
				m.cfg.Warden = m.warden
				m.warden.begin = nil
				if typed { // by the command on the PATH, which bin/nestbox names
					m.cfg.Self = m.lay.NestboxExe("1.0.0")
				}
				var err error
				m.goesOn(func() { _, err = m.change() }, nil)
				if err != nil {
					t.Fatal(err)
				}
				m.wantData(dataConverted)
				m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
				if m.program("1.0.0") != build {
					t.Errorf("the program in place is %q", m.program("1.0.0"))
				}
				if left, _ := fsx.Match(m.lay.NestboxDir("1.0.0"), filepath.Base(m.lay.NestboxExe("1.0.0"))+".*"); len(left) > 0 {
					t.Errorf("beside it there is %v", left)
				}
			})
			t.Run(name+", refused then", func(t *testing.T) {
				t.Parallel()
				m := placed(t, layout.Linux)
				m.cfg.Version = "1.0.0"
				m.converts(targetOK)
				first := m.cfg
				kill(m)
				dies(func() { _, _ = m.change() })
				m.cfg = first
				if typed {
					m.cfg.Self = m.lay.NestboxExe("1.0.0")
				}
				m.cfg.SetSize = func(context.Context) (int64, error) { return 1 << 30, nil }
				m.cfg.FreeSpace = func(string) (int64, error) { return 0, nil }
				var err error
				m.goesOn(func() { _, err = m.change() }, nil)
				if e := switchError(t, err); e.Code != switchlog.CodeNoSpace || !m.sh.loaded {
					t.Errorf("the error is %+v, nestbox runs: %v", e, m.sh.loaded)
				}
				if m.program("1.0.0") != before {
					t.Errorf("the program in place is %q", m.program("1.0.0"))
				}
			})
		}
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// stopHook runs does before the system service is stopped.
type stopHook struct {
	Platform
	does func() error
}

func (p stopHook) Stop(ctx context.Context) error {
	if err := p.does(); err != nil {
		return err
	}
	return p.Platform.Stop(ctx)
}

// slowStop is a system service manager that, as launchd, still has the system
// service for some looks after it was told to stop it, and takes a start
// meanwhile without starting anything.
type slowStop struct {
	Platform
	m      *host
	left   int
	onStop func()
	refuse int // how many starts it refuses then
	starts int
}

func (p *slowStop) Stop(context.Context) error {
	p.left = 4
	p.onStop()
	return nil
}

func (p *slowStop) Running(ctx context.Context) (bool, error) {
	if p.left > 0 {
		if p.left--; p.left == 0 {
			p.m.sh.loaded = false
		}
		return true, nil
	}
	return p.Platform.Running(ctx)
}

func (p *slowStop) Start(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	p.starts++
	if p.left > 0 {
		return nil
	}
	if p.starts <= p.refuse {
		return errors.New("Bootstrap failed: 5: Input/output error")
	}
	return p.Platform.Start(ctx)
}

// An install that is interrupted while the system service stops waits for its
// end before it starts it again, and tries again where the start is refused.
func TestAnInterruptionWhileTheSystemServiceStopsLeavesItRunning(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.silent()
	ctx, stop := context.WithCancel(context.Background())
	p := &slowStop{Platform: m.cfg.Platform, m: m, onStop: stop, refuse: 1}
	m.cfg.Platform = p
	if _, _, err := m.changing(ctx); err == nil {
		t.Fatal("no error")
	}
	if !m.sh.loaded {
		t.Errorf("the system service does not run: %v", m.sh.calls)
	}
	m.wantLink("1.0.0")
}

// One that is interrupted once the links have moved still starts the new
// version.
func TestAnInterruptionAfterTheLinksHaveMovedStartsTheNewVersion(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.silent()
	ctx, stop := context.WithCancel(context.Background())
	m.cfg.WriteMarket = func(layout.Layout, string) error { stop(); return nil }
	m.cfg.Platform = &slowStop{Platform: m.cfg.Platform, m: m, onStop: func() {}}
	_, _, _ = m.changing(ctx)
	if !m.sh.loaded {
		t.Errorf("the system service does not run: %v", m.sh.calls)
	}
	m.wantLink("1.1.0")
}

// An install that was killed had stopped the system service: the next one
// starts it again also where it fails, is refused or is interrupted itself.
func TestTheInstallAfterAKilledOneThatFailsStartsTheVersionBefore(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		prepare func(m *host)
		stage   string
	}{
		"fails": {func(m *host) { m.converts(targetFails) }, switchlog.StageConvert},
		"is refused": {func(m *host) {
			m.cfg.Forms = func(context.Context) (DataForms, error) { return DataForms{State: DataTooNew}, nil }
		}, switchlog.StageCheck},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := killed(t, switchlog.StageConvert, func(m *host, j *switchlog.Journal) { m.saved(j, true); m.converted() })
			c.prepare(m)
			_, err := m.change()
			if e := switchError(t, err); e.Stage != c.stage || !e.Runs {
				t.Errorf("the error is %+v", e)
			}
			contains(t, err.Error(), "nestbox 1.0.0 runs on")
			if !m.sh.loaded {
				t.Errorf("nothing runs: %v", m.sh.calls)
			}
			m.wantData(dataBefore)
		})
	}
}

// Where nestbox did not run before, a failure says so and what starts it.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAFailureOnAStoppedHostSaysThatNothingRuns(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetFails)
	m.sh.loaded = false
	_, err := m.change()
	if e := switchError(t, err); e.Runs || m.sh.loaded {
		t.Errorf("the error is %+v", e)
	}
	contains(t, err.Error(), "nestbox 1.0.0 stays in place and does not run; 'nestbox install' starts it")
}

// Of two installs at once the second finds the first one's journal just before
// it would write its own, and changes nothing.
func TestOfTwoInstallsAtOnceTheSecondIsRefused(t *testing.T) {
	t.Parallel()
	d, _ := runningDriver(t)
	m := placed(t, layout.Linux)
	other := &switchlog.Journal{ID: "sw-20261212T090000Z-1.2.0", Caller: switchlog.CallerInstall, Kind: switchlog.KindRolling, From: "1.0.0",
		To: "1.2.0", Driver: d}
	other.Begin(switchlog.StageKeeper, m.clk.Now())
	m.cfg.CheckExtensions = func(context.Context) ([]switchlog.Extension, error) {
		return nil, switchlog.Write(m.lay.SwitchJournal(), other)
	}
	_, err := m.change()
	if e := switchError(t, err); e.Code != switchlog.CodeRunning || e.Reason != "a switch to nestbox 1.2.0 is under way (keeper)" {
		t.Errorf("the error is %+v", e)
	}
	if j := m.journal(); j.ID != other.ID || j.Result != nil || fileExists(m.lay.NestboxExe("1.1.0")) {
		t.Errorf("the journal is %+v", j)
	}
}

// A system service that came up since install first asked is stopped before the
// data is touched, and runs again afterwards.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestASystemServiceThatCameUpMeanwhileIsStoppedForTheSwitch(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetFails)
	m.sh.loaded = false
	m.cfg.StopWait = stopping.Poll
	m.cfg.CheckExtensions = func(context.Context) ([]switchlog.Extension, error) { m.sh.loaded = true; return nil, nil }
	_, err := m.change()
	if e := switchError(t, err); e.Stage != switchlog.StageConvert || !e.Runs {
		t.Errorf("the error is %+v", e)
	}
	if m.sh.count("systemctl --user stop") != 1 || !m.sh.loaded {
		t.Errorf("loaded %v, calls %v", m.sh.loaded, m.sh.calls)
	}
}

// A switch that no keeper will take is not left under way: a restart that the
// system service manager does not take, and an interruption while the warden is
// asked, end it.
func TestASwitchThatNobodyWillTakeIsEnded(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(m *host, stop func()){
		"no restart": func(m *host, _ func()) {
			m.warden.begin = nil
			m.cfg.Environ = append(m.cfg.Environ, serviceRoleEnv+"=folder")
			m.cfg.Platform = apartPlatform{m.cfg.Platform, func() error { return errors.New("cannot ask") }}
		},
		"interrupted": func(m *host, stop func()) { m.cfg.Warden = cutWarden{m.warden, stop} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.cfg.Version = "1.0.0"
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			prepare(m, stop)
			if _, _, err := m.changing(ctx); err == nil {
				t.Fatal("no error")
			}
			m.wantResult(switchlog.OutcomeFailed, switchlog.StageKeeper, switchlog.CodeCancelled)
			if m.program("1.0.0") != "nestbox program of 1.0.0" {
				t.Errorf("the program in place is %q", m.program("1.0.0"))
			}
			if m.out.String() != "" {
				t.Errorf("install says %q", m.out)
			}
		})
	}
}

func TestTheWaitForAnUpdateOnTrialIsNamed(t *testing.T) {
	t.Parallel()
	j := &switchlog.Journal{WaitingFor: &switchlog.Waiting{What: "switch"}}
	if w := outcome.WaitWords(j); w != "Waiting for the update on trial to end." {
		t.Errorf("install says %q", w)
	}
	if strings.Contains(outcome.WaitWords(&switchlog.Journal{}), "Waiting") {
		t.Error("a switch that waits for nothing waits")
	}
}

// Where the file system has no hard links, the program that is kept is copied.
func TestAProgramIsKeptWithoutHardLinksToo(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	from, to := filepath.Join(dir, "nestbox"), filepath.Join(dir, "nestbox"+beforeMark+"sw-1")
	if err := os.WriteFile(from, []byte("a program"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := linkOrCopy(from, to, func(string, string) error { return errors.New("operation not permitted") }); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(to)
	if b, _ := os.ReadFile(to); err != nil || string(b) != "a program" || fi.Mode().Perm() != 0o755 {
		t.Errorf("kept as %q, %v", b, err)
	}
}
