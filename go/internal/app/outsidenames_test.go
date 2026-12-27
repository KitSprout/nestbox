package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// outsideName is a name nestbox writes or matches that belongs to someone
// else: Claude Code, the MCP protocol, an operating system's service manager,
// HTTP. Its owner decides its spelling, so nestbox's own word choices
// (session for conversation, host for machine, service for server) never
// apply to it.
type outsideName struct {
	name     string // exactly as written in the file
	file     string // where nestbox writes or matches it, relative to internal/
	contract string // whose name it is
	source   string // what says so
}

// outsideNames pins the outside names whose spelling holds one of the words
// nestbox has renamed in its own vocabulary, each where nestbox writes or
// matches it. A rename that reaches one of them fails here.
var outsideNames = []outsideName{
	// The MCP protocol, as the tool process answers Claude Code.
	{"\"serverInfo\"", "mcp/mcp.go", "MCP initialize result", "MCP specification; the real Claude Code refused a result without it"},
	{"\"protocolVersion\"", "mcp/mcp.go", "MCP initialize result", "MCP specification"},
	{"\"capabilities\"", "mcp/mcp.go", "MCP initialize result", "MCP specification"},
	{"\"server/discover\"", "mcp/mcp_test.go", "MCP discovery probe Claude Code sends before initialize", "the 2.1.339 program file"},
	{"\"notifications/initialized\"", "mcp/mcp_test.go", "MCP notification", "MCP specification"},
	{"\"mcpServers\"", "plugin/files.go", "the plugin's .mcp.json", "Claude Code plugins reference"},
	// Claude Code's settings keys.
	{"\"mcpServers\"", "changes/view/query.go", "Claude Code settings", "Claude Code settings reference"},
	{"\"enabledMcpjsonServers\"", "changes/view/query.go", "Claude Code settings", "Claude Code settings reference"},
	{"\"disabledMcpjsonServers\"", "changes/view/query.go", "Claude Code settings", "Claude Code settings reference"},
	{"\"enableAllProjectMcpServers\"", "changes/view/query.go", "Claude Code settings", "Claude Code settings reference"},
	{"\"crossSessionInbound\"", "changes/view/query.go", "Claude Code settings", "cross-session messaging page"},
	{"\"isolatePeerMachines\"", "changes/view/query.go", "Claude Code settings", "the 2.1.339 program file"},
	// Claude Code's hook input and output.
	{"`json:\"session_id\"`", "hook/hook.go", "Claude Code hook input", "Claude Code hooks reference"},
	{"`json:\"hookSpecificOutput\"`", "hook/hook.go", "Claude Code hook output", "Claude Code hooks reference"},
	{"`json:\"hookEventName\"`", "hook/hook.go", "Claude Code hook output", "Claude Code hooks reference"},
	{"`json:\"additionalContext,omitempty\"`", "hook/hook.go", "Claude Code hook output", "Claude Code hooks reference"},
	{"`json:\"sessionTitle,omitempty\"`", "hook/hook.go", "Claude Code hook output", "Claude Code changelog 2.1.336"},
	{"\"SessionStart\"", "decl/decl.go", "Claude Code hook event", "Claude Code hooks reference"},
	{"\"SessionEnd\"", "decl/decl.go", "Claude Code hook event", "Claude Code hooks reference"},
	// Claude Code's command line.
	{"\"--remote-control-session-name-prefix\"", "launch/launch.go", "claude remote-control option", "the captured remote-control help"},
	{"\"--session-id\"", "claudecli/startopts.go", "claude remote-control option", "the captured remote-control help"},
	{"\"--no-create-session-in-dir\"", "claudecli/startopts.go", "claude remote-control option", "the captured remote-control help"},
	{"\"--no-create-session-in-dir\"", "claudecli/keepenv.go", "claude remote-control option", "the captured remote-control help"},
	{"\"--keep-environment\"", "claudecli/keepenv.go", "claude remote-control option", "the 2.1.352 program file and a live run"},
	{"\"--session-id\"", "proc/proc.go", "a Claude Code session process's command line", "the 2.1.328 process lists"},
	{"\"--no-session-persistence\"", "claudecli/usage.go", "claude option of print mode", "the 2.1.339 program file"},
	// Claude Code's output and debug log, matched by text.
	{"\"signed-in claude.ai account or organization changed on this machine\"", "claudetext/statusline.go", "claude remote-control output", "Claude Code changelog 2.1.340"},
	{"\"This folder is already served by \"", "claudetext/statusline.go", "claude remote-control output", "captured 2.1.352, and its program file"},
	{"\"Error: Server unreachable for\"", "claudetext/statusline.go", "claude remote-control output", "captured 2.1.323 to 2.1.328"},
	{"\"[bridge:init] Registered, server environmentId=\"", "claudetext/debugline.go", "Claude Code debug log", "captured debug logs"},
	{"\"[bridge:session] Transcript log: \"", "sessions/files/transcript.go", "Claude Code debug log", "captured debug logs"},
	{"reason=session_not_active", "sessions/files/transcript.go", "Claude Code debug log", "captured debug logs"},
	{"\"[print.ts] end_session received, reason=archived\"", "sessions/files/transcript.go", "Claude Code debug log", "captured debug logs"},
	{"\"Current session\"", "usage/text.go", "Claude Code /usage report", "captured /usage report 2.1.328"},
	// The stand-in's copies of the same texts.
	{"\"Error: The signed-in claude.ai account or organization changed on this machine.\"", "fakeclaude/service.go", "claude remote-control output", "Claude Code changelog 2.1.340"},
	{"Error: Server unreachable for %d minutes, giving up.", "fakeclaude/service.go", "claude remote-control output", "captured 2.1.323 to 2.1.328"},
	{"\"[DEBUG] [bridge:init] Registered, server environmentId=\"", "fakeclaude/service.go", "Claude Code debug log", "captured debug logs"},
	// Operating systems and protocols.
	{"\"[Service]\\n\"", "sysservice/systemd.go", "systemd unit section", "systemd.service(5)"},
	{"\".service\"", "sysservice/names.go", "systemd unit file suffix", "systemd.unit(5)"},
	{"\"LimitLoadToSessionType\"", "sysservice/launchd.go", "launchd property list key", "launchd.plist(5)"},
	{"\"/run/service/nestbox\"", "sysservice/service.go", "s6-overlay's supervision folder of a longrun", "s6-overlay documentation"},
	{"\"DBUS_SESSION_BUS_ADDRESS\"", "app/roles.go", "the D-Bus session bus variable", "D-Bus specification"},
	{"HTTP/1.1\\r\\nHost: ", "online/netprobe/probe.go", "HTTP request header", "RFC 9110"},
}

