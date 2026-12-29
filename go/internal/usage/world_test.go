package usage_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/usage"
)

const testExe = "/opt/claude/2.1.350/claude"

// claude is the stand-in Claude Code of a usage read: it counts the reads
// and gives the result a test sets.
type claude struct {
	*coretest.FakeClaude
	mu    sync.Mutex
	reads int
	dirs  []string
	exes  []string
	env   [][]string
	// windows counts the reads of the login with its window.
	windows int
}

func (c *claude) AuthStatus(ctx context.Context) (claudecli.Auth, error) {
	c.mu.Lock()
	c.windows++
	c.mu.Unlock()
	return c.FakeClaude.AuthStatus(ctx)
}

func (c *claude) Usage(ctx context.Context, dir string) claudecli.UsageResult {
	c.mu.Lock()
	c.reads++
	c.dirs = append(c.dirs, dir)
	c.mu.Unlock()
	return c.FakeClaude.Usage(ctx, dir)
}

func (c *claude) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// world stands in for what the usage module meets: the launch spec of the
// entry (which names the Claude Code to run) and the login fact.
type world struct {
	jobs  coretest.Jobs // those of the other modules
	t     *testing.T
	c     core.Core
	exe   string
	noExe bool
	// version, when set, has the launch spec name that version's executable of the
	// data location in the place of exe.
	version string
	login   *bool // when set, the login fact
	// hostText, when set, is written to host.toml at the first start, before
	// the settings are read.
	hostText string
	reads    []bool                // the usage-read notifications, in order
	accounts []records.AccountRead // those the login was read as
	// asked is what a query does that has the login read first; nil goes on at once.
	asked func(answer func())
	claude
}

func (w *world) Name() string         { return "world" }
func (w *world) Declare(d *decl.Decl) {}
func (w *world) Start(c core.Core) error {
	w.c = c
	_ = w.jobs.Start(c)
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		if !w.noExe {
			d.Exe = w.exe
			if w.version != "" {
				d.Exe = c.Layout().ClaudeExe(w.version)
			}
			d.Env = append(d.Env, "CLAUDE_CODE_PLUGIN_DIRS=/plugins", "SERVICE=1")
		}
	}))
	if w.login != nil {
		c.Publish(facts.SetLogin(*w.login))
	}
	c.Contribute(core.LoginReader(func(answer func()) {
		if w.asked == nil {
			answer()
			return
		}
		w.asked(answer)
	}))
	c.Contribute(core.AccountReader(func(*store.Tx) ([]core.AccountRead, error) { return w.accounts, nil }))
	c.On(core.OnNotify(jobs.Notify, core.Observe, func(any) { w.reads = append(w.reads, core.JobRuns(c, jobs.UsageRead)) }))
	c.Contribute(core.AccountReader(func(*store.Tx) ([]records.AccountRead, error) { return w.accounts, nil }))
	c.On(core.OnNotify(core.NotifyUsageRead, core.Observe, func(data any) { w.reads = append(w.reads, data.(bool)) }))
	if path := c.Layout().HostSettings(); w.hostText != "" {
		if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				w.t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("schema = 2\n"+w.hostText), 0o600); err != nil {
				w.t.Fatal(err)
			}
		}
	}
	// The module that keeps the confirmed copies reads the files at start.
	_, _ = c.SettingsFiles().Reload()
	return nil
}

// newWorld starts a warden over the usage module and the world, with
// recording turned off so that only what a test asks for reads.
func newWorld(t *testing.T) (*world, *coretest.Harness) {
	t.Helper()
	return newWorldWith(t, "[usage]\nrecord = false\n")
}

// newWorldWith starts the warden with hostText as host.toml; "" leaves every
// setting at its default.
func newWorldWith(t *testing.T, hostText string) (*world, *coretest.Harness) {
	t.Helper()
	return newWorldOn(t, hostText, coretest.Options{})
}

// newWorldOn is newWorldWith on a harness with the options o.
func newWorldOn(t *testing.T, hostText string, o coretest.Options) (*world, *coretest.Harness) {
	t.Helper()
	return newWorldOf(t, "", hostText, o)
}

// newWorldOf is newWorldOn with the services on a version of the data location.
func newWorldOf(t *testing.T, version, hostText string, o coretest.Options) (*world, *coretest.Harness) {
	t.Helper()
	o.Folders = []string{}
	w := &world{t: t, exe: testExe, version: version, hostText: hostText}
	w.claude.FakeClaude = coretest.NewFakeClaude("2.1.350")
	w.claude.FakeClaude.SetUsage(good(42))
	w.claude.FakeClaude.SetAuth(claudecli.Auth{LoggedIn: true, Method: claudecli.MethodClaudeAI,
		EmailHash: "0123456789abcdef0123456789abcdef"})
	mod := &fresh{mk: func() *usage.Module {
		return usage.New(usage.WithClaude(func(_ core.Core, exe string, env []string) (claudecli.Claude, error) {
			w.mu.Lock()
			w.exes = append(w.exes, exe)
			w.env = append(w.env, env)
			w.mu.Unlock()
			return &w.claude, nil
		}))
	}}
	h := coretest.New(t, o, w, mod)
	h.Settle()
	return w, h
}

