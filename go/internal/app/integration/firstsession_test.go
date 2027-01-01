package integration

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/fakeclaude"
)

// The entry and a folder are online with no session of their own, and with
// both options that let their later sessions outlive the service; a folder
// whose setting says so has its session from the start. A session opened from
// the app is a service's first.
func TestServicesAreOnlineWithNoSessionUntilOneIsOpenedFromTheApp(t *testing.T) {
	scenario(t)
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks = true, true }, namesTheOption(t))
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

// namesTheOption has the planted wrapper name the option and the record of the service, as the real program file does.
func namesTheOption(t *testing.T) func(*host) {
	return func(m *host) {
		f, err := os.OpenFile(under.layout(m.home).ClaudeExe("2.1.350"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if _, err := f.WriteString("# --keep-environment " + claudetext.HostPointer + "\n"); err != nil {
			t.Fatal(err)
		}
	}
}

// Of two open sessions the one that messages wait for is open again after a restart of the
// service, before anybody writes, and what came meanwhile comes in there. Where Claude
// Code's record of the service is not as known it stays as it is, and the message waits.
func TestTheSessionThatAMessageWaitsForIsOpenAgainAfterARestart(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	var shape *fakeclaude.Session
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true
		shape = c
	}, namesTheOption(t), "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	steer(t, m, records, fakeclaude.Control{Plugins: true,
		Service: fakeclaude.Service{Register: true, StartDelayMS: 300, Session: shape, Pointer: true}})
	pid := func() int { srv := m.services(records); return srv[len(srv)-1].PID }
	restart := func() {
		t.Helper()
		was := pid()
		m.confirmAtTerminal("restart", "entry", "--now")
		if !within(onlinePatience, func() bool { return pid() != was }) {
			t.Fatalf("the entry was not started again\n%s", m.systemServiceOutput())
		}
		m.waitEntryOnline("online again", isOnline)
	}
	restart() // the service that keeps a record of itself
	if err := os.MkdirAll(filepath.Join(session, strconv.Itoa(pid())), 0o700); err != nil {
		t.Fatal(err)
	}
	one := openedID(t, openAs(t, session, pid(), "one"))
	m.waitState("entry", one, "active")
	two := openedID(t, openAs(t, session, pid(), "two"))
	m.waitState("entry", two, "active")

	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "automatic", session = "entry/2"}]`)
	restart()
	m.waitState("entry", two, "active")
	if got := m.sessionStates("entry")[one]; got != "ended" {
		t.Errorf("the other session is %s", got)
	}
	send := func(body string) string {
		return dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": body})["id"].(string)
	}
	id := send("the build is red")
	saw := filepath.Join(session, strconv.Itoa(pid()), two, "saw.jsonl")
	if !within(onlinePatience, func() bool {
		b, err := os.ReadFile(saw)
		return err == nil && strings.Contains(string(b), "the build is red")
	}) {
		t.Fatalf("the message did not come in: %s\n%s", m.command("inbox", "read", id), m.systemServiceOutput())
	}

	// The same after a stop and a start of the whole of nestbox, as at a reboot, hours later.
	m.stopSystemService()
	files, _ := filepath.Glob(filepath.Join(under.layout(m.home).ConfigDir, "projects", "*", "bridge-pointer.host.json"))
	if len(files) != 1 {
		t.Fatalf("records of a service: %q", files)
	}
	old := realClock.Now().Add(-5 * time.Hour)
	if err := os.Chtimes(files[0], old, old); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	m.waitEntryOnline("online after a stop of nestbox", isOnline)
	m.waitState("entry", two, "active")

	if err := os.WriteFile(files[0], []byte(`{"first": "", "environmentId": "env_other_form"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	restart()
	waits := send("the build is green")
	if within(5*time.Second, func() bool { return m.sessionStates("entry")[two] == "active" }) {
		t.Fatal("a session was named in a record of another form")
	}
	if got := m.inboxState(waits); got != "unread" {
		t.Errorf("the message is %s", got)
	}
	m.stopSystemService()
}
