package claudetext_test

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	. "nestbox/internal/claudetext"
	"nestbox/internal/decl"
	"nestbox/internal/fakeclaude"
)

// The patterns that have no sample among those of the stand-in Claude Code,
// each with why: they are no text that Claude Code writes and nestbox reads.
var unsampled = map[string]string{
	"session_log_name":        "a place: the name of a file",
	"computer_pointer":        "places: the names of files",
	"project_folder_name":     "a place: the name of a folder",
	"service_help":            "its samples are the two help files of the stand-in",
	"command_names":           "its sample is the help file of the stand-in",
	"remote_control_off_vars": "a copied list",
	"model_windows":           "a copied list",
	"settings_rules":          "a copied list",
	"exit_cannot_register":    "an exit code",
	"session_process":         "the shape of a process",
	"claude_process":          "the shape of a process",
}

// read is one sample: the values its placeholders are filled with and what the
// pattern's reader makes of the filled text.
type read struct {
	with []string // placeholder, value, ...
	want any
}

// logLine is what the readers of a debug log make of a sample of one.
type logLine struct {
	Level                        string
	Connection, Processes, InLog any
	Hook                         HookEnded
}

func ofLog(text string) logLine {
	l, ok := ParseDebugLine("2026-12-28T10:00:00.000Z " + text)
	if !ok {
		return logLine{}
	}
	hook, _ := l.HookEnd("nestbox")
	return logLine{Level: l.Level, Connection: l.OfConnection(), Processes: l.OfProcesses(), InLog: l.InSession(), Hook: hook}
}

type recordLine struct {
	Count  any
	Title  Title
	Prompt Prompt
	Reply  Reply
}

type usageLine struct {
	Plan, Source, Reason string
	Kinds                []string
}

type window struct{ Earlier, Later string }

func jsonOf(text string) map[string]any {
	var m map[string]any
	if json.Unmarshal([]byte(text), &m) != nil {
		return nil
	}
	return m
}

