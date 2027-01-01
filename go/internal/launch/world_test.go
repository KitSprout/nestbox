package launch_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/launch"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// world is a warden with the launch module, a stand-in for the Claude Code
// versions (which give every service its executable) and for the sessions
// (which say when a folder is busy), and temporary places for the user's and
// the managed settings files.
type world struct {
	t       *testing.T
	h       *coretest.Harness
	c       core.Core
	root    string
	locator ccsettings.Locator
	keeps   claudecheck.Result // whether the Claude Code in use keeps an environment; "" while it is not known
	options []string           // the start options that its help lists

	before func(layout.Layout) // makes the data location ready
	start  func(core.Core)     // at each start of the warden
	opts   []launch.Option     // further options of the module
	from   time.Time           // the clock at the beginning, zero for the harness's own

	mu       sync.Mutex
	login    []string
	loginErr error
	reads    int
	busy     map[string]bool
	// turns are the folders in which nestbox begins turns by itself, as the inbox says.
	turns map[string]bool
	// newOnly: each such turn is one of a new session.
	newOnly bool
	// chosen are the sessions that are to be open first, by their folder.
	chosen map[string]string
	// first is whether Claude Code can be told which session it takes up first.
	first claudecheck.Result
	// sessions are those that are recorded.
	sessions []records.SessionRecord
	// below are the folders in which a notice stands below an answer.
	below map[string]bool
	// brings are those into whose sessions an item brings messages.
	brings map[string]bool
}

// claudeV is the Claude Code version of every service.
const claudeV = "2.1.350"

type standIn struct{ w *world }

func (s standIn) Name() string       { return "standin" }
func (s standIn) Declare(*decl.Decl) {}
func (s standIn) Start(c core.Core) error {
	s.w.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = "/c/claude", s.w.project(folder)
		d.ClaudeVersion = claudeV
	}))
	c.Contribute(core.CapabilityReader(func(version, name string) (claudecheck.Finding, bool) {
		if name == "first_session" {
			return claudecheck.Finding{Capability: name, Result: s.w.first}, true
		}
		if version != claudeV {
			s.w.t.Errorf("asked for %s of %q", name, version)
		}
		if name == "start_options" {
			return claudecheck.Finding{Capability: name, Result: claudecheck.Yes, By: decl.FoundByHelp, Detail: s.w.options}, true
		}
		return claudecheck.Finding{Capability: name, Result: s.w.keeps}, s.w.keeps != ""
	}))
	c.Contribute(core.SessionReader(func(*store.Tx) ([]records.SessionRecord, error) { return s.w.sessions, nil }))
	if s.w.start != nil {
		s.w.start(c)
	}
	c.Contribute(core.DeliveryReader(func(folder string) records.Delivery {
		return records.Delivery{Turns: s.w.turns[folder], NewOnly: s.w.newOnly, Below: s.w.below[folder], Brings: s.w.brings[folder]}
	}))
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), s.w.busy[f]))
	}
	return nil
}

func (w *world) project(folder string) string {
	if folder == core.EntryFolder {
		return w.c.Layout().Entry
	}
	p := filepath.Join(w.root, "projects", folder)
	_ = os.MkdirAll(p, 0o755)
	return p
}

var baseLogin = []string{"PATH=/usr/bin", "HOME=/home/u", "SSH_AUTH_SOCK=/tmp/agent", "EDITOR=vi"}

func newWorld(t *testing.T, folders ...string) *world {
	t.Helper()
	return newWorldWith(t, folders, nil)
}

func newWorldWith(t *testing.T, folders []string, before func(*world)) *world {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, root: root, busy: map[string]bool{}, login: baseLogin, keeps: claudecheck.No, options: []string{claudecli.NoFirstSession}}
	w.locator = ccsettings.Locator{UserSettings: filepath.Join(root, "user", "settings.json"),
		ManagedDir: filepath.Join(root, "managed")}
	if before != nil {
		before(w)
	}
	mod := launch.New(append([]launch.Option{
		launch.WithLoginShell(func(ctx context.Context, shell string) ([]string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.reads++
			return w.login, w.loginErr
		}),
		launch.WithBaseEnv(func() []string { return []string{"PATH=/service/bin", "SHELL=/bin/zsh", "SERVICE=1"} }),
		launch.WithUnit("0::/", func(string) (string, error) { return "", exec.ErrNotFound }), // wherever the tests run
		launch.WithLocator(w.locator)}, w.opts...)...)
	w.h = coretest.New(t, coretest.Options{Folders: folders, Before: w.before, Start: w.from}, standIn{w}, mod)
	return w
}

// writeSettings writes the host and folder lists and has the warden read
// them, as a confirmed change will.
func (w *world) writeSettings(host, foldersToml string) {
	w.t.Helper()
	l := w.h.Layout
	for path, text := range map[string]string{l.HostSettings(): host, l.FolderSettings(): foldersToml} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("schema = 2\n"+text), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.c.Notify(core.NotifySettings, nil)
	w.h.Settle()
}

func (w *world) spec(folder string) ipc.LaunchSpec {
	w.t.Helper()
	specs, _, _ := w.h.Keeper.State()
	s, ok := specs[ipc.Folder(folder)]
	if !ok {
		w.t.Fatalf("the keeper holds no spec of %s", folder)
	}
	return s
}

func (w *world) env(folder string) map[string]string {
	m := map[string]string{}
	for _, kv := range w.spec(folder).Env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func (w *world) file(folder string) map[string]any {
	w.t.Helper()
	b, err := os.ReadFile(w.h.Layout.ServiceSettings(ipc.Folder(folder).Parts()))
	if err != nil {
		w.t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		w.t.Fatalf("%v\n%s", err, b)
	}
	return m
}

func (w *world) fileText(path string) string {
	b, _ := os.ReadFile(path)
	return string(b)
}

func (w *world) denyRules(folder string) []any {
	d, _ := w.file(folder)["permissions"].(map[string]any)["deny"].([]any)
	return d
}

func (w *world) setBusy(folder string, busy bool) {
	w.busy[folder] = busy
	w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), busy))
	w.h.Settle()
}

func (w *world) restartNow(folder string) {
	w.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: "apply", Now: true})
	w.h.Settle()
}

// writeRaw writes a settings file of Claude Code's.
func writeRaw(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func hasArg(args []string, a string) bool {
	for _, x := range args {
		if x == a {
			return true
		}
	}
	return false
}

func argAfter(args []string, a string) (string, bool) {
	for i, x := range args {
		if x == a && i+1 < len(args) {
			return args[i+1], true
		}
	}
	return "", false
}

// service is the keeper's report of a folder's service.
func (w *world) service(folder string) ipc.ServiceProc {
	w.t.Helper()
	for _, s := range w.h.Keeper.Services() {
		if s.Name == folder {
			return s
		}
	}
	w.t.Fatalf("no service of %s", folder)
	return ipc.ServiceProc{}
}

func (w *world) advance(d time.Duration) { w.h.Advance(d) }

var errShell = errors.New("no shell")
