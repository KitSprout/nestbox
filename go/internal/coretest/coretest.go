// Package coretest is the harness the core and every feature module test
// against: the real core loop over a temporary data location and database,
// with a fake clock, a fake keeper speaking the real keeper messages, a fake
// process table, a fake Claude Code, log records kept as values, and helpers
// that drive the loop deterministically: Settle runs it until it is quiet,
// Advance moves the clock from one due timer to the next and settles after
// each.
package coretest

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clocktest"
	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// startOf is the fake clock's first reading of a harness.
func startOf(o Options) time.Time {
	if o.Start.IsZero() {
		return Start
	}
	return o.Start
}

// Start is the fake clock's first reading in every harness that sets no
// other.
var Start = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// Options tune a harness.
type Options struct {
	// Version and Reader are the program's version and database reader
	// version; defaults "1.0.0" and 1.
	Version string
	Reader  int
	// NoKeeper runs the warden without a keeper.
	NoKeeper bool
	// Folders, when not nil, are made known (enabled) before the modules
	// start, the entry always among them, through a small module of the
	// harness that stands in for the folder list (and so owns the enabled
	// fact).
	Folders []string
	// Disabled are those of Folders that are turned off.
	Disabled []string
	// PluginProtocol is the warden's current plugin protocol; default the
	// program's own.
	PluginProtocol int
	// WaysOut is what the user can do about a database that a later version wrote; nil:
	// nothing is said.
	WaysOut func(*store.NewerError) string
	// Env is the kind of installation; default the platform's own.
	Env layout.Env
	// AsRoot makes the core take nestbox as running as root.
	AsRoot bool
	// Host is the host name; default "box".
	Host string
	// Start, when set, is the fake clock's first reading instead of Start.
	Start time.Time
	// HostClock makes the fake clock like a real host's (clocktest.NewHost),
	// for what happens when the host sleeps or its clock is set.
	HostClock bool
	// Settings is the reading of the settings files the warden starts
	// with; nil starts with every default.
	Settings *settings.Set
	// TimerScale multiplies the warden's own waits (core.Options.TimerScale).
	TimerScale float64
	// Socket serves the local socket; Serve answers its requests.
	Socket bool
	// Passed is core.Options.Passed.
	Passed func()
	// BeforeSocket is core.Options.BeforeSocket.
	BeforeSocket func(*settings.Set)
	// WorkerTakes is core.Options.InlineTakes.
	WorkerTakes func(name string) time.Duration
	// KeeperPID is the keeper's pid the warden signals when it hangs.
	KeeperPID int
	// Holder holds the servers of its folders in the keeper's place.
	Holder *FakeHolder
	// At is the data location; nil is a fresh one.
	At *layout.Layout
	// Before runs on the data location before the warden starts: to plant
	// a damaged database, say.
	Before func(layout.Layout)
}

// PlantJournal writes the journal of a switch of versions, as its driver does.
func PlantJournal(t testing.TB, lay layout.Layout, j *switchlog.Journal) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
		t.Fatal(err)
	}
}

// PlantUnreadableJournal puts a journal in its place that no user can read: a
// link to itself.
func PlantUnreadableJournal(t testing.TB, lay layout.Layout) {
	t.Helper()
	path := lay.SwitchJournal()
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.RemoveAll(path), os.Symlink(path, path)); err != nil {
		t.Fatal(err)
	}
}

// SwitchGoesTo writes the journal j and tells the warden of it, as the keeper
// does when a stage begins and when the switch ends.
func (h *Harness) SwitchGoesTo(j *switchlog.Journal) {
	h.T.Helper()
	PlantJournal(h.T, h.Layout, j)
	h.Keeper.TellSwitch(j)
	h.Settle()
}

