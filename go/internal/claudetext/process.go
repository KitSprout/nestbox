package claudetext

import (
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/pattern"
)

// backendIDArg is a session's backend id as Claude Code passes it.
var backendIDArg = pattern.Late(`^cse_[A-Za-z0-9_]+$`)

// BackendID returns the backend session id (cse_…) that follows
// --session-id, as a separate argument, in a Claude Code session
// process's command line, or "" when there is none of that shape.
func BackendID(args []string) string {
	for i, a := range args {
		if a == "--session-id" && i+1 < len(args) && validBackendID(args[i+1]) {
			return args[i+1]
		}
	}
	return ""
}

// validBackendID tells whether id has the shape of a backend session id.
func validBackendID(id string) bool { return backendIDArg().MatchString(id) }

// The folders and packages that tell a Claude Code process.
const (
	versionsOfClaude = "/claude/versions/"
	versionsOfOurs   = "/versions/claude/"
	remoteOfClaude   = "/.claude/remote/"
	npmPackage       = "@anthropic-ai/claude-code"
	npmAgentSDK      = "@anthropic-ai/claude-agent-sdk"
)

// IsClaude reports whether a process with that executable and those arguments is
// Claude Code: its executable is named claude, lies under a Claude Code versions
// folder or Claude's remote service folder, or it is node running the npm
// package or the CLI the Agent SDK bundles.
func IsClaude(exe string, args []string) bool {
	names := []string{exe}
	if len(args) > 0 {
		names = append(names, args[0])
	}
	for _, n := range names {
		if n == "" {
			continue
		}
		if b := filepath.Base(n); b == "claude" || b == "claude.exe" {
			return true
		}
		if strings.Contains(n, versionsOfClaude) || strings.Contains(n, versionsOfOurs) ||
			strings.Contains(n, remoteOfClaude) {
			return true
		}
	}
	for idx, a := range args {
		if idx <= scriptWithin && isPackage(a) {
			return true
		}
	}
	return false
}

// scriptWithin is the last argument at which node's script can stand.
const scriptWithin = 2

func isPackage(arg string) bool {
	return strings.Contains(arg, npmPackage) || strings.Contains(arg, npmAgentSDK)
}

// serverCommands start a Remote Control server: the command and its other names,
// each of which prints the same help.
var serverCommands = []string{"remote-control", "bridge", "rc", "remote", "sync"}

// daemonCommand runs Claude Code's own service.
const daemonCommand = "daemon"

// IsServer reports whether a process with that executable and those arguments is a
// Remote Control server. One whose command stands behind an option that is not known
// is told by the word remote-control alone.
func IsServer(exe string, args []string) bool {
	if !IsClaude(exe, args) {
		return false
	}
	args = ofProgram(args)
	i, ok := firstWord(args)
	switch {
	case !ok:
		return slices.Contains(args[i:], serverCommands[0])
	case i > 0 && slices.Contains(firstWordOnly, args[i]):
		return false
	}
	return slices.Contains(serverCommands, args[i])
}

// IsDaemon reports whether a process with that executable and those arguments is
// Claude Code's own service, which starts what runs in the background.
func IsDaemon(exe string, args []string) bool {
	rest := ofProgram(args)
	return IsClaude(exe, args) && len(rest) > 0 && rest[0] == daemonCommand
}

// ofProgram is what Claude Code itself is given of a process's arguments: those
// after its executable, or after the script that node runs.
func ofProgram(args []string) []string {
	for i, a := range args {
		if i > 0 && i <= scriptWithin && isPackage(a) {
			return args[i+1:]
		}
	}
	if len(args) == 0 {
		return nil
	}
	return args[1:]
}
