package hooktext

import (
	"testing"

	"nestbox/internal/core/question"
)

func TestAPromptIsTheUsersUnlessItBeginsWithAWrapperOfClaudeCodes(t *testing.T) {
	for _, c := range []struct {
		name, prompt string
		user         bool
	}{
		{"typed", "look at the build", true},
		{"none given", "", true},
		{"nestbox's own line", question.Line(2, "k3x"), false},
		{"nestbox's delivery line", question.DeliveryLine(2, "k3x"), false},
		{"the user on that line", "why does it say " + question.Line(2, "k3x"), true},
		{"a subagent's report", "<agent-message from=\"a1\">\n[Subagent hand-back] done\n</agent-message>", false},
		{"the end of background work", "<task-notification>\n<task-id>b1</task-id>\n</task-notification>", false},
		{"another session's message", "<cross-session-message from=\"uds:1\" from-name=\"x\">\nhello\n</cross-session-message>", false},
		{"one sent over Remote Control", "<cross-session-message from-session=\"s1\">\nThe following ...", false},
		{"with the line Claude Code puts before it", "Another Claude session sent a message:\n<cross-session-message from=\"x\">\nhello", false},
		{"with a blank line first", "\n  <task-notification>\n", false},
		{"the end of another session's turn", "[Cross-session idle notice] The session \"x\" is idle.", false},
		{"the usage limit's reset", "Your claude.ai usage limit has reset. Continue from where you left off.", false},
		{"the user on the usage limit", "Your claude.ai usage limit has reset, I read. Is that so?", true},
		{"that line typed by the user", "Another Claude session sent a message: is that a bug?", true},
		{"a wrapper named in the text", "what does <task-notification> mean?", true},
		{"another tag that begins alike", "<task-notifications> is what I called it", true},
		{"a tag of the user's", "<b>look</b>", true},
	} {
		if got := FromUser(c.prompt); got != c.user {
			t.Errorf("%s: the user's = %v, want %v", c.name, got, c.user)
		}
	}
}

func TestOnlyAnotherSessionsMessageIsFromASession(t *testing.T) {
	for prompt, want := range map[string]bool{
		"<cross-session-message from=\"x\">\nhello":                                  true,
		"Another Claude session sent a message:\n<cross-session-message from=\"x\">": true,
		"<agent-message from=\"a1\">\ndone":                                          false,
		"what does <cross-session-message> mean?":                                    false,
	} {
		if got := FromSession(prompt); got != want {
			t.Errorf("%q: %v", prompt, got)
		}
	}
}

func TestAnEmptyPromptRightAfterTheAnswerIsNotTheUsers(t *testing.T) {
	for _, c := range []struct {
		prompt   string
		answered bool
		user     bool
	}{{"", true, false}, {" \n", true, false}, {"", false, true}, {"and now this", true, true}, {"<task-notification>", true, false}} {
		if got := FromUserAfter(c.prompt, c.answered); got != c.user {
			t.Errorf("%q after an answer (%v): the user's = %v", c.prompt, c.answered, got)
		}
	}
}
