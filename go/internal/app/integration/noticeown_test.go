package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// With the way automatic nestbox begins one turn in the session that is to tell, by the
// program's own line and hook: Claude is given the number and the senders, nothing of what they
// wrote, and the message waits as before. A way without its session is refused.
func TestTheSessionThatIsToTellIsGivenOneTurn(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	if !within(onlinePatience, func() bool { return strings.Contains(m.command("sessions", "--json").stdout, `entry/1"`) }) {
		t.Fatalf("the entry has no session: %s", m.command("sessions", "--json"))
	}
	if out, code := m.onTerminal("settings", "set", "inbox.notice.way", "automatic"); code == 0 || !strings.Contains(out, "entry/1") {
		t.Errorf("without a session that tells: exit %d, %s", code, out)
	}
	m.confirmAtTerminal("settings", "set", "inbox.notice.show_in", "entry/1")
	if out := m.confirmAtTerminal("settings", "set", "inbox.notice.way", "automatic"); !strings.Contains(strings.Join(strings.Fields(out), " "), "spends usage") {
		t.Errorf("the answer does not say what a turn costs: %s", out)
	}
	srv := m.services(records)
	dir := filepath.Join(session, strconv.Itoa(srv[len(srv)-1].PID))
	id := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "the build is red"})["id"].(string)
	saw := func() string { b, _ := os.ReadFile(filepath.Join(dir, "saw.jsonl")); return string(b) }
	const told = "Nestbox inbox: 1 message that no session has (nestbox)"
	if !within(onlinePatience, func() bool { return strings.Contains(saw(), told) }) {
		t.Fatalf("the session was given no turn: %s\n%s", saw(), m.systemServiceOutput())
	}
	// A second message begins the second turn, and nothing did meanwhile.
	dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "and the docs"})
	if !within(onlinePatience, func() bool { return strings.Contains(saw(), "2 messages that no session has") }) {
		t.Fatalf("not told of the second: %s", saw())
	}
	if text := saw(); strings.Count(text, "Nestbox inbox") != 2 || strings.Contains(text, "the build is red") {
		t.Errorf("Claude was given %s", text)
	}
	if s := m.inboxState(id); s != "unclaimed" && s != "unread" {
		t.Errorf("the message is %s", s)
	}
}
