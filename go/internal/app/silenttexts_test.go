package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/capabilities"
	"nestbox/internal/claudecheck"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
	"nestbox/internal/online"
	"nestbox/internal/proc"
	"nestbox/internal/status"
	"nestbox/internal/store"
)

// A new version of Claude Code whose sessions write no heartbeat while its services stay
// connected: they stay online, after a day of it the limits of the host name that line
// alone, over a restart of nestbox too, and once the lines are back nothing is listed.
//
//gate:slow it runs some hours of looks at a service, half a minute apart
func TestAVersionThatWritesNoHeartbeats(t *testing.T) {
	host := &versionHost{inUse: endedV}
	h := coretest.New(t, coretest.Options{Folders: []string{"web"}}, host, status.New(),
		&anew{name: capabilities.Name, mk: func() core.Module {
			return capabilities.New(capabilities.WithClaude(func(_ core.Core, exe string) (claudecheck.Program, error) {
				return coretest.NewFakeClaude(filepath.Base(filepath.Dir(exe))), nil
			}))
		}},
		&anew{name: online.Name, mk: func() core.Module {
			return online.New(online.WithProbe(func(context.Context, string) error { return nil }),
				online.WithProcesses(online.Processes{Proc: coretest.NewFakeProc(), Cwd: func(int) (string, error) { return "", proc.ErrNotFound }}))
		}})
	log := h.Layout.ServiceDebugLog(ipc.Folder("web").Parts())
	add := func(path string, lines ...string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		at := h.Clock.Now()
		for _, l := range lines {
			if _, err := f.WriteString(at.UTC().Format("2006-01-02T15:04:05.000Z") + " [DEBUG] " + l + "\n"); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chtimes(path, at, at); err != nil {
			t.Fatal(err)
		}
	}
	session := filepath.Join(filepath.Dir(log), "debug-cse_1.log")
	runsOn := func() {
		host.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), host.inUse))
		host.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "web", Running: []string{"cse_1"}})
	}
	begins := func() { // the service on the version in use, and its session
		t.Helper()
		runsOn()
		h.Advance(time.Second)
		h.Keeper.Output("web", "·✔︎· Connected · studio/web\n", "")
		add(log, "[bridge:init] Registered, server environmentId=env_1", "[bridge:watch] connecting -> connected",
			"[bridge:session] Transcript log: /l/bridge-transcript-cse_1.jsonl")
		add(session, "SSETransport: Connected")
	}
	runs := func(d time.Duration, beats bool) {
		t.Helper()
		for range int(d / (10 * time.Minute)) {
			if beats {
				add(session, "CCRClient: Heartbeat sent")
			}
			h.Advance(10 * time.Minute)
		}
	}
	want := func(when string, silent bool) {
		t.Helper()
		if v := h.W.Facts().Online(ipc.Folder("web")); v.State != online.StateOnline {
			t.Errorf("%s: the folder is %+v", when, v)
		}
		b, err := json.Marshal(status.Build(host.c).Host["limits"])
		if err != nil {
			t.Fatal(err)
		}
		n := strings.Count(string(b), "claude_text_silent")
		line := strings.Contains(string(b), "Claude Code "+freshV+" has not written the line that a heartbeat of a session went out for a day; ")
		if silent && (n != 1 || !line) || !silent && n != 0 {
			t.Errorf("%s: %d texts are listed, want the heartbeats: %v\n%s", when, n, silent, b)
		}
		if evs := h.EventsOf("claude_capability_lost"); len(evs) != 0 {
			t.Errorf("%s: %+v", when, evs)
		}
	}
	h.Settle()
	begins()
	runs(time.Hour, true)
	want("the version before", false)

	host.inUse = freshV
	host.c.Publish(facts.SetClaudeInUse(freshV))
	host.c.Services().InvalidateSpecs()
	h.Settle()
	h.Keeper.Exit("web", 0)
	h.Settle()
	h.Advance(5 * time.Second)
	begins()
	runs(time.Hour, false)
	// 22 hours more, as the warden before would have written them.
	if err := host.c.Tx(func(tx *store.Tx) error {
		r, err := tx.Exec(`UPDATE capabilities_texts SET ran = ran + ? WHERE version = ? AND text = 'session_heartbeat_sent' AND ran > 0`,
			(22 * time.Hour).Milliseconds(), freshV)
		if err == nil {
			if n, _ := r.RowsAffected(); n != 1 {
				t.Errorf("%d rows of the heartbeats are kept, want one", n)
			}
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	h.Restart()
	runsOn()
	h.Advance(time.Second)
	add(session, "Another line")
	runs(30*time.Minute, false)
	want("23 hours and a half", false)
	runs(time.Hour, false)
	want("24 hours and a half", true)
	runs(20*time.Minute, true)
	want("the lines are back", false)
}
