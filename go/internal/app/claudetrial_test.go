package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/fakerelease"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/online"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions"
	"nestbox/internal/versions/claude"
	"nestbox/internal/versions/nestbox"
)

// trialHost is a host whose services run a Claude Code of the data location: what
// install left, and which folders are busy.
type trialHost struct{ c core.Core }

const (
	beforeV  = "2.1.350"
	triedV   = "2.1.351"
	platform = "linux-x64"
)

func trialContent(v string) []byte { return []byte("#!/bin/sh\necho " + v + "\n") }

func (h *trialHost) Name() string { return "trialhost" }
func (h *trialHost) Declare(d *decl.Decl) {
	d.Table("setup_steps")
	d.Migration(decl.Migration{Version: 1,
		SQL: `CREATE TABLE setup_steps (name TEXT PRIMARY KEY, value TEXT NOT NULL, at INTEGER NOT NULL)`})
}
func (h *trialHost) Start(c core.Core) error {
	h.c = c
	for _, f := range c.Facts().Folders() {
		c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(f), false))
	}
	sum := sha256.Sum256(trialContent(beforeV))
	return c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps VALUES (?, ?, 0)`, sysservice.ClaudeRow,
			`{"version":"`+beforeV+`","exe":"/x","sha256":"`+hex.EncodeToString(sum[:])+`","channel":"latest"}`)
		return err
	})
}

// trialOf is a warden that judges its services by what they print and by the probe,
// with a version of Claude Code on the site that every service is online before.
type trialOf struct {
	*coretest.Harness
	c core.Core
}

func newTrial(t *testing.T) *trialOf {
	t.Helper()
	h, site := &trialHost{}, fakerelease.NewClaude(t)
	updates := versions.New(versions.Options{Nestbox: []nestbox.Option{nestbox.WithoutKeys()}, Claude: []claude.Option{
		claude.WithNeeds(func(*settings.Set) []claudecheck.Need { return claudecheck.Always() }),
		claude.WithDist(func(c core.Core) (download.Dist, error) {
			return download.New(site.Config(t, c.Layout(), platform, c.Clock(), c.Log()))
		}),
		claude.WithClaude(func(_ core.Core, exe string) (claudecli.Claude, error) {
			return coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe))), nil
		})}})
	e := &trialOf{Harness: coretest.New(t, coretest.Options{Folders: []string{"docs", "web"}, Before: func(l layout.Layout) {
		exe := l.ClaudeExe(beforeV)
		if err := os.MkdirAll(filepath.Dir(exe), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(exe, trialContent(beforeV), 0o755); err != nil {
			t.Fatal(err)
		}
	}}, h, updates, online.New(online.WithProbe(func(context.Context, string) error { return nil })))}
	e.c = h.c
	e.Settle()
	for _, f := range e.folders() {
		e.connect(f)
	}
	e.Advance(time.Minute)
	for _, f := range e.folders() {
		if v := e.verdict(f); v.State != online.StateOnline {
			t.Fatalf("%s is %+v before the new version", f, v)
		}
	}
	site.AddVersion(t, triedV, platform, trialContent(triedV))
	site.SetChannel("latest", triedV)
	return e
}

func (e *trialOf) folders() []string { return e.c.Facts().Folders() }

func (e *trialOf) connect(folder string) {
	e.Keeper.Output(folder, "·✔︎· Connected · box/"+folder+"\n", "")
}

func (e *trialOf) verdict(folder string) facts.Verdict { return e.c.Facts().Online(ipc.Folder(folder)) }

// runs is the version of the launch spec that the keeper holds for the folder.
func (e *trialOf) runs(folder string) string {
	specs, _, _ := e.Keeper.State()
	return e.Layout.ClaudeVersionOf(specs[ipc.Folder(folder)].Exe)
}

func (e *trialOf) on(version string) int {
	n := 0
	for _, f := range e.folders() {
		if e.runs(f) == version {
			n++
		}
	}
	return n
}

// begin has the new version tried: its first folder is online, with a hook signal
// of its session. It returns that folder.
func (e *trialOf) begin(connects bool) string {
	e.T.Helper()
	if r := e.Call(coretest.Terminal(), true, coredecl.OpUpdateNw, nil); !r.OK {
		e.T.Fatalf("update now: %+v", r.Error)
	}
	first := ""
	for _, f := range e.folders() {
		if e.runs(f) == triedV {
			first = f
		}
	}
	if first == "" || e.on(triedV) != 1 {
		e.T.Fatalf("%d services on the new version", e.on(triedV))
	}
	if connects {
		e.connect(first)
		e.Advance(time.Minute)
		e.Signal(first, "c1", decl.HookSessionStart, nil)
	}
	return first
}

// A version whose service comes online in the first folder and in no other is taken
// back: the folders after the first, switched together, are judged by what runs there
// now, not by what ran before.
func TestAVersionOnlineInTheFirstFolderAloneIsTakenBack(t *testing.T) {
	e := newTrial(t)
	e.begin(true)
	if n := e.on(triedV); n != 3 {
		t.Fatalf("%d services on the new version once the first folder passed", n)
	}
	e.Advance(2 * api.OnlineWait)
	if n := e.on(beforeV); n != 3 || e.c.Facts().ClaudeInUse() != beforeV || len(e.EventsOf("version_rolled_back")) != 1 {
		t.Fatalf("%d of 3 services are back, %s in use, told %+v", n, e.c.Facts().ClaudeInUse(), e.EventsOf("version_rolled_back"))
	}
}

// The first folder's service before takes its time to end: a hook signal of its
// session, or its being online, says nothing of the new version.
func TestTheFirstFolderIsNotPassedByWhatStillEndsThere(t *testing.T) {
	e := newTrial(t)
	e.Keeper.Lingers = true
	first := e.begin(false)
	e.Signal(first, "c0", decl.HookStop, nil)
	e.Advance(10 * time.Second)
	if n := e.on(triedV); n != 1 {
		t.Fatalf("%d services on the new version while the first one's before still ends", n)
	}
	e.Keeper.EndStopped()
	e.Settle()
	e.connect(first)
	e.Advance(time.Minute)
	if n := e.on(triedV); n != 1 {
		t.Fatalf("%d services on the new version before a hook signal of its own sessions", n)
	}
	e.Signal(first, "c1", decl.HookSessionStart, nil)
	if n := e.on(triedV); n != 3 {
		t.Fatalf("%d services on the new version once its own session's hook came", n)
	}
}

// The same of a later folder: another event while its service before still ends
// does not pass it.
func TestALaterFolderIsNotPassedByWhatStillEndsThere(t *testing.T) {
	e := newTrial(t)
	first := e.begin(false)
	e.connect(first)
	e.Advance(time.Minute)
	e.Keeper.Lingers = true
	e.Signal(first, "c1", decl.HookSessionStart, nil)
	e.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(first), true))
	e.Settle()
	e.c.Publish(facts.SetBusy(facts.BusySessions, ipc.Folder(first), false))
	e.Advance(20 * time.Second)
	if n := e.on(triedV); n != 3 {
		t.Fatalf("%d services on the new version while the second one's before still ends", n)
	}
	e.Keeper.EndStopped()
	e.Advance(2 * api.OnlineWait)
	if n := e.on(beforeV); n != 3 || e.c.Facts().ClaudeInUse() != beforeV {
		t.Fatalf("%d of 3 services are back, %s in use", n, e.c.Facts().ClaudeInUse())
	}
}

// A start that the operating system refuses is a run of the new version too.
func TestAVersionWhoseStartIsRefusedIsTakenBack(t *testing.T) {
	e := newTrial(t)
	first := e.begin(false)
	e.Advance(time.Second)
	refused := ipc.ExitStartRefused
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder(first), State: ipc.StateExited, ExitCode: &refused, Since: e.Clock.Now()})
	e.Keeper.Report(ipc.ServiceProc{Service: ipc.Folder(first), State: ipc.StateBackoff, ExitCode: &refused, Since: e.Clock.Now()})
	e.Advance(api.OnlineWait)
	if ev := e.EventsOf("version_rolled_back"); len(ev) != 1 || ev[0].Fields["reason"] != "did_not_run" {
		t.Fatalf("told %+v", ev)
	}
}

// Every service comes online on the new version: each is restarted once.
func TestAVersionThatWorksRestartsEachServiceOnce(t *testing.T) {
	e := newTrial(t)
	first := e.begin(true)
	pids := map[string]int{first: e.Keeper.PID(first)}
	for range e.folders() {
		for _, f := range e.folders() {
			if _, seen := pids[f]; !seen && e.runs(f) == triedV {
				pids[f] = e.Keeper.PID(f)
				e.connect(f)
			}
		}
		e.Advance(time.Minute)
	}
	if e.c.Facts().ClaudeInUse() != triedV || len(e.EventsOf("version_rolled_back")) != 0 {
		t.Fatalf("%s in use", e.c.Facts().ClaudeInUse())
	}
	for _, f := range e.folders() {
		if e.Keeper.PID(f) != pids[f] {
			t.Errorf("%s was restarted again", f)
		}
	}
}
