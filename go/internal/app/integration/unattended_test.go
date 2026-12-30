package integration

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/fakeclaude"
)

// A program of the host has no terminal: it restarts one folder once the user
// allows it, never everything, and adds no folder, with --yes neither. At a
// terminal --yes adds one without the question. Its backup is made too.
func TestWhatAProgramWithoutATerminalMayDoAndAnAddWithoutTheQuestion(t *testing.T) {
	scenario(t)
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}, Trust: `{"trusted":false,"directory":"/nowhere"}`})
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	dir := filepath.Join(m.home, "web")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if r := m.run("", nil, "add", dir, "--yes"); r.code != api.ExitNotAllowed {
		t.Fatalf("added without a terminal: %+v", r)
	}
	out := m.confirmAtTerminal("add", dir, "--yes")
	if strings.Contains(out, "Continue?") || !strings.Contains(out, "start its service and trust everything under it") || !strings.Contains(out, "web is online") {
		t.Fatalf("add --yes prints\n%s", out)
	}
	m.waitFolderOnline("web")
	if m.logLines("folders.trust") == "" {
		t.Fatal("an answer that names another folder is taken without a word")
	}
	if r := m.run("", nil, "restart", "web"); r.code != api.ExitNotAllowed || !strings.Contains(r.stderr, "actions.unattended") {
		t.Fatalf("with the setting off: %+v", r)
	}
	m.confirmAtTerminal("settings", "set", "actions.unattended", "true")
	runs := len(m.services(records))
	if r := m.run("", nil, "restart", "--all"); r.code != api.ExitNotAllowed {
		t.Fatalf("everything was restarted without a terminal: %+v", r)
	}
	if r := m.run("", nil, "restart", "web"); r.code != 0 {
		t.Fatalf("with the setting on: %+v", r)
	}
	if !within(onlinePatience, func() bool { return len(m.services(records)) > runs }) {
		t.Fatal("the folder was not restarted")
	}
	other := filepath.Join(m.home, "other")
	if err := os.MkdirAll(other, 0o700); err != nil {
		t.Fatal(err)
	}
	if r := m.run("", nil, "add", other, "--yes"); r.code != api.ExitNotAllowed {
		t.Errorf("added without a terminal, with the setting on: %+v", r)
	}
	backups := m.withDestination(false)
	if r := m.run("", nil, "backup", "run"); r.code != 0 {
		t.Fatalf("a backup with the setting on: %+v", r)
	}
	s := m.waitBackup("ok")
	if _, err := os.Stat(filepath.Join(backups, filepath.FromSlash(s.Last.RunDir), "manifest.json")); err != nil {
		t.Errorf("no backup: %v", err)
	}
	m.stopSystemService()
}
