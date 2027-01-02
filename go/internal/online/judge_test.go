package online

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// The beginnings of the debug logs' lines, as Claude Code writes them.
const (
	patRegistered    = "[bridge:init] Registered, server environmentId="
	patServiceFailed = "[bridge:heartbeat] Failed"
	patAuthFailed    = "Poll: Authentication failed (401)"
	patWatch         = "[bridge:watch] "
	patAnswered      = "[bridge:api] POST .../work/cse_a/heartbeat -> 200 lease_extended=true state=active"
	patHeartbeat     = "CCRClient: Heartbeat sent"
	patHeartFailed   = "CCRClient: Heartbeat failed"
	patNoResponse    = "SSETransport: No response within"
	patConnError     = "SSETransport: Connection error"
)

func stamp(at time.Time, level, msg string) string {
	return at.UTC().Format("2006-01-02T15:04:05.000Z") + " [" + level + "] " + msg + "\n"
}

func TestTheVerdictFollowsTheOnlineRule(t *testing.T) {
	t.Parallel()
	conn := claudetext.StatusLine{Kind: claudetext.KindConnected, Text: "Connected · box/a"}
	now := t0.Add(10 * time.Minute)
	cases := []struct {
		name string
		in   inputs
		want judgement
	}{
		{"registered by its status line", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true},
			judgement{State: StateOnline, Registered: true}},
		{"registered by its debug log", inputs{Now: now, Started: t0, Probe: probeOK,
			Debug: debugSignals{Readable: true, Registered: true}}, judgement{State: StateOnline, Registered: true}},
		{"probe failing", inputs{Now: now, Started: t0, Probe: probeFailed, Line: conn, HasLine: true},
			judgement{State: StateDown, Reason: reasonUnreachable, Registered: true}},
		{"reconnecting", inputs{Now: now, Started: t0, Probe: probeOK, Line: claudetext.StatusLine{Kind: claudetext.KindReconnecting}, HasLine: true,
			Debug: debugSignals{Registered: true}}, judgement{State: StateDown, Reason: reasonUnreachable, Registered: true}},
		{"gave up", inputs{Now: now, Started: t0, Probe: probeOK, Line: claudetext.StatusLine{Kind: claudetext.KindGaveUp}, HasLine: true,
			Debug: debugSignals{Registered: true}}, judgement{State: StateDown, Reason: reasonUnreachable, Registered: true}},
		{"a recent failure line", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true,
			Debug: debugSignals{LastFailure: now.Add(-time.Minute)}}, judgement{State: StateDown, Reason: reasonUnreachable, Registered: true}},
		{"an old failure line with fresh heartbeats", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true,
			Debug: debugSignals{LastFailure: now.Add(-5 * time.Minute), LastHeartbeat: now.Add(-time.Minute), Owing: true}},
			judgement{State: StateOnline, Registered: true}},
		{"an old failure line newer than every stale heartbeat", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true,
			Debug: debugSignals{LastFailure: now.Add(-5 * time.Minute), SessionFailure: now.Add(-5 * time.Minute), LastHeartbeat: now.Add(-8 * time.Minute), Owing: true}},
			judgement{State: StateDown, Reason: reasonUnreachable, Registered: true}},
		{"an old failure of the service's own while the heartbeats are stale", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true,
			Debug: debugSignals{LastFailure: now.Add(-5 * time.Minute), LastHeartbeat: now.Add(-8 * time.Minute), Owing: true}},
			judgement{State: StateOnline, Registered: true}},
		{"registered by the heartbeats of a session that has ended", inputs{Now: now, Started: t0, Probe: probeOK, Debug: debugSignals{Readable: true, Beaten: true}},
			judgement{State: StateOnline, Registered: true}},
		{"stale heartbeats alone", inputs{Now: now, Started: t0, Probe: probeOK, Line: conn, HasLine: true,
			Debug: debugSignals{LastHeartbeat: now.Add(-20 * time.Minute), Owing: true}},
			judgement{State: StateOnline, Registered: true}},
		{"not registered yet", inputs{Now: t0.Add(time.Minute), Started: t0, Probe: probeOK, Debug: debugSignals{Readable: true}},
			judgement{State: StateStarting}},
		{"not registered within the wait", inputs{Now: t0.Add(api.OnlineWait), Started: t0, Probe: probeOK, Debug: debugSignals{Readable: true}},
			judgement{State: StateDown, Reason: reasonNotOnline}},
		{"nothing readable, probe fine", inputs{Now: t0.Add(api.OnlineWait), Started: t0, Probe: probeOK},
			judgement{State: StateOnline, Limited: true}},
	}
	for _, c := range cases {
		if got := judge(c.in); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}

