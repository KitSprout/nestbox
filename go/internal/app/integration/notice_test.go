package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/claudecli"
	"nestbox/internal/fakeclaude"
)

// A message that nobody has is told of in the user's turns by the program's own hooks: in
// a folded row at the end, and from the service's next start in a table below the answer.
// Claude is given nothing of either: the prompt it sees and the answer in the transcript are
// as they were.
func TestTheUserIsShownWhatNobodyHasAndClaudeIsNot(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Turns, c.Lines, c.Transcript, c.Script = true, true, true, true, true, "text The answer.\ntext More of it.\n"
	}, nil, "NESTBOX_TEST_INBOX_DROP="+drop)
	m.waitEntryOnline("online", isOnline)
	dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "the build | is red"})

	// spoken is what stands in the file of the entry's session after a turn of the user's.
	spoken := func(address, name string) (dir, text string) {
		t.Helper()
		if !within(onlinePatience, func() bool { return strings.Contains(m.command("sessions", "--json").stdout, address+`"`) }) {
			t.Fatalf("there is no session %s: %s", address, m.command("sessions", "--json"))
		}
		srv := m.services(records)
		dir = filepath.Join(session, strconv.Itoa(srv[len(srv)-1].PID))
		sent := false
		if !within(onlinePatience, func() bool {
			for _, o := range claudecli.OpenSessions(m.p.layout(m.home).ConfigDir) {
				sent = sent || o.Socket != "" && claudecli.SendLine(t.Context(), o.Socket, "go on") == nil
			}
			return sent
		}) {
			t.Fatal("the session takes no line")
		}
		if !within(commandTime, func() bool {
			b, err := os.ReadFile(filepath.Join(dir, name))
			text = string(b)
			return err == nil && strings.Contains(text, "Nestbox inbox")
		}) {
			shown, _ := os.ReadFile(filepath.Join(dir, "shown.jsonl"))
			t.Fatalf("nothing is shown: %s\n%s\n%s", text, shown, m.command("inbox"))
		}
		return dir, text
	}

	for _, set := range [][]string{{"format", "folded"}, {"way", "next_turn"}} {
		if out, code := m.onTerminal("settings", "set", "inbox.notice."+set[0], set[1]); code != 0 && !strings.Contains(out, "already") {
			t.Fatal(out)
		}
	}
	dir, text := spoken("entry/1", "notices.txt")
	if want := "Stop says: Nestbox inbox: 1 unclaimed\nStop says: nestbox: the build | is red\n"; text != want {
		t.Errorf("the row %q, want %q", text, want)
	}
	if shown, _ := os.ReadFile(filepath.Join(dir, "shown.jsonl")); strings.Contains(string(shown), "Nestbox") {
		t.Errorf("below an answer too: %s", shown)
	}

	if out := m.confirmAtTerminal("settings", "set", "inbox.notice.format", "table"); !strings.Contains(out, "nestbox restart entry") {
		t.Errorf("the answer does not say that the service has to start again: %s", out)
	}
	m.confirmAtTerminal("restart", "entry", "--now")
	m.waitEntryOnline("online again", isOnline)
	dir, text = spoken("entry/2", "shown.jsonl")
	if want := `"text":"The answer.\n\n| Nestbox inbox | 1 unclaimed |\n| --- | --- |\n| nestbox | the build \\| is red |"`; !strings.Contains(text, want) {
		t.Errorf("shown %s, want %s", text, want)
	}
	if !within(commandTime, func() bool {
		b, _ := os.ReadFile(filepath.Join(dir, "shown.jsonl"))
		text = string(b)
		return strings.Contains(text, "More of it.")
	}) ||
		strings.Count(text, "Nestbox inbox") != 1 {
		t.Errorf("below each text: %s", text)
	}
	// The file is there only when a hook gave Claude something.
	if saw, _ := os.ReadFile(filepath.Join(dir, "saw.jsonl")); strings.Contains(string(saw), "Nestbox") {
		t.Errorf("Claude saw %s", saw)
	}
	files, _ := filepath.Glob(filepath.Join(m.p.layout(m.home).ConfigDir, "projects", "*", "*.jsonl"))
	found := false
	for _, f := range files {
		b, _ := os.ReadFile(f)
		found = found || strings.Contains(string(b), "The answer.")
		if strings.Contains(string(b), "| Nestbox inbox |") {
			t.Errorf("the transcript has the notice: %s", f)
		}
	}
	if !found {
		t.Errorf("no transcript has the answer: %q", files)
	}
}
