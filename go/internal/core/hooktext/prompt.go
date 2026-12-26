package hooktext

import (
	"strings"

	"nestbox/internal/core/question"
)

// sessionWrapper is the tag Claude Code begins another session's message with.
const sessionWrapper = "cross-session-message"

// wrappers are the tags Claude Code begins a prompt with that is not the
// user's: a background subagent's report, the end of background work and
// another session's message.
var wrappers = []string{"agent-message", "task-notification", sessionWrapper}

// notices are the beginnings of the prompts Claude Code sends without a tag:
// that another session has nothing to do any more, and that work goes on
// after a usage limit.
var notices = []string{"[Cross-session idle notice]", "Your claude.ai usage limit has reset. Continue "}

// Lead is the line Claude Code puts before another session's message where it
// shows the prompt whole.
const Lead = "Another Claude session sent a message:"

// FromUser tells whether a prompt, as the UserPromptSubmit hook is given it,
// is the user's. Claude Code runs that hook for its own prompts too, and only
// how the prompt begins tells them apart in time: the transcript, which marks
// them, is written after the hook. Three look like the user's: one scheduled
// inside the session, the first of a session that another session opened, and
// a line a local program writes to the session. nestbox's own lines, which
// start the turn that asks about waiting messages or brings them in by
// themselves, are told by their form.
func FromUser(prompt string) bool {
	if question.Own(prompt) {
		return false
	}
	for _, w := range wrappers {
		if begins(prompt, w) {
			return false
		}
	}
	for _, n := range notices {
		if strings.HasPrefix(strings.TrimSpace(prompt), n) {
			return false
		}
	}
	return true
}

// FromUserAfter is FromUser for a prompt that comes while nestbox's own
// question stands or right after its answer, when answered is set: Claude Code
// sends an empty one then when the service was restarted under the box. An empty
// prompt anywhere else counts as the user's.
func FromUserAfter(prompt string, answered bool) bool {
	return !(answered && strings.TrimSpace(prompt) == "") && FromUser(prompt)
}

// FromSession tells whether a prompt is another session's message.
func FromSession(prompt string) bool { return begins(prompt, sessionWrapper) }

// begins tells whether the prompt begins with the tag, the line Claude Code
// puts before it aside.
func begins(prompt, tag string) bool {
	p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(prompt), Lead))
	rest, ok := strings.CutPrefix(p, "<"+tag)
	return ok && (rest == "" || strings.ContainsAny(rest[:1], "> \t\r\n"))
}
