package ccsettings

import "strings"

// The key and the tool the sandbox and the bypass mark are read from.
const (
	sandboxKey  = "sandbox.enabled"
	commandTool = "Bash"
)

// SandboxState is whether a sandbox is in effect for a service and whether its
// commands can go beyond Claude Code's confirmations.
type SandboxState struct {
	InEffect bool
	// Source is the settings file that turns the sandbox on; "" when none.
	Source string
	// CanBypass is the bypass mark: no sandbox is in effect and no rule in
	// effect denies the command tool, so a command can reach what the file
	// protections only guard against accidents.
	CanBypass bool
	// Unknown: managed settings could not be read and nothing else turns the
	// sandbox on, so what holds is not known; CanBypass is then false.
	Unknown bool
}

// Sandbox reads the sandbox in effect from the settings in effect: the
// sandbox is Claude Code's own setting, resolved as the settings in effect
// resolve it, and the bypass mark is set when none is in effect and no deny
// rule covers the command tool. It reads nothing itself and changes nothing.
func Sandbox(e Effective) SandboxState {
	var s SandboxState
	if v, ok := e.Setting(sandboxKey); ok && string(v.Value) == "true" {
		s.InEffect, s.Source = true, v.File.Path
		return s
	}
	if e.ManagedUnknown() {
		s.Unknown = true
		return s
	}
	s.CanBypass = !commandToolDenied(e.Rules.Deny)
	return s
}

// commandToolDenied reports whether a deny rule takes the command tool away
// altogether: the tool named alone, or with a pattern that matches every
// command.
func commandToolDenied(deny []Rule) bool {
	for _, r := range deny {
		text := strings.TrimSpace(r.Text)
		if text == commandTool || text == commandTool+"(*)" || text == commandTool+"(**)" || text == commandTool+"(:*)" {
			return true
		}
	}
	return false
}
