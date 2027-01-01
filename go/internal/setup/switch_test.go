package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
	"nestbox/internal/switchlog"
)

func (m *host) journal() *switchlog.Journal {
	m.t.Helper()
	j, err := switchlog.Read(m.lay.SwitchJournal())
	if err != nil {
		m.t.Fatal(err)
	}
	return j
}

func (m *host) clearJournal() { _ = os.Remove(m.lay.SwitchJournal()) }

func (m *host) wantLink(version string) {
	m.t.Helper()
	if link, _ := os.Readlink(m.lay.Bin()); link != m.lay.NestboxExe(version) {
		m.t.Errorf("bin/nestbox -> %s, want %s", link, version)
	}
}

// placed is a host on which 1.0.0 is in place and runs, without the rest of
// what an install does, and whose cfg installs 1.1.0.
func placed(t *testing.T, env layout.Env) *host {
	t.Helper()
	m := newHost(t, env)
	for _, d := range append(m.lay.Dirs(), m.lay.NestboxDir("1.0.0")) {
		if err := fsx.EnsureDir(d); err != nil {
			t.Fatal(err)
		}
	}
	m.write(m.lay.NestboxExe("1.0.0"), "nestbox program of 1.0.0")
	m.write(m.lay.HostSettings(), dataBefore)
	m.point("1.0.0")
	if err := m.svc.Install(context.Background(), (&state{Change: hostswitch.Change{Cfg: m.cfg}}).SystemServiceSpec()); err != nil {
		t.Fatal(err)
	}
	m.sh.calls = nil
	m.warden.version = "1.0.0"
	m.cfg.Version = "1.1.0"
	return m
}

func (m *host) write(path, text string) {
	m.t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// converts makes the switch one that converts, by a program that does what
// does says.
func (m *host) converts(does string) {
	m.setSelf(targetScript(does))
	m.cfg.Forms = func(context.Context) (config.DataForms, error) {
		if b, _ := os.ReadFile(m.lay.HostSettings()); string(b) == dataConverted {
			return config.DataForms{}, nil
		}
		return config.DataForms{State: config.DataOlder, Forms: []config.DataForm{{Name: "settings", Have: 1, Reads: 2}}}, nil
	}
}

// change runs the part of install that changes the version.
func (m *host) change() (ended bool, err error) {
	m.t.Helper()
	_, ended, err = m.changing(context.Background())
	return ended, err
}

func (m *host) changing(ctx context.Context) (*state, bool, error) {
	m.out.Reset()
	m.warn.Reset()
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: m.warn, Report: outcome.Report{Version: m.cfg.Version}}}
	defer st.Program().DropOwn()
	ended, err := st.ChangeVersion(ctx)
	return st, ended, err
}

// wantData: the stored data is as text says, and the file that a conversion
// adds is there only when it is converted.
func (m *host) wantData(text string) {
	m.t.Helper()
	if b, _ := os.ReadFile(m.lay.HostSettings()); string(b) != text {
		m.t.Errorf("the stored data is %q, want %q", b, text)
	}
	if hostswitch.FileExists(filepath.Join(m.lay.Data, addedFile)) != (text == dataConverted) {
		m.t.Error("the file that the conversion adds does not fit the stored data")
	}
}

func (m *host) wantResult(outcome, stage, code string) {
	m.t.Helper()
	j := m.journal()
	if j == nil || j.Result == nil || j.Driver != nil || j.Result.Outcome != outcome || j.Result.Stage != stage || j.Result.Code != code {
		m.t.Errorf("the journal is %+v with the result %+v, want %s %s %s", j, j.Result, outcome, stage, code)
	}
}

func switchError(t *testing.T, err error) *outcome.SwitchError {
	t.Helper()
	var e *outcome.SwitchError
	if !errors.As(err, &e) {
		t.Fatalf("the error is %v, want one of a switch", err)
	}
	return e
}

