package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// folderIn is a listed folder's status in a status document.
func folderIn(doc map[string]any, short string) map[string]any {
	folders, _ := doc["folders"].([]any)
	for _, f := range folders {
		if m, ok := f.(map[string]any); ok && m["folder"] == short {
			return m
		}
	}
	return nil
}

// setService rewrites the stand-in Claude Code's control file, so its next
// runs behave as given.
func (m *host) setService(s fakeclaude.Service, records string) {
	m.t.Helper()
	b, err := json.Marshal(fakeclaude.Control{Service: s, RecordDir: records,
		Auth: map[string]any{"loggedIn": true, "authMethod": "claude.ai"}})
	if err != nil {
		m.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(m.home, "claude", "control.json"), b, 0o600); err != nil {
		m.t.Fatal(err)
	}
}

// A folder held after its service's Claude Code refused the trust twice, the
// user having accepted the trust question since: nestbox restart on it
// releases the hold, one start is tried and the folder comes online with
// its event closed; refused once more it is held again.
func TestARestartOnAFolderHeldForRefusedTrustTriesOneStartAndAFreshRefusalHoldsItAgain(t *testing.T) {
	scenario(t)
	refuse := fakeclaude.Service{Print: "Workspace not trusted", ExitAfterMS: 50, ExitCode: 1}
	m, records := claudeHost(t, fakeclaude.Control{Service: refuse}, "NESTBOX_TEST_KEEPER_TIMER_SCALE=0.01")
	project := filepath.Join(m.home, "web")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", project, "--name", "web")
	waitFolder := func(what string, cond func(map[string]any) bool) map[string]any {
		t.Helper()
		var last map[string]any
		if !within(onlinePatience, func() bool {
			doc, _, ok := m.statusJSON()
			last = folderIn(doc, "web")
			return ok && last != nil && cond(last)
		}) {
			t.Fatalf("folder web was never %s; last %v\n%s", what, last, m.systemServiceOutput())
		}
		return last
	}
	held := func(f map[string]any) bool { return f["state"] == "needs_action" && f["reason"] == "trust_refused" }
	waitFolder("held for the refused trust", held)
	if n := len(m.eventsOpenFor("folder_needs_action", "web")); n != 1 {
		t.Fatalf("%d open events for the hold, want 1", n)
	}

	// The user accepted the trust question: the service now registers.
	webStarts := func() (n int) {
		for _, r := range m.services(records) {
			if strings.HasSuffix(r.Cwd, "/web") {
				n++
			}
		}
		return n
	}
	starts := webStarts()
	m.setService(fakeclaude.Service{Register: true}, records)
	m.confirmAtTerminal("restart", "web")
	waitFolder("online after the restart", func(f map[string]any) bool { return f["state"] == "online" })
	if n := webStarts() - starts; n != 1 {
		t.Fatalf("%d starts of web after the restart, want one", n)
	}
	if n := len(m.eventsOpenFor("folder_needs_action", "web")); n != 0 {
		t.Fatalf("the hold's event is still open (%d)", n)
	}

	// Refused again: the hold is back at once.
	m.setService(refuse, records)
	m.confirmAtTerminal("restart", "web", "--now")
	waitFolder("held again", held)
	m.stopSystemService()
}

// eventsOpenFor lists the open events of a code for a folder.
func (m *host) eventsOpenFor(code, folder string) []map[string]any {
	var out []map[string]any
	for _, e := range m.openEvents(code) {
		if e["folder"] == folder {
			out = append(out, e)
		}
	}
	return out
}
