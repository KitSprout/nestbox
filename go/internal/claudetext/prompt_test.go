package claudetext

import "testing"

func TestAPromptOfClaudeCodeIsToldByHowItBegins(t *testing.T) {
	t.Parallel()
	for prompt, want := range map[string]struct{ own, session bool }{
		"look at the build":                                                   {},
		"<agent-message from=\"a1\">\ndone":                                   {own: true},
		"\n  <task-notification>\n":                                           {own: true},
		"<cross-session-message from=\"x\">":                                  {own: true, session: true},
		SessionLead + "\n<cross-session-message from=\"x\">\nhello":           {own: true, session: true},
		SessionLead + " is that a bug?":                                       {},
		"[Cross-session idle notice] The session \"x\" is idle.":              {own: true},
		"Your claude.ai usage limit has reset. Continue from where you were.": {own: true},
		"what does <task-notification> mean?":                                 {},
		"<task-notifications> is what I called it":                            {},
	} {
		if own, session := OwnPrompt(prompt), PromptOfSession(prompt); own != want.own || session != want.session {
			t.Errorf("%q: Claude Code's %v, a session's %v, want %+v", prompt, own, session, want)
		}
	}
}

func TestThePromptOfARecordIsKnownWithWhatClaudeCodePutsAroundIt(t *testing.T) {
	t.Parallel()
	for text, want := range map[string]bool{
		"a line":                               true,
		SessionLead + "\na line":               true,
		SessionLead + "\na line\n\nAnswer it.": true,
		SessionLead + "\na line that goes on":  false,
		"before it: a line":                    false,
	} {
		if got := (Prompt{Text: text, BySystem: true}).Is("a line"); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	if (Prompt{Text: SessionLead + "\na line"}).Is("a line") {
		t.Error("the user's own text with those words is taken for the line")
	}
}