// TempLayout is a data location in a fresh temporary folder, removed when
// the test ends. The folder is short, so the socket's path fits.
func TempLayout(t testing.TB) layout.Layout {
	t.Helper()
	home, err := os.MkdirTemp("/tmp", "nbcore")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	lay, err := layout.New(layout.Linux, home, func(k string) string {
		if k == "XDG_DATA_HOME" {
			return filepath.Join(home, "d")
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	return lay
}

// Harness is one warden under test.
type Harness struct {
	// CID names the requests of Call; "" has each named by itself.
	CID string

	T      testing.TB
	list   *folderList
	Clock  *clocktest.Fake
	Layout layout.Layout
	Logs   *logtest.Sink
	Keeper *FakeKeeper
	Proc   *FakeProc
	Claude *FakeClaude
	W      *core.Warden

	o    Options
	mods []core.Module
	ext  *extensionModule
	told []string // what was told of extensions' services: the module and the fact
}

// New starts a warden over the modules on a fresh temporary data location
// and settles it.
func New(t testing.TB, o Options, mods ...core.Module) *Harness {
	t.Helper()
	var lay layout.Layout
	if o.At != nil {
		lay = *o.At
	} else {
		lay = TempLayout(t)
	}
	if o.Before != nil {
		o.Before(lay)
	}
	if o.Version == "" {
		o.Version = "1.0.0"
	}
	if o.Reader == 0 {
		o.Reader = store.Form
	}
	if o.Host == "" {
		o.Host = "box"
	}
	newClock := clocktest.New
	if o.HostClock {
		newClock = clocktest.NewHost
	}
	h := &Harness{T: t, Clock: newClock(startOf(o)), Layout: lay, Logs: &logtest.Sink{}, Proc: NewFakeProc(),
		Claude: NewFakeClaude("2.1.350"), o: o, mods: mods}
	if !o.NoKeeper {
		h.Keeper = NewFakeKeeper(t)
	}
	h.start()
	return h
}

func (h *Harness) start() {
	h.T.Helper()
	mods := h.mods
	if h.o.Folders != nil {
		h.list = &folderList{folders: append([]string{core.EntryFolder}, h.o.Folders...), off: h.o.Disabled}
		mods = append([]core.Module{h.list},
			mods...)
	}
	h.ext = nil
	if !slices.ContainsFunc(mods, func(m core.Module) bool { return m.Name() == extensionName }) {
		h.ext = &extensionModule{}
		mods = append(slices.Clone(mods), h.ext)
	}
	opts := core.Options{Layout: h.Layout, Version: h.o.Version, Reader: h.o.Reader, Host: h.o.Host, Env: h.o.Env, AsRoot: func() bool { return h.o.AsRoot }, PluginProtocol: h.o.PluginProtocol, WaysOut: h.o.WaysOut,
		Clock: h.Clock, Log: logx.New(h.Logs, h.Clock, nil, "warden"), Proc: h.Proc, InlineWorkers: true, InlineTakes: h.o.WorkerTakes,
		KeeperPID: h.o.KeeperPID, Socket: h.o.Socket, Passed: h.o.Passed, BeforeSocket: h.o.BeforeSocket, UID: os.Getuid(), Settings: h.o.Settings, TimerScale: h.o.TimerScale,
		Told: func(module string, c facts.Change) {
			if c.Service.Kind == ipc.KindExtension {
				h.told = append(h.told, module+": "+c.Fact.String())
			}
		}}
	if h.Keeper != nil {
		opts.KeeperLink = h.Keeper
	}
	if h.o.Holder != nil {
		opts.ServerHolder = h.o.Holder
	}
	w, err := core.New(opts, mods...)
	if err != nil {
		h.T.Fatal(err)
	}
	if h.Keeper != nil {
		h.Keeper.Attach(w)
	}
	if err := w.Start(h.T.Context()); err != nil {
		h.T.Fatal(err)
	}
	h.W = w
	h.T.Cleanup(func() { w.Close() })
	h.Settle()
}

// Restart ends the warden and starts a new one over the same data location,
// clock and keeper, as after a crash: the keeper keeps its desired state and
// says hello, naming the specs it holds; the new warden says hello and
// compares.
func (h *Harness) Restart() {
	h.T.Helper()
	h.W.Close()
	h.start()
}

// RestartAs is Restart with a warden of another version, as in an update that runs the
// services on.
func (h *Harness) RestartAs(version string) {
	h.T.Helper()
	h.o.Version = version
	h.Restart()
}

// RestartKeeper ends the warden and the keeper and starts both again, as after
// a reboot or once the keeper has replaced itself: no service runs, and the
// keeper holds the specs of before.
func (h *Harness) RestartKeeper() {
	h.T.Helper()
	h.W.Close()
	h.Keeper.StartAgain()
	h.start()
}

// Settle runs the loop until nothing is queued.
func (h *Harness) Settle() {
	h.T.Helper()
	for i := 0; i < 1000; i++ {
		if h.W.RunPending() >= core.RunawayLimit {
			h.T.Fatalf("the loop never became quiet: a timer is re-armed at a time already past, at %s",
				h.Clock.Now().Format(time.RFC3339Nano))
		}
		if h.W.Quiet() {
			return
		}
	}
	h.T.Fatal("the loop did not become quiet")
}

// Advance moves the clock by d, stopping at each due timer on the way and
// settling the loop there, so timers re-armed by handlers fire at their own
// times.
func (h *Harness) Advance(d time.Duration) {
	h.AdvanceTo(h.Clock.Now().Add(d))
}

// AdvanceTo is Advance to a time.
func (h *Harness) AdvanceTo(end time.Time) {
	h.Settle()
	for {
		next, ok := h.Clock.Next()
		if !ok || next.After(end) {
			break
		}
		h.Clock.AdvanceTo(next)
		h.Settle()
	}
	h.Clock.AdvanceTo(end)
	h.Settle()
}

// Call sends a request as caller and settles; it returns the response.
func (h *Harness) Call(c core.Caller, tty bool, op string, args any) api.Response {
	h.T.Helper()
	req, err := api.NewRequest(op, h.CID, args)
	if err != nil {
		h.T.Fatal(err)
	}
	if c.Class == decl.Hook || c.Class == decl.ToolProcess || c.Hand {
		req.PV = api.PluginProtocol
	}
	req.TTY = tty
	var got *api.Response
	h.W.Request(c, req, func(r api.Response) {
		if got == nil {
			got = &r
		}
	})
	h.Settle()
	if got == nil {
		h.T.Fatalf("%s: no answer", op)
	}
	return *got
}

// Terminal is a terminal command's caller.
func Terminal() core.Caller { return core.Caller{Class: decl.Terminal, PID: 4000, UID: os.Getuid()} }

// AllowUnattended turns actions.unattended on, as a hand edit of the host's
// settings file read by the module of c would.
func (h *Harness) AllowUnattended(c core.Core) {
	h.T.Helper()
	path := h.Layout.HostSettings()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		h.T.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("schema = 2\n[actions]\nunattended = true\n"), 0o600); err != nil {
		h.T.Fatal(err)
	}
	if _, err := c.SettingsFiles().Reload(); err != nil {
		h.T.Fatal(err)
	}
	h.Settle()
}

// Other is a command run by a session, or anything else.
func Other() core.Caller { return core.Caller{Class: decl.Other, PID: 4001, UID: os.Getuid()} }

// ToolOf is the tool process of a session in folder.
func ToolOf(folder, session string) core.Caller {
	return core.Caller{Class: decl.ToolProcess, PID: 4002, UID: os.Getuid(), Folder: folder, Session: session}
}

// HookOf is the hook program for event in a session of folder.
func HookOf(folder, session, event string) core.Caller {
	return core.Caller{Class: decl.Hook, PID: 4003, UID: os.Getuid(), Folder: folder, Session: session, Event: event}
}

// HandHookOf is the hook program of the session named session that the user opened
// by hand, under no service, sending event.
func HandHookOf(session, event string) core.Caller {
	return core.Caller{Class: decl.Other, PID: 4004, UID: os.Getuid(), Session: session, Event: event, Hand: true}
}

// HandToolOf is the tool process of the session named session that the user
// opened by hand, whose Claude Code process runs in dir; "" when that could not
// be read.
func HandToolOf(session, dir string) core.Caller {
	return core.Caller{Class: decl.Other, PID: 4005, UID: os.Getuid(), Session: session, Dir: dir, Hand: true}
}

// Tool calls a session tool as the tool process of a session in
// folder.
func (h *Harness) Tool(folder, session, tool string, args any) api.Response {
	h.T.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		h.T.Fatal(err)
	}
	return h.Call(ToolOf(folder, session), false, coredecl.OpToolCall, coredecl.ToolCallArgs{Name: tool, Args: raw})
}

// Confirm confirms a change as a session of the entry does: the hook puts the change's
// text into the call, the user says yes, and the call runs with it.
func (h *Harness) Confirm(session, id string) api.Response {
	h.T.Helper()
	args := change.ConfirmArgs{ID: id}
	if r := h.Call(HookOf(core.EntryFolder, session, "ChangesConfirm"), false, coredecl.OpQuestion, change.IDArgs{ID: id}); r.OK {
		var q change.QuestionReply
		h.Decode(r, &q)
		args.Summary, args.Details = q.Summary, q.Details
	}
	return h.Tool(core.EntryFolder, session, coredecl.ToolConfirm, args)
}

// Signal sends a hook signal from a session in folder.
func (h *Harness) Signal(folder, session, event string, payload any) {
	h.T.Helper()
	var raw json.RawMessage
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			h.T.Fatal(err)
		}
		raw = b
	}
	r := h.Call(HookOf(folder, session, event), false, coredecl.OpSignal, coredecl.SignalArgs{Event: event, Payload: raw})
	if !r.OK {
		h.T.Fatalf("signal %s refused: %+v", event, r.Error)
	}
}

