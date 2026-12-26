package core

// NotifyClaudeWanted asks, with a ClaudeWanted, for a Claude Code version of
// at least Minimum to be taken into use now, without waiting for idle. The
// module that owns the Claude Code versions listens to it.
const NotifyClaudeWanted = "claude_wanted"

// ClaudeWanted is the data of NotifyClaudeWanted.
type ClaudeWanted struct {
	Minimum string
	// Done is called once, in the loop: with "" when services are started with
	// such a version, or with why there is none.
	Done func(why string)
}
