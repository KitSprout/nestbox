package plugin_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/plugin"
	"nestbox/internal/settings"
	"nestbox/internal/store"
)

var (
	codeNeedsYou = events.Define("test_needs_you", events.Action, events.Doc("An event that needs the user."))
	codeOther    = events.Define("test_other", events.Action, events.Doc("Another event that needs the user."))
	codeRecord   = events.Define("test_record", events.Record, events.Doc("An event only for the record."))
)

// standIn gives every folder a launch spec that loads the plugin of the
// version named for it, so the keeper starts a service for each, and lets a
// test emit events and ask for text.
type standIn struct {
	w *world
	c core.Core
}

func (s *standIn) Name() string { return "standin" }
func (s *standIn) Declare(d *decl.Decl) {
	d.Code(codeNeedsYou, codeOther, codeRecord)
	d.Op(decl.Op{Name: "standin_noop", Kind: decl.Query, Args: struct{}{}, Reply: struct{}{}, Doc: "Nothing."})
}
func (s *standIn) Start(c core.Core) error {
	s.c = c
	for _, f := range append([]string{core.EntryFolder}, s.w.folders...) {
		c.Publish(facts.SetEnabled(f, true))
	}
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd = "/c/claude", "/srv/"+folder
		d.Env = []string{"CLAUDE_CODE_PLUGIN_DIRS=" + c.Layout().NestboxPlugin(s.w.versionOf(folder))}
	}))
	c.Contribute(core.SubscriptionReader(func(_ *store.Tx, session string) ([]any, error) { return s.w.own[session], nil }))
	c.Contribute(core.DeliveryReader(func(folder string) core.Delivery {
		items, _, _ := events.EffectiveSubscriptions(c.Settings(), folder, core.EntryFolder)
		return core.Delivery{Items: items}
	}))
	c.Contribute(core.TextPart(func(r hooktext.Request) hooktext.Piece {
		s.w.mu.Lock()
		defer s.w.mu.Unlock()
		s.w.asked = append(s.w.asked, r)
		return s.w.piece[r.Event]
	}))
	return nil
}

// world is a warden with the plugin module over a self-test the test steers.
type world struct {
	t *testing.T
	h *coretest.Harness
	s *standIn

	mu       sync.Mutex
	versions map[string]string // folder -> nestbox version its service loads
	failing  map[string]error  // version -> why its self-test fails
	tested   []string          // versions self-tested, in order
	asked    []hooktext.Request
	piece    map[string]hooktext.Piece // event -> what the stand-in contributes
	folders  []string
	own      map[string][]any // session -> the items it subscribed to itself
}

func (w *world) versionOf(folder string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if v := w.versions[folder]; v != "" {
		return v
	}
	return "1.0.0"
}

func (w *world) fail(version string, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.failing[version] = err
}

func (w *world) testedVersions() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string(nil), w.tested...)
}

func newWorld(t *testing.T, versions map[string]string, folders ...string) *world {
	t.Helper()
	return newWorldWith(t, versions, nil, folders...)
}

// newWorldWith is newWorld over the settings read from the given text of the
// host's and the folders' files (nil: every default).
func newWorldWith(t *testing.T, versions map[string]string, set *settings.Set, folders ...string) *world {
	t.Helper()
	return newWorldAt(t, 0, versions, set, folders...)
}

// newWorldAt is newWorldWith over a warden that serves the given plugin
// protocol (0: the current one).
func newWorldAt(t *testing.T, protocol int, versions map[string]string, set *settings.Set, folders ...string) *world {
	t.Helper()
	w := &world{t: t, versions: versions, failing: map[string]error{}, piece: map[string]hooktext.Piece{}, folders: folders}
	w.s = &standIn{w: w}
	mod := plugin.New(plugin.WithSelfTest(func(_ context.Context, dir string) error {
		v := filepath.Base(filepath.Dir(dir))
		w.mu.Lock()
		defer w.mu.Unlock()
		w.tested = append(w.tested, v)
		return w.failing[v]
	}))
	w.h = coretest.New(t, coretest.Options{Settings: set, PluginProtocol: protocol}, w.s, mod)
	return w
}

// round moves the clock by one re-check interval.
func (w *world) round() { w.h.Advance(time.Minute) }

func (w *world) emit(code *events.Code, folder, what string) {
	w.t.Helper()
	w.s.c.Emit(code, events.Occurrence{Folder: folder, What: what, Key: what})
	w.h.Settle()
}

func (w *world) text(folder, session, op string) plugin.TextReply {
	w.t.Helper()
	event := "SessionStart"
	if op == plugin.OpTurnText {
		event = "UserPromptSubmit"
	} else if op == plugin.OpAnswerText {
		event = "PostToolUse"
	}
	r := w.h.Call(coretest.HookOf(folder, session, event), false, op, plugin.TextArgs{Event: event, ID: "id1", LocalSession: "s-" + session})
	if !r.OK {
		w.t.Fatalf("%s: %+v", op, r.Error)
	}
	var out plugin.TextReply
	w.h.Decode(r, &out)
	return out
}

func (w *world) open(code string) []events.Event {
	var out []events.Event
	for _, e := range w.h.Events(false) {
		if e.Code == code {
			out = append(out, e)
		}
	}
	return out
}

// debugLog appends lines to a session's debug log of a folder.
func (w *world) debugLog(folder, name string, lines ...string) {
	w.t.Helper()
	dir := w.h.Layout.ServiceLogs(ipc.Folder(folder).Parts())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		w.t.Fatal(err)
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		w.t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(strings.Join(lines, "\n") + "\n"); err != nil {
		w.t.Fatal(err)
	}
}

// failedLine is a debug-log line of a nestbox hook that ended with status 1,
// at an offset after the harness's start.
func failedLine(at time.Time) string {
	return at.UTC().Format("2006-01-02T15:04:05.000Z") +
		" [DEBUG] Hooks: UserPromptSubmit [command hook] (plugin nestbox@inline) finished with status 1 (12ms)"
}

var _ = ipc.StateRunning
