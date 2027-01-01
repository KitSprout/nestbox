package inbox_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/hooktext"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/question"
	"nestbox/internal/core/records"
	"nestbox/internal/core/turns"
	"nestbox/internal/coretest"
	"nestbox/internal/coretest/claudeways"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/extform"
	"nestbox/internal/inbox"
	"nestbox/internal/inbox/handover"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
)

// world stands in for what the inbox meets: the sessions the sessions
// module records and publishes, the folders' records, and a module that keeps
// refused content when the test asks for one.
type world struct {
	requests int // how many the extensions' programs made
	t        *testing.T
	woken    bool // nestbox's lines reach the sessions in the words of a hook that woke them
	c        core.Core
	h        *coretest.Harness
	m        *inbox.Module
	sessions []records.SessionRecord
	kept     []core.Refused
	keep     bool
	// ends answers each item handed to an extension; handed are those given.
	ends   func(handover.Task) extform.Outcome
	run    handover.Runner // runs the programs themselves, when set
	handed []handover.Task
	// talks are the sessions as conversations, by id; status is what Claude
	// Code's own records say of them, and lines what was written to them.
	talks  map[string]records.Talk
	status map[string]string
	lines  []string
	deaf   bool // no line can be written
	job    bool // another module does something that may not be cut short
	// turned is a session that Claude Code's records give as turnedTo from the second read
	// on.
	turned, turnedTo string
	reads            int
	// modes are the permission modes the folders' sessions start in; nil: not
	// known.
	modes map[string]string
	// beside is what another part of a turn's text says.
	beside string
	// prompts are when each session's newest prompt came.
	// lineAt when that was nestbox's own line.
	prompts, lineAt map[string]time.Time
	// lacks are the capabilities that Claude Code does not have, with when each was
	// last tried; seen what the inbox told of them, by the folder.
	lacks map[string]time.Time
	seen  []string
	// others are the sessions told to have been given what others wrote.
	others []string
	// closed are the sessions' modes and folders that take no line; limit is what the
	// usage readings tell of.
	closed map[string]bool
	limit  records.UsageLimit
	// asks are the sessions that the inbox asked for; cannot, where set, is why none is
	// opened, and holds, where set, keeps a request before anything is recorded of it.
	asks []*newSession
	// stopped are those that the inbox had end.
	stopped []string
	cannot  error
	never   string // the folder in which none can be opened for now
	// spent is a version that counts as taking no line and was tried today.
	spent string
	holds func(open func())
	// below is, by the hooks that wait, the process above each; wakes are the lines that they
	// were answered with, each after its session, and ends how many ended without one. shut
	// are the folders whose settings keep out what comes from outside.
	below map[int]int
	wakes []string
	over  int
	shut  map[string]bool
	// dead are the sessions whose sockets refuse, refused when they did.
	dead    map[string]bool
	refused []time.Time
	// named are the sessions named to Claude Code at their folder's last start.
	named map[string]records.Named
	// reading, where set, is called while the inbox reads the sessions, after it took the time.
	reading func(*store.Tx)
	// before is what other modules do at a start, before the inbox begins.
	before func(core.Core)
}

func (w *world) Name() string { return "world" }

var codeAction = events.Define("test_action", events.Action, events.Doc("A test's action event."))

func (w *world) Declare(d *decl.Decl) { d.Code(codeAction, codeDown, codeDisk) }

