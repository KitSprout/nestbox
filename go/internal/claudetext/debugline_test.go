package claudetext

import (
	"testing"
	"time"
)

func TestOnlyAStampedLineIsReadAsOneOfADebugLog(t *testing.T) {
	t.Parallel()
	l, ok := ParseDebugLine("2026-11-20T14:54:38.306Z [ERROR] [bridge:work] a message")
	want := DebugLine{At: time.Date(2026, 11, 20, 14, 54, 38, 306e6, time.UTC), Level: LevelError, Msg: "[bridge:work] a message"}
	if !ok || l != want {
		t.Fatalf("got %+v %v, want %+v", l, ok, want)
	}
	for _, s := range []string{
		"", "    at x (cli.js:1)", "2026-11-20 [DEBUG] a date alone", "2026-11-20T14:99:38.306Z [DEBUG] no such time",
		"2026-11-20T14:54:38.306Z a message without a level", "2026-11-20T14:54:38.306Z [] an empty level",
		"2026-11-20T14:54:38.306Z [debug] a level in small letters", "2026-11-20T14:54:38.306Z [DEBUG]no space",
	} {
		if l, ok := ParseDebugLine(s); ok {
			t.Errorf("%q read as %+v", s, l)
		}
	}
}

// One table for every reader: what each makes of a line. A line is read by
// more than one only where the table says so.
func TestEachReaderOfADebugLineTakesOnlyItsOwnLines(t *testing.T) {
	t.Parallel()
	cases := []struct {
		msg                            string
		connection, processes, session any
		hook                           *HookEnded
	}{
		// A service's log: its connection.
		{msg: "[bridge:init] Registered, server environmentId=env_abc, other", connection: Registered{Env: "env_abc"}},
		{msg: "[bridge:init] Registered, server environmentId=env_abc", connection: Registered{Env: "env_abc"}},
		{msg: "[bridge:heartbeat] Failed for sessionId=x", connection: HeartbeatFailed{}},
		{msg: "[bridge:api] POST .../work/cse_a/heartbeat -> 200 lease_extended=true state=active", connection: HeartbeatAnswered{}},
		{msg: "[bridge:api] POST .../work/cse_a/heartbeat"},
		{msg: "[bridge:api] POST .../work/cse_a/heartbeat -> 404"},
		{msg: "Poll: Authentication failed (401)", connection: LoginRefused{}},
		{msg: "[bridge:watch] connected -> backoff after network", connection: Watch{From: "connected", To: "backoff after network"}},
		{msg: "[bridge:watch] connecting -> connected", connection: Watch{From: "connecting", To: "connected"}},
		{msg: "[bridge:watch] poll (fallback): unreachable"},
		{msg: "Error: Workspace not trusted. Please run `claude` first.", connection: NeedsPerson{Reason: NeedTrust}},
		{msg: "Remote Control is disabled by your organization's policy", connection: NeedsPerson{Reason: NeedDisabled}},
		{msg: "a hook said: Workspace not trusted"},
		// A service's log: the processes of its sessions.
		{msg: "[bridge:session] Transcript log: /h/bridge-transcript-cse_a.jsonl ", processes: CopyNamed{Path: "/h/bridge-transcript-cse_a.jsonl"}},
		{msg: "[bridge:work] At capacity (1/1), cannot spawn new session", processes: AtCapacity{}},
		{msg: "Bridge session failed: Process exited with error", processes: CannotStart{Exited: true}},
		{msg: `"Error: Bridge session failed: Process exited with error\n    at x"`, processes: CannotStart{Exited: true}},
		{msg: "Bridge session failed: working folder not found", processes: CannotStart{}},
		{msg: "[bridge:session] spawn error: ENOENT", processes: CannotStart{}},
		{msg: "[bridge:session] sessionId=[REDACTED] workId=cse_a exited status=failed duration=2s",
			processes: ProcessEnded{Session: "cse_a", Ran: 2 * time.Second}},
		{msg: "[bridge:session] sessionId=[REDACTED] workId=cse_a exited status=interrupted duration=6h 28m 37s",
			processes: ProcessEnded{Session: "cse_a", Ran: 6*time.Hour + 28*time.Minute + 37*time.Second}},
		{msg: "[bridge:session] sessionId=[REDACTED] workId=cse_a exited status=failed", processes: ProcessEnded{Session: "cse_a"}},
		{msg: "[bridge:session] sessionId=[REDACTED] failed exit_code=1 pid=17506"},
		// A session's log.
		{msg: "CCRClient: Heartbeat sent", session: HeartbeatSent{}},
		{msg: "CCRClient: Heartbeat failed: ECONNRESET", session: HeartbeatFailed{}},
		{msg: "SSETransport: Connected", session: StreamConnected{}},
		{msg: "SSETransport: No response within 30s", session: StreamFailed{}},
		{msg: "SSETransport: Connection error: reset", session: StreamFailed{}},
		{msg: "[print.ts] end_session received, reason=archived", session: ArchiveEnd{}},
		{msg: "[print.ts] stale 'archived' end_session ignored", session: ArchiveEnd{Stale: true}},
		{msg: "[print.ts] end_session received, reason=other"},
		{msg: "CCRClient: Epoch mismatch (409, reason=session_not_active), shutting down", session: Refused{Archived: true}},
		{msg: "CCRClient: Epoch mismatch (409, reason=other), shutting down", session: Refused{}},
		{msg: "CCRClient: 3 consecutive 404s — session gone, exiting", session: NoSession{}},
		{msg: "CCRClient: 12 consecutive 404s — session gone, exiting", session: NoSession{}},
		{msg: "CCRClient: delivery batch returned 404"},
		{msg: "CCRClient: 3 consecutive auth failures with a valid-looking token — server-side auth unrecoverable, exiting"},
		{msg: "CCRClient: 3 consecutive auth failures (HTTP 401) — no refresh delivered, exiting"},
		{msg: "CCRClient:  consecutive 404s — session gone, exiting"},
		{msg: "Hook output: CCRClient: 3 consecutive 404s — session gone, exiting"},
		{msg: "3 consecutive 404s — session gone, exiting"},
		{msg: "Hook output: CCRClient: Heartbeat sent"},
		// A session's log: the hooks of a plugin.
		{msg: "Hooks: SessionStart:startup [command hook] (plugin nest@inline) finished with status 1 (27ms)",
			hook: &HookEnded{Hook: "SessionStart:startup", Event: "SessionStart", Ending: "finished with status 1 (27ms)", Failed: true}},
		{msg: "Hooks: Stop [command hook] (plugin nest@inline) finished with status 0 (17ms)",
			hook: &HookEnded{Hook: "Stop", Event: "Stop", Ending: "finished with status 0 (17ms)"}},
		{msg: "Hooks: Stop [command hook] (plugin nest@inline) timed out after 5000ms (5035ms)",
			hook: &HookEnded{Hook: "Stop", Event: "Stop", Ending: "timed out after 5000ms (5035ms)", Failed: true}},
		{msg: "Hooks: Stop [command hook] (plugin nest@inline) failed to start",
			hook: &HookEnded{Hook: "Stop", Event: "Stop", Ending: "failed to start", Failed: true}},
		{msg: "Hooks: Stop [command hook] (plugin nest@inline) moved to the background (14ms)",
			hook: &HookEnded{Hook: "Stop", Event: "Stop", Ending: "moved to the background (14ms)"}},
		{msg: "SessionEnd:other [command hook 1] completed with status 1",
			hook: &HookEnded{Hook: "SessionEnd:other", Event: "SessionEnd", Ending: "completed with status 1", Failed: true}},
		{msg: "ConfigChange:skills [command hook] completed with status 0",
			hook: &HookEnded{Hook: "ConfigChange:skills", Event: "ConfigChange", Ending: "completed with status 0"}},
		{msg: "SessionEnd:other [command hook 2] completed with status 1"},
		{msg: "Hooks: Stop [command hook] (plugin other@inline) finished with status 1 (1ms)"},
		{msg: `"Hooks: Stop [command hook] (plugin nest@inline) finished with status 1 (1ms)"`},
		{msg: "Stop [command hook 1] finished with status 1"},
		{msg: " [command hook 1] completed with status 1"},
		{msg: "a b [command hook 1] completed with status 1"},
		{msg: "[bridge:session] workId=a/b exited status=x duration=1s"},
		{msg: "[bridge:session] workId=a b exited status=x duration=1s"},
		{msg: "[bridge:session] workId= exited status=x duration=1s"},
		{msg: "[bridge:session] workId=cse_a exited status=x duration=-3s", processes: ProcessEnded{Session: "cse_a"}},
		{msg: "an ordinary message"},
	}
	for _, c := range cases {
		l := DebugLine{Msg: c.msg}
		if got := l.OfConnection(); got != c.connection {
			t.Errorf("%q of the connection: %#v, want %#v", c.msg, got, c.connection)
		}
		if got := l.OfProcesses(); got != c.processes {
			t.Errorf("%q of the processes: %#v, want %#v", c.msg, got, c.processes)
		}
		if got := l.InSession(); got != c.session {
			t.Errorf("%q in a session: %#v, want %#v", c.msg, got, c.session)
		}
		got, ok := l.HookEnd("nest")
		if want := c.hook; ok != (want != nil) || ok && got != *want {
			t.Errorf("%q of a hook: %+v %v, want %+v", c.msg, got, ok, want)
		}
	}
}

