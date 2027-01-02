package online

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/core"
)

// A session whose process has ended says nothing of the service any more, however it
// ended: here its token ran out while the computer slept, or the backend refused it at the
// wake. Its log ends with a heartbeat that failed, newer than its last one, and stays so.
func TestTheLastFailureOfASessionThatHasEndedDoesNotJudgeItsFolder(t *testing.T) {
	t.Parallel()
	const name = "debug-cse_0a.log"
	slept, wake := t0, t0.Add(40*time.Hour)
	next := wake.Add(4 * time.Minute) // a run after the one that slept
	exited := stamp(wake.Add(56*time.Second), "DEBUG", "[bridge:session] sessionId=[REDACTED] workId=cse_0a exited status=failed duration=40h 1m 2s")
	registered := "[bridge:init] Registered, server environmentId=env_a"
	failing := stamp(slept.Add(time.Minute), "DEBUG", "SSETransport: Connected") + stamp(wake.Add(-9*time.Hour), "DEBUG", patHeartbeat) +
		stamp(wake.Add(32*time.Second), "WARN", patHeartFailed+": ECONNRESET: The socket connection was closed unexpectedly.")
	endings := map[string]string{
		"its token ended":     "CCRClient: session_token expired (exp=2026-12-31T18:00:45.000Z) — no refresh was delivered, exiting",
		"refused at the wake": "CCRClient: Epoch mismatch (409, reason=epoch_stale), shutting down",
	}
	for ending, last := range endings {
		for _, c := range []struct {
			name       string
			since, now time.Time
			exit       bool            // the service's log tells of the end
			running    map[string]bool // the logs of the processes that run; nil: not known
			later      string          // what the session's log has after that
			want       string
		}{
			{"told by the service", slept, wake.Add(5 * time.Minute), true, nil, "", StateOnline},
			{"told by the processes", slept, wake.Add(5 * time.Minute), false, map[string]bool{}, "", StateOnline},
			{"much later", slept, wake.Add(40 * time.Minute), true, map[string]bool{}, "", StateOnline},
			{"in the next run", next, next.Add(4 * time.Minute), false, map[string]bool{}, "", StateOnline},
			{"the next run, its start taken for too early", slept, next.Add(4 * time.Minute), false, map[string]bool{}, "", StateOnline},
			{"its process runs, as far as is known", slept, wake.Add(5 * time.Minute), false, map[string]bool{name: true}, "", StateDown},
			{"nothing tells of its process", slept, wake.Add(5 * time.Minute), false, nil, "", StateDown},
			{"a new process of it fails", slept, wake.Add(30 * time.Minute), true, map[string]bool{name: true},
				stamp(wake.Add(20*time.Minute), "DEBUG", "SSETransport: Connected") + stamp(wake.Add(29*time.Minute), "WARN", patHeartFailed), StateDown},
			{"a new process of it goes on", slept, wake.Add(30 * time.Minute), true, map[string]bool{name: true},
				stamp(wake.Add(20*time.Minute), "DEBUG", "SSETransport: Connected") + stamp(wake.Add(29*time.Minute), "DEBUG", patHeartbeat), StateOnline},
		} {
			t.Run(ending+", "+c.name, func(t *testing.T) {
				t.Parallel()
				dir := t.TempDir()
				service := stamp(slept.Add(time.Second), "DEBUG", registered)
				if c.exit {
					service += exited
				}
				service += stamp(next.Add(time.Second), "DEBUG", registered)
				log := filepath.Join(dir, "debug.log")
				for file, text := range map[string]string{log: service, filepath.Join(dir, name): failing + stamp(wake.Add(55*time.Second), "ERROR", last) + c.later} {
					if err := os.WriteFile(file, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
					if err := os.Chtimes(file, c.now, c.now); err != nil {
						t.Fatal(err)
					}
				}
				dbg := readDebug([]string{log}, c.since, c.now, c.running, nil)
				if j := judge(inputs{Now: c.now, Started: c.since, Probe: probeOK, Connected: true, Debug: dbg}); j.State != c.want {
					t.Errorf("%s %s, want %s", j.State, j.Reason, c.want)
				}
			})
		}
	}
}

// A folder whose service is connected is not restarted for a session that ended nor for one
// heartbeat that failed, and is for heartbeats that go on failing.
func TestAConnectedServiceIsRestartedForNoSingleFailure(t *testing.T) {
	t.Parallel()
	const service, session = "debug.log", "debug-cse_0a.log"
	ends := func(f *fixture, write func(file string, msgs ...string)) {
		write(session, patHeartFailed+": ECONNRESET", "CCRClient: Epoch mismatch (409, reason=epoch_stale), shutting down")
		f.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a"})
	}
	for name, c := range map[string]struct {
		happens  func(f *fixture, write func(file string, msgs ...string))
		restarts int
	}{
		"a session ends": {happens: ends},
		"a session ends while the network is away": {happens: func(f *fixture, write func(string, ...string)) {
			f.net.down = true
			f.h.Advance(minutes(2))
			ends(f, write)
			f.net.down = false
		}},
		"one heartbeat fails": {happens: func(f *fixture, write func(string, ...string)) {
			write(service, patServiceFailed+" for sessionId=x")
			f.h.Advance(minutes(4))
			write(service, patAnswered)
		}},
		"one heartbeat fails and the network is away for a moment": {happens: func(f *fixture, write func(string, ...string)) {
			write(service, patServiceFailed+" for sessionId=x")
			f.net.down = true
			f.h.Advance(minutes(1))
			f.net.down = false
			f.h.Advance(minutes(3))
			write(service, patAnswered)
		}},
		"the heartbeats go on failing": {restarts: 1, happens: func(f *fixture, write func(string, ...string)) {
			for range 10 {
				write(service, patServiceFailed+" for sessionId=x")
				f.h.Advance(minutes(1))
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			log := f.h.Layout.ServiceDebugLog("folder", "a")
			write := func(file string, msgs ...string) {
				t.Helper()
				path := filepath.Join(filepath.Dir(log), file)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				before, _ := os.ReadFile(path)
				var b strings.Builder
				b.Write(before)
				for _, m := range msgs {
					b.WriteString(stamp(f.h.Clock.Now(), "DEBUG", m))
				}
				if err := os.WriteFile(path, []byte(b.String()), 0o600); err != nil {
					t.Fatal(err)
				}
				if err := os.Chtimes(path, f.h.Clock.Now(), f.h.Clock.Now()); err != nil {
					t.Fatal(err)
				}
			}
			write(service, patRegistered+"env_a")
			write(session, "SSETransport: Connected")
			f.w.c.Notify(core.NotifySessionProcesses, core.SessionProcesses{Folder: "a", Running: []string{"cse_0a"}})
			f.online("a")
			f.h.Advance(minutes(5))
			write(session, patHeartbeat)
			f.h.Advance(minutes(4))
			first := f.service("a").PID
			c.happens(f, write)
			f.h.Advance(minutes(10))
			f.connect("a")
			f.h.Advance(signalInterval)
			if again := f.service("a").PID != first; again != (c.restarts > 0) {
				t.Errorf("restarted: %v, %+v", again, f.m.state("a").lastRestart)
			}
			f.wantState("a", StateOnline, "")
		})
	}
}