func (w *world) Start(c core.Core) error {
	w.c = c
	if _, err := c.SettingsFiles().Reload(); err != nil { // as the folders' module does before the inbox starts
		return err
	}
	if w.before != nil {
		w.before(c)
	}
	c.Contribute(core.SessionReader(func(tx *store.Tx) ([]records.SessionRecord, error) {
		if w.reading != nil {
			w.reading(tx)
		}
		return slices.Clone(w.sessions), nil
	}))
	c.Contribute(core.TalkReader(func(_ *store.Tx, folder string) (out []records.Talk, _ error) {
		for _, s := range w.sessions {
			if s.Folder == folder {
				tk := w.talks[s.ID]
				tk.ID, tk.LocalID, tk.Open, tk.Turns = s.ID, s.LocalID, s.Active, s.Turns
				tk.Idle = w.status[s.ID] == claudetext.SessionIdle
				out = append(out, tk)
			}
		}
		return out, nil
	}))
	c.Contribute(core.JobsUnderWay(func() []jobs.Job {
		if w.job {
			return []jobs.Job{{Name: jobs.Switch}}
		}
		return nil
	}))
	c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
		return records.FolderRecords{HostNames: []string{"oldbox", "box"}}, nil
	}))
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) { d.Exe, d.Cwd = "/c/claude", "/x/"+folder }))
	for _, ev := range []string{"UserPromptSubmit", "Stop", "StopFailure", "Interrupt", "PreToolUse", "PostToolUse", "SessionStart", "SessionEnd"} {
		c.On(core.OnSignal(ev, core.Observe, w.signal)) // as the sessions module does before the inbox
	}
	for _, f := range []string{"notes", "web"} {
		c.Publish(facts.SetClaudeVersion(ipc.Folder(f), "2.1.358"))
	}
	c.Contribute(core.CapabilityReader(func(version, name string) (claudecheck.Finding, bool) {
		f := claudecheck.Finding{Capability: name, Result: claudecheck.Unknown}
		if name == "session_line" && w.spent != "" && version == w.spent {
			f.Result, f.Tried, f.Try = claudecheck.No, c.Now(), func() bool { return false }
		} else if tried, no := w.lacks[name]; no {
			f.Result, f.Tried = claudecheck.No, tried
			f.Try = func() bool { w.lacks[name] = c.Now(); return true }
		}
		return f, true
	}))
	c.On(core.OnNotify(core.NotifyCapabilitySeen, core.Observe, func(d any) {
		s := d.(core.CapabilitySeen)
		w.seen = append(w.seen, fmt.Sprintf("%s %s %v", s.Capability, s.Folder, s.There))
	}))
	c.On(core.OnNotify(core.NotifyOthersGiven, core.Observe, func(d any) { w.others = append(w.others, d.(string)) }))
	c.Contribute(core.LineTaker(func(folder string, own int, mode string) bool {
		if own > 0 { // which has a settings file of its own
			return !w.closed[fmt.Sprintf("%s/%d", folder, own)]
		}
		return !w.closed[folder] && !w.closed[mode]
	},
		func(folder string) bool { return !w.closed[folder] }, func(folder string, _ int) bool { return w.shut[folder] }))
	c.Contribute(core.SessionOpener(w.opener))
	c.On(core.OnNotify(core.NotifySessionBlank, core.Observe, func(d any) { w.stopped = append(w.stopped, d.(string)) }))
	for _, s := range w.asks {
		w.tells(s)
	}
	c.Contribute(core.UsageLimitReader(func(*store.Tx) records.UsageLimit { return w.limit }))
	c.Contribute(core.FirstNamer(func(folder string) records.Named { return w.named[folder] }))
	c.Publish(facts.SetEnviron([]string{"PATH=/usr/bin:/bin"}))
	c.Contribute(core.TextPart(func(hooktext.Request) hooktext.Piece { return hooktext.Piece{Context: w.beside} }))
	if w.modes != nil {
		c.Contribute(core.ModeReader(func(folder string) string { return w.modes[folder] }))
	}
	if w.keep {
		c.Contribute(core.KeepPart(func(r core.Refused) core.KeptRef {
			w.kept = append(w.kept, r)
			return core.KeptRef{ID: "blk-1"}
		}))
	}
	for _, cv := range w.sessions {
		if cv.Active {
			c.Publish(facts.SetSession(cv.ID, &facts.Session{ID: cv.ID, Folder: cv.Folder, Address: cv.Address}))
		}
	}
	return nil
}

