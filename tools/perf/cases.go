package main

import (
	"encoding/json"
	"maps"
	"strings"
)

// host is one isolated host, as the integration layer's
// TestHostsForComparingVersions describes it.
type host struct {
	Home    string              `json:"home"`
	Env     []string            `json:"env"`
	Exe     string              `json:"exe"`
	Tool    []string            `json:"tool"`
	Session string              `json:"session"`
	Hooks   map[string][]string `json:"hooks"`
	Traces  string              `json:"traces"`
}

// benchCase is one thing a person or Claude Code waits for.
type benchCase struct {
	name string
	// inSession: Claude Code starts it, so the runner in the session does.
	inSession bool
	command   func(h host) command
	// wrong says what is wrong with a run that ended with 0, "" for nothing.
	wrong func(s sample) string
}

// cases are all of them, in the order of the table.
func cases() []benchCase {
	var out []benchCase
	for _, e := range []struct {
		event string
		extra map[string]any
	}{
		{"Stop", map[string]any{"stop_hook_active": false}},
		{"UserPromptSubmit", map[string]any{"prompt": "hello"}},
		{"PreToolUse", map[string]any{"tool_name": "Bash", "tool_input": map[string]any{"command": "ls"}}},
		{"SessionStart", map[string]any{"source": "startup"}},
		{"SubagentStop", nil},
	} {
		out = append(out, benchCase{name: "hook " + e.event, inSession: true, command: func(h host) command {
			in := map[string]any{"session_id": h.Session, "hook_event_name": e.event, "cwd": h.Home}
			maps.Copy(in, e.extra)
			b, _ := json.Marshal(in)
			return command{Args: h.Hooks[e.event], Stdin: string(b)}
		}})
	}
	for _, t := range []struct{ name, tool string }{ // the last release has them by the same names
		{"tool process, one list of events", "events_list"},
		{"tool process, one extension tool", "ext_notes_list"},
	} {
		out = append(out, benchCase{name: t.name, inSession: true, wrong: toolFailed, command: func(h host) command {
			return command{Args: h.Tool, Stdin: toolCall(t.tool)}
		}})
	}
	for _, line := range []string{"version", "status", "status --json", "status -v", "folders", "sessions", "events", "inbox",
		"changes", "settings keys", "update", "logs", "notes list"} {
		out = append(out, benchCase{name: "nestbox " + line, command: func(h host) command {
			return command{Args: append([]string{h.Exe}, strings.Fields(line)...), Env: h.Env}
		}})
	}
	return out
}

// toolCall is what Claude Code writes to a tool process for its start and
// one call of tool.
func toolCall(tool string) string {
	return strings.Join([]string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"perf","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":{}}}`,
	}, "\n") + "\n"
}

// toolFailed reads the tool process's answer to the call.
func toolFailed(s sample) string {
	for line := range strings.Lines(s.Out) {
		var m struct {
			ID     *int
			Error  json.RawMessage
			Result struct{ IsError bool }
		}
		if json.Unmarshal([]byte(line), &m) != nil || m.ID == nil || *m.ID != 1 {
			continue
		}
		if m.Error != nil || m.Result.IsError {
			return "the call failed: " + strings.TrimSpace(line)
		}
		return ""
	}
	return "the call has no answer"
}