// A running keeper is handed the switch in its first stage without a driver,
// with bin/nestbox still naming the version before; install says each stage
// that the journal notes.
func TestAnInstallHandsTheSwitchToTheKeeperAndFollowsIt(t *testing.T) {
	t.Parallel()
	for _, convert := range []bool{false, true} {
		m := placed(t, layout.Linux)
		m.warden.former = true // the version before is asked first
		m.cfg.Terminal = true
		stage, kind := switchlog.StageKeeper, switchlog.KindRolling
		if convert {
			m.converts(targetOK)
			stage, kind = switchlog.StageBackup, switchlog.KindConversion
		}
		takes := m.warden.begin
		m.warden.begin = func() *api.Error {
			j := m.journal()
			if j.Stage != stage || j.Kind != kind || j.Driver != nil || j.Result != nil || j.From != "1.0.0" || j.To != "1.1.0" ||
				j.Caller != switchlog.CallerInstall || j.OnFailure != switchlog.OnFailureReport || j.AskedBy.Type != switchlog.AskedByTerminal ||
				(j.Set == "set-20261212T090000Z-1.0.0") != convert || j.ID != "sw-20261212T090000Z-1.1.0" {
				t.Errorf("the journal handed on is %+v", j)
			}
			m.wantLink("1.0.0")
			if !hostswitch.FileExists(m.lay.NestboxExe("1.1.0")) || !hostswitch.FileExists(m.lay.NestboxInstalledSum("1.1.0")) {
				t.Error("the program is not placed")
			}
			return takes()
		}
		if ended, err := m.change(); ended || err != nil {
			t.Fatal(ended, err)
		}
		m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
		contains(t, m.warn.String(), "Changing to nestbox 1.1.0; all services restart...\nStarting nestbox 1.1.0...\n")
		if strings.Contains(m.warn.String(), "Copying the stored data") != convert {
			t.Errorf("the stages said are\n%s", m.warn)
		}
		if n := m.sh.count("systemctl --user stop") + m.sh.count(restartCall); n != 0 {
			t.Errorf("install touched the system service: %v", m.sh.calls)
		}
	}
}

// The way back needs the lock on the stored data: where it can never be taken,
// install stops nothing.
func TestASwitchIsRefusedWhereTheLockCannotBeOpened(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetOK)
	m.silent()
	if err := os.MkdirAll(m.lay.SwitchLock(), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := m.change()
	e := switchError(t, err)
	if e.Code != switchlog.CodeNotRecorded || e.Stage != switchlog.StageCheck || !e.Runs || e.Half || !strings.Contains(e.Reason, m.lay.SwitchLock()) {
		t.Errorf("the error is %+v", e)
	}
	if m.sh.count("systemctl --user stop") != 0 || m.journal() != nil {
		t.Errorf("it had begun: %q, %+v", m.sh.calls, m.journal())
	}
	m.wantLink("1.0.0")
	m.wantData(dataBefore)
}

func TestASwitchThatTheKeeperRefusesEndsAsFailedAndChangesNothing(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	// The same number with another file: the program before comes back too.
	m.cfg.Version = "1.0.0"
	m.warden.begin = func() *api.Error {
		return &api.Error{Code: switchlog.CodeRunning, Message: "Another switch is under way."}
	}
	_, err := m.change()
	e := switchError(t, err)
	if e.Code != switchlog.CodeRunning || e.InPlace || !e.Runs {
		t.Errorf("the error is %+v", e)
	}
	m.wantResult(switchlog.OutcomeFailed, switchlog.StageKeeper, switchlog.CodeRunning)
	m.wantLink("1.0.0")
	if b, _ := os.ReadFile(m.lay.NestboxExe("1.0.0")); string(b) != "nestbox program of 1.0.0" {
		t.Errorf("the program in place is %q", b)
	}
}