// signal follows the turns of the session, as the sessions module records them.
func (w *world) signal(s core.Signal) {
	var in struct {
		Error  string `json:"error"`
		Prompt string `json:"prompt"`
		Source string `json:"source"`
	}
	_ = json.Unmarshal(s.Payload, &in)
	if s.Event == "UserPromptSubmit" && s.At.After(w.prompts[s.Session]) {
		w.prompts[s.Session] = s.At
		if delete(w.lineAt, s.Session); question.Own(in.Prompt) {
			w.lineAt[s.Session] = s.At
		}
	}
	at := s.At
	if s.Event == "Interrupt" {
		at = turns.Interrupts(at, w.lineAt[s.Session])
	}
	for i := range w.sessions {
		if r := &w.sessions[i]; r.ID == s.Session {
			r.Turns = r.Turns.Hook(s.Event, at, in.Error, true, w.prompts[s.Session])
			if s.Event == "SessionEnd" || s.Event == "SessionStart" && in.Source != "compact" {
				r.Turns = r.Turns.Leaves(s.At, w.status[r.ID] == "waiting")
			}
		}
	}
}

type opt struct {
	keep     bool
	modes    map[string]string // the permission modes the folders' sessions start in
	folders  string            // folders.toml body
	settings string            // host.toml body
	rules    string            // rules.toml body
	// hostClock has the clock be like a host's, which can be set back.
	hostClock bool
	// extensions brings the module of the extensions, with the channels of their services; it
	// starts after the inbox, as in the program.
	extensions bool
	// takes is how long the program for an item runs, on the clock.
	takes time.Duration
	// works is how long another module's work beside the loop takes, by its name.
	works map[string]time.Duration
}

// newWorld starts a warden over the inbox and the world, with folders notes
// and web listed and the settings given.
func newWorld(t *testing.T, o opt) *world {
	t.Helper()
	return newWorldWith(t, o)
}

// newWorldWith is newWorld with more modules, which start after the way into Claude Code's
// sessions.
func newWorldWith(t *testing.T, o opt, more ...core.Module) *world {
	t.Helper()
	w := &world{t: t, keep: o.keep, modes: o.modes, talks: map[string]records.Talk{}, prompts: map[string]time.Time{}, lineAt: map[string]time.Time{}, lacks: map[string]time.Time{}, closed: map[string]bool{}, status: map[string]string{}, below: map[int]int{}, shut: map[string]bool{}, dead: map[string]bool{}}
	way := claudeways.New(claudeways.WithHost(claudeways.Host{Open: func() map[string]claudetext.OpenSession {
		out := map[string]claudetext.OpenSession{}
		for id, st := range w.status {
			out[id] = claudetext.OpenSession{ID: id, Status: st, Socket: id}
		}
		if w.reads++; w.reads > 1 && w.turned != "" {
			out[w.turned] = claudetext.OpenSession{ID: w.turned, Status: w.turnedTo, Socket: w.turned}
		}
		return out
	}, Send: func(_ context.Context, socket, text string) error {
		if w.dead[socket] {
			w.refused = append(w.refused, w.h.Clock.Now())
			return errors.New("connection refused")
		}
		if w.deaf {
			return errors.New("no such socket")
		}
		w.lines = append(w.lines, socket+" "+text)
		return nil
	}}), claudeways.WithParents(func(pid int) int { return w.below[pid] }))
	m := inbox.New(inbox.WithRunner(func(ctx context.Context, t handover.Task, environ []string) extform.Outcome {
		if len(environ) == 0 {
			w.t.Error("an item was handed over without an environment")
		}
		w.handed = append(w.handed, t)
		if w.run != nil {
			return w.run(ctx, t, environ)
		}
		if w.ends != nil {
			return w.ends(t)
		}
		return extform.Outcome{End: extform.Done}
	}))
	folders := o.folders
	if folders == "" {
		folders = "[[folder]]\nshort = \"notes\"\npath = \"/n\"\n[[folder]]\nshort = \"web\"\npath = \"/w\"\n"
	}
	mods := slices.Concat([]core.Module{w, way}, more, []core.Module{m})
	if o.extensions {
		mods = append(mods, coretest.Extensions())
	}
	h := coretest.New(t, coretest.Options{Folders: []string{"notes", "web"}, HostClock: o.hostClock, WorkerTakes: func(worker string) time.Duration {
		if strings.HasSuffix(worker, "handover") {
			return o.takes
		}
		return o.works[worker]
	}, Before: func(l layout.Layout) {
		write(t, l.HostSettings(), "schema = 2\n"+o.settings)
		write(t, l.FolderSettings(), "schema = 2\n"+folders)
		write(t, l.RulesSettings(), "schema = 2\n"+o.rules)
	}}, mods...)
	w.h, w.m = h, m
	h.Settle()
	return w
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// settings rewrites a settings file and reloads.
func (w *world) settings(path func() string, body string) {
	w.t.Helper()
	write(w.t, path(), "schema = 2\n"+body)
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		w.t.Fatal(err)
	}
	w.h.Settle()
}

