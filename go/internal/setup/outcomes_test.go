package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/placing"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/reach"
	"nestbox/internal/setup/records"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

// ctrlC gives a function that is one Ctrl+C at the install of m. It returns once
// that has had its effect.
func (m *host) ctrlC() (press func()) {
	keys := make(chan os.Signal)
	m.cfg.CtrlC = keys
	return func() { keys <- os.Interrupt; keys <- nil }
}

// installs runs install while the clock goes on.
func (m *host) installs() (r outcome.Report, err error) {
	m.t.Helper()
	m.out.Reset()
	m.warn.Reset()
	m.goesOn(func() { r, err = Run(context.Background(), m.cfg) }, nil)
	return r, err
}

// atRead is an input that calls first when it is read and then gives nothing.
type atRead struct{ first func() }

func (r atRead) Read([]byte) (int, error) { r.first(); select {} }

// loggedOutNow has the host without a login, and a login that waits for a code.
func (m *host) loggedOutNow() {
	m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedOut}, 0
	m.claude.session = &stubLogin{url: "https://claude.ai/login"}
}

// atCall is a warden at whose requests something happens.
type atCall struct {
	reach.Warden
	does func(req api.Request)
}

func (w atCall) Call(ctx context.Context, req api.Request) (api.Response, error) {
	w.does(req)
	return w.Warden.Call(ctx, req)
}

// ended is what is seen of an install.
type ended struct {
	outcome string
	exit    int
	says    string // the whole result, or a part of the error
	warns   string // a part of standard error
}

func (m *host) wantEnd(r outcome.Report, err error, want ended) {
	m.t.Helper()
	said := m.out.String()
	if i := strings.LastIndex(strings.TrimSuffix(said, "\n"), "\n"); i >= 0 {
		said = said[i+1:]
	}
	if fails := want.outcome == outcome.Failed || want.outcome == outcome.NeedsLogin; fails != (err != nil) || r.Outcome != want.outcome || r.Exit != want.exit {
		m.t.Errorf("outcome %s, exit %d, %v; want %s, %d", r.Outcome, r.Exit, err, want.outcome, want.exit)
	}
	if err != nil {
		if !strings.Contains(err.Error(), want.says) || r.Message != err.Error() {
			m.t.Errorf("the error is %q", err)
		}
	} else if said != want.says+"\n" || r.Message != want.says {
		m.t.Errorf("the result is %q, want %q", said, want.says)
	}
	if !strings.Contains(m.warn.String(), want.warns) {
		m.t.Errorf("standard error lacks %q:\n%s", want.warns, m.warn)
	}
}

const (
	saysNoLogin     = "nestbox does not run yet, since it has no login to Claude ("
	saysEntryLeft   = "Not done yet: waiting for the entry to come online. 'nestbox install' goes on from there.\n"
	saysLoginEnded  = " Its login to Claude has ended: run 'nestbox login renew'."
	saysByItself    = "The wait was ended; %s online without it. 'nestbox status' shows how it stands.\n"
	placedInstall   = "~/.local/share/nestbox/bin/nestbox install"
	saysEntryOnline = "Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry."
)

