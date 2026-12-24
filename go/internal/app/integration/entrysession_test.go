package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"nestbox/internal/fakeclaude"
)

// The entry is online with no session of its own, and with both options that
// let its later sessions outlive the service; a folder's
// service has its session from the start. A session opened from the app
// is the entry's first.
func TestTheEntryIsOnlineWithNoSessionUntilOneIsOpenedFromTheApp(t *testing.T) {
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
	_, web := liveService(t, m, records, session, "/web")
	m.waitState("web", web, "active")
	if folders["web"] == 0 || len(m.sessionStates("entry")) != 0 {
		t.Fatalf("folders %v, the entry's sessions %v", folders, m.sessionStates("entry"))
	}
	kept := func(r fakeclaude.Record) bool {
		return hasArgs(r, "--no-create-session-in-dir", "--keep-environment")
	}
	for _, r := range m.services(records) {
		if kept(r) != (r.PID == entry) {
			t.Errorf("service %d (entry %d) started with %q", r.PID, entry, r.Args)
		}
	}
	dir := filepath.Join(session, strconv.Itoa(entry))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	m.waitState("entry", openedID(t, openAs(t, session, entry, "first")), "active")
	m.stopSystemService()
}
