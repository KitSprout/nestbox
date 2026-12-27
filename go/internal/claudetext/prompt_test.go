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

func TestTheRecordOfAnOpenSessionAndTheLineToIt(t *testing.T) {
	t.Parallel()
	s, ok := ParseOpenSession([]byte(`{"pid":10,"sessionId":"a","status":"idle","messagingSocketPath":"/s/10"}`))
	if !ok || s != (OpenSession{ID: "a", Status: SessionIdle, Socket: "/s/10"}) {
		t.Errorf("%+v %v", s, ok)
	}
	for _, b := range []string{"", "not JSON", `{"status":"idle"}`} {
		if s, ok := ParseOpenSession([]byte(b)); ok {
			t.Errorf("%q read as %+v", b, s)
		}
	}
	b, err := PromptLine("a <line>\nof two")
	if want := `{"message":{"content":"a \u003cline\u003e\nof two","role":"user"},"type":"user"}` + "\n"; err != nil || string(b) != want {
		t.Errorf("%q %v", b, err)
	}
}

func TestTheTrustInAFolderIsRead(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]Trust{
		`{"trusted":false,"directory":"/s/web/docs","root":"/s/web"}`: {Root: "/s/web"},
		`{"trusted":true,"directory":"/s/plain"}`:                     {Trusted: true, Root: "/s/plain"},
	} {
		if got, err := ParseTrust([]byte(out)); err != nil || got != want {
			t.Errorf("%s: %+v %v", out, got, err)
		}
	}
	for out, want := range map[string]string{
		`{"state":"trusted"}`: "workspace-trust gave another form of answer",
		"Trusted.":            "workspace-trust: invalid character 'T' looking for beginning of value",
	} {
		if _, err := ParseTrust([]byte(out)); err == nil || err.Error() != want {
			t.Errorf("%s: %v", out, err)
		}
	}
}