// Decode reads a successful response's data into v, failing the test on an
// error response.
func (h *Harness) Decode(r api.Response, v any) {
	h.T.Helper()
	if _, text := v.(*string); r.Reply != nil && !text { // a tool's text: the reply it was laid out from
		b, err := json.Marshal(r.Reply)
		if err != nil {
			h.T.Fatal(err)
		}
		r.Data = b
	}
	if err := r.DecodeData(v); err != nil {
		h.T.Fatalf("response: %v", err)
	}
}

// Events lists the events: the open ones, or with all every one.
func (h *Harness) Events(all bool) []events.Event {
	h.T.Helper()
	list, err := h.W.Events().List(h.T.Context(), all)
	if err != nil {
		h.T.Fatal(err)
	}
	return list
}

// EventsOf lists the events of code, open or closed.
func (h *Harness) EventsOf(code string) []events.Event {
	var out []events.Event
	for _, e := range h.Events(true) {
		if e.Code == code {
			out = append(out, e)
		}
	}
	return out
}

// folderList is the harness's stand-in for the folder list: it makes its
// folders known and enabled, as the folders module will.
type folderList struct {
	folders []string
	off     []string
	c       core.Core
}

func (f *folderList) Name() string         { return "harness" }
func (f *folderList) Declare(d *decl.Decl) {}
func (f *folderList) Start(c core.Core) error {
	f.c = c
	for _, folder := range f.folders {
		c.Publish(facts.SetEnabled(folder, !slices.Contains(f.off, folder)))
	}
	return nil
}

// SetEnabled makes a folder enabled or disabled, as the folders module does.
func (h *Harness) SetEnabled(folder string, enabled bool) {
	h.list.c.Publish(facts.SetEnabled(folder, enabled))
	h.Settle()
}

// RemoveFolder takes a folder off the list, as the folders module does.
func (h *Harness) RemoveFolder(folder string) {
	h.list.c.Publish(facts.RemoveFolder(folder))
	h.Settle()
}
