package hooktext

import (
	"strings"

	"nestbox/internal/claudetext"
	"nestbox/internal/core/question"
)

// FromUser tells whether a prompt, as the UserPromptSubmit hook is given it,
// is the user's. Claude Code runs that hook for its own prompts too, and only
// how the prompt begins tells them apart in time: the transcript, which marks
// them, is written after the hook. Three look like the user's: one scheduled
// inside the session, the first of a session that another session opened, and
// a line a local program writes to the session. nestbox's own lines, which
// start the turn that asks about waiting messages or brings them in by
// themselves, are told by their form.
func FromUser(prompt string) bool {
	return !question.Own(prompt) && !claudetext.OwnPrompt(prompt)
}

// FromUserAfter is FromUser for a prompt that comes while nestbox's own
// question stands or right after its answer, when answered is set: Claude Code
// sends an empty one then when the service was restarted under the box. An empty
// prompt anywhere else counts as the user's.
func FromUserAfter(prompt string, answered bool) bool {
	return !(answered && strings.TrimSpace(prompt) == "") && FromUser(prompt)
}

// FromSession tells whether a prompt is another session's message.
func FromSession(prompt string) bool { return claudetext.PromptOfSession(prompt) }