// The warden does not answer, or does not know the request: install stops the
// system service, saves and converts by the new version's program, moves the
// link and starts the system service, whose keeper goes on.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestInstallDrivesTheSwitchThatNoKeeperTakes(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(m *host){
		"no answer":       func(m *host) { m.cfg.Warden = &failingWarden{err: api.ErrNoWarden} },
		"unknown request": func(m *host) { m.warden.begin = nil },
		"stopped host":    func(m *host) { m.sh.loaded = false },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.converts(targetOK)
			prepare(m)
			started := false
			takes := m.sh.onLoad
			m.sh.onLoad = func() {
				started = true
				j := m.journal()
				if j.Stage != switchlog.StageKeeper || j.Driver != nil || j.Result != nil {
					t.Errorf("the keeper that starts finds %+v", j)
				}
				m.wantLink("1.1.0")
				m.wantData(dataConverted)
				takes()
			}
			if ended, err := m.change(); ended || err != nil {
				t.Fatal(ended, err)
			}
			if !started {
				t.Fatal("the system service was not started")
			}
			m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
			if l, err := switchlog.ReadList(m.lay.BackupSet(m.journal().Set)); err != nil || l == nil {
				t.Errorf("the copy made before the conversion: %v, %v", l, err)
			}
		})
	}
}

// A warden whose answer was cut off because the keeper ended it at once has
// passed the switch on: install does not drive it too.
func TestAnAnswerCutOffByTheSwitchItselfIsNoReasonToDriveIt(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.Warden = cutWarden{m.warden, func() { _ = m.keeperTakes() }}
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	if n := m.sh.count("systemctl --user stop"); n != 0 {
		t.Errorf("install drove the switch: %v", m.sh.calls)
	}
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
}

type cutWarden struct {
	reach.Warden
	does func()
}

func (w cutWarden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if req.Op == hostswitch.OpSwitchBegin {
		w.does()
		return api.Response{}, errors.New("connection closed")
	}
	return w.Warden.Call(ctx, req)
}

// A failure before the version is in place puts the stored data back, writes
// the result and starts the version before, which finds a switch that ended.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAFailureBeforeTheNewVersionIsInPlacePutsEverythingBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ does, stage, says, code string }{
		{targetFailsBackup, switchlog.StageBackup, "no space left on device", switchlog.CodeNoSpace},
		{targetFails, switchlog.StageConvert, "folders.toml: entry 3 cannot be converted", switchlog.CodeConvertFailed},
		{targetSignalled, switchlog.StageConvert, "it was ended by a signal (terminated)", switchlog.CodeCutOff},
		{targetSilent, switchlog.StageConvert, "exit status 4", switchlog.CodeConvertFailed},
	} {
		t.Run(c.does, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			m.converts(c.does)
			m.warden.begin = nil
			logs := &logtest.Sink{}
			m.cfg.Log = logx.New(logs, m.cfg.Clock, nil, "setup")
			var found *switchlog.Journal
			m.sh.onLoad = func() { found = m.journal() }
			_, err := m.change()
			for _, op := range []string{"switch.child", "switch.failed"} {
				if len(logs.Find("", op, c.code, "")) != 1 {
					t.Errorf("the log does not give %s the code %s: %v", op, c.code, logs.Find("", op, "", ""))
				}
			}
			e := switchError(t, err)
			if e.Stage != c.stage || e.Code != c.code || e.Reason != c.says || e.InPlace || !e.Runs {
				t.Errorf("the error is %+v", e)
			}
			if found == nil || found.Result == nil {
				t.Error("the version before was started before the result was written")
			}
			m.wantResult(switchlog.OutcomeReturned, c.stage, c.code)
			m.wantData(dataBefore)
			m.wantLink("1.0.0")
			if hostswitch.FileExists(m.lay.BackupSet(m.journal().Set)) {
				t.Error("the copy is still there")
			}
		})
	}
}