// fresh makes a new usage module each time the warden starts, so a restart of
// the harness forgets what the module kept in memory, as a real one does.
type fresh struct {
	mk func() *usage.Module
	m  *usage.Module
}

func (f *fresh) Name() string            { return usage.Name }
func (f *fresh) Declare(d *decl.Decl)    { f.mk().Declare(d) }
func (f *fresh) Start(c core.Core) error { f.m = f.mk(); return f.m.Start(c) }

// good is a successful /usage result with one quota at the percent.
func good(pct float64) claudecli.UsageResult {
	reset := time.Date(2026, 12, 1, 14, 0, 0, 0, time.UTC)
	return claudecli.UsageResult{OK: true, Source: "2.1.350", Quotas: []claudetext.Quota{{
		Kind: "five_hour", Percent: &pct, ResetsAt: &reset, Severity: "ok",
		Raw: json.RawMessage(`{"kind":"five_hour","percent":42,"extra":1}`)}}}
}

// settings writes host.toml and has the warden read it.
func (w *world) settings(h *coretest.Harness, text string) {
	w.t.Helper()
	path := h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		w.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schema = 2\n"+text), 0o600); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	h.Settle()
}

func (w *world) record(h *coretest.Harness, interval string) {
	w.t.Helper()
	w.settings(h, "[usage]\nrecord = true\ninterval = \""+interval+"\"\n")
}

// query asks for the usage as a terminal command does.
func query(t *testing.T, h *coretest.Harness) usage.UsageReply {
	t.Helper()
	var r usage.UsageReply
	h.Decode(h.Call(coretest.Terminal(), false, usage.OpUsage, nil), &r)
	return r
}

// toolQuery calls the usage tool of a session and returns its text.
func toolQuery(t *testing.T, h *coretest.Harness, folder, session string) string {
	t.Helper()
	return toolText(t, h, folder, session, usage.OpUsage, nil)
}

// toolText calls a tool as a session and returns its text.
func toolText(t *testing.T, h *coretest.Harness, folder, session, tool string, args any) string {
	t.Helper()
	resp := h.Tool(folder, session, tool, args)
	if !resp.OK {
		t.Fatalf("tool %s: %+v", tool, resp.Error)
	}
	var text string
	h.Decode(resp, &text)
	return text
}

func history(t *testing.T, h *coretest.Harness, a usage.HistoryArgs) usage.HistoryReply {
	t.Helper()
	var r usage.HistoryReply
	h.Decode(h.Call(coretest.Terminal(), false, usage.OpHistory, a), &r)
	return r
}

// failure is the error response of a call, failing the test when it worked.
func failure(t *testing.T, r api.Response) *api.Error {
	t.Helper()
	if r.OK || r.Error == nil {
		t.Fatalf("the call worked: %+v", r)
	}
	return r.Error
}

// useExe changes the Claude Code the launch spec names, as a version switch.
func (w *world) useExe(exe string) {
	w.exe = exe
	w.c.Services().InvalidateSpecs()
	// A running service takes a new spec with its restart, as a version switch orders it.
	w.c.Services().WhenIdle(ipc.Folder(core.EntryFolder), whenidle.Action{Kind: whenidle.Restart, Reason: "version_switch", Now: true})
}

func at(h *coretest.Harness, d time.Duration) string {
	return h.Clock.Now().Add(d).UTC().Format(time.RFC3339)
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

var _ = fmt.Sprint

type apiResponse = api.Response
type coreCore = core.Core

var errCannotStart = errors.New("cannot start")

func newRequest(t *testing.T, op string) (api.Request, error) {
	t.Helper()
	return api.NewRequest(op, "", nil)
}

// holdRenewLock holds the lock a login renewal holds.
func holdRenewLock(t *testing.T, h *coretest.Harness) func() {
	t.Helper()
	release, err := fsx.TryLock(h.Layout.RenewLock())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(release)
	return release
}

func coretestTerminal() core.Caller { return coretest.Terminal() }

// statusField is the host's usage_recording field of the status.
func statusField(t *testing.T, w *world) map[string]any {
	t.Helper()
	doc := w.c.Status()
	v, ok := doc.Host["usage_recording"]
	if !ok {
		t.Fatalf("no usage_recording in the status: %+v", doc.Host)
	}
	b, _ := json.Marshal(v.Value)
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// toolRequest makes a request the way a session's tool call is sent.
func toolRequest(t *testing.T, _ api.Request) api.Request {
	t.Helper()
	args, _ := json.Marshal(usage.NoArgs{})
	req, err := api.NewRequest(coredecl.OpToolCall, "", coredecl.ToolCallArgs{Name: usage.OpUsage, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	req.PV = api.PluginProtocol
	return req
}

// inZonePlus8 makes the host's zone UTC+08:00 for one test, whatever the
// zone of the host running it, so that the times a text shows are known.
// Call it before newWorld, so the zone is restored after the world stops.
func inZonePlus8(t *testing.T) {
	t.Helper()
	old := time.Local
	time.Local = time.FixedZone("UTC+8", 8*60*60)
	t.Cleanup(func() { time.Local = old })
}
