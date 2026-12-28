package core

import "nestbox/internal/claudecheck"

// NotifyClaudeVersions is sent, with a list of ClaudeVersion, by the module that
// owns the Claude Code versions: at its start, once there is a new one, and when
// one is gone. What is kept of a version that is not in the list goes. One held
// for what it lacks is listed, not usable, also without its executable.
const NotifyClaudeVersions = "claude_versions"

// ClaudeVersion is a Claude Code version whose executable is there. Usable:
// services may run it, so what is not known of it yet is found out.
type ClaudeVersion struct {
	Version string
	Usable  bool
}

// NotifyClaudeRepaired is sent, with the version, by the same module once the
// executable of a version was repaired: what was found out of the damaged one
// does not count.
const NotifyClaudeRepaired = "claude_repaired"

// NotifyClaudeChecked is sent, with a ClaudeChecked, by the same module once a
// new version is verified, and without findings when a version verified before is
// set aside for what the settings have come to need.
const NotifyClaudeChecked = "claude_checked"

// ClaudeChecked is the data of NotifyClaudeChecked: what was found out of the
// version on the way, of what a service needs.
type ClaudeChecked struct {
	Version string
	Found   []claudecheck.Finding
}
