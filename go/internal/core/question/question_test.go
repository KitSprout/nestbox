package question

import "testing"

// wake is what a hook wrote as it reaches the session that it woke.
func wake(said string) string {
	return "<task-notification>\n<summary>Stop hook feedback</summary>\n</task-notification>\n<system-reminder>\n" +
		"Stop hook blocking error from command \"SessionStart:startup\": " + said + "\n</system-reminder>"
}

func TestNestboxsLinesAreKnownAgain(t *testing.T) {
	for want, c := range map[string]struct {
		line string
		kind Kind
	}{
		"nestbox: 1 message waits for this session; question k3x. Without a note from nestbox, do nothing.": {Line(1, "k3x"), Asks},
		"nestbox: 3 messages wait for this session; question k3x. Without a note from nestbox, do nothing.": {Line(3, "k3x"), Asks},
		"nestbox: 1 message for this session; delivery k3x. Without a note from nestbox, do nothing.":       {DeliveryLine(1, "k3x"), Delivers},
		"nestbox: 4 messages for this session; delivery k3x. Without a note from nestbox, do nothing.":      {DeliveryLine(4, "k3x"), Delivers},
		"nestbox: notice k3x. Without a note from nestbox, do nothing.":                                     {NoticeLine("k3x"), Tells},
	} {
		if c.line != want {
			t.Errorf("line: %q", c.line)
		}
		for _, p := range []string{c.line, "\n" + c.line + " \n", wake(c.line), wake(c.line + "\n")} {
			if kind, id, ok := Of(p); !ok || kind != c.kind || id != "k3x" || !Own(p) {
				t.Errorf("%q: %q %q %v", p, kind, id, ok)
			}
		}
	}
}

func TestAPromptThatOnlyHoldsALineIsNotNestboxs(t *testing.T) {
	l := DeliveryLine(1, "k3x")
	for _, p := range []string{"", "what is this? " + Line(1, "k3x"), Line(1, "k3x") + " Is that yours?",
		"nestbox: 1 message waits for this session; question k3x", "nestbox: 1 message for this session; delivery k3x. Is that yours?",
		"why this? " + wake(l), wake(l) + " Is that yours?", wake("my own rule: " + l), wake("the tests fail"), wake(""),
		"<task-notification>\n" + l + "\n</task-notification>", wake(wake(l))} {
		if kind, id, ok := Of(p); ok || Own(p) {
			t.Errorf("%q counts as %q %q", p, kind, id)
		}
	}
}
