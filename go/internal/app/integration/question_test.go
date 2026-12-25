package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// A message waits, the user is silent for the set time: the idle session gets
// nestbox's line, its hook has it show the question, and the answer's hook
// brings the message in, which is then read. While the box stands the session
// waits for the user and holds up no restart. All of it runs through the
// program's own hooks and the session's socket.
func TestASilentUserIsAskedInAnIdleSessionAndTheAnswerBringsTheMessageIn(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	m.confirmAtTerminal("settings", "set", "entry.subscribe", `["messages"]`)
	m.confirmAtTerminal("settings", "set", "inbox.waiting_notice_after", "12h")
	srv := m.services(records)
	dir := filepath.Join(session, strconv.Itoa(srv[len(srv)-1].PID))
	id := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "the build is red"})["id"].(string)

	read := func(name string) string {
		t.Helper()
		var b []byte
		if !within(onlinePatience, func() (ok bool) {
			var err error
			b, err = os.ReadFile(filepath.Join(dir, name))
			return err == nil
		}) {
			t.Fatalf("no %s\n%s", name, m.systemServiceOutput())
		}
		return string(b)
	}
	if text := read("question.txt"); !strings.Contains(text, "entry: 1 message waiting, from nestbox.") || strings.Contains(text, "the build is red") {
		t.Fatalf("the question: %s", text)
	}
	if !within(commandTime, func() bool { return strings.Contains(m.command("sessions", "--json").stdout, `"activity":"waiting"`) }) {
		t.Fatalf("the session does not wait for the user: %s", m.command("sessions", "--json"))
	}
	if s := m.inboxState(id); s != "unread" {
		t.Fatalf("before the answer the message is %s", s)
	}
	if err := os.WriteFile(filepath.Join(dir, "answer.txt"), []byte("Bring it in"), 0o600); err != nil {
		t.Fatal(err)
	}
	if text := read("answered.txt"); !strings.Contains(text, "the build is red") {
		t.Fatalf("the answer brings %q", text)
	}
	if !within(commandTime, func() bool { return m.inboxState(id) == "done" }) {
		t.Fatalf("after the answer the message is %s", m.inboxState(id))
	}
}