// How a first install ends.
//
//gate:slow installs in every case, each recording its steps
func TestHowAFirstInstallEnds(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		prepare func(m *host, press func())
		want    ended
		rows    string // the step that is not recorded
		again   string // the result once what was missing is there
	}{
		"complete": {func(*host, func()) {}, ended{outcome.Installed, 0, "nestbox is installed. " + saysEntryOnline, "Next: "}, "", "nestbox is already installed. The entry is online."},
		"no login, no terminal": {func(m *host, _ func()) { m.loggedOutNow() },
			ended{outcome.NeedsLogin, api.ExitNotAllowed, saysNoLogin + "no code was entered). Run '" + placedInstall + "' again in a terminal to log in", ""}, stepLogin,
			"nestbox is installed. " + saysEntryOnline},
		"no login at a terminal": {func(m *host, _ func()) { m.loggedOutNow(); m.cfg.Terminal = true },
			ended{outcome.NeedsLogin, api.ExitError, saysNoLogin + "no code was entered). Run '" + placedInstall + "' again to log in", ""}, stepLogin,
			"nestbox is installed. " + saysEntryOnline},
		"Ctrl+C at the login": {func(m *host, press func()) { m.loggedOutNow(); m.cfg.Terminal, m.cfg.In = true, atRead{press} },
			ended{outcome.NeedsLogin, api.ExitError, saysNoLogin + "the login was cancelled). Run '" + placedInstall + "' again to log in", ""}, stepLogin,
			"nestbox is installed. " + saysEntryOnline},
		"a code that is not accepted": {func(m *host, _ func()) {
			m.loggedOutNow()
			m.cfg.Terminal, m.claude.session.err = true, claudecli.ErrLoginFailed
			m.in.WriteString("wrong\n")
		}, ended{outcome.NeedsLogin, api.ExitError, saysNoLogin + "the login did not go through: the code was not accepted)", ""}, stepLogin, "nestbox is installed. " + saysEntryOnline},
		"the entry does not come online": {func(m *host, _ func()) { m.warden.states, m.warden.reason = []string{"held"}, "login_invalid" },
			ended{outcome.Installed, 0, "nestbox is installed. Its own folder, the entry, is not online: login invalid.", saysEntryLeft}, stepEntry, "nestbox is installed. " + saysEntryOnline},
		"Ctrl+C at the wait for the entry": {func(m *host, press func()) {
			m.warden.states = []string{"starting"}
			looks := 0
			m.cfg.Warden = atCall{m.warden, func(api.Request) {
				if looks++; looks == 2 {
					press()
				}
			}}
		}, ended{outcome.Installed, 0, "nestbox is installed. Its own folder, the entry, is not online: starting.", saysEntryLeft}, stepEntry, "nestbox is installed. " + saysEntryOnline},
		"Ctrl+C before the warden has answered": {func(m *host, press func()) {
			m.warden.states = []string{"no warden"}
			m.cfg.Warden = atCall{m.warden, func(api.Request) { press() }}
		}, ended{outcome.Installed, 0, "nestbox is installed. Its own folder, the entry, is not online: nestbox's background process is not answering yet.", saysEntryLeft}, stepEntry, "nestbox is installed. " + saysEntryOnline},
		"the warden does not answer": {func(m *host, _ func()) { m.warden.states = []string{"no warden"} },
			ended{outcome.Failed, api.ExitWardenDown, "nestbox 1.0.0 is in place but does not run: starting it failed (start): nestbox's background process is not answering", ""}, stepEntry,
			"nestbox is installed. " + saysEntryOnline},
		"Ctrl+C in another step": {func(m *host, press func()) { m.claude.onVerify = press },
			ended{outcome.Failed, api.ExitError, "install was interrupted at the step \"downloading and verifying Claude Code\"; run " + placedInstall + " again, steps already done are skipped", ""},
			stepLogin, "nestbox is installed. " + saysEntryOnline},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			sound := m.cfg
			c.prepare(m, m.ctrlC())
			r, err := m.installs()
			m.wantEnd(r, err, c.want)
			rows := m.rows("")
			if rows[hostswitch.StepCopy] != "done" || c.rows != "" && rows[c.rows] != "" || (rows[rowSetupComplete] != "") != (name == "complete") {
				t.Errorf("the records are %v", rows)
			}
			// The link is the last step; before it a failure names the program by its path.
			if _, err := os.Lstat(m.lay.Shortcut()); (err != nil) != strings.Contains(c.want.says, placedInstall) && c.want.exit != 0 {
				if name != "a code that is not accepted" { // of whose text a part is held against
					t.Errorf("the link: %v", err)
				}
			}
			if noLogin := c.want.outcome == outcome.NeedsLogin; noLogin && m.sh.loaded {
				t.Error("the system service was started without a login")
			}
			m.cfg, m.claude.statuses, m.claude.onVerify = sound, []claudecli.Auth{loggedIn}, nil
			m.warden.states, m.warden.reason = []string{"online"}, ""
			if r, err = m.installs(); err != nil || r.Message != c.again || r.Exit != 0 {
				t.Errorf("the next one: %+v, %v", r, err)
			}
		})
	}
}

