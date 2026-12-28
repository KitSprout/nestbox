package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/ipc"
)

// The user adds the example extension and lets the sessions of one folder
// add notes: that folder's session adds one, the entry's is refused, both read
// the list, and the user's Claude Code settings stay as they were.
func TestAnExtensionsActionRunsOnlyInTheFoldersTheUserNamed(t *testing.T) {
	scenario(t)
	m, records, session := turnsHost(t)
	m.waitEntryOnline("online", isOnline)
	project := filepath.Join(m.home, "web")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", project, "--name", "web")
	var entryPID, webPID int
	if !within(onlinePatience, func() bool {
		entryPID, webPID = 0, 0
		for _, r := range m.services(records) {
			if strings.HasSuffix(r.Cwd, "/web") {
				webPID = r.PID
			} else {
				entryPID = r.PID
			}
		}
		return entryPID != 0 && webPID != 0
	}) {
		t.Fatalf("the folder's service did not start\n%s", m.systemServiceOutput())
	}
	m.waitFolderOnline("web")

	settings := filepath.Join(m.home, ".claude", "settings.json")
	before, _ := os.ReadFile(settings)
	// In the menu: the folder of the notes typed anew, then Claude let add
	// notes only in web's sessions; the Enter typed last adds it.
	m.termAnswer = menuUp + menuUp + "\r" + strings.Repeat("\x7f", len("~/notes")) + "~/my notes\r" +
		menuDown + "\r" + menuDown + "\r" + menuDown + " \r" + menuDown
	if out, code := m.onTerminal("extensions", "add", exampleDir()); code != 0 || !strings.Contains(out, "notes was added") {
		t.Fatalf("add: exit %d\n%s", code, out)
	}
	m.termAnswer = ""
	if after, _ := os.ReadFile(settings); string(after) != string(before) {
		t.Errorf("the user's Claude Code settings changed:\n%s\nbefore:\n%s", after, before)
	}

	add := call(1, "ext_notes_add", map[string]any{"text": "call Dana", "title": "venue"})
	text, isErr := toolText(t, ask(t, session, entryPID, "entry-add", add)[1])
	if !isErr || !strings.Contains(text, "run 'nestbox extensions set notes' in a terminal to allow it") {
		t.Errorf("the entry's session adds a note: %q", text)
	}
	text, isErr = toolText(t, ask(t, session, webPID, "web-add", add)[1])
	if isErr || !strings.Contains(text, "Added venue.") {
		t.Errorf("the folder's session adds a note: %q\n%s", text, m.logLines("core.refuse"))
	}
	if b, err := os.ReadFile(filepath.Join(m.home, "my notes", "venue.txt")); err != nil || string(b) != "call Dana\n" {
		t.Errorf("the note is %q %v", b, err)
	}
	list := call(1, "ext_notes_list", map[string]any{})
	for name, pid := range map[string]int{"entry": entryPID, "web": webPID} {
		if text, isErr := toolText(t, ask(t, session, pid, name+"-list", list)[1]); isErr || !strings.Contains(text, `"name":"venue","size":10`) {
			t.Errorf("the list in %s: %q", name, text)
		}
	}
	for _, f := range []string{"entry", "web"} {
		if b, err := os.ReadFile(m.data("run", "services", ipc.Folder(f).Kind, f, "settings.json")); err != nil || !strings.Contains(string(b), `"mcp__plugin_nestbox_nestbox__ext_*"`) {
			t.Errorf("the service settings of %s have no rule for the extensions' tools: %v", f, err)
		}
	}
	m.stopSystemService()
}