// readers give, by a pattern's name, what its reader makes of a text.
var readers = map[string]func(string) any{
	"debug_line": func(s string) any {
		l, _ := ParseDebugLine("2026-12-28T10:00:00.000Z " + s)
		return DebugLine{Level: l.Level, Msg: l.Msg}
	},
	"status_connected":    statusOf,
	"status_reconnecting": statusOf,
	"status_reconnected":  statusOf,
	"status_gave_up":      statusOf,
	"folder_served_elsewhere": func(s string) any {
		return ServedLine([]byte(s + "\n"))
	},
	"needs_person": func(s string) any { return DetectReason([]byte(s + "\n")) },
	"login_window": func(s string) any {
		e, l := ParseLoginWindow(s, time.UTC)
		if e == nil || l == nil {
			return window{}
		}
		return window{e.Format(time.RFC3339), l.Format(time.RFC3339)}
	},
	"login_text":     func(s string) any { return IsLoginText([]byte(s)) },
	"option_refused": func(s string) any { return OptionRefused([]byte(s)) },
	"login_address":  func(s string) any { return LoginURL([]byte(s + "\n")) },
	"own_prompt":     func(s string) any { return [2]bool{OwnPrompt(s), PromptOfSession(s)} },
	"hook_failed":    func(s string) any { l, _ := ParseDebugLine("2026-12-28T10:00:00.000Z " + s); return l.OfHook() },
	"hook_feedback": func(s string) any {
		said, _ := Woken(s)
		return [2]any{said, OwnPrompt(s)}
	},
	"failed_turn": func(s string) any {
		class, _ := jsonOf(s)["error"].(string)
		return [2]bool{LoginFailed(class), LimitMet(class)}
	},
	"open_session_record":        func(s string) any { o, _ := ParseOpenSession([]byte(s)); return o },
	"opened_job":                 func(s string) any { return OpenedJob(s, "") },
	"session_archived_elsewhere": func(s string) any { return ArchivedElsewhere(s) },
	"prompt_line": func(s string) any {
		b, err := PromptLine("hello")
		return err == nil && reflect.DeepEqual(jsonOf(s), jsonOf(string(b)))
	},
	"transcript_record": func(s string) any {
		var r recordLine
		r.Count = ParseCountLine([]byte(s))
		r.Title, _ = ParseTitle([]byte(s))
		r.Prompt, _ = ParsePrompt([]byte(s))
		r.Reply, _ = ParseReply([]byte(s))
		return r
	},
	"transcript_copy": func(s string) any {
		if id, ok := CopySession(s); ok {
			return id
		}
		r, _ := ParseCopyRecord([]byte(s))
		return r
	},
	"first_session": func(s string) any {
		b, err := NameFirst([]byte(s), "cse_b")
		return [2]bool{err == nil, strings.HasPrefix(string(b), `{"sessionId":"session_b","environmentId":"env_1",`)}
	},
	"consent_key": func(s string) any { return jsonOf(s)[ConsentKey] },
	"folder_trust_key": func(s string) any {
		projects, _ := jsonOf(s)["projects"].(map[string]any)
		entry, _ := projects["/srv/web"].(map[string]any)
		return entry[TrustField]
	},
	"model_prices": func(s string) any {
		p, err := ParsePrices([]byte(s))
		if err != nil || p["model-a"].Input == nil {
			return nil
		}
		return *p["model-a"].Input
	},
	"version_answer":   func(s string) any { return VersionWord(s) },
	"keep_environment": func(s string) any { return strings.Contains(s, KeepEnvironment) },
	"login_status":     loginOf,
	"login_method":     loginOf,
	"usage_answer": func(s string) any {
		a, _ := ParseUsage([]byte(s + "\n"))
		u := usageLine{Plan: a.Plan, Source: a.Source, Reason: a.Reason}
		for _, q := range a.Quotas {
			u.Kinds = append(u.Kinds, q.Kind)
		}
		return u
	},
	"daemon_help": func(s string) any {
		later := strings.ReplaceAll(strings.Replace(s, "  uninstall ", "  install           Install the background service\n  uninstall ", 1), "disabled", "there")
		return [3]bool{ParseHelp(s).ServiceInstall, ParseHelp(later).ServiceInstall, ParseHelp(strings.Replace(later, "claude daemon", "claude", 1)).ServiceInstall}
	},
	"plugin_help": func(s string) any {
		without := func(line string) bool { return ParseHelp(strings.Replace(s, line, "  other", 1)).Plugins }
		return [4]bool{ParseHelp(s).Plugins, without("  disable"), without("  uninstall|remove"), ParseHelp(strings.Replace(s, "claude plugin", "claude", 1)).Plugins}
	},
	"trust_answer": func(s string) any { t, _ := ParseTrust([]byte(s)); return t },
}

func statusOf(s string) any { return StatusLines([]byte(s + "\n")) }

func loginOf(s string) any {
	l, err := ParseLogin([]byte(s))
	if err != nil {
		return err.Error()
	}
	ends := ""
	if l.Ends != nil {
		ends = l.Ends.Format(time.RFC3339)
	}
	return [6]any{l.LoggedIn, l.Method, ends, l.Email, l.OrgID, l.OrgName}
}

func init() {
	// The other debug-log patterns are read by the readers of a log line.
	for _, name := range []string{"bridge_registered", "bridge_heartbeat_failed", "bridge_heartbeat_answered", "bridge_watch", "poll_login_refused",
		"session_heartbeat_sent", "session_heartbeat_failed", "stream_connected", "stream_failed", "archive_end",
		"archive_end_stale", "epoch_mismatch", "session_not_found", "transcript_copy_named", "service_at_capacity", "session_cannot_start",
		"session_process_ended", "hook_ended"} {
		readers[name] = func(s string) any { return ofLog(s) }
	}
}

