package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"nestbox/internal/fakeclaude"
)

// The entry and a folder are online with no session of their own, and with
// both options that let their later sessions outlive the service; a folder
// whose setting says so has its session from the start. A session opened from
// the app is a service's first.
func TestServicesAreOnlineWithNoSessionUntilOneIsOpenedFromTheApp(t *testing.T) {
	scenario(t)
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks = true, true }, func(m *host) {
		// The planted wrapper names the option, as the real program file does.
		f, err := os.OpenFile(under.layout(m.home).ClaudeExe("2.1.330"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("# --keep-environment\n"); err != nil {
			t.Fatal(err)
		}
	})
	m.waitEntryOnline("online", isOnline)
	entry, folders := folderServices(t, m, records, "web")
	web := folders["web"]
	if web == 0 || len(m.sessionStates("entry"))+len(m.sessionStates("web")) != 0 {
		t.Fatalf("folders %v, sessions of the entry %v and of web %v", folders, m.sessionStates("entry"), m.sessionStates("web"))
	}
	for _, r := range m.services(records) {
		if !hasArgs(r, "--no-create-session-in-dir", "--keep-environment") {
			t.Errorf("service %d (entry %d) started with %q", r.PID, entry, r.Args)
		}
	}
	for name, pid := range map[string]int{"entry": entry, "web": web} {
		if err := os.MkdirAll(filepath.Join(session, strconv.Itoa(pid)), 0o700); err != nil {
			t.Fatal(err)
		}
		m.waitState(name, openedID(t, openAs(t, session, pid, "first-"+name)), "active")
	}

	m.confirmAtTerminal("settings", "set", "folder.create_session", "true", "--folder", "web", "--now")
	now, id := liveService(t, m, records, session, "/web")
	if now == web {
		t.Fatal("web's service was not started again")
	}
	m.waitState("web", id, "active")
	m.stopSystemService()
}
