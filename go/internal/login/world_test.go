package login_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/login"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

const testExe = "/opt/claude/2.1.350/claude"

// The login file the stand-in Claude Code reads: its status follows the
// file, as the real one follows its login.
type credFile struct {
	LoggedIn bool   `json:"loggedIn"`
	Method   string `json:"method"`
	Earlier  string `json:"earlier,omitempty"`
	Later    string `json:"later,omitempty"`
	Email    string `json:"email,omitempty"`
	Org      string `json:"org,omitempty"`
	Token    string `json:"token,omitempty"`
}

// claude is the stand-in Claude Code: its status is read from the login file
// (or from keychain when the test says the login has no file), and its login
// command is a session the test steers.
type claude struct {
	*coretest.FakeClaude
	creds string

	mu       sync.Mutex
	reads    int
	texts    int             // how often the text with the window was asked for
	keychain *claudecli.Auth // the status of a login with no file
	readErr  error
	textErr  error
	onWindow func() // called when the text is asked for
	noEnd    bool   // the JSON names no end of the login
	// has and early are what the answer and the text show that the version gives.
	has   func(*claudecli.Auth)
	early claudetext.Has
	noURL error
	// onCode is what the login command does with a code: it may write the
	// login file and returns how it ended.
	onCode func(code string) error
	codes  int
	closed int
	starts int // how many logins were started
}

// AuthStatus is Login with the window, as the real one's.
func (c *claude) AuthStatus(ctx context.Context) (claudecli.Auth, error) {
	a, err := c.Login(ctx)
	if err != nil || !a.LoggedIn {
		return a, err
	}
	a, _ = c.LoginWindow(ctx, a)
	return a, nil
}

// Login gives the login without the earlier end of its window, which only the
// text names.
func (c *claude) Login(context.Context) (claudecli.Auth, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	if c.readErr != nil {
		return claudecli.Auth{}, c.readErr
	}
	a := c.auth()
	a.Earlier = nil
	if c.noEnd {
		a.Later = nil
	}
	if c.has != nil {
		c.has(&a)
	}
	return a, nil
}

func (c *claude) LoginWindow(_ context.Context, a claudecli.Auth) (claudecli.Auth, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.texts++
	if c.onWindow != nil {
		c.onWindow()
	}
	if c.textErr != nil {
		return a, c.textErr
	}
	now := c.auth()
	a.Earlier, a.Later, a.HasEarly = now.Earlier, now.Later, c.early
	return a, nil
}

// auth is the login as it is now.
func (c *claude) auth() claudecli.Auth {
	if c.keychain != nil {
		return *c.keychain
	}
	b, err := os.ReadFile(c.creds)
	if err != nil {
		return claudecli.Auth{} // no login: logged out
	}
	var f credFile
	if json.Unmarshal(b, &f) != nil {
		return claudecli.Auth{}
	}
	a := claudecli.Auth{LoggedIn: f.LoggedIn, Method: f.Method, EmailHash: f.Email, OrgHash: f.Org}
	if t, err := time.Parse(time.RFC3339, f.Earlier); err == nil {
		a.Earlier = &t
	}
	if t, err := time.Parse(time.RFC3339, f.Later); err == nil {
		a.Later = &t
	}
	return a
}

func (c *claude) StartLogin(context.Context) (claudecli.LoginSession, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.starts++
	if c.noURL != nil {
		return nil, "", c.noURL
	}
	return &loginSession{c: c}, "https://claude.ai/oauth/authorize?code=true&state=s1", nil
}

func (c *claude) textCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.texts
}

func (c *claude) readCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

type loginSession struct {
	c    *claude
	done bool
}

func (s *loginSession) Code(_ context.Context, code logx.Secret) (claudecli.LoginResult, error) {
	s.c.mu.Lock()
	s.c.codes++
	f := s.c.onCode
	s.c.mu.Unlock()
	s.done = true
	if f == nil {
		return claudecli.LoginResult{ExitCode: 1}, claudecli.ErrLoginFailed
	}
	if err := f(string(code)); err != nil {
		return claudecli.LoginResult{ExitCode: 1, Took: 3 * time.Second, Lines: 4}, err
	}
	return claudecli.LoginResult{}, nil
}

