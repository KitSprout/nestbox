package setup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/clocktest"
	"nestbox/internal/download"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/fakerelease"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

func TestMain(m *testing.M) {
	fakeclaude.RunIfAsked(targetEnv, installEnv)
	runTargetIfAsked()
	runInstallIfAsked()
	os.Exit(m.Run())
}

const claudeVersion = "2.1.327"

// shell stands for the system service manager's commands: it records them and
// answers like a manager that has the system service loaded once it was enabled or
// bootstrapped.
type shell struct {
	mu     sync.Mutex
	calls  []string
	loaded bool
	fail   map[string]error // by command-line prefix
	sysDir string
	// lingerDir is where systemd keeps the accounts that linger.
	lingerDir string
	// onLoad runs when the system service is loaded, that is started.
	onLoad func()
	// onStop runs when it is stopped.
	onStop func()
	// loadedFrom is the definition file the manager reports for the loaded
	// system service; "": none named.
	loadedFrom string
}

func (s *shell) run(_ context.Context, name string, args ...string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := strings.Join(append([]string{name}, args...), " ")
	s.calls = append(s.calls, line)
	for p, err := range s.fail {
		if strings.HasPrefix(line, p) {
			return nil, err
		}
	}
	switch {
	case strings.Contains(line, "is-enabled"), strings.Contains(line, "is-active"), strings.HasPrefix(line, "launchctl print"):
		if !s.loaded {
			return nil, &sysservice.ExitError{Code: 3}
		}
		if s.loadedFrom != "" && strings.HasPrefix(line, "launchctl print") {
			return []byte("\tpath = " + s.loadedFrom + "\n"), nil
		}
	case strings.HasPrefix(line, "systemctl --user show -p FragmentPath"):
		if s.loaded {
			return []byte("FragmentPath=" + s.loadedFrom + "\n"), nil
		}
	case strings.Contains(line, "enable --now"), strings.HasPrefix(line, "launchctl bootstrap gui"), strings.HasPrefix(line, "launchctl bootstrap user"):
		s.loaded = true
		if s.onLoad != nil {
			s.onLoad()
		}
	case strings.HasPrefix(line, "systemctl --user start"):
		s.loaded = true
		if s.onLoad != nil {
			s.onLoad()
		}
	case strings.Contains(line, "disable --now"), strings.HasPrefix(line, "systemctl --user stop"), strings.HasPrefix(line, "launchctl bootout user"):
		s.loaded = false
		if s.onStop != nil {
			s.onStop()
		}
	case strings.HasPrefix(line, "loginctl enable-linger"):
		return nil, os.WriteFile(filepath.Join(s.lingerDir, args[1]), nil, 0o600)
	case strings.HasPrefix(line, "sudo rm -f"):
		_ = os.Remove(args[len(args)-1])
	case strings.HasPrefix(line, "sudo /usr/bin/install"):
		// stands for sudo install: copy the staged file into place
		b, err := os.ReadFile(args[len(args)-2])
		if err != nil {
			return nil, err
		}
		return nil, os.WriteFile(args[len(args)-1], b, 0o644)
	}
	return nil, nil
}

