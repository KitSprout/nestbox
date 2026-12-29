package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// A message waits in a session that is idle, where an item has the user asked: it gets
// nestbox's line, its hook has it show the question, and the answer's hook
// brings the message in, which is then read. While the box stands the session
// waits for the user and holds up no restart. All of it runs through the
// program's own hooks and the session's socket.
func TestTheUserIsAskedInAnIdleSessionAndTheAnswerBringsTheMessageIn(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	// The service can be online before its session has said that it began.
	if !within(onlinePatience, func() bool { return strings.Contains(m.command("sessions", "--json").stdout, `entry/1"`) }) {
		t.Fatalf("the entry has no session: %s", m.command("sessions", "--json"))
	}
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "ask_first", session = "entry/1"}]`)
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
	if !within(commandTime, func() bool { return m.inboxState(id) == "read" }) {
		t.Fatalf("after the answer the message is %s", m.inboxState(id))
	}
}

// Messages that come in by themselves reach a session at work, and what becomes of each
// goes by the end of its own turn: the one whose permission is refused is broken off, the
// one that the waiting line begins right after it ends as usual, and one that failed at the
// usage limit holds back what comes next.
func TestMessagesComeIntoASessionAtWorkAndGoByTheEndOfTheirOwnTurn(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	srv := m.services(records)
	dir := filepath.Join(session, strconv.Itoa(srv[len(srv)-1].PID))
	fakeclaude.Steer(t, dir, "turn", "pause\npermission Bash")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "automatic", session = "entry/1"}]`)
	send := func(body string) string {
		return dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": body})["id"].(string)
	}
	wait := func(name, want string) {
		t.Helper()
		if !within(onlinePatience, func() bool {
			b, err := os.ReadFile(filepath.Join(dir, name))
			return err == nil && strings.Contains(string(b), want)
		}) {
			b, _ := os.ReadFile(filepath.Join(dir, name))
			t.Fatalf("%s is %q, want %q\n%s", name, b, want, m.systemServiceOutput())
		}
	}
	state := func(id, want string) {
		t.Helper()
		if !within(commandTime, func() bool { return strings.Contains(m.command("inbox", "read", id).stdout, want) }) {
			t.Fatalf("want %q:\n%s", want, m.command("inbox", "read", id).stdout)
		}
	}
	first := send("the first message")
	wait("pause.1.started", "")
	wait("saw.jsonl", "the first message")
	second := send("the second message")
	wait("held.txt", "1") // the session is at work and keeps the line
	fakeclaude.Steer(t, dir, "pause.1.release", "")
	wait("permission.txt", "Bash")
	fakeclaude.Steer(t, dir, "permission.answer", "deny")
	wait("saw.jsonl", "the second message")
	state(first, "broken off in")
	state(second, "read")
	if out := m.command("inbox", "read", second).stdout; strings.Contains(out, "broken off") {
		t.Fatalf("the turn after the refused one is broken off too:\n%s", out)
	}
	fakeclaude.Steer(t, dir, "turn", "stopfailure rate_limit")
	third := send("the third message")
	state(third, "broken off in")
	fourth := send("the fourth message")
	state(fourth, "unread")
	if b, _ := os.ReadFile(filepath.Join(dir, "saw.jsonl")); strings.Count(string(b), "the first message") != 1 || strings.Contains(string(b), "the fourth message") {
		t.Fatalf("the session was given\n%s", b)
	}
}
