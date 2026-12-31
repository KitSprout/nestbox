package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// The backend has a session no more, whose process ends without its last hook: it ends for
// nestbox at once, though its service runs on, and what is addressed to it, or was kept for it,
// is told as unclaimed. One that crashed beside it stays, since its next message has it open again.
func TestASessionThatTheBackendHasNoMoreEndsAndKeepsNoMessage(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop)
	m.waitEntryOnline("online", isOnline)
	pid, first := liveService(t, m, records, session, "")
	m.waitState("entry", first, "active")
	second := openedID(t, openAs(t, session, pid, "a"))
	m.waitState("entry", second, "active")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "next_turn", session = "entry/2"}]`)
	send := func(body string) string {
		return dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": body})["id"].(string)
	}
	kept := send("the build is red")
	if s := m.inboxState(kept); s != "unread" {
		t.Fatalf("before the end the message is %s", s)
	}

	if err := os.WriteFile(filepath.Join(session, strconv.Itoa(pid), second, "not-found"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m.waitState("entry", second, "ended")
	for name, id := range map[string]string{"kept for it": kept, "sent since": send("the build is green")} {
		if !within(commandTime, func() bool { return strings.Contains(m.command("inbox", "read", id).stdout, "session gone") }) {
			t.Errorf("%s: %s", name, m.command("inbox", "read", id))
		}
	}
	if got := m.sessionStates("entry")[first]; got != "active" {
		t.Errorf("the session beside it is %s", got)
	}
	m.noEventOpen()
	m.stopSystemService()
}
