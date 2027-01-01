package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// What the user sees of a message that comes in: a block above Claude's text, made by the
// program's own hooks, once, and not in the transcript.
func TestTheUserSeesAMessageThatComesInAboveClaudesText(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Readopt, c.Hooks, c.Turns, c.Lines, c.Transcript = true, true, true, true, true, true
	}, nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	m.waitSession("entry/1")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "automatic", session = "entry/1"}]`)
	before := len(m.services(records))
	m.confirmAtTerminal("restart", "entry") // the hook of a shown text stands in the service's settings from its next start
	// The restart waits until the entry is idle, and until then the old service is online.
	var dir string
	if !within(onlinePatience, func() bool {
		srv := m.services(records)
		dir = filepath.Join(session, strconv.Itoa(srv[len(srv)-1].PID))
		_, err := os.Stat(dir)
		return len(srv) > before && err == nil
	}) {
		t.Fatalf("the entry was not started again\n%s", m.systemServiceOutput())
	}
	m.waitEntryOnline("online again", isOnline)
	fakeclaude.Steer(t, dir, "turn", "text first\ntext second")
	id := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "title": "The build", "body": "It is red:\n```\nmain.go:3\n```", "labels": []string{"ci"}})["id"].(string)
	if !within(onlinePatience, func() bool { return m.inboxState(id) == "read" }) {
		t.Fatalf("the message is %s\n%s", m.inboxState(id), m.logLines("inbox."))
	}
	var shown []string
	if !within(commandTime, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "shown.jsonl"))
		shown = nil
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			var x struct{ Text string }
			if json.Unmarshal([]byte(l), &x) == nil {
				shown = append(shown, x.Text)
			}
		}
		return len(shown) >= 2
	}) {
		t.Fatalf("shown: %q\n%s", shown, m.logLines("inbox."))
	}
	first := shown[len(shown)-2]
	head, rest, _ := strings.Cut(first, "\nTitle: ")
	if !strings.HasPrefix(head, "````nestbox\n\U0001F4EC Inbox (") || !strings.Contains(head, ")\nFrom: nestbox\n  20") ||
		rest != "The build\n#ci\n\nIt is red:\n```\nmain.go:3\n```\n````\n\nfirst" {
		t.Errorf("above the first text:\n%s", first)
	}
	if second := shown[len(shown)-1]; second != "second" {
		t.Errorf("above the second text: %s", second)
	}
}