func TestTheDebugLogsGiveRegistrationFailuresHeartbeatsAndCauses(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	service := filepath.Join(dir, "debug.log")
	start := t0
	now := t0.Add(10 * time.Minute)
	log := stamp(start.Add(-time.Hour), "DEBUG", patServiceFailed+" for an earlier run") +
		stamp(start.Add(time.Second), "DEBUG", patRegistered+"env_abc, other") +
		stamp(start.Add(2*time.Minute), "DEBUG", patServiceFailed+" for sessionId=x") +
		stamp(start.Add(3*time.Minute), "DEBUG", "Hooks: echoed "+patServiceFailed)
	if err := os.WriteFile(service, []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	session := stamp(start.Add(time.Minute), "DEBUG", "spawned") +
		stamp(start.Add(90*time.Second), "DEBUG", patHeartFailed+": young, not counted") +
		stamp(start.Add(5*time.Minute), "DEBUG", patHeartbeat) +
		stamp(start.Add(6*time.Minute), "DEBUG", patConnError+": reset")
	if err := os.WriteFile(filepath.Join(dir, "debug-cse_abc.log"), []byte(session), 0o600); err != nil {
		t.Fatal(err)
	}
	s := readDebug([]string{service}, start, now, nil, nil)
	want := debugSignals{Readable: true, Written: true, Told: true, Registered: true, EnvID: "env_abc", LastFailure: start.Add(6 * time.Minute),
		SessionFailure: start.Add(6 * time.Minute), LastHeartbeat: start.Add(5 * time.Minute), Beaten: true, Owing: true}
	if s != want {
		t.Fatalf("got %+v\nwant %+v", s, want)
	}

	auth := stamp(start.Add(time.Second), "ERROR", patAuthFailed)
	if err := os.WriteFile(service, []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := readDebug([]string{service}, start, now, nil, nil); s.Reason != reasonLoginInvalid {
		t.Fatalf("reason %q", s.Reason)
	}
	if s := readDebug([]string{filepath.Join(dir, "absent", "debug.log")}, start, now, nil, nil); s.Readable {
		t.Fatal("an absent log reads as readable")
	}
}

// The debug log's connection state: leaving connected starts the cut, its
// return to connected ends it; a close followed at once by a reconnect is
// no cut.
func TestTheDebugLogTellsWhenTheConnectionWasCut(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	log := stamp(at(1), "DEBUG", patWatch+"connected -> backoff after closed") +
		stamp(at(1), "DEBUG", patWatch+"backoff -> connecting") +
		stamp(at(1), "DEBUG", patWatch+"connecting -> connected") +
		stamp(at(5), "DEBUG", patWatch+"connected -> backoff after network") +
		stamp(at(6), "DEBUG", patWatch+"backoff -> connecting") +
		stamp(at(6), "DEBUG", patWatch+"connecting -> backoff after network") +
		stamp(at(7), "DEBUG", patWatch+"poll (fallback): unreachable")
	var s debugSignals
	scanServiceLog([]byte(log), t0, &s, nil, false)
	if !s.CutSince.Equal(at(5)) {
		t.Fatalf("cut since %s, want %s", s.CutSince, at(5))
	}
	s = debugSignals{}
	scanServiceLog([]byte(log+stamp(at(8), "DEBUG", patWatch+"connecting -> connected")), t0, &s, nil, false)
	if !s.CutSince.IsZero() {
		t.Fatalf("cut since %s after the reconnect", s.CutSince)
	}
}

// A session's failure line shows the service cut off only while its own
// status line does not say Connected.
func TestAConnectedStatusLineWinsOverAFailureLine(t *testing.T) {
	t.Parallel()
	now := t0.Add(10 * time.Minute)
	dbg := debugSignals{LastFailure: now.Add(-time.Minute)}
	conn := claudetext.StatusLine{Kind: claudetext.KindConnected, Text: "Connected · box/a"}
	if cut, _ := cutOff(inputs{Now: now, Line: conn, HasLine: true, Debug: dbg}); cut {
		t.Fatal("cut off while the status line says Connected")
	}
	if cut, _ := cutOff(inputs{Now: now, Debug: dbg}); !cut {
		t.Fatal("not cut off by a recent failure line without a status line")
	}
	rec := claudetext.StatusLine{Kind: claudetext.KindReconnecting, Text: "Reconnecting · retrying in 2.3s"}
	if cut, _ := cutOff(inputs{Now: now, Line: rec, HasLine: true}); !cut {
		t.Fatal("not cut off by a Reconnecting line")
	}
}

// A failure line counts only until the same thing is seen working again: a
// session's heartbeat by its next heartbeat, its stream by the stream's next
// connection, the service's own heartbeat by its connection coming back.
func TestAFailureLineCountsOnlyUntilTheSameThingWorksAgain(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }
	spawned := stamp(at(0), "DEBUG", "spawned")
	cases := []struct {
		name     string
		service  string
		sessions []string
		want     time.Time
	}{
		{"a heartbeat after the failed ones", "", []string{spawned + stamp(at(5), "ERROR", patHeartFailed+": ECONNRESET") +
			stamp(at(6), "ERROR", patHeartFailed+": ECONNRESET") + stamp(at(7), "DEBUG", patHeartbeat)}, time.Time{}},
		{"a heartbeat failing again", "", []string{spawned + stamp(at(5), "ERROR", patHeartFailed) +
			stamp(at(6), "DEBUG", patHeartbeat) + stamp(at(7), "ERROR", patHeartFailed)}, at(7)},
		{"a stream connected again", "", []string{spawned + stamp(at(5), "ERROR", patConnError+": reset") +
			stamp(at(6), "ERROR", patNoResponse+" 30s") + stamp(at(7), "DEBUG", "SSETransport: Connected")}, time.Time{}},
		{"a stream still failing while the heartbeats go out", "", []string{spawned + stamp(at(5), "ERROR", patConnError) +
			stamp(at(6), "DEBUG", patHeartbeat)}, at(5)},
		{"a failed heartbeat and a stream connected again", "", []string{spawned + stamp(at(5), "ERROR", patHeartFailed) +
			stamp(at(6), "DEBUG", "SSETransport: Connected")}, at(5)},
		{"another session's heartbeats", "", []string{spawned + stamp(at(5), "ERROR", patHeartFailed),
			spawned + stamp(at(6), "DEBUG", patHeartbeat)}, at(5)},
		{"one failed heartbeat of the service", stamp(at(5), "DEBUG", patServiceFailed+" for sessionId=x"), nil, time.Time{}},
		{"the service's heartbeats failing for less than the window", stamp(at(4), "DEBUG", patServiceFailed+" for sessionId=x") +
			stamp(at(7), "DEBUG", patServiceFailed+" for sessionId=x"), nil, time.Time{}},
		{"the service's heartbeats failing for longer", stamp(at(3), "DEBUG", patServiceFailed+" for sessionId=x") +
			stamp(at(5), "DEBUG", patServiceFailed+" for sessionId=y") + stamp(at(7), "DEBUG", patServiceFailed+" for sessionId=x"), nil, at(7)},
		{"one of them answered between", stamp(at(3), "DEBUG", patServiceFailed+" for sessionId=x") +
			stamp(at(5), "DEBUG", patAnswered) + stamp(at(7), "DEBUG", patServiceFailed+" for sessionId=x"), nil, time.Time{}},
		{"answered again after all", stamp(at(3), "DEBUG", patServiceFailed+" for sessionId=x") +
			stamp(at(7), "DEBUG", patServiceFailed+" for sessionId=x") + stamp(at(8), "DEBUG", patAnswered), nil, time.Time{}},
		{"the service connected again", stamp(at(2), "DEBUG", patServiceFailed+" for sessionId=x") + stamp(at(6), "DEBUG", patServiceFailed+" for sessionId=x") +
			stamp(at(7), "DEBUG", patWatch+"connecting -> connected"), nil, time.Time{}},
	}
	for _, c := range cases {
		var s debugSignals
		scanServiceLog([]byte(c.service), t0, &s, nil, false)
		for _, l := range c.sessions {
			scanSessionLog([]byte(l), t0, at(8), life{runs: true}, &s, nil, "", false)
		}
		if !s.LastFailure.Equal(c.want) {
			t.Errorf("%s: last failure %s, want %s", c.name, s.LastFailure, c.want)
		}
	}
}

// A cause that only a person can fix, told in the service's log; and a change
// between two states that are not connected, which begins no cut.
func TestTheServicesLogGivesACauseAndNoCutWithoutAConnection(t *testing.T) {
	t.Parallel()
	var s debugSignals
	scanServiceLog([]byte(stamp(t0, "ERROR", "Error: Workspace not trusted. Please run `claude` first.")+
		stamp(t0, "DEBUG", patWatch+"backoff -> connecting")), t0, &s, nil, false)
	if s.Reason != reasonTrustRefused || !s.CutSince.IsZero() {
		t.Fatalf("%+v", s)
	}
}
