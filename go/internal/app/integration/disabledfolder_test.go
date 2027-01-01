package integration

import (
	"regexp"
	"strings"
	"syscall"
	"testing"
)

// A message sent to a folder while it is disabled is accepted and waits; after
// the folder is enabled and an item names its next session, that one's turn brings the
// message in.
func TestAMessageSentToADisabledFolderWaitsAndShowsAfterItIsEnabled(t *testing.T) {
	scenario(t)
	m, records, session := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	_, services := folderServices(t, m, records, "web", "docs")
	hookAs(t, session, services["web"], "SessionStart", "s-web")

	m.confirmAtTerminal("disable", "docs", "--now")
	if !within(onlinePatience, func() bool {
		for _, r := range m.services(records) {
			if strings.HasSuffix(r.Cwd, "/docs") && syscall.Kill(r.PID, 0) == nil && alive(r.PID) {
				return false
			}
		}
		return true
	}) {
		t.Fatalf("docs' service did not stop\n%s", m.systemServiceOutput())
	}

	text, isErr := toolText(t, ask(t, session, services["web"], "send",
		call(1, "inbox_send", map[string]any{"to": "docs", "text": "written while docs was off"}))[1])
	id := regexp.MustCompile(`msg-\w+`).FindString(text)
	if isErr || id == "" {
		t.Fatalf("the send to the disabled folder: %q\n%s", text, m.systemServiceOutput())
	}

	m.confirmAtTerminal("enable", "docs")
	var docs int
	if !within(onlinePatience, func() bool {
		for _, r := range m.services(records) {
			if strings.HasSuffix(r.Cwd, "/docs") && syscall.Kill(r.PID, 0) == nil && alive(r.PID) {
				docs = r.PID
			}
		}
		return docs != 0
	}) {
		t.Fatalf("docs' service did not start after enabling\n%s", m.systemServiceOutput())
	}
	m.waitFolderOnline("docs")
	hookAs(t, session, docs, "SessionStart", "s-docs")
	m.confirmAtTerminal("settings", "set", "folder.deliver", `[{way = "next_turn", session = "docs/1"}]`, "--folder", "docs")
	out := hookAs(t, session, docs, "UserPromptSubmit", "s-docs")
	for _, want := range []string{"[nestbox message " + id, "written while docs was off"} {
		if !strings.Contains(out, want) {
			t.Fatalf("the turn's text lacks %q: %s\n%s", want, out, m.logLines("core.refuse"))
		}
	}
	m.stopSystemService()
}