//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAConversionThatDoesNotEndIsEndedAtItsLimit(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetHangs)
	m.warden.begin = nil
	m.cfg.Clock = lateLimit{m.clk, m}
	go func() {
		m.untilConverted()
		m.clk.BlockUntil(1) // the limit counts from when the program runs, which it can do before it is counted
		m.clk.Advance(switchlog.ConvertLimit)
	}()
	_, err := m.change()
	if e := switchError(t, err); e.Stage != switchlog.StageConvert || e.Reason != "it did not end within 15 minutes" {
		t.Errorf("the error is %+v", e)
	}
	m.wantData(dataBefore)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeConvertFailed)
}

// lateLimit is the clock of a busy host: the limit of a conversion is set only
// once the program has converted, and a moment later.
type lateLimit struct {
	*clocktest.Fake
	m *host
}

func (c lateLimit) NewTimer(d time.Duration) clock.Timer {
	if d == switchlog.ConvertLimit && c.m.journal().Stage == switchlog.StageConvert {
		c.m.untilConverted()
		_ = clock.Sleep(context.Background(), clock.Real(), 50*time.Millisecond)
	}
	return c.Fake.NewTimer(d)
}

// untilConverted waits until the stand-in has written its half of the
// conversion, and says whether it has: one that never began is not waited for
// without end.
func (m *host) untilConverted() bool {
	for end := clock.Real().Now().Add(time.Minute); clock.Real().Now().Before(end); {
		if b, _ := os.ReadFile(m.lay.HostSettings()); string(b) == dataConverted {
			return true
		}
		_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
	}
	return false
}

//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAnInterruptedInstallThatDrivesPutsEverythingBack(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetHangs)
	m.warden.begin = nil
	ctx, stop := context.WithCancel(context.Background())
	go func() {
		m.untilConverted()
		stop()
	}()
	if _, _, err := m.changing(ctx); err == nil {
		t.Fatal("no error")
	}
	m.wantData(dataBefore)
	m.wantResult(switchlog.OutcomeReturned, switchlog.StageConvert, switchlog.CodeCutOff)
	if !m.sh.loaded {
		t.Error("the version before was not started again")
	}
}

// From the links on nothing is put back: the new version stays, and the error
// says how to go back.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAFailureOfTheNewVersionInPlaceLeavesItThere(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetOK)
	m.warden.begin = nil
	m.sh.onLoad = func() {
		j := m.journal()
		j.Begin(switchlog.StageStart, m.clk.Now())
		j.End(switchlog.OutcomeFailed, switchlog.CodeStartFailed, "the warden said no hello within 30 seconds", m.clk.Now())
		if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
			t.Error(err)
		}
	}
	m.write(m.lay.KeeperLog(), strings.Repeat("an older line\n", 30)+"the last line\n")
	report, err := Run(context.Background(), m.cfg)
	if e := switchError(t, err); !e.InPlace || e.Stage != switchlog.StageStart {
		t.Errorf("the error is %+v", e)
	}
	if want := "nestbox 1.1.0 is in place but does not run: starting it failed (start): the warden said no hello within 30 seconds. " +
		"To go back, run '~/.local/share/nestbox/bin/nestbox install --version 1.0.0'"; err.Error() != want {
		t.Errorf("the error says %q", err)
	}
	if report.Exit != api.ExitWardenDown || report.Outcome != outcome.Failed || report.From != "1.0.0" || report.Version != "1.1.0" ||
		report.Code != switchlog.CodeStartFailed || report.Log != m.lay.KeeperLog() {
		t.Errorf("the report is %+v", report)
	}
	if n := strings.Count(m.warn.String(), "an older line"); n != outcome.LogTail-1 || !strings.Contains(m.warn.String(), "  the last line\n") {
		t.Errorf("%d lines of the log are shown:\n%s", n+1, m.warn)
	}
	m.wantData(dataConverted)
	m.wantLink("1.1.0")
}