// How an install ends on a host where nestbox was in place.
//
//gate:slow installs twice in every case, each recording its steps
func TestHowAnInstallEndsWhereNestboxWasInPlace(t *testing.T) {
	t.Parallel()
	next := func(m *host) { m.cfg.Version = "1.1.0"; m.setSelf("nestbox program, build 2") }
	for name, c := range map[string]struct {
		prepare func(m *host, press func())
		want    ended
	}{
		"nothing to do": {func(*host, func()) {}, ended{outcome.AlreadyInstalled, 0, "nestbox is already installed. The entry is online.", ""}},
		"the login has ended": {func(m *host, _ func()) { m.loggedOutNow(); m.claude.session = nil }, // no login is started
			ended{outcome.AlreadyInstalled, 0, "nestbox is already installed." + saysLoginEnded, ""}},
		"the login is by a key": {func(m *host, _ func()) {
			m.claude.statuses, m.claude.asked = []claudecli.Auth{{LoggedIn: true, Method: "api_key"}}, 0
		}, ended{outcome.AlreadyInstalled, 0, "nestbox is already installed. Its login is by \"api_key\", and Remote Control needs a claude.ai login: run 'nestbox login renew'.", ""}},
		"the login is being renewed": {func(m *host, _ func()) {
			m.loggedOutNow()
			release, err := fsx.TryLock(m.lay.RenewLock())
			if err != nil {
				m.t.Fatal(err)
			}
			m.t.Cleanup(release)
		}, ended{outcome.AlreadyInstalled, 0, "nestbox is already installed. Its login to Claude has ended, and a renewal of it is under way.", ""}},
		"the login has ended, another version": {func(m *host, _ func()) {
			m.loggedOutNow()
			next(m)
			m.warden.begin = func() *api.Error {
				m.warden.states, m.warden.calls = []string{"no warden", "starting/registering", "held/login_invalid"}, 0
				return m.keeperTakes()
			}
		}, ended{outcome.Installed, 0, "nestbox is installed. Not online: the entry (login invalid)." + saysLoginEnded, ""}},
		"stopped, the login has ended": {func(m *host, _ func()) { m.loggedOutNow(); m.sh.loaded = false },
			ended{outcome.Installed, 0, "nestbox is installed. It has no login to Claude (no code was entered): run 'nestbox login renew'.", ""}},
		"stopped, Ctrl+C at the login": {func(m *host, press func()) {
			m.loggedOutNow()
			m.sh.loaded, m.cfg.Terminal, m.cfg.In = false, true, atRead{press}
		}, ended{outcome.Installed, 0, "nestbox is installed. It has no login to Claude (the login was cancelled): run 'nestbox login renew'.", ""}},
		"stopped": {func(m *host, _ func()) {
			m.sh.loaded = false
			m.warden.states = []string{"no warden", "starting", "online"}
			m.warden.calls = 0
		},
			ended{outcome.Installed, 0, "nestbox is installed. " + saysEntryOnline, ""}},
		"stopped, the entry does not come online": {func(m *host, _ func()) { m.sh.loaded = false; m.warden.states = []string{"starting/registering"} },
			ended{outcome.Installed, 0, "nestbox is installed. Its own folder, the entry, is not online: registering.", ""}},
		"stopped, the warden does not answer": {func(m *host, _ func()) { m.sh.loaded = false; m.warden.states = []string{"no warden"} },
			ended{outcome.Failed, api.ExitWardenDown, "nestbox 1.0.0 is in place but does not run: starting it failed (start): nestbox's background process is not answering", ""}},
		"stopped, Ctrl+C at the wait for the entry": {func(m *host, press func()) {
			m.sh.loaded, m.warden.states = false, []string{"starting/registering"}
			m.cfg.Warden = atCall{m.warden, func(api.Request) { press() }}
		}, ended{outcome.Installed, 0, "nestbox is installed. Its own folder, the entry, is not online: registering.", fmt.Sprintf(saysByItself, "the entry comes")}},
		"the login has ended and the warden does not answer": {func(m *host, _ func()) { m.loggedOutNow(); m.warden.states = []string{"no warden"} },
			ended{outcome.Failed, api.ExitWardenDown, "nestbox 1.0.0 is in place but does not run: starting it failed (start): nestbox's background process is not answering", ""}},
		"the entry is not online": {func(m *host, _ func()) { m.warden.states, m.warden.reason = []string{"held"}, "login_invalid" },
			ended{outcome.AlreadyInstalled, 0, "nestbox is already installed. The entry is held (login invalid).", ""}},
		"a service does not come online on another version": {func(m *host, _ func()) {
			next(m)
			m.warden.begin = func() *api.Error {
				m.warden.states, m.warden.calls = []string{"starting"}, 0
				return m.keeperTakes()
			}
		}, ended{outcome.Installed, 0, "nestbox is installed. Not online: the entry (starting).", ""}},
		"Ctrl+C at the wait for the services": {func(m *host, press func()) {
			next(m)
			looks := 0
			m.warden.begin = func() *api.Error {
				m.warden.states, m.warden.calls = []string{"no warden", "starting"}, 0
				m.cfg.Warden.(*pressing).at = func() {
					if looks++; looks == 3 {
						press()
					}
				}
				return m.keeperTakes()
			}
			m.cfg.Warden = &pressing{Warden: m.warden}
		}, ended{outcome.Installed, 0, "nestbox is installed. Not online: the entry (starting).", fmt.Sprintf(saysByItself, "the services come")}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := newHost(t, layout.Linux)
			m.warden.version = "1.0.0"
			m.mustRun()
			c.prepare(m, m.ctrlC())
			r, err := m.installs()
			m.wantEnd(r, err, c.want)
			if !m.sh.loaded {
				t.Error("the system service does not run")
			}
			if strings.Contains(m.warn.String(), "Next: ") {
				t.Errorf("the next step of a first install is named:\n%s", m.warn)
			}
			if held := strings.Contains(c.want.says, "Not online: the entry"); held != (len(r.NotOnline) == 1) {
				t.Errorf("not online: %+v", r.NotOnline)
			}
		})
	}
}

