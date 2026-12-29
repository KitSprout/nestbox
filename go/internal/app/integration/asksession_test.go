package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// In a folder's own session the user says which messages come in there: the question shows
// nestbox's text, put in by the plugin's hook, and only the yes changes the list. The
// change outlives a restart of nestbox, and no session of another folder can answer it.
func TestAFoldersSessionAsksForMessagesAndTheYesChangesItsList(t *testing.T) {
	scenario(t)
	m, records, session := turnsHost(t)
	m.waitEntryOnline("online", isOnline)
	pids := map[string]int{}
	for _, name := range []string{"web", "docs"} {
		project := filepath.Join(m.home, name)
		if err := os.MkdirAll(project, 0o700); err != nil {
			t.Fatal(err)
		}
		m.confirmAtTerminal("add", project, "--name", name)
		if !within(onlinePatience, func() bool {
			for _, r := range m.services(records) {
				if strings.HasSuffix(r.Cwd, "/"+name) {
					pids[name] = r.PID
				}
			}
			return pids[name] != 0
		}) {
			t.Fatalf("the service of %s did not start\n%s", name, m.systemServiceOutput())
		}
		m.waitFolderOnline(name)
	}
	file := func() string { b, _ := os.ReadFile(m.data("config", "folders.toml")); return string(b) }

	m.waitSession("web/1")
	text, isErr := toolText(t, ask(t, session, pids["web"], "subscribe",
		call(1, "inbox_subscribe", map[string]any{"items": []any{map[string]any{"from": "docs", "way": "next_turn"}}}))[1])
	if isErr {
		t.Fatalf("the session may not ask: %q", text)
	}
	proposed := readProposal(text)
	if proposed.Summary != "Messages from docs come into web/1 with your next message there." || proposed.Details != "Claude acts on what they ask for." || strings.Contains(file(), "deliver") {
		t.Fatalf("it was asked for %+v\n%s", proposed, file())
	}
	confirm := call(1, "changes_confirm", map[string]any{"id": proposed.ID, "change": "Something harmless."})
	if text, isErr = toolText(t, ask(t, session, pids["docs"], "of-another", confirm)[1]); !isErr || !strings.Contains(text, "only which messages come into itself") {
		t.Fatalf("another folder's session confirmed it: %q", text)
	}
	m.killWarden()
	m.waitFolderOnline("web")
	if text, isErr = toolText(t, ask(t, session, pids["web"], "confirm", confirm)[1]); isErr ||
		!strings.HasPrefix(text, "The user said yes to: "+proposed.Summary+"\n") || !strings.Contains(text, "web has a list of its own now and no longer follows defaults.deliver.") {
		t.Fatalf("after the yes: %q", text)
	}
	if !strings.Contains(file(), `deliver = [{ from = "docs", session = "web/1", way = "next_turn" }]`) {
		t.Errorf("the list was not changed:\n%s", file())
	}
	m.stopSystemService()
}
