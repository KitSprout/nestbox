package online

import (
	"context"
	"errors"
	"testing"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/services"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

const testExe = "/opt/claude/2.1.350/claude"

// world stands in for what the online module meets: install's rows (the
// setup_steps table), a busy source, extra environment for the launch spec,
// and a listener for the trust refusals sent on.
type world struct {
	jobs          coretest.Jobs // those of the other modules
	c             core.Core
	setupDone     bool
	noClaude      bool
	env           []string
	cwd           string
	trustRefused  []string
	loginChecks   []core.LoginCheck
	accountChecks []string // the folders whose start asked for a login read
	restartHeld   []string // folders a restart was asked for while held
	runLogs       []services.RunLog
}

func (w *world) Name() string { return "world" }
func (w *world) Declare(d *decl.Decl) {
	d.Table("setup_steps")
	d.Migration(decl.Migration{Version: 1,
		SQL: `CREATE TABLE setup_steps (name TEXT PRIMARY KEY, value TEXT NOT NULL, at INTEGER NOT NULL)`})
}
func (w *world) Start(c core.Core) error {
	w.c = c
	_ = w.jobs.Start(c)
	err := c.Tx(func(tx *store.Tx) error {
		if !w.noClaude {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow,
				`{"version":"2.1.350","exe":"`+testExe+`"}`); err != nil {
				return err
			}
		}
		if w.setupDone {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, '1', 0)`, sysservice.SetupCompleteRow); err != nil {
				return err
			}
		}
		return nil
	})
	c.Contribute(core.SpecPart(func(folder string, d *core.SpecDraft) {
		d.Env = append(d.Env, w.env...)
		if w.cwd != "" {
			d.Cwd = w.cwd // the folder list gives it
		}
		if !w.noClaude {
			d.Exe = testExe // the module of the Claude Code versions gives it
		}
	}))
	c.On(core.OnNotify(core.NotifyLoginCheck, core.Act, func(data any) {
		if lc := data.(core.LoginCheck); lc.Reason != core.ServiceStarted {
			w.loginChecks = append(w.loginChecks, lc)
		} else {
			w.accountChecks = append(w.accountChecks, lc.Folder)
		}
	}))
	c.On(core.OnNotify(core.NotifyRestartHeld, core.Act, func(data any) {
		w.restartHeld = append(w.restartHeld, data.(string))
	}))
	c.On(core.OnNotify(services.NotifyRunLog, core.Act, func(data any) {
		w.runLogs = append(w.runLogs, data.(services.RunLog))
	}))
	c.On(core.OnNotify(core.NotifyTrustRefused, core.Act, func(data any) {
		w.trustRefused = append(w.trustRefused, data.(string))
	}))
	return err
}

// idle says every folder is idle (or busy) from the sessions source.
func (w *world) idle(folders ...string) {
	for _, f := range folders {
		w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
}

func (w *world) busy(folder string) {
	w.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(folder), true))
}

// netState is the probe's answer; proxy is the proxy the last probe was
// given.
type netState struct {
	down   bool
	proxy  string
	probes int // how many probes ran
}

func (n *netState) probe(_ context.Context, proxy string) error {
	n.proxy = proxy
	n.probes++
	if n.down {
		return errors.New("no route to host")
	}
	return nil
}

type fixture struct {
	t   *testing.T
	h   *coretest.Harness
	w   *world
	net *netState
	m   *Module
}

func newFixture(t *testing.T, w *world, extra ...Option) *fixture {
	t.Helper()
	return newFixtureNet(t, w, &netState{}, extra...)
}

// newFixtureNet is newFixture with the network as n says from the start.
func newFixtureNet(t *testing.T, w *world, n *netState, extra ...Option) *fixture {
	t.Helper()
	if w == nil {
		w = &world{}
	}
	m := New(append([]Option{WithProbe(n.probe), noProcesses()}, extra...)...)
	h := coretest.New(t, coretest.Options{Folders: []string{"a"}}, w, m)
	w.idle(core.EntryFolder, "a")
	h.Settle()
	return &fixture{t: t, h: h, w: w, net: n, m: m}
}

// connect makes the folder's running service print its connected line.
func (f *fixture) connect(folder string) {
	f.h.Keeper.Output(folder, "·✔︎· Connected · box/"+folder+"\n", "")
}

func (f *fixture) verdict(folder string) facts.Verdict {
	return f.h.W.Facts().Online(ipc.Folder(folder))
}

func (f *fixture) wantState(folder, state, reason string) {
	f.t.Helper()
	if v := f.verdict(folder); v.State != state || v.Reason != reason {
		f.t.Fatalf("%s: verdict %+v, want %s %q", folder, v, state, reason)
	}
}

// online brings the folder's service online.
func (f *fixture) online(folder string) {
	f.t.Helper()
	f.connect(folder)
	f.h.Advance(signalInterval)
	f.wantState(folder, StateOnline, "")
}

func (f *fixture) service(folder string) ipc.ServiceProc {
	p, _ := f.h.W.Facts().Service(ipc.Folder(folder))
	return p
}

// sentFor lists the messages of a type the warden sent about folder.
func (f *fixture) sentFor(typ, folder string) []ipc.Message {
	var out []ipc.Message
	for _, m := range f.h.Keeper.Sent(typ) {
		if m.Service == ipc.Folder(folder) {
			out = append(out, m)
		}
	}
	return out
}

func (f *fixture) open(code, folder string) []events.Event {
	var out []events.Event
	for _, e := range f.h.EventsOf(code) {
		if e.Folder == folder && e.State == events.Open {
			out = append(out, e)
		}
	}
	return out
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

// runLogsOf lists the debug-log reports of one folder.
func (w *world) runLogsOf(folder string) []services.RunLog {
	var out []services.RunLog
	for _, r := range w.runLogs {
		if r.Folder == folder {
			out = append(out, r)
		}
	}
	return out
}

// noProcesses is a host without processes, so that a test reads none of the real one.
func noProcesses() Option {
	return WithProcesses(Processes{Proc: coretest.NewFakeProc(), Cwd: func(int) (string, error) { return "", proc.ErrNotFound }})
}
