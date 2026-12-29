package integration

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/coretest/extdir"
)

// A session sends to an extension; nestbox runs the extension's program with
// the message, in the environment of the services; the program answers with
// nestbox api send, and the answer comes into the asking session at its next
// turn. While the outside is away the message waits and is tried again.
func TestAMessageToAnExtensionIsHandedToItsProgramWhichAnswersTheSession(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, pids := folderServices(t, m, records, "web")
	m.confirmAtTerminal("settings", "set", "folder.deliver", `[{way = "next_turn"}]`, "--folder", "web")

	dir := filepath.Join(m.home, "ci")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(m.home, "away")
	for name, text := range map[string]string{
		"nestbox-extension.json": extdir.Head("ci", "1.0.0", "build and report") + `,
			"messages": {"subscribe": [{"kind": "message", "run": ["./take.sh"]}]}}`,
		"take.sh": fmt.Sprintf("#!/bin/sh\n[ -e '%s' ] && { echo 'no network' >&2; exit 6; }\ncat > item.json\n"+
			"exec '%s' api send --reply-to \"$NESTBOX_EXT_ITEM_ID\" --text \"built $NESTBOX_EXT_ITEM_TEXT\"\n", away, m.p.exe),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.termAnswer = "\r"
	if out, code := m.onTerminal("extensions", "add", dir); code != 0 || !strings.Contains(out, "ci was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""

	tool := func(name string, args map[string]any) string {
		t.Helper()
		text, isErr := toolText(t, ask(t, session, pids["web"], fmt.Sprintf("web-%s-%d", name, dropSeq.Add(1)), call(1, name, args))[1])
		if isErr {
			t.Fatalf("%s: %s", name, text)
		}
		return text
	}
	hookAs(t, session, pids["web"], "SessionStart", "local-web")
	sent := func(body string) string {
		return reMsg.FindString(tool("inbox_send", map[string]any{"to": "extension:ci", "text": body}))
	}
	first := sent("main")
	if !within(commandTime, func() bool { return m.inboxState(first) == "answered" }) {
		t.Fatalf("the message is %s\n%s", m.inboxState(first), m.logLines("inbox.handover"))
	}
	if b, err := os.ReadFile(m.data("extensions", "ci", "data", "item.json")); err != nil || !strings.Contains(string(b), `"text":"main"`) {
		t.Errorf("the item: %s %v", b, err)
	}
	if out := hookAs(t, session, pids["web"], "UserPromptSubmit", "local-web"); !strings.Contains(out, "built main") {
		t.Errorf("the answer did not come in: %s", out)
	}

	if err := os.WriteFile(away, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	second := sent("docs")
	if !within(commandTime, func() bool { return strings.Contains(m.command("inbox").stdout, "retry ") }) {
		t.Fatalf("no retry in the list:\n%s", m.command("inbox").stdout)
	}
	if err := os.Remove(away); err != nil {
		t.Fatal(err)
	}
	// Saving its settings tries at once.
	m.termAnswer = menuDown + "\r"
	if out, code := m.onTerminal("extensions", "set", "ci"); code != 0 {
		t.Fatalf("set: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if !within(commandTime, func() bool { return m.inboxState(second) == "answered" }) {
		t.Fatalf("after set the message is %s\n%s", m.inboxState(second), m.logLines("inbox.handover"))
	}
	m.stopSystemService()
}