func (s *loginSession) Close() {
	s.c.mu.Lock()
	s.c.closed++
	s.c.mu.Unlock()
}

// world stands in for what the login module meets: the folder list (it
// writes the enabled fact), the launch spec naming Claude Code, the busy
// source, and a usage read that can be under way.
type world struct {
	jobs    coretest.Jobs // those of the other modules
	c       core.Core
	folders []string
	under   map[string]string // the accounts that running services were started under
	told    []core.LoginRead  // what each read of the login told
	noExe   bool              // no launch spec names a Claude Code
	version string            // the version of the one that they name, from the data location
}

func (w *world) Name() string         { return "world" }
func (w *world) Declare(d *decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	w.jobs.Switches = true
	_ = w.jobs.Start(c)
	c.On(core.OnNotify(core.NotifyLoginRead, core.Observe, func(data any) { w.told = append(w.told, data.(core.LoginRead)) }))
	for _, f := range append([]string{core.EntryFolder}, w.folders...) {
		c.Publish(facts.SetEnabled(f, true))
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
		c.Publish(facts.SetStartedUnder(ipc.Folder(f), w.under[f]))
	}
	// The sessions' records: session-1 has an address.
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) {
		return []records.SessionRecord{{ID: "session-1", Address: "box/a/1", Folder: "a"}}, nil
	}))
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if !w.noExe {
			d.Exe = testExe
			if w.version != "" {
				d.Exe = c.Layout().ClaudeExe(w.version)
			}
		}
		d.Env = append(d.Env, "CLAUDE_CONFIG_DIR=/cfg")
	}))
	_, _ = c.SettingsFiles().Reload()
	return nil
}

func (w *world) add(folder string) {
	w.folders = append(w.folders, folder)
	w.c.Publish(facts.SetEnabled(folder, true))
	w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), false))
	w.c.Services().InvalidateSpecs()
}

// runsUnder says which account the folder's service was started under, for the
// wardens after this one too.
func (f *fixture) runsUnder(folder, organization string) {
	if f.w.under == nil {
		f.w.under = map[string]string{}
	}
	f.w.under[folder] = organization
	f.w.c.Publish(facts.SetStartedUnder(ipc.Folder(folder), organization))
	f.h.Settle()
}

// acknowledge marks the open event of the account handled, as a terminal does.
func (f *fixture) acknowledge() {
	f.t.Helper()
	for _, e := range f.open("account_changed") {
		if err := f.h.W.Events().Ack(f.t.Context(), e.ID, "terminal"); err != nil {
			f.t.Fatal(err)
		}
	}
}

// fresh makes a new module at each warden start, so a restart forgets what
// the module kept in memory.
type fresh struct {
	cl *claude
	m  *login.Module
	by *string // who reminds of the login's end in nestbox's place
}

func (f *fresh) mk() *login.Module {
	return login.New(login.WithClaude(func(core.Core, string, []string) (claudecli.Claude, error) { return f.cl, nil }),
		login.WithReminder(func() string { return *f.by }))
}
func (f *fresh) Name() string            { return login.Name }
func (f *fresh) Declare(d *decl.Decl)    { f.mk().Declare(d) }
func (f *fresh) Start(c core.Core) error { f.m = f.mk(); return f.m.Start(c) }

// listener is a module that starts after the login's and hears of its reads.
type listener struct{ heard func() }

func (*listener) Name() string       { return "listener" }
func (*listener) Declare(*decl.Decl) {}
func (l *listener) Start(c core.Core) error {
	c.On(core.OnNotify(core.NotifyLoginRead, core.Observe, func(any) {
		if l.heard != nil {
			l.heard()
		}
	}))
	return nil
}

type fixture struct {
	t  *testing.T
	h  *coretest.Harness
	w  *world
	cl *claude

	after    listener
	reminder string // who reminds of the login's end in nestbox's place
}

// earlier is the earlier end of the window of the first login in tests.
var earlier = coretest.Start.Add(20 * 24 * time.Hour)

// newFixture starts a warden with a valid login ending in 20 days and the
// folders given, besides the entry.
func newFixture(t *testing.T, folders ...string) *fixture {
	t.Helper()
	return newFixtureOn(t, coretest.Options{}, folders...)
}