// nestboxWords are nestbox's renames of its own vocabulary: each pair is a
// word an outside name may hold and the word nestbox uses for its own things.
var nestboxWords = [][2]string{
	{"server", "service"}, {"Server", "Service"}, {"SERVER", "SERVICE"},
	{"machine", "host"}, {"Machine", "Host"}, {"MACHINE", "HOST"},
	{"conversation", "session"}, {"Conversation", "Session"},
}

// nestboxSpelling is the name with nestbox's own words put in, the form a
// rename of nestbox's vocabulary would leave.
func nestboxSpelling(name string) string {
	for _, w := range nestboxWords {
		name = strings.ReplaceAll(name, w[0], w[1])
	}
	return name
}

// Every outside name is still written where nestbox writes it, in its
// owner's spelling, and nestbox's own words have not replaced its words.
func TestOutsideNamesKeepTheirOwnersSpelling(t *testing.T) {
	for _, n := range outsideNames {
		b, err := os.ReadFile(filepath.Join("..", filepath.FromSlash(n.file)))
		if err != nil {
			t.Errorf("%s: %v (the table names where %s is written)", n.file, err, n.name)
			continue
		}
		text := string(b)
		renamed := nestboxSpelling(n.name)
		switch {
		case renamed != n.name && strings.Contains(text, renamed):
			t.Errorf("%s holds %s where %s is meant: the name belongs to %s (%s); it is not nestbox's to rename",
				n.file, renamed, n.name, n.contract, n.source)
		case !strings.Contains(text, n.name):
			t.Errorf("%s no longer holds %s, a name of %s (%s); if it moved, update this table, and if it was renamed, "+
				"restore it: it is not nestbox's to rename", n.file, n.name, n.contract, n.source)
		}
	}
}