// Where a package's own supervisor starts nestbox, install ends once the links
// name the version.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestAnInstallBeforeAPackageStartsNestboxEndsAtTheHandOver(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.converts(targetOK)
	m.sh.loaded = false
	m.cfg.Platform = supervised{m.cfg.Platform}
	ended, err := m.change()
	if err != nil || !ended {
		t.Fatal(ended, err)
	}
	if j := m.journal(); j.Stage != switchlog.StageKeeper || j.Driver != nil || j.Result != nil {
		t.Errorf("the keeper that starts finds %+v", j)
	}
	m.wantLink("1.1.0")
	m.wantData(dataConverted)
	if m.sh.loaded || m.sh.count("systemctl --user stop") != 0 {
		t.Errorf("install told the supervisor something itself: %v", m.sh.calls)
	}
}

// supervised is a platform on which a package's supervisor starts nestbox.
type supervised struct{ config.Platform }

func (supervised) Supervised() bool { return true }

func TestAnInstallFromASessionHandsTheSwitchOnAndEnds(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.Environ = append(m.cfg.Environ, config.ServiceRoleEnv+"=folder")
	m.warden.begin = func() *api.Error { return nil } // taken, and not ended yet
	if ended, err := m.change(); err != nil || !ended {
		t.Fatal(ended, err)
	}
	if m.out.String() != "nestbox 1.1.0 is in place. The services restart now; 'nestbox version' shows the result.\n" {
		t.Errorf("the output is %q", m.out)
	}
	// No warden answers: the restart is asked for, and the keeper that starts
	// finds the switch in its first stage.
	m = placed(t, layout.Linux)
	m.converts(targetOK)
	m.cfg.Environ = append(m.cfg.Environ, config.ServiceRoleEnv+"=folder")
	m.cfg.Warden = &failingWarden{err: api.ErrNoWarden}
	if ended, err := m.change(); err != nil || !ended {
		t.Fatal(ended, err)
	}
	if j := m.journal(); j.Stage != switchlog.StageBackup || j.Driver != nil || j.Result != nil {
		t.Errorf("the keeper that starts finds %+v", j)
	}
	if m.sh.count("systemctl --user restart --no-block") != 1 || m.sh.count("systemctl --user stop") != 0 {
		t.Errorf("calls %v", m.sh.calls)
	}
	m.wantData(dataBefore)
}

func TestACheckThatFailsChangesNothing(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		forms       config.DataForms
		size, free  int64
		code, error string
	}{
		{config.DataForms{State: config.DataOlder}, 100 << 20, 350 << 20, switchlog.CodeNoSpace,
			"nestbox 1.1.0 needs 500 MB free to install, and 350 MB are free"},
		{config.DataForms{State: config.DataTooNew, By: "1.2.0", Forms: []config.DataForm{{Name: "database", Have: 3, Reads: 2}}}, 0, 0, hostswitch.CodeDataTooNew,
			"the stored data was written by nestbox 1.2.0 in a later form than nestbox 1.1.0 reads (database 3, it reads 2). " +
				"Run 'nestbox update' to bring the newest nestbox, or 'nestbox install --version 1.2.0' to bring the version that wrote it. Or move ~/.local/share/nestbox/state/nestbox.db away: nestbox then goes on " +
				"with its newest copy of the database that it can read, or with an empty one."},
		{config.DataForms{State: config.DataTooOld, By: "0.9.0"}, 0, 0, hostswitch.CodeDataTooOld,
			"the stored data is in an earlier form than nestbox 1.1.0 converts; install nestbox 0.9.0 first"},
	} {
		m := placed(t, layout.Linux)
		claude := m.lay.ClaudeExe("2.1.347")
		if err := os.MkdirAll(filepath.Dir(claude), 0o700); err != nil {
			t.Fatal(err)
		}
		m.write(claude, "")
		if err := os.Truncate(claude, 300<<20); err != nil {
			t.Fatal(err)
		}
		m.cfg.Forms = func(context.Context) (config.DataForms, error) { return c.forms, nil }
		m.cfg.SetSize = func(context.Context) (int64, error) { return c.size, nil }
		m.cfg.FreeSpace = func(string) (int64, error) { return c.free, nil }
		_, err := m.change()
		if e := switchError(t, err); e.Code != c.code || e.Stage != switchlog.StageCheck || e.Reason != c.error || !e.Runs || e.Log != "" {
			t.Errorf("the error is %+v", e)
		}
		contains(t, err.Error(), "nestbox 1.0.0 runs on")
		if m.journal() != nil || hostswitch.FileExists(m.lay.NestboxExe("1.1.0")) {
			t.Error("something was placed or written")
		}
		m.wantLink("1.0.0")
	}
}

