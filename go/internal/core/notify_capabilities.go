package core

import (
	"nestbox/internal/claudecheck"
	"nestbox/internal/core/records"
)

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

// NotifyCapabilitySeen is sent, with a CapabilitySeen, by the module that sees
// Claude Code at work and with it that a version has a capability, or that it does
// not. Send it with SeeCapability.
const NotifyCapabilitySeen = "capability_seen"

// CapabilitySeen is the data of NotifyCapabilitySeen: the version that did it, the
// capability, the folder it was seen in ("" for none), and whether it was there.
// Not there is only what came whole and lacks what nestbox reads: an answer that
// did not come, was cut off or tells of an error says nothing of the version.
type CapabilitySeen struct {
	Version    string
	Capability string
	Folder     string
	There      bool
	// NoLonger says that it is not there although it was seen before, and that this counts.
	NoLonger bool
}

// SeeCapability tells what was seen of a capability of a version. It costs a look
// in the memory where that is known already, so it may be called at each use.
func SeeCapability(c Core, s CapabilitySeen) {
	if s.Version == "" {
		return
	}
	want := claudecheck.No
	if s.There {
		want = claudecheck.Yes
	}
	f, known := records.Capability(c, s.Version, s.Capability)
	if d, _ := claudecheck.Of(s.Capability); known && f.Result == want && !d.ByFolders {
		return
	}
	c.Notify(NotifyCapabilitySeen, s)
}
