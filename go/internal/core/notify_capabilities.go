package core

import "nestbox/internal/claudecheck"

// NotifyClaudeVersions is sent, with a list of ClaudeVersion, by the module that
// owns the Claude Code versions: once at its start, and when one is gone. What
// is kept of a version that is not in the list goes.
const NotifyClaudeVersions = "claude_versions"

// ClaudeVersion is a Claude Code version whose executable is there. Usable:
// services may run it, so what is not known of it yet is found out.
type ClaudeVersion struct {
	Version string
	Usable  bool
}

// NotifyClaudeChecked is sent, with a ClaudeChecked, by the same module once a
// new version is verified.
const NotifyClaudeChecked = "claude_checked"

// ClaudeChecked is the data of NotifyClaudeChecked: what was found out of the
// version.
type ClaudeChecked struct {
	Version string
	Found   []claudecheck.Finding
}