func TestAnInstallNamesTheExtensionsThatRest(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.CheckExtensions = func(context.Context, string, map[string]string) ([]placing.Resting, error) {
		return []placing.Resting{{Extension: switchlog.Extension{Name: "notes", Version: "1.2.0", Problems: []string{"interface 1 is not served by this version"}}}}, nil
	}
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	contains(t, m.warn.String(), "notes 1.2.0 cannot run until it is updated: interface 1 is not served by this version. nestbox updates it after the switch, if a version that fits is out.\n")
	if j := m.journal(); len(j.Extensions) != 1 || j.Extensions[0].Name != "notes" {
		t.Errorf("the journal names %v", j.Extensions)
	}
}

// The services that were online when the switch began are waited for; one that
// does not come online is named with its reason and is no failure.
func TestAServiceThatDoesNotComeOnlineAfterTheSwitchIsNamed(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	row := func(short, state, reason string) map[string]any {
		return map[string]any{"folder": short, "state": state, "reason": reason}
	}
	before := []map[string]any{row("entry", "online", ""), row("web", "online", ""), row("docs", "online", ""), row("old", "disabled", "")}
	after := []map[string]any{row("entry", "online", ""), row("web", "down", "exit 1"), row("docs", "starting", ""), row("old", "disabled", "")}
	w := &rowsWarden{fakeWarden: m.warden, rows: before, seen: make(chan struct{}, 4096)}
	m.cfg.Warden = w
	takes := m.warden.begin
	m.warden.begin = func() *api.Error { w.rows = after; return takes() }
	st, _, err := m.changing(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(st.WereOnline, []string{"entry", "web", "docs"}) {
		t.Fatalf("online before: %v", st.WereOnline)
	}
	for len(w.seen) > 0 {
		<-w.seen
	}
	defer advanceWhileBlocked(m, w.seen, 10*reach.PollInterval)()
	left, err := st.waitOnline(context.Background(), st.WereOnline)
	if err != nil {
		t.Fatal(err)
	}
	if got := outcome.NotOnlineLine(left); got != "nestbox is installed. Not online: web (its service ended with exit code 1), docs (starting)." {
		t.Errorf("install says %q", got)
	}
}

type rowsWarden struct {
	*fakeWarden
	rows []map[string]any
	seen chan struct{}
}

func (w *rowsWarden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if req.Op == hostswitch.OpSwitchBegin {
		return w.fakeWarden.Call(ctx, req)
	}
	w.seen <- struct{}{}
	return api.Reply(map[string]any{"host": map[string]any{"nestbox": map[string]any{"version": "1.0.0"}}, "folders": w.rows})
}

func TestFollowingSaysWhatTheSwitchWaitsForAndEndsWhereAStageDoesNot(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerInstall, Kind: switchlog.KindConversion, From: "1.0.0", To: "1.1.0",
		WaitingFor: &switchlog.Waiting{What: "login_renewal"}}
	j.Begin(switchlog.StageBackup, m.clk.Now())
	j.WaitingFor = &switchlog.Waiting{What: "login_renewal"}
	if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	st := &state{Change: hostswitch.Change{Cfg: m.cfg, Out: m.out, Warn: m.warn}}
	ended := make(chan error, 1)
	go func() { ended <- st.Follow(context.Background(), "sw-1") }()
	for range 3 { // a wait is not counted against the stage
		m.clk.BlockUntil(1)
		m.clk.Advance(time.Hour)
	}
	m.clk.BlockUntil(1)
	j.WaitingFor = nil
	if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
	clocktest.Until("the end of what follows the switch", func() bool {
		if m.clk.Waiters() > 0 {
			m.clk.Advance(time.Minute)
		}
		return len(ended) > 0
	})
	if e := switchError(t, <-ended); e.InPlace || e.Reason != "it has not ended after 20 minutes" {
		t.Errorf("the error is %+v", e)
	}
	contains(t, m.warn.String(), "Waiting for the login renewal to end.\n")
}