// newFixtureOn is newFixture on a harness with the options o.
func newFixtureOn(t *testing.T, o coretest.Options, folders ...string) *fixture {
	t.Helper()
	return newFixtureOf(t, "", o, folders...)
}

// newFixtureOf is newFixtureOn with the services on a version of the data location.
func newFixtureOf(t *testing.T, version string, o coretest.Options, folders ...string) *fixture {
	t.Helper()
	w := &world{folders: folders, version: version}
	cl := &claude{FakeClaude: coretest.NewFakeClaude("2.1.350")}
	f := &fixture{t: t, w: w, cl: cl}
	o.Before = func(l layout.Layout) {
		cl.creds = filepath.Join(l.ConfigDir, ".credentials.json")
		f.writeLogin(credFile{LoggedIn: true, Method: claudecli.MethodClaudeAI, Earlier: rfc(earlier),
			Later: rfc(earlier.Add(48 * time.Hour)), Email: "acct1", Token: "t1"})
	}
	h := coretest.New(t, o, w, &fresh{cl: cl, by: &f.reminder}, &f.after)
	f.h = h
	h.Settle()
	return f
}

func rfc(t time.Time) string { return t.UTC().Format(time.RFC3339) }

func (f *fixture) writeLogin(c credFile) {
	f.t.Helper()
	b, _ := json.Marshal(c)
	if err := os.MkdirAll(filepath.Dir(f.cl.creds), 0o700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.cl.creds, b, 0o600); err != nil {
		f.t.Fatal(err)
	}
}

// renewing reports whether a renewal is under way: it holds the lock that another one, and a
// usage read, wait for.
func (f *fixture) renewing() bool {
	f.t.Helper()
	release, err := fsx.TryLock(f.h.Layout.RenewLock())
	if err == nil {
		release()
		return false
	}
	if !errors.Is(err, fsx.ErrLocked) {
		f.t.Fatal(err)
	}
	return true
}

func (f *fixture) status() login.StatusReply {
	f.t.Helper()
	var r login.StatusReply
	f.h.Decode(f.h.Call(coretest.Terminal(), false, login.OpStatus, nil), &r)
	return r
}

func (f *fixture) open(code string) []events.Event {
	var out []events.Event
	for _, e := range f.h.EventsOf(code) {
		if e.State == events.Open {
			out = append(out, e)
		}
	}
	return out
}

func (f *fixture) loginHolds() map[string]bool {
	out := map[string]bool{}
	for _, folder := range f.h.W.Facts().Folders() {
		for _, h := range f.h.W.Holds(ipc.Folder(folder)) {
			if h.Module == login.Name {
				out[folder] = true
			}
		}
	}
	return out
}

func (f *fixture) service(folder string) ipc.ServiceProc {
	p, _ := f.h.W.Facts().Service(ipc.Folder(folder))
	return p
}

func (f *fixture) toolText(r api.Response) string {
	f.t.Helper()
	var s string
	if r.OK {
		f.h.Decode(r, &s)
		return s
	}
	return r.Error.Message
}

// pending is a call whose answer may come later.
type pending struct {
	r   api.Response
	got bool
}

// callAsync sends a tool call without waiting for its answer.
func (f *fixture) callAsync(c core.Caller, tool string) *pending {
	f.t.Helper()
	req, err := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: tool, Args: json.RawMessage(`{}`)})
	if err != nil {
		f.t.Fatal(err)
	}
	req.PV = api.PluginProtocol
	p := &pending{}
	f.h.W.Request(c, req, func(r api.Response) { p.r, p.got = r, true })
	f.h.Settle()
	return p
}

func attrsText(as []slog.Attr) string {
	var b strings.Builder
	for _, a := range as {
		b.WriteString(a.Key + "=" + a.Value.Resolve().String() + " ")
	}
	return b.String()
}

// jump moves the clock straight to t, as across a host's sleep: each due
// timer runs once there, without the many runs on the way.
func (f *fixture) jump(t time.Time) {
	f.h.Settle()
	f.h.Clock.AdvanceTo(t)
	f.h.Settle()
}