// open records a running session and publishes it, as sessions does.
func (w *world) open(id, folder string, seq string) {
	addr := "box/" + folder + "/" + seq
	w.sessions = append(w.sessions, records.SessionRecord{ID: id, LocalID: id, Address: addr, Folder: folder, State: "active", Active: true})
	w.c.Publish(facts.SetSession(id, &facts.Session{ID: id, Folder: folder, Address: addr}))
	w.h.Settle()
}

// title gives a recorded session a title.
func (w *world) title(id, title string) {
	for i := range w.sessions {
		if w.sessions[i].ID == id {
			w.sessions[i].Title = title
		}
	}
}

// end marks a session archived, as sessions does.
func (w *world) end(id string) {
	for i := range w.sessions {
		if w.sessions[i].ID == id {
			w.sessions[i].Active, w.sessions[i].State = false, "archived"
			w.sessions[i].Ended, w.sessions[i].Gone = w.c.Now(), true
		}
	}
	w.c.Publish(facts.SetSession(id, nil))
	w.c.Notify(core.NotifySessionArchived, id)
	w.h.Settle()
}

// lose ends a session that the backend has no more, as sessions does.
func (w *world) lose(id string) {
	for i := range w.sessions {
		if s := &w.sessions[i]; s.ID == id {
			s.Active, s.State, s.Ended, s.Gone, s.BackendGone = false, "ended", w.c.Now(), true, true
			s.Turns = s.Turns.Leaves(w.c.Now(), w.status[id] == "waiting")
		}
	}
	w.c.Publish(facts.SetSession(id, nil))
	w.c.Notify(core.NotifySessionArchived, id)
	w.h.Settle()
}

// stop ends a session that Claude Code can resume, as its service's stop
// does; resume opens it again under its id and address.
func (w *world) stop(id string)   { w.runs(id, false) }
func (w *world) resume(id string) { w.runs(id, true) }

func (w *world) runs(id string, active bool) {
	for i := range w.sessions {
		s := &w.sessions[i]
		if s.ID != id {
			continue
		}
		if active {
			s.Active, s.State, s.Ended, s.Gone = true, "active", time.Time{}, false
			w.c.Publish(facts.SetSession(id, &facts.Session{ID: id, Folder: s.Folder, Address: s.Address}))
		} else {
			s.Active, s.State, s.Ended, s.OpenAtStop = false, "ended", w.c.Now(), true
			w.c.Publish(facts.SetSession(id, nil))
		}
	}
	w.h.Settle()
}

// send writes a message from a session through the write path.
func (w *world) send(from, to, body string, more ...func(*inbox.Draft)) (inbox.WriteReply, error) {
	w.t.Helper()
	d := inbox.Draft{Source: w.source(from), To: to, Body: body}
	for _, f := range more {
		f(&d)
	}
	r, err := w.m.Write(d)
	w.h.Settle()
	return r, err
}