func (s *shell) count(prefix string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, c := range s.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

// stubClaude is a Claude Code whose answers the test scripts. The check of it
// and the rest accept anything unless set.
type stubClaude struct {
	claudecli.Claude
	exe      string
	verify   error
	statuses []claudecli.Auth // answers of AuthStatus in turn; the last repeats
	authErr  error
	session  *stubLogin
	asked    int
	onVerify func()
	// plugins are the claude plugin commands run, each as one line; settings,
	// when set, is the user settings file they write as Claude Code does.
	plugins   []string
	settings  string
	pluginErr error // the answer of every plugin command
}

// Plugin stands in for `claude plugin`: it records the command and writes the
// two keys Claude Code's own commands write.
func (c *stubClaude) Plugin(_ context.Context, args ...string) error {
	c.plugins = append(c.plugins, strings.Join(args, " "))
	if c.pluginErr != nil {
		return c.pluginErr
	}
	if c.settings == "" {
		return nil
	}
	doc := map[string]any{}
	if b, err := os.ReadFile(c.settings); err == nil {
		_ = json.Unmarshal(b, &doc)
	}
	section := func(key string) map[string]any {
		m, _ := doc[key].(map[string]any)
		if m == nil {
			m = map[string]any{}
		}
		doc[key] = m
		return m
	}
	switch {
	case len(args) == 3 && args[0] == "marketplace" && args[1] == "add":
		section("extraKnownMarketplaces")["nestbox-local"] = map[string]any{"source": map[string]any{"source": "directory", "path": args[2]}}
	case len(args) == 2 && (args[0] == "install" || args[0] == "enable"):
		section("enabledPlugins")[args[1]] = true
	case len(args) == 3 && args[0] == "marketplace" && args[1] == "remove":
		delete(section("extraKnownMarketplaces"), args[2])
		delete(section("enabledPlugins"), "nestbox@"+args[2])
	}
	b, _ := json.Marshal(doc)
	if err := os.MkdirAll(filepath.Dir(c.settings), 0o700); err != nil {
		return err
	}
	return os.WriteFile(c.settings, b, 0o600)
}

func (c *stubClaude) Exe() string { return c.exe }

// Version is that of the folder the executable was placed in.
func (c *stubClaude) Version(context.Context) (claudecli.Version, error) {
	if c.onVerify != nil {
		c.onVerify()
	}
	return claudecli.ParseVersion(filepath.Base(filepath.Dir(c.exe)))
}

// Short prints what a good Claude Code does, unless verify is set.
func (c *stubClaude) Short(_ context.Context, args ...string) (claudecli.Printed, error) {
	return claudecli.Printed{Stdout: fakeclaude.CheckOutput(args...)}, c.verify
}
func (c *stubClaude) AuthStatus(context.Context) (claudecli.Auth, error) {
	if c.authErr != nil {
		return claudecli.Auth{}, c.authErr
	}
	i := min(c.asked, len(c.statuses)-1)
	c.asked++
	return c.statuses[i], nil
}
func (c *stubClaude) StartLogin(context.Context) (claudecli.LoginSession, string, error) {
	if c.session == nil {
		return nil, "", errors.New("no login expected")
	}
	return c.session, c.session.url, nil
}

type stubLogin struct {
	url    string
	err    error
	codes  []string
	closed bool
}

func (l *stubLogin) Code(_ context.Context, code logx.Secret) (claudecli.LoginResult, error) {
	l.codes = append(l.codes, code.Reveal())
	return claudecli.LoginResult{}, l.err
}
func (l *stubLogin) Close() { l.closed = true }

var (
	loggedIn  = claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI}
	loggedOut = claudecli.Auth{}
)

// host is one temporary host: its home, data location, release site,
// system service manager and install configuration.
type host struct {
	t      *testing.T
	home   string
	lay    layout.Layout
	clk    *clocktest.Fake
	site   *fakerelease.ClaudeSite
	sh     *shell
	svc    *sysservice.Manager
	self   string
	out    *bytes.Buffer
	warn   *bytes.Buffer
	in     *bytes.Buffer
	claude *stubClaude
	warden *fakeWarden
	cfg    Config
}

// goosOf is the system of an installation of env.
func goosOf(env layout.Env) string {
	if env == layout.MacOS {
		return "darwin"
	}
	return "linux"
}

