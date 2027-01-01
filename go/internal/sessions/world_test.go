package sessions_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/sessions"
	"nestbox/internal/store"
)

// versions stands in for the module that writes each folder's Claude Code
// version.
type versions struct {
	c    core.Core
	v    map[string]string
	mode string   // the permission mode of every service's launch spec, when set
	env  []string // the environment of every service's launch spec
	log  string   // the debug log that web's launch spec has, when set
	// login is the read of the login before a query; nil answers at once.
	login func(answer func())
	// known, when set, is the folders' records, as the folders module reads them.
	known []records.KnownFolder
}

func (v *versions) Name() string       { return "versions" }
func (*versions) Declare(d *decl.Decl) {}
func (v *versions) Start(c core.Core) error {
	if v.known != nil {
		c.Contribute(core.FolderReader(func(*store.Tx) (records.FolderRecords, error) {
			return records.FolderRecords{Known: v.known}, nil
		}))
	}
	v.c = c
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Exe, d.Cwd, d.Env = "/c/claude", "/srv/"+folder, v.env
		if v.mode != "" {
			d.Args = append(d.Args, "--permission-mode", v.mode)
		}
		if v.log != "" && folder == "web" {
			d.Args = append(d.Args, "--debug-file", v.log)
		}
	}))
	c.Contribute(core.LoginReader(func(answer func()) {
		if v.login == nil {
			answer()
			return
		}
		v.login(answer)
	}))
	for f, ver := range v.v {
		c.Publish(facts.SetClaudeVersion(ipc.Folder(f), ver))
	}
	return nil
}

// world is a warden with the sessions module, the folders web and docs,
// and web's service running as pid 500.
type world struct {
	*coretest.Harness
	t    *testing.T
	proc *coretest.FakeProc
	c    core.Core
	v    *versions // its c is the handle of the newest start
}

const servicePID = 500

func newWorld(t *testing.T, claude string, before func(layout.Layout)) *world {
	t.Helper()
	return newWorldIn(t, claude, "", before)
}

// newWorldIn is newWorld with the permission mode of the services' launch
// specifications.
func newWorldIn(t *testing.T, claude, mode string, before func(layout.Layout)) *world {
	t.Helper()
	return newWorldFull(t, claude, mode, nil, before)
}

// newWorldFull is newWorldIn with the environment of the services' launch
// specifications.
func newWorldFull(t *testing.T, claude, mode string, env []string, before func(layout.Layout)) *world {
	t.Helper()
	return newWorldOn(t, coretest.Options{}, claude, mode, env, before)
}

// newWorldOn is newWorldFull on a harness with the options o.
func newWorldOn(t *testing.T, o coretest.Options, claude, mode string, env []string, before func(layout.Layout)) *world {
	t.Helper()
	p := coretest.NewFakeProc()
	v := &versions{v: map[string]string{"web": claude, "docs": claude}, mode: mode, env: env}
	o.Folders = []string{"web", "docs"}
	o.Before = func(lay layout.Layout) {
		if before != nil {
			before(lay)
		}
	}
	h := coretest.New(t, o, v, sessions.New(sessions.WithProc(p)))
	w := &world{Harness: h, t: t, proc: p, c: v.c, v: v}
	// A short turn timeout keeps the tests' clock walks short.
	os.MkdirAll(filepath.Dir(h.Layout.HostSettings()), 0o700)
	if err := os.WriteFile(h.Layout.HostSettings(), []byte("schema = 2\nsessions.turn_timeout = \"2m\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.c.SettingsFiles().Reload(); err != nil {
		t.Fatal(err)
	}
	w.serviceUp()
	return w
}

func (w *world) serviceUp() {
	w.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder("web"), State: ipc.StateRunning, PID: servicePID,
		Start: coretest.Start.Add(-time.Hour)})
	w.Settle()
}

// sessionProc puts a session process under web's service.
func (w *world) sessionProc(pid int, id string, start time.Time) {
	w.proc.Add(proc.Info{PID: pid, PPID: servicePID, Start: start, Exe: "/usr/local/bin/claude",
		Args: []string{"claude", "--session-id", id}})
}

func (w *world) busy(folder string) bool { return w.c.Facts().Busy(ipc.Folder(folder)) }

// entry is a session as it is listed, "" and 0 where the answer has null.
type entry struct {
	sessions.Entry
	Address, Title, Activity, Model string
	Turns                           int
	LastSignalAt                    time.Time
}

// listing is the answer of a list with its sessions read so.
type listing struct {
	sessions.ListReply
	Sessions []entry
}

func (l *listing) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, &l.ListReply); err != nil {
		return err
	}
	for _, e := range l.ListReply.Sessions {
		l.Sessions = append(l.Sessions, entry{Entry: e, Address: plain(e.Address), Title: plain(e.Title), Activity: plain(e.Activity),
			Model: plain(e.Model), Turns: plain(e.Turns), LastSignalAt: plain(e.LastSignalAt)})
	}
	return nil
}

func plain[T any](v *T) (out T) {
	if v != nil {
		out = *v
	}
	return out
}

func (w *world) list(all bool) []entry {
	w.t.Helper()
	var r listing
	w.Decode(w.Call(coretest.Terminal(), true, sessions.OpList, sessions.ListArgs{All: all}), &r)
	return r.Sessions
}

func (w *world) toolText(session, tool string) string {
	w.t.Helper()
	r := w.Tool("web", session, tool, struct{}{})
	if !r.OK {
		w.t.Fatalf("%s: %+v", tool, r.Error)
	}
	var s string
	if err := json.Unmarshal(r.Data, &s); err != nil {
		w.t.Fatalf("%s did not reply text: %s", tool, r.Data)
	}
	return s
}

// writeSpool writes one spool file as the hook program does.
func writeSpool(t *testing.T, lay layout.Layout, id, event string, at time.Time, session string, payload any) {
	t.Helper()
	pl, _ := json.Marshal(payload)
	b, _ := json.Marshal(map[string]any{"v": 1, "id": id, "event": event, "t": at, "pid": 900, "pv": 1,
		"payload": json.RawMessage(pl),
		"ancestors": []map[string]any{
			{"pid": 800, "ppid": 700},
			{"pid": 700, "ppid": servicePID, "backend_id": session},
			{"pid": servicePID, "ppid": 1, "start": coretest.Start.Add(-time.Hour)}}})
	if err := os.MkdirAll(lay.Spool(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lay.Spool(), id+".json"), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func spoolFiles(t *testing.T, lay layout.Layout) []string {
	t.Helper()
	m, _ := filepath.Glob(filepath.Join(lay.Spool(), "*.json"))
	return m
}

// claudeInUse says which Claude Code version services are started with.
func (w *world) claudeInUse(version string) {
	w.c.Publish(facts.SetClaudeInUse(version))
	w.Settle()
}