// The journal cannot be written: nothing is stopped or changed.
func TestASwitchThatCannotBeRecordedIsNotBegun(t *testing.T) {
	t.Parallel()
	if os.Getuid() == 0 {
		t.Skip("root writes and reads where the mode forbids it")
	}
	m := placed(t, layout.Linux)
	m.cfg.Version = "1.0.0" // the same number, another file
	state := filepath.Dir(m.lay.SwitchJournal())
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(state, 0o700) })
	_, err := m.change()
	if e := switchError(t, err); e.Code != switchlog.CodeNotRecorded || e.InPlace || !e.Runs {
		t.Errorf("the error is %+v", e)
	}
	if b, _ := os.ReadFile(m.lay.NestboxExe("1.0.0")); string(b) != "nestbox program of 1.0.0" {
		t.Errorf("the program in place is %q", b)
	}
	if n := m.sh.count("systemctl --user stop"); n != 0 {
		t.Errorf("calls %v", m.sh.calls)
	}
}

// Another build of the version in place that fails to convert the data leaves
// the build before in its place, since the data is as that one reads it.
func TestAFailedBuildOfTheSameVersionLeavesTheOneBefore(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.Version = "1.0.0"
	m.converts(targetFails)
	m.warden.begin = nil
	var ran string
	m.sh.onLoad = func() { b, _ := os.ReadFile(m.lay.Bin()); ran = string(b) }
	_, err := m.change()
	switchError(t, err)
	m.wantData(dataBefore)
	if ran != "nestbox program of 1.0.0" {
		t.Errorf("the system service started %q", ran)
	}
}

// A warden that has just started cannot place its caller yet: it is asked
// again.
func TestAWardenThatHasJustStartedIsAskedAgain(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	takes, asked := m.warden.begin, 0
	m.warden.begin = func() *api.Error {
		if asked++; asked == 1 {
			go func() { m.clk.BlockUntil(1); m.clk.Advance(reach.PollInterval) }()
			return &api.Error{Code: api.CodeStarting}
		}
		return takes()
	}
	if _, err := m.change(); err != nil || asked != 2 {
		t.Fatal(asked, err)
	}
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
}

// On a host whose system service is not registered, as uninstall leaves it,
// the login comes before the start, as at a first install: the keeper that the
// system service's step starts then goes on with the switch.
//
//gate:slow two installs and an uninstall in one test, each recording and fsyncing its steps; the time follows the host's load
func TestAnInstallOfAnotherVersionAfterAnUninstallStartsItOnceTheLoginIsThere(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	m.cfg.Version = "1.1.0"
	m.converts(targetOK)
	m.write(m.lay.HostSettings(), dataBefore)
	m.cfg.HostName = ""
	takes, asked := m.sh.onLoad, 0
	m.sh.onLoad = func() {
		asked = m.claude.asked
		if j := m.journal(); j.Stage != switchlog.StageKeeper || j.Driver != nil || j.Result != nil {
			t.Errorf("the keeper that starts finds %+v", j)
		}
		takes()
	}
	before := m.claude.asked
	m.mustRun()
	if asked != before+1 {
		t.Errorf("the login was read %d times before the start", asked-before)
	}
	m.wantResult(switchlog.OutcomeDone, switchlog.StageDone, "")
	m.wantLink("1.1.0")
	contains(t, m.out.String(), "nestbox is installed. Its own folder, the entry, is online in the Claude app")
}