// pressing is a warden at whose requests, once at is set, something happens.
type pressing struct {
	reach.Warden
	at func()
}

func (w *pressing) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if w.at != nil {
		w.at()
	}
	return w.Warden.Call(ctx, req)
}

// Ctrl+C at a switch of versions: until something has changed it is cancelled;
// from then on it goes on, and the command says so and ends.
//
//gate:slow it starts the program that install has just placed; macOS checks a new file at its first start
func TestWhatCtrlCDoesToASwitch(t *testing.T) {
	t.Parallel()
	const (
		cancelled  = "nestbox 1.1.0 is not installed: it was cancelled before anything had changed. nestbox 1.0.0 runs on"
		goesOn     = "The switch to nestbox 1.1.0 goes on; 'nestbox version' shows the result."
		cancelling = "Cancelling the switch to nestbox 1.1.0, unless it has begun already.\n"
		says       = "The switch to nestbox 1.1.0 goes on; this command ends once it is handed on.\n"
	)
	for name, c := range map[string]struct {
		prepare func(m *host, press func())
		want    ended
		link    string
		result  string // of the journal; "" for none, or no journal
	}{
		"at the check": {func(m *host, press func()) {
			m.cfg.CheckExtensions = func(context.Context, string, map[string]string) ([]placing.Resting, error) { press(); return nil, nil }
		}, ended{outcome.Failed, api.ExitError, cancelled, ""}, "1.0.0", ""},
		"as the program is placed": {func(m *host, press func()) {
			m.cfg.WritePlugin = func(string, string, string) error { press(); return nil }
		}, ended{outcome.Failed, api.ExitError, cancelled, ""}, "1.0.0", ""},
		"while a job is waited for": {func(m *host, press func()) {
			m.cfg.Warden = waitsFor{m.warden, press}
		}, ended{outcome.Failed, api.ExitError, cancelled, cancelling + "Waiting for the backup to end.\n"}, "1.0.0", switchlog.OutcomeFailed},
		"as a warden is asked that does not know the request": {func(m *host, press func()) {
			m.warden.begin = nil
			m.cfg.Warden = atCall{m.warden, func(req api.Request) {
				if req.Op == hostswitch.OpSwitchBegin {
					press()
				}
			}}
		}, ended{outcome.Failed, api.ExitError, cancelled, cancelling}, "1.0.0", switchlog.OutcomeFailed},
		"while the keeper drives it": {func(m *host, press func()) {
			m.warden.begin = func() *api.Error {
				j := m.journal()
				j.Driver = &switchlog.Driver{PID: os.Getppid()}
				m.putJournal(j)
				go func() { m.clk.BlockUntil(1); press() }()
				return nil
			}
		}, ended{outcome.Installed, 0, goesOn, ""}, "1.0.0", ""},
		"while install drives it": {func(m *host, press func()) {
			m.converts(targetOK)
			m.warden.begin = nil
			m.sh.onStop = press
			m.sh.onLoad = nil
		}, ended{outcome.Installed, 0, goesOn, says}, "1.1.0", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := placed(t, layout.Linux)
			press := m.ctrlC()
			c.prepare(m, press)
			r, err := m.installs()
			m.wantEnd(r, err, c.want)
			m.wantLink(c.link)
			j, got := m.journal(), ""
			if j != nil && j.Result != nil {
				got = j.Result.Outcome
			}
			if got != c.result || !m.sh.loaded {
				t.Errorf("the journal is %+v, nestbox runs: %v", j, m.sh.loaded)
			}
			if c.want.exit != 0 && r.Code != switchlog.CodeCancelled {
				t.Errorf("the code is %q", r.Code)
			}
			if name == "while install drives it" {
				m.wantData(dataConverted)
				if j.Driver != nil || j.Stage != switchlog.StageKeeper {
					t.Errorf("the switch is not handed on: %+v", j)
				}
			}
		})
	}
}