// Each pattern has a sample that its reader reads to the value written here,
// or is named above with why it has none.
func TestEveryPatternReadsItsSamples(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	debug := func(msg, level string) read { return read{want: DebugLine{Level: level, Msg: msg}} }
	log := func(level string, l logLine, with ...string) read {
		l.Level = level
		return read{with: with, want: l}
	}
	status := func(kind, text string, with ...string) read {
		return read{with: with, want: []StatusLine{{Kind: kind, Text: text}}}
	}
	reason := func(r string, with ...string) read { return read{with: with, want: r} }
	hook := func(name, event, ending string, failed bool) HookEnded {
		return HookEnded{Hook: name, Event: event, Ending: ending, Failed: failed}
	}
	table := map[string]read{
		"debug_line/service": debug("[bridge:shutdown] SIGINT received, shutting down", "DEBUG"),
		"debug_line/session": debug("CCRClient: Heartbeat sent", "DEBUG"),
		"debug_line/stream":  debug("SSETransport: Connected", "DEBUG"),
		"debug_line/print":   debug("[print.ts] end_session received, reason=archived", "DEBUG"),

		"bridge_registered": log("DEBUG", logLine{Connection: Registered{Env: "env_1"}}, "env", "env_1"),
		"bridge_heartbeat_failed": log("DEBUG", logLine{Connection: HeartbeatFailed{}},
			"id", "cse_a", "work", "cse_a", "why", "refused"),
		"bridge_heartbeat_answered": log("DEBUG", logLine{Connection: HeartbeatAnswered{}}, "id", "cse_a"),
		"bridge_watch": log("DEBUG", logLine{Connection: Watch{From: "connecting", To: "connected"}},
			"from", "connecting", "to", "connected"),
		"bridge_watch/lost":              log("DEBUG", logLine{Connection: Watch{From: "connected", To: "backoff after silent"}}),
		"poll_login_refused":             log("ERROR", logLine{Connection: LoginRefused{}}),
		"session_heartbeat_sent":         log("DEBUG", logLine{InLog: HeartbeatSent{}}),
		"session_heartbeat_failed":       log("WARN", logLine{InLog: HeartbeatFailed{}}),
		"stream_connected":               log("DEBUG", logLine{InLog: StreamConnected{}}),
		"stream_failed/no_response":      log("ERROR", logLine{InLog: StreamFailed{}}),
		"stream_failed/connection_error": log("ERROR", logLine{InLog: StreamFailed{}}, "why", "no_response_body"),
		"archive_end":                    log("DEBUG", logLine{InLog: ArchiveEnd{}}),
		"archive_end_stale":              log("DEBUG", logLine{InLog: ArchiveEnd{Stale: true}}),
		"epoch_mismatch/archived":        log("ERROR", logLine{InLog: Refused{Archived: true}}),
		"epoch_mismatch/superseded":      log("ERROR", logLine{InLog: Refused{}}),
		"session_not_found":              log("ERROR", logLine{InLog: NoSession{}}),
		"transcript_copy_named": log("DEBUG", logLine{Processes: CopyNamed{Path: "/srv/web/copy.jsonl"}},
			"path", "/srv/web/copy.jsonl"),
		"service_at_capacity":              log("DEBUG", logLine{Processes: AtCapacity{}}, "live", "2", "max", "2", "work", "cse_a"),
		"session_cannot_start/spawn_error": log("DEBUG", logLine{Processes: CannotStart{}}, "exe", "/srv/claude"),
		"session_cannot_start/no_folder":   log("ERROR", logLine{Processes: CannotStart{}}, "folder", "/srv/web"),
		"session_cannot_start/exited":      log("ERROR", logLine{Processes: CannotStart{Exited: true}}),
		"session_process_ended": log("DEBUG", logLine{Processes: ProcessEnded{Session: "cse_a", Ran: 87 * time.Second}},
			"id", "cse_a", "status", "failed", "duration", "1m 27s"),
		"hook_ended/first": log("DEBUG", logLine{Hook: hook("SessionStart:startup", "SessionStart",
			"finished with status 1 (11ms)", true)}, "hook", "SessionStart:startup", "code", "1", "ms", "11"),
		"hook_ended/first_single": log("DEBUG", logLine{Hook: hook("Stop", "Stop", "finished with status 0 (6ms)", false)},
			"hook", "Stop", "code", "0", "ms", "6"),
		"hook_ended/timed_out": log("DEBUG", logLine{Hook: hook("Stop", "Stop", "timed out after 5000ms (5035ms)", true)},
			"hook", "Stop", "ms", "5035"),
		"hook_ended/not_started": log("DEBUG", logLine{Hook: hook("Stop", "Stop", "failed to start", true)}, "hook", "Stop"),
		"hook_ended/second": log("DEBUG", logLine{Hook: hook("SessionEnd:other", "SessionEnd", "completed with status 0", false)},
			"hook", "SessionEnd:other", "code", "0"),

		"hook_failed/wake":    {with: []string{"hook", "SessionStart:resume", "event", "SessionStart", "text", "a line"}, want: true},
		"hook_failed/stopped": {with: []string{"hook", "UserPromptSubmit", "event", "UserPromptSubmit", "code", "137"}, want: true},

		"status_connected/connected": status(KindConnected, "Connected · mybox/web", "name", "mybox/web"),
		"status_connected/ready":     status(KindConnected, "Ready · web", "name", "web"),
		"status_reconnecting": status(KindReconnecting, "Reconnecting · retrying in 2.3s · disconnected 0s",
			"retry", "2.3s", "gone", "0s"),
		"status_reconnected": status(KindConnected, "[10:00:00] Reconnected after 1s", "time", "10:00:00", "after", "1s"),
		"status_gave_up/unreachable": status(KindGaveUp, "[10:00:00] Error: Server unreachable for 11 minutes, giving up.",
			"time", "10:00:00", "minutes", "11"),
		"status_gave_up/persistent": status(KindGaveUp, "[10:00:00] Error: Persistent errors for 10 minutes, giving up.",
			"time", "10:00:00", "minutes", "10", "live", "1"),
		"folder_served_elsewhere/terminal": {want: "Error: This folder is already served by a terminal " +
			"`claude remote-control` on this device. Stop it first."},
		"folder_served_elsewhere/another": {want: "Error: This folder is already served by another Claude Code on this " +
			"device. Stop it first."},

		"needs_person/untrusted":          reason(NeedTrust, "folder", "/srv/web"),
		"needs_person/consent_unanswered": reason(NeedConsent),
		"needs_person/consent_asked":      reason(NeedConsent),
		"needs_person/question":           reason(NeedQuestion),
		"needs_person/policy_disabled":    reason(NeedDisabled),
		"needs_person/policy_off":         reason(NeedDisabled),
		"needs_person/no_organization":    reason(NeedDisabled),
		"needs_person/not_enabled":        reason(NeedDisabled),
		"needs_person/not_yet":            reason(NeedDisabled),
		"needs_person/feature_flags":      reason(NeedEnv),
		"needs_person/other_host":         reason(NeedEnv),
		"needs_person/no_subscription":    reason(NeedEnv),
		"needs_person/logged_out":         reason(NeedLogin),
		"needs_person/narrow_login":       reason(NeedLogin),
		"needs_person/eligibility":        reason(NeedLoginPolicy),
		"needs_person/trusted_device":     reason(NeedLoginPolicy),
		"needs_person/device_session":     reason(NeedLoginPolicy),
		"needs_person/account_changed":    reason(NeedAccount),

		"needs_person/account_changed_session": reason(NeedAccount),

		"login_window": {with: []string{"earlier", "2027-01-28", "later", "2027-01-30", "exact", "2027-01-30T10:00:00.000Z"},
			want: window{"2027-01-28T00:00:00Z", "2027-01-30T10:00:00Z"}},
		"login_text":     {with: []string{"method", "Claude Max account"}, want: true},
		"daemon_help":    {want: [3]bool{false, true, false}},        // as it is, with the install, and as another command's help
		"plugin_help":    {want: [4]bool{true, false, false, false}}, // as it is, without a command, and as another command's help
		"option_refused": {with: []string{"option", "--json"}, want: true},
		"login_address": {with: []string{"client", "c1", "state", "s1"},
			want: "https://claude.com/cai/oauth/authorize?code=true&client_id=c1&state=s1"},
		"own_prompt/session":       {with: []string{"from", "cse_a", "text", "hi"}, want: [2]bool{true, true}},
		"own_prompt/lead":          {with: []string{"from", "cse_a", "text", "hi"}, want: [2]bool{true, true}},
		"own_prompt/agent":         {with: []string{"text", "done"}, want: [2]bool{true, false}},
		"own_prompt/background":    {with: []string{"text", "done"}, want: [2]bool{true, false}},
		"own_prompt/idle":          {with: []string{"text", "web"}, want: [2]bool{true, false}},
		"own_prompt/limit":         {want: [2]bool{true, false}},
		"hook_feedback":            {with: []string{"command", "SessionStart:startup", "text", "hi\nthere\n"}, want: [2]any{"hi\nthere", true}},
		"failed_turn/login":        {want: [2]bool{true, false}},
		"failed_turn/organization": {want: [2]bool{true, false}},
		"failed_turn/limit":        {want: [2]bool{false, true}},
		"failed_turn/account":      {want: [2]bool{true, false}},

		"open_session_record": {with: []string{"pid", "12", "started", "140", "session", "local-a", "status", "idle", "socket", "/run/12.sock"},
			want: OpenSession{ID: "local-a", Status: SessionIdle, Socket: "/run/12.sock", Started: "140"}},
		"open_session_record/background": {with: []string{"pid", "12", "started", "140", "session", "local-a", "job", "local", "name", "web/1", "status", "busy",
			"socket", "/run/12.sock", "bridge", "session_a"}, want: OpenSession{ID: "local-a", Status: "busy", Socket: "/run/12.sock", Job: "local", Bridge: "session_a", Started: "140"}},
		"opened_job":                 {with: []string{"job", "0a1b2c3d"}, want: "0a1b2c3d"},
		"session_archived_elsewhere": {want: true},
		"prompt_line":                {want: true},
		"transcript_record/session_owner": {with: []string{"account", "a1", "organization", "o1", "session", "local-a"},
			want: recordLine{Count: SessionOwner{Session: "local-a", Organization: "o1"}}},
		"transcript_record/custom_title": {with: []string{"title", "web/1", "session", "local-a"},
			want: recordLine{Title: Title{Text: "web/1", Given: true}}},
		"transcript_record/ai_title": {with: []string{"title", "Fix it", "session", "local-a"},
			want: recordLine{Title: Title{Text: "Fix it"}}},
		"transcript_record/agent_name": {with: []string{"title", "web/1", "session", "local-a"}, want: recordLine{}},
		"transcript_record/hook_system_message": {with: []string{"event", "Stop", "text", "Stop says: hi", "uuid", "n1",
			"time", "2026-12-28T10:00:00Z", "session", "local-a", "version", "2.1.358"}, want: recordLine{}},
		"transcript_record/user": {with: []string{"text", "hi", "uuid", "u1", "time", "2026-12-28T10:00:00Z",
			"session", "local-a", "version", "2.1.358"}, want: recordLine{Prompt: Prompt{Text: "hi"}}},
		"transcript_record/user_meta": {with: []string{"text", "hi", "uuid", "u1", "time", "2026-12-28T10:00:00Z",
			"session", "local-a", "version", "2.1.358"}, want: recordLine{Prompt: Prompt{Text: "hi", BySystem: true}}},
		"transcript_record/user_system": {with: []string{"text", "hi", "uuid", "u1", "time", "2026-12-28T10:00:00Z",
			"session", "local-a", "version", "2.1.358"}, want: recordLine{Prompt: Prompt{Text: "hi", BySystem: true}}},
		"transcript_record/user_outside": {with: []string{"text", "hi", "uuid", "u1", "time", "2026-12-28T10:00:00Z",
			"session", "local-a", "version", "2.1.355"}, want: recordLine{Prompt: Prompt{Text: "hi", BySystem: true}}},
		"transcript_record/user_wake": {with: []string{"text", "hi", "uuid", "u1", "time", "2026-12-28T10:00:00Z",
			"session", "local-a", "version", "2.1.352"}, want: recordLine{Prompt: Prompt{Text: "hi"}}},
		"transcript_record/answer_own": {with: []string{"id", "msg_1", "text", "done", "uuid", "u2",
			"time", "2026-12-28T10:00:00Z", "session", "local-a", "version", "2.1.358"}, want: recordLine{Count: OwnAnswer{At: at}}},
		"transcript_record/answer_sidechain": {with: []string{"model", "model-a", "id", "msg_1", "text", "done", "uuid", "u2",
			"time", "2026-12-28T10:00:00Z", "session", "local-a", "version", "2.1.358"},
			want: recordLine{Count: Call{At: at, ID: "msg_1", Session: "local-a", Model: "model-a", Input: 2, Output: 4, CacheRead: 20532,
				CacheWrite: 17997, CacheWrite1h: 17997}}},
		"transcript_record/answer": {with: []string{"model", "model-a", "id", "msg_1", "text", "done", "uuid", "u2",
			"time", "2026-12-28T10:00:00Z", "session", "local-a", "version", "2.1.358"},
			want: recordLine{
				Count: Call{At: at, ID: "msg_1", Session: "local-a", Model: "model-a", Input: 2, Output: 4, CacheRead: 20532,
					CacheWrite: 17997, CacheWrite1h: 17997},
				Reply: Reply{Model: "model-a", At: at, Used: 38531, CacheTTL: time.Hour}}},

		"transcript_copy/name": {with: []string{"id", "cse_a"}, want: "cse_a"},
		"transcript_copy/hook_response": {with: []string{"hook", "SessionStart:resume", "code", "0", "session", "cse_a",
			"time", "2026-12-28T10:00:00Z"}, want: CopyRecord{Kind: CopyNewProcess, Resumed: true}},
		"transcript_copy/hook_started": {with: []string{"hook", "SessionStart:startup", "session", "cse_a",
			"time", "2026-12-28T10:00:00Z"}, want: CopyRecord{Kind: CopyNewProcess}},
		"transcript_copy/user": {with: []string{"text", "hi", "session", "cse_a", "time", "2026-12-28T10:00:00Z"},
			want: CopyRecord{Kind: CopyTurnStart}},
		"transcript_copy/init":            {with: []string{"session", "cse_a"}, want: CopyRecord{Kind: CopyInit}},
		"transcript_copy/thinking_tokens": {with: []string{"session", "cse_a"}, want: CopyRecord{Kind: CopyWork}},
		"transcript_copy/assistant":       {with: []string{"session", "cse_a"}, want: CopyRecord{Kind: CopyWork}},
		"transcript_copy/result": {with: []string{"session", "cse_a", "time", "2026-12-28T10:00:00Z"},
			want: CopyRecord{Kind: CopyTurnEnd}},
		"transcript_copy/result_interrupted": {with: []string{"session", "cse_a", "time", "2026-12-28T10:00:00Z"},
			want: CopyRecord{Kind: CopyTurnEnd}},
		"transcript_copy/end_session": {with: []string{"request", "req_1", "uuid", "u3"},
			want: CopyRecord{Kind: CopyEndSession, Archived: true}},

		"first_session/none":  {with: []string{"environment", "env_1"}, want: [2]bool{true, true}},
		"first_session/named": {with: []string{"session", "session_a", "environment", "env_1"}, want: [2]bool{true, true}},
		"consent_key":         {want: true},
		"folder_trust_key":    {with: []string{"folder", "/srv/web"}, want: true},
		"model_prices":        {with: []string{"model", "model-a"}, want: 3.0},
		"version_answer":      {with: []string{"version", "2.1.358"}, want: "2.1.358"},
		"keep_environment":    {want: true},
		"login_status": {want: [6]any{true, "claude.ai", "2027-01-30T10:00:00Z", "dana@example.com",
			"00000000-0000-0000-0000-000000000001", "Example"}},
		"login_status/logged_out": {want: [6]any{false, "none", "", "", "", ""}},
		"login_method":            {want: [6]any{true, "claude.ai", "", "", "", ""}},
		"usage_answer/start":      {with: []string{"id", "start"}, want: usageLine{Plan: "Claude Max", Reason: UsageUnreadable}},
		"usage_answer/version": {with: []string{"id", "version", "version", "2.1.352"},
			want: usageLine{Source: "2.1.352", Reason: UsageUnreadable}},
		"usage_answer/usage":      {with: []string{"id", "usage"}, want: usageLine{Kinds: []string{"weekly_all"}}},
		"usage_answer/unknown":    {with: []string{"id", "usage", "subtype", "get_usage"}, want: usageLine{Reason: UsageUnreadable}},
		"trust_answer":            {with: []string{"dir", "/srv/web"}, want: Trust{Root: "/srv/web"}},
		"trust_answer/repository": {with: []string{"dir", "/srv/web/docs", "root", "/srv/web"}, want: Trust{Root: "/srv/web"}},
	}

	samples := map[string][]fakeclaude.Sample{}
	seen := map[string]bool{}
	for _, s := range fakeclaude.Samples() {
		samples[s.Name] = append(samples[s.Name], s)
		if !slices.ContainsFunc(Patterns, func(p decl.Pattern) bool { return p.Name == s.Name }) {
			continue // a line that nestbox does not read
		}
		key := s.Name
		if s.Variant != "" {
			key += "/" + s.Variant
		}
		seen[key] = true
		r, ok := table[key]
		if !ok {
			t.Errorf("%s: the table says nothing of this sample", key)
			continue
		}
		text := s.Text
		for i := 0; i+1 < len(r.with); i += 2 {
			text = strings.ReplaceAll(text, "{{"+r.with[i]+"}}", r.with[i+1])
		}
		if strings.Contains(text, "{{") {
			t.Errorf("%s: a placeholder is left in %q", key, text)
			continue
		}
		reader := readers[s.Name]
		if reader == nil {
			t.Errorf("%s: no reader", key)
			continue
		}
		if got := reader(text); !reflect.DeepEqual(got, r.want) {
			t.Errorf("%s: read as %#v, want %#v", key, got, r.want)
		}
	}
	for key := range table {
		if !seen[key] {
			t.Errorf("%s: the table has it, the samples do not", key)
		}
	}
	for _, p := range Patterns {
		why, listed := unsampled[p.Name]
		if listed {
			if len(samples[p.Name]) > 0 {
				t.Errorf("%s has a sample and is listed as without one (%s)", p.Name, why)
			}
			continue
		}
		if len(samples[p.Name]) == 0 {
			t.Errorf("%s has no sample", p.Name)
			continue
		}
		for _, text := range slices.Concat(p.Texts, p.Words) {
			if text == "get_usage" || text == "get_binary_version" {
				continue // what nestbox asks for
			}
			if !slices.ContainsFunc(samples[p.Name], func(s fakeclaude.Sample) bool { return strings.Contains(s.Text, text) }) {
				t.Errorf("%s: no sample holds %q", p.Name, text)
			}
		}
	}
}
