package coretest

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"syscall"

	"nestbox/internal/claudecli"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// FakeProc is a process table for tests: processes are added by hand, and
// signals are recorded instead of sent.
type FakeProc struct {
	mu      sync.Mutex
	procs   map[int]proc.Info
	signals []Sent
}

// Sent is one signal a test's code sent.
type Sent struct {
	PID   int
	Group bool
	Sig   syscall.Signal
}

// NewFakeProc returns an empty process table.
func NewFakeProc() *FakeProc { return &FakeProc{procs: map[int]proc.Info{}} }

// Add puts processes in the table.
func (p *FakeProc) Add(infos ...proc.Info) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, i := range infos {
		p.procs[i.PID] = i
	}
}

// Remove takes a process out of the table.
func (p *FakeProc) Remove(pid int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.procs, pid)
}

func (p *FakeProc) Get(pid int) (proc.Info, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	i, ok := p.procs[pid]
	if !ok {
		return proc.Info{}, proc.ErrNotFound
	}
	if i.Run == "" {
		i.Run = i.Start.String()
	}
	return i, nil
}

func (p *FakeProc) List() ([]proc.Info, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []proc.Info
	for _, i := range p.procs {
		i.Exe, i.Args = "", nil
		out = append(out, i)
	}
	return out, nil
}

func (p *FakeProc) Signal(pid int, sig syscall.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.signals = append(p.signals, Sent{PID: pid, Sig: sig})
	return nil
}

func (p *FakeProc) KillGroup(pgid int, sig syscall.Signal) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.signals = append(p.signals, Sent{PID: pgid, Group: true, Sig: sig})
	return nil
}

// Signals lists the signals sent so far.
func (p *FakeProc) Signals() []Sent {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Sent(nil), p.signals...)
}

var _ proc.Proc = (*FakeProc)(nil)

// FakeClaude is a Claude Code executable for component tests, answering from
// its fields without running anything. For tests that must run an
// executable, the fakeclaude package is the stand-in.
type FakeClaude struct {
	mu      sync.Mutex
	exe     string
	version claudecli.Version
	auth    claudecli.Auth
	usage   claudecli.UsageResult
	err     error
}

// NewFakeClaude returns a logged-in Claude Code of the given version.
func NewFakeClaude(version string) *FakeClaude {
	v, _ := claudecli.ParseVersion(version)
	return &FakeClaude{exe: "/fake/claude", version: v, auth: claudecli.Auth{LoggedIn: true,
		Method: claudecli.MethodClaudeAI}}
}

// SetVersion, SetAuth, SetUsage and SetError change its answers;
// SetError makes every call fail with err (nil restores them).
func (c *FakeClaude) SetVersion(v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.version, _ = claudecli.ParseVersion(v)
}

func (c *FakeClaude) SetAuth(a claudecli.Auth) { c.mu.Lock(); c.auth = a; c.mu.Unlock() }
func (c *FakeClaude) SetUsage(u claudecli.UsageResult) {
	c.mu.Lock()
	c.usage = u
	c.mu.Unlock()
}
func (c *FakeClaude) SetError(err error) { c.mu.Lock(); c.err = err; c.mu.Unlock() }

func (c *FakeClaude) Exe() string { return c.exe }

func (c *FakeClaude) Version(context.Context) (claudecli.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.version, c.err
}

// Short prints what a good Claude Code does for the commands of its check, with
// the login SetAuth gave; it knows no other command.
func (c *FakeClaude) Short(_ context.Context, args ...string) (claudecli.Printed, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := fakeclaude.CheckOutput(args...)
	switch {
	case c.err != nil:
		return claudecli.Printed{}, c.err
	case out == nil:
		return claudecli.Printed{}, fmt.Errorf("the fake Claude Code knows no command %q", args)
	case args[0] == "auth" && args[len(args)-1] == "--json":
		out, _ = json.Marshal(map[string]any{"loggedIn": c.auth.LoggedIn, "authMethod": c.auth.Method})
	}
	return claudecli.Printed{Stdout: out}, nil
}

func (c *FakeClaude) AuthStatus(context.Context) (claudecli.Auth, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.auth, c.err
}

// Login gives what AuthStatus gives: the tests' logins have their window.
func (c *FakeClaude) Login(context.Context) (claudecli.Auth, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.auth, c.err
}

// LoginWindow gives the login the window of the one the test set.
func (c *FakeClaude) LoginWindow(_ context.Context, a claudecli.Auth) (claudecli.Auth, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	a.Earlier, a.Later = c.auth.Earlier, c.auth.Later
	return a, c.err
}

func (c *FakeClaude) Usage(context.Context, string) claudecli.UsageResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.usage
}

func (c *FakeClaude) StartLogin(context.Context) (claudecli.LoginSession, string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return nil, "", c.err
	}
	return fakeLogin{}, "https://claude.ai/login/fake", nil
}

// Plugin answers Claude Code's plugin commands; the warden runs none.
func (c *FakeClaude) Plugin(context.Context, ...string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

type fakeLogin struct{}

func (fakeLogin) Code(context.Context, logx.Secret) (claudecli.LoginResult, error) {
	return claudecli.LoginResult{}, nil
}
func (fakeLogin) Close() {}

var _ claudecli.Claude = (*FakeClaude)(nil)