// waitsFor is a warden that has a backup under way.
type waitsFor struct {
	reach.Warden
	press func()
}

func (w waitsFor) Call(ctx context.Context, req api.Request) (api.Response, error) {
	if req.Op != hostswitch.OpSwitchBegin {
		return w.Warden.Call(ctx, req)
	}
	w.press()
	return api.Response{OK: true, WaitingFor: "backup"}, nil
}

// A failure after the link was made still says how the command is found, and one
// before it names the program by a path that can be typed as it stands.
func TestAFailedInstallNamesACommandThatIsFound(t *testing.T) {
	t.Parallel()
	m := everydayHost(t, false)
	m.warden.states = []string{"no warden"}
	r, err := m.installs()
	if err == nil || r.Exit != api.ExitWardenDown || !strings.Contains(m.warn.String(), "~/.local/bin is not on PATH. To run nestbox by name, add this line to ~/.zshrc:\n") {
		t.Errorf("%v\n%s", err, m.warn)
	}
	m = newHost(t, layout.MacOS)
	m.loggedOutNow()
	if _, err := m.installs(); err == nil || !strings.Contains(err.Error(), `Run '~/Library/Application\ Support/nestbox/bin/nestbox install' again in a terminal`) {
		t.Error(err)
	}
}

// inPackage is a host on which nestbox was installed and a package's own supervisor
// starts it, which has not done so yet; its login has ended, and none can be begun.
func inPackage(t *testing.T) (m *host, definition string) {
	t.Helper()
	m = newHost(t, layout.Linux)
	m.warden.version = "1.0.0"
	m.mustRun()
	m.loggedOutNow()
	m.claude.session, m.sh.loaded, m.sh.calls, m.cfg.Platform = nil, false, nil, supervised{m.cfg.Platform}
	m.warden.states, m.warden.calls = []string{"no warden"}, 0
	return m, m.cfg.Platform.Files((&state{Change: hostswitch.Change{Cfg: m.cfg}}).SystemServiceSpec())[0].Path
}

