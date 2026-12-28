package claudetext

import (
	"path/filepath"
	"regexp"
	"strings"
)

// backendIDArg is a session's backend id as Claude Code passes it.
var backendIDArg = regexp.MustCompile(`^cse_[A-Za-z0-9_]+$`)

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
func validBackendID(id string) bool { return backendIDArg.MatchString(id) }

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
		if idx > 2 {
			break
		}
		if strings.Contains(a, npmPackage) || strings.Contains(a, npmAgentSDK) {
			return true
		}
	}
	return false
}