// jobWarden runs a job that may not be cut short when the switch is first
// offered, and knows the session that asks.
type jobWarden struct {
	*fakeWarden
	jobs []string // the answers to the first offers, "" none
	look func()   // runs once an offer was answered with a job and install waits
}

func (w *jobWarden) Call(ctx context.Context, req api.Request) (api.Response, error) {
	switch {
	case req.Op == "whoami":
		return api.Reply(map[string]any{"id": "6f0c1f0e", "folder": "web", "address": "mini/web/2", "title": nil})
	case req.Op == hostswitch.OpSwitchBegin && len(w.jobs) > 0:
		job := w.jobs[0]
		w.jobs = w.jobs[1:]
		go w.look()
		r, err := api.Reply(nil)
		r.WaitingFor = job
		return r, err
	}
	return w.fakeWarden.Call(ctx, req)
}

// untilWaiting returns once install sleeps on the test's clock.
func (m *host) untilWaiting() {
	clocktest.Until("install to sleep", func() bool { return m.clk.Waiters() > 0 })
}

func TestAJobThatMayNotBeCutShortIsWaitedFor(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	w := &jobWarden{fakeWarden: m.warden, jobs: []string{"backup", "backup", "login_renewal"}}
	m.cfg.Warden = w
	w.look = func() {
		m.untilWaiting()
		// A keeper that starts now passes the switch over.
		if j := m.journal(); j.Stage != switchlog.StageCheck || j.Driver == nil || j.WaitingFor == nil || j.Changed() {
			t.Errorf("while it waits the journal holds %+v", j)
		}
		m.clk.Advance(reach.PollInterval)
	}
	takes := m.warden.begin
	m.warden.begin = func() *api.Error {
		if j := m.journal(); j.Stage != switchlog.StageKeeper || j.Driver != nil || j.WaitingFor != nil {
			t.Errorf("the keeper is given %+v", j)
		}
		return takes()
	}
	if ended, err := m.change(); ended || err != nil {
		t.Fatal(ended, err)
	}
	m.wantLink("1.1.0")
	said := m.warn.String()
	if strings.Count(said, "Waiting for the backup to end.") != 1 || strings.Count(said, "Waiting for the login renewal to end.") != 1 {
		t.Errorf("install says %q", said)
	}
}

func TestAnInstallEndedWhileItWaitsForAJobChangesNothing(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m.cfg.Warden = &jobWarden{fakeWarden: m.warden, jobs: []string{"backup"}, look: func() { m.untilWaiting(); cancel() }}
	if _, _, err := m.changing(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	m.wantResult(switchlog.OutcomeFailed, switchlog.StageCheck, switchlog.CodeCancelled)
	m.wantLink("1.0.0")
}

func TestTheJournalNamesTheSessionThatAsked(t *testing.T) {
	t.Parallel()
	m := placed(t, layout.Linux)
	m.cfg.Environ = append(m.cfg.Environ, config.ServiceRoleEnv+"=folder")
	m.warden.begin = func() *api.Error { return nil }
	m.cfg.Warden = &jobWarden{fakeWarden: m.warden}
	if _, err := m.change(); err != nil {
		t.Fatal(err)
	}
	if a := m.journal().AskedBy; a == nil || a.Type != switchlog.AskedBySession || a.Folder != "web" || a.Session != "6f0c1f0e" || a.Address != "mini/web/2" {
		t.Errorf("asked by %+v", a)
	}
}