// forget takes records of install away.
func (m *host) forget(names ...string) {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	if err := errors.Join((records.Table{DB: db, Clk: m.clk}).Delete(context.Background(), names...), db.Close()); err != nil {
		m.t.Fatal(err)
	}
}

// stepTimes are the records of install with their times.
func (m *host) stepTimes() (out []string) {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT name || ' ' || at FROM setup_steps ORDER BY name`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	if err != nil {
		m.t.Fatal(err)
	}
	return out
}

// Where a package's own supervisor starts nestbox, an install of the version in place
// starts nothing and begins no login. It puts back the file that the supervisor's script
// reads, and records nothing anew.
func TestAnInstallOfTheVersionInPlaceInAPackageLeavesTheStartToThePlatform(t *testing.T) {
	t.Parallel()
	for name, spoil := range map[string]func(m *host, file string){
		"whole":           func(*host, string) {},
		"changed by hand": func(m *host, file string) { m.write(file, "x") },
		"gone": func(m *host, file string) {
			if err := os.Remove(file); err != nil {
				m.t.Fatal(err)
			}
		},
		"no records": func(m *host, _ string) {
			if err := errors.Join(os.Remove(m.lay.DB()), os.RemoveAll(m.lay.DBBackups())); err != nil {
				m.t.Fatal(err)
			}
		},
		"its entry never came online": func(m *host, _ string) { m.forget(stepEntry, rowSetupComplete) },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m, file := inPackage(t)
			was, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			spoil(m, file)
			var times [2][]string
			for i := range times {
				began := m.clk.Now()
				r, err := m.installs()
				m.wantEnd(r, err, ended{outcome.AlreadyInstalled, 0, "nestbox is already installed; the platform starts it.", ""})
				if waited := m.clk.Now().Sub(began); waited > 0 {
					t.Errorf("install waited %s for what does not run", waited)
				}
				times[i] = m.stepTimes()
				m.clk.Advance(time.Minute)
			}
			if !slices.Equal(times[0], times[1]) {
				t.Errorf("recorded anew by the second:\n%q\nafter\n%q", times[1], times[0])
			}
			if now, _ := os.ReadFile(file); string(now) != string(was) {
				t.Errorf("the file that nestbox is started by is\n%s\nwant\n%s", now, was)
			}
			for _, verb := range []string{"start", "restart", "stop", "enable", "daemon-reload"} {
				if m.sh.count("systemctl --user "+verb) != 0 {
					t.Errorf("install told the supervisor something itself: %v", m.sh.calls)
				}
			}
			if m.sh.loaded {
				t.Error("install started nestbox")
			}
		})
	}
}

// What only looks like it: a first install that was ended before nestbox had started is
// gone on with, and beside a nestbox that runs the entry is looked at.
func TestAnInstallInAPackageStartsWhatNeverStartedAndLooksAtWhatRuns(t *testing.T) {
	t.Parallel()
	m, _ := inPackage(t)
	m.claude.statuses, m.claude.asked = []claudecli.Auth{loggedIn}, 0
	m.warden.states = []string{"online"}
	m.forget(stepSystemService, sysservice.SpecRow, stepEntry, stepShortcut, rowSetupComplete)
	r, err := m.installs()
	m.wantEnd(r, err, ended{outcome.Installed, 0, "nestbox is installed. " + saysEntryOnline, ""})
	if !m.sh.loaded {
		t.Error("nobody starts nestbox")
	}
	r, err = m.installs()
	m.wantEnd(r, err, ended{outcome.AlreadyInstalled, 0, "nestbox is already installed. The entry is online.", ""})
}