func newHost(t *testing.T, env layout.Env) *host {
	t.Helper()
	// a short path: the socket path of the data location has a length limit
	// and a name that a pattern would read as another one
	home, err := os.MkdirTemp("/tmp", "nb[1]set")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	// The Unraid plugin passes its data home and config folder in the
	// environment; a test gives it places under its own home.
	getenv := func(string) string { return "" }
	if env == layout.Unraid {
		getenv = func(k string) string {
			switch k {
			case "XDG_DATA_HOME":
				return filepath.Join(home, "xdg")
			case "CLAUDE_CONFIG_DIR":
				return filepath.Join(home, ".claude")
			}
			return ""
		}
	}
	lay, err := layout.New(env, home, getenv)
	if err != nil {
		t.Fatal(err)
	}
	clk := clocktest.New(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	site := fakerelease.NewClaude(t)
	site.SetChannel("latest", claudeVersion)
	site.AddVersion(t, claudeVersion, "linux-x64", []byte("#!/bin/sh\necho stand-in\n"))
	dist, err := download.New(site.Config(t, lay, "linux-x64", clk, nil))
	if err != nil {
		t.Fatal(err)
	}
	m := &host{t: t, home: home, lay: lay, clk: clk, site: site, out: &bytes.Buffer{}, warn: &bytes.Buffer{}, in: &bytes.Buffer{}}
	m.sh = &shell{sysDir: t.TempDir(), lingerDir: t.TempDir(), fail: map[string]error{}}
	m.svc, err = sysservice.New(sysservice.Config{Layout: lay, Env: env, Run: m.sh.run, RunTTY: m.sh.run, UID: 501, SystemDir: m.sh.sysDir, AccountHome: home,
		User: "tester", LingerDir: m.sh.lingerDir})
	if err != nil {
		t.Fatal(err)
	}
	m.self = filepath.Join(t.TempDir(), "nestbox-self")
	m.setSelf("nestbox program, build 1")
	m.claude = &stubClaude{statuses: []claudecli.Auth{loggedIn}}
	m.cfg = Config{
		Layout: lay, Out: m.out, Err: m.warn, Self: m.self, Version: "1.0.0", Reader: 1,
		Environ: []string{"PATH=/usr/bin:/bin:" + filepath.Join(home, "bin"), "HOME=" + home},
		User:    "tester", GOOS: goosOf(env), AddWait: 3 * time.Minute, Clock: clk, Platform: m.svc, Dist: dist,
		Claude: func(exe string, _ []string) (claudecli.Claude, error) {
			m.claude.exe = exe
			return m.claude, nil
		},
	}
	m.cfg.In = m.in
	m.warden = &fakeWarden{states: []string{"online"}}
	m.warden.begin = m.keeperTakes
	m.cfg.Warden = m.warden
	m.sh.onLoad = func() { _ = m.keeperTakes() }
	return m
}

// keeperTakes stands for the keeper of either version: it takes a switch that
// nobody drives, if there is one, and carries it to its end at once.
func (m *host) keeperTakes() *api.Error {
	j, err := switchlog.Read(m.lay.SwitchJournal())
	if err != nil || !j.UnderWay() || j.Driver != nil {
		return nil
	}
	for _, s := range []string{switchlog.StageKeeper, switchlog.StageStart, switchlog.StageDone} {
		j.Begin(s, m.clk.Now())
	}
	m.point(j.To)
	j.End(switchlog.OutcomeDone, "", "", m.clk.Now())
	if err := switchlog.Write(m.lay.SwitchJournal(), j); err != nil {
		m.t.Error(err)
	}
	m.warden.runs(j.To)
	return nil
}

// point makes bin/nestbox name version.
func (m *host) point(version string) {
	m.t.Helper()
	_ = os.Remove(m.lay.Bin())
	if err := os.Symlink(m.lay.NestboxExe(version), m.lay.Bin()); err != nil {
		m.t.Fatal(err)
	}
}

func (m *host) setSelf(content string) {
	m.t.Helper()
	if err := os.WriteFile(m.self, []byte(content), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

// run runs install and returns its error; the output so far is in m.out.
func (m *host) run() error {
	m.t.Helper()
	m.out.Reset()
	m.warn.Reset()
	_, err := Run(context.Background(), m.cfg)
	return err
}

func (m *host) mustRun() {
	m.t.Helper()
	if err := m.run(); err != nil {
		m.t.Fatalf("install failed: %v\noutput:\n%s", err, m.out)
	}
}

// rows reads the setup_steps rows with the given name prefix.
func (m *host) rows(prefix string) map[string]string {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(Module()); err != nil {
		m.t.Fatal(err)
	}
	got, err := records{db: db, clk: m.clk}.list(context.Background(), prefix)
	if err != nil {
		m.t.Fatal(err)
	}
	return got
}

func contains(t *testing.T, text, want string) {
	t.Helper()
	if !strings.Contains(text, want) {
		t.Errorf("missing %q in:\n%s", want, text)
	}
}

// replaceWithOtherSigner replaces the site's manifest of claudeVersion with
// one signed by a key the install does not pin.
func replaceWithOtherSigner(t *testing.T, m *host) {
	t.Helper()
	key := fakerelease.NewKey(t, "other")
	m.site.AddVersionSignedBy(t, claudeVersion, "linux-x64", []byte("#!/bin/sh\necho other\n"), key)
}

// fakeWarden answers the status request with the entry in each of its states
// in turn; the last repeats. A state "no warden" is a warden that is not
// answering yet.
type fakeWarden struct {
	mu     sync.Mutex
	states []string
	reason string
	calls  int
	// version is the nestbox version the warden says it runs; "": none said.
	version string
	// former is a warden of 0.4, which knows the status by its former name.
	former bool
	// begin answers the request that hands a switch to the keeper; nil: the
	// warden does not know the request.
	begin func() *api.Error
	seen  chan struct{} // a value for each request, for a test that moves the clock
}

// runs says from now on that the warden runs version, where it said one.
func (w *fakeWarden) runs(version string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.version != "" {
		w.version = version
	}
}

func (w *fakeWarden) looked() <-chan struct{} { return w.channel() }

func (w *fakeWarden) channel() chan struct{} {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.seen == nil {
		w.seen = make(chan struct{}, 4096)
	}
	return w.seen
}

func (w *fakeWarden) Call(_ context.Context, req api.Request) (api.Response, error) {
	if req.Op == opSwitchBegin {
		if w.begin == nil {
			return api.Fail(&api.Error{Code: api.CodeUnknownOp, Message: "unknown operation switch_begin"}), nil
		}
		if e := w.begin(); e != nil {
			return api.Fail(e), nil
		}
		return api.Reply(nil)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if knows := map[bool]string{true: opStatusFormer, false: opStatus}[w.former]; req.Op != knows {
		return api.Fail(&api.Error{Code: api.CodeUnknownOp, Message: "nestbox has no operation " + req.Op}), nil
	}
	i := min(w.calls, len(w.states)-1)
	w.calls++
	if w.seen != nil {
		select {
		case w.seen <- struct{}{}:
		default:
		}
	}
	if w.states[i] == "no warden" {
		return api.Response{}, api.ErrNoWarden
	}
	// "starting/registering" is a state with a reason of its own.
	state, reason, own := strings.Cut(w.states[i], "/")
	if !own {
		reason = w.reason
	}
	return api.Reply(map[string]any{"host": map[string]any{"nestbox_version": w.version}, "folders": []map[string]any{
		{"short": "entry", "state": state, "reason": reason}}})
}

func (w *fakeWarden) asked() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.calls
}

// failingWarden answers every request with an error.
type failingWarden struct {
	err   error
	calls atomic.Int32
	seen  chan struct{}
}

func (w *failingWarden) looked() <-chan struct{} {
	if w.seen == nil {
		w.seen = make(chan struct{}, 4096)
	}
	return w.seen
}

func (w *failingWarden) Call(context.Context, api.Request) (api.Response, error) {
	w.calls.Add(1)
	select {
	case w.seen <- struct{}{}:
	default:
	}
	return api.Response{}, w.err
}
