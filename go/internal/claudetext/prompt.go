package claudetext

import (
	"strings"

	"nestbox/internal/pattern"
)

// The tags Claude Code begins a prompt with that is not the user's: another
// session's message, a background subagent's report and the end of background
// work.
const (
	sessionWrapper = "cross-session-message"
	agentWrapper   = "agent-message"
	taskWrapper    = "task-notification"
)

var wrappers = []string{agentWrapper, taskWrapper, sessionWrapper}

// The beginnings of the prompts Claude Code sends without a tag:
// that another session has nothing to do any more, and that work goes on
// after a usage limit.
const (
	noticeIdle  = "[Cross-session idle notice]"
	noticeLimit = "Your claude.ai usage limit has reset. Continue "
)

var notices = []string{noticeIdle, noticeLimit}

// SessionLead is the line Claude Code puts before another session's message where
// it shows the prompt whole.
const SessionLead = "Another Claude session sent a message:"

// OwnPrompt tells whether a prompt, as the UserPromptSubmit hook is given it, is
// one Claude Code sent by itself, by how it begins.
func OwnPrompt(prompt string) bool {
	for _, w := range wrappers {
		if begins(prompt, w) {
			return true
		}
	}
	for _, n := range notices {
		if strings.HasPrefix(strings.TrimSpace(prompt), n) {
			return true
		}
	}
	return false
}

// PromptOfSession tells whether a prompt is another session's message.
func PromptOfSession(prompt string) bool { return begins(prompt, sessionWrapper) }

// What stands around the words of a hook that wakes its session: it names every such hook
// one of Stop, whichever event had started it.
const (
	wakeSummary = "Stop hook feedback"
	wakeLead    = "Stop hook blocking error from command "
)

var woken = pattern.Late(`(?s)^\s*<` + taskWrapper + `>\s*<summary>` + wakeSummary + `</summary>\s*</` + taskWrapper + `>\s*` +
	`<system-reminder>\s*` + wakeLead + `"[^"\n]*": (.*?)\s*</system-reminder>\s*$`)

// Woken is what a hook wrote that woke the session (asyncRewake), where the prompt is
// that and nothing else.
func Woken(prompt string) (said string, ok bool) {
	m := woken().FindStringSubmatch(prompt)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// begins tells whether the prompt begins with the tag, the line Claude Code
// puts before it aside.
func begins(prompt, tag string) bool {
	p := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(prompt), SessionLead))
	rest, ok := strings.CutPrefix(p, "<"+tag)
	return ok && (rest == "" || strings.ContainsAny(rest[:1], "> \t\r\n"))
}
