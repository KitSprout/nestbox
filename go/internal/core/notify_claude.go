package core

// NotifyClaudeWanted asks, with a ClaudeWanted, for a Claude Code version of
// at least Minimum to be taken into use now, without waiting for idle. The
// module that owns the Claude Code versions listens to it. One with no Minimum
// takes the last one back.
const NotifyClaudeWanted = "claude_wanted"

// ClaudeWanted is the data of NotifyClaudeWanted.
type ClaudeWanted struct {
	Minimum string
	// Begin is called once, in the loop, right before the first service is
	// switched for it; nothing has stopped until then.
	Begin func()
	// Done is called once, in the loop: with "" when services are started with
	// such a version, or with why there is none for now: a version that failed,
	// a switched folder that is held for another cause than the version, or a
	// network that stays down. What was begun goes on by itself then.
	Done func(why string)
}