func TestTheTextOfAQuotedErrorIsItsFirstLineWithoutTheLead(t *testing.T) {
	t.Parallel()
	for msg, want := range map[string]string{
		"a message":                            "a message",
		"Error: not in quotes":                 "Error: not in quotes",
		`"Error: Error: no such file\n  at x"`: "no such file",
		`"one line"`:                           "one line",
		`"Error: \n  at x"`:                    "Error: ",
	} {
		if got := (DebugLine{Msg: msg}).Text(); got != want {
			t.Errorf("%q: %q, want %q", msg, got, want)
		}
	}
}

func TestASessionsFilesAreToldByTheirNames(t *testing.T) {
	t.Parallel()
	if n := SessionLogName("cse_a"); n != "debug-cse_a.log" || !IsSessionLog(n) {
		t.Errorf("the log of cse_a: %q", n)
	}
	for _, n := range []string{"debug.log", "debug-other.log", "debug-cse_a.log.1"} {
		if IsSessionLog(n) {
			t.Errorf("%s is taken for a session's log", n)
		}
	}
	if id, ok := CopySession(CopyName("cse_a")); !ok || id != "cse_a" {
		t.Errorf("the copy of cse_a: %q %v", id, ok)
	}
	for _, n := range []string{"cse_a.jsonl", "bridge-transcript-.jsonl", "bridge-transcript-cse_a.log"} {
		if id, ok := CopySession(n); ok {
			t.Errorf("%s is taken for the copy of %q", n, id)
		}
	}
}