func (w *world) mustSend(from, to, body string, more ...func(*inbox.Draft)) string {
	w.t.Helper()
	r, err := w.send(from, to, body, more...)
	if err != nil {
		w.t.Fatalf("send %s -> %s: %v", from, to, err)
	}
	return r.ID
}

func (w *world) source(session string) inbox.Source {
	if session == "nestbox" {
		return inbox.Source{Type: inbox.SourceNestbox}
	}
	for _, c := range w.sessions {
		if c.ID == session {
			return inbox.Source{Type: inbox.SourceSession, ID: c.ID, Address: c.Address, Folder: c.Folder}
		}
	}
	w.t.Fatalf("no session %s", session)
	return inbox.Source{}
}

// text is what the inbox brings into session at event.
func (w *world) text(folder, session, event string) string {
	return w.c.Text(hooktext.Request{Event: event, Folder: folder, Session: session, Login: true}).Context
}

func (w *world) turn(folder, session string) string {
	return w.text(folder, session, "UserPromptSubmit")
}

// prompt is a turn that begins with a prompt: the hook's signal, then the
// text it asks for.
func (w *world) prompt(folder, session, prompt string) string {
	w.t.Helper()
	w.h.Signal(folder, session, "UserPromptSubmit", map[string]string{"prompt": prompt})
	return w.turn(folder, session)
}

// ack is the hook's report that the text reached Claude Code.
func (w *world) ack(folder, session string) {
	w.t.Helper()
	r := w.h.Call(coretest.HookOf(folder, session, "UserPromptSubmit"), false, claudeways.OpDelivered, claudeways.DeliveredArgs{Event: "UserPromptSubmit"})
	if !r.OK {
		w.t.Fatalf("delivered: %+v", r.Error)
	}
}

// read is nestbox inbox read --json.
func (w *world) read(id string) inbox.Row {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), false, inbox.OpRead, inbox.IDArgs{ID: id})
	var row inbox.Row
	w.h.Decode(r, &row)
	return row
}

func (w *world) state(id string) string { return w.read(id).State }

// list is nestbox inbox --json with args.
func (w *world) list(a inbox.ListArgs) inbox.ListReply {
	w.t.Helper()
	r := w.h.Call(coretest.Terminal(), false, inbox.OpList, a)
	var l inbox.ListReply
	w.h.Decode(r, &l)
	return l
}

// tool calls an inbox tool as session of folder and returns its text.
func (w *world) tool(folder, session, name string, args any) (string, *api.Error) {
	w.t.Helper()
	r := w.h.Tool(folder, session, name, args)
	if !r.OK {
		return "", r.Error
	}
	var s string
	w.h.Decode(r, &s)
	return s, nil
}

func (w *world) host(field string) any {
	return w.c.Status().Host[field].Value
}

// unclaimed and failed are the counts of the status.
func (w *world) unclaimed() any { return w.host("inbox").(map[string]any)["unclaimed"] }
func (w *world) failed() any    { return w.host("inbox").(map[string]any)["failed"] }

func (w *world) rejected() []events.Event { return w.h.EventsOf("message_rejected") }

func ids(l inbox.ListReply) []string {
	var out []string
	for _, r := range l.Messages {
		out = append(out, r.ID)
	}
	return out
}

func contains(t *testing.T, s, sub string) {
	t.Helper()
	if !strings.Contains(s, sub) {
		t.Fatalf("%q does not contain %q", s, sub)
	}
}

func lacks(t *testing.T, s, sub string) {
	t.Helper()
	if strings.Contains(s, sub) {
		t.Fatalf("%q contains %q", s, sub)
	}
}

func asJSON(v any) string { b, _ := json.Marshal(v); return string(b) }

var _ = coredecl.OpConfirm

func coretestTerminal() core.Caller { return coretest.Terminal() }

// sweepAt is the sweep's notification as if it ran d from now.
func sweepAt(w *world, d time.Duration) core.Sweep { return core.Sweep{At: w.h.Clock.Now().Add(d)} }
