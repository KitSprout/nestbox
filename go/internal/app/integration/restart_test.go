package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/fakeclaude"
)

// resumeDelay is how long after its start a stand-in service resumes the
// earlier sessions of its folder, as a real service did some seconds
// after it started; longer than the warden's first look at the sessions
// of the new service.
const resumeDelay = 16 * time.Second

// refusingHost is sessionHost whose services start pre-created
// sessions with ids, which run their own hooks, and resume the earlier
// ones, which the backend refuses.
func refusingHost(t *testing.T) (m *host, records, session string) {
	t.Helper()
	return sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.RefuseEarlier, c.ResumeAfterMS = true, true, true, int(resumeDelay/time.Millisecond)
	}, nil)
}

// readoptingHost is sessionHost whose services start pre-created
// sessions with ids, which run their own hooks, and take up the
// folder's last one again, which the backend still holds.
func readoptingHost(t *testing.T) (m *host, records, session string) {
	t.Helper()
	return sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Readopt = true, true, true
	}, nil)
}

// waitState waits until the session id of the folder is in state.
func (m *host) waitState(folder, id, state string) map[string]string {
	m.t.Helper()
	var states map[string]string
	if !within(onlinePatience, func() bool {
		states = m.sessionStates(folder)
		return states[id] == state
	}) {
		m.t.Fatalf("session %s of %s was never %s: %v\n%s", id, folder, state, states, m.systemServiceOutput())
	}
	return states
}

// waitSession waits until the session with the address, such as entry/1, is known: one
// that a service starts by itself is so a little after the service is online, and only
// then can a setting name it.
func (m *host) waitSession(address string) {
	m.t.Helper()
	var r result
	if !within(onlinePatience, func() bool {
		r = m.command("sessions", "--json")
		return strings.Contains(r.stdout, "/"+address+`"`)
	}) {
		m.t.Fatalf("there is no session %s: %s\n%s", address, r, m.systemServiceOutput())
	}
}

// noEventOpen fails when any event is open but those of the computer the test
// runs on, whose disk and memory are not the test's.
func (m *host) noEventOpen() {
	m.t.Helper()
	r := m.command("events", "--json")
	var l struct {
		Events []map[string]any `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &l) != nil {
		m.t.Fatalf("events: %s", r)
	}
	for _, e := range l.Events {
		if e["code"] != "disk_low" && e["code"] != "memory_low" {
			m.t.Fatalf("open events: %s", r)
		}
	}
}

// liveService is the process id of the running service of the folder whose
// working folder ends in dir ("" for any), with its session's id.
func liveService(t *testing.T, m *host, records, session, dir string) (pid int, id string) {
	t.Helper()
	if !within(onlinePatience, func() bool {
		for _, r := range m.services(records) {
			if !strings.HasSuffix(r.Cwd, dir) || syscall.Kill(r.PID, 0) != nil {
				continue
			}
			b, err := os.ReadFile(filepath.Join(session, strconv.Itoa(r.PID), "session-id"))
			if err == nil {
				pid, id = r.PID, strings.TrimSpace(string(b))
				return true
			}
		}
		return false
	}) {
		t.Fatalf("no running service of %s with a session\n%s", dir, m.systemServiceOutput())
	}
	return pid, id
}

// sessionStates gives the state of each of the folder's sessions.
func (m *host) sessionStates(folder string) map[string]string {
	m.t.Helper()
	r := m.command("sessions", "--all", "--json")
	var l struct {
		Sessions []struct{ ID, Folder, State string } `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &l) != nil {
		m.t.Fatalf("sessions: %s", r)
	}
	out := map[string]string{}
	for _, s := range l.Sessions {
		if s.Folder == folder {
			out[s.ID] = s.State
		}
	}
	return out
}

// refusedAndQuiet waits until the session old, which the backend
// refused to resume, is no longer active (ended: its SessionEnd came at the
// stop, and a refused resume leaves an ended session ended), then
// checks that no session of the folder but current is active and that
// no event opens while a failed open would have been raised.
func (m *host) refusedAndQuiet(folder, old, current string) {
	m.t.Helper()
	m.waitState(folder, current, "active")
	m.waitState(folder, old, "ended")
	// A failed open is raised at most a hold and a scan after its line.
	if within(resumeDelay+15*time.Second, func() bool { return len(m.eventsOpenFor("session_open_failed", folder)) > 0 }) {
		m.t.Fatalf("an event opened for the refused resume: %v", m.eventsOpenFor("session_open_failed", folder))
	}
	states := m.sessionStates(folder)
	for id, st := range states {
		if st == "active" && id != current {
			m.t.Fatalf("session %s is still active beside %s: %v", id, current, states)
		}
	}
	if states[current] != "active" || states[old] != "ended" {
		m.t.Fatalf("after the refusal: %v", states)
	}
	m.noEventOpen()
}

// After everything is stopped with the data kept (as an uninstall without
// purge leaves it) and started again (as the next install does), the entry's
// new service resumes the session of the earlier run some seconds after
// it started and the backend refuses it. The earlier session's
// SessionEnd, sent while the warden was already gone, ended it; exactly one
// session of the entry is active and no event is open.
func TestAfterAFullStopAndStartTheSessionTheBackendRefusesToResumeIsEndedAndNothingOpens(t *testing.T) {
	scenario(t)
	m, records, session := refusingHost(t)
	m.waitEntryOnline("online", isOnline)
	// The entry's is the only service.
	const dir = ""
	_, old := liveService(t, m, records, session, dir)
	m.waitState("entry", old, "active")

	m.stopSystemService()
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	_, current := liveService(t, m, records, session, dir)
	m.refusedAndQuiet("entry", old, current)
	m.stopSystemService()
}

// With the warden running on, a folder's service is restarted on request; its
// session ends with the service, and the new service resumes it, which
// the backend refuses. The same holds: one active session of the
// folder and nothing open.
func TestAfterAServiceRestartTheSessionTheBackendRefusesToResumeIsEndedAndNothingOpens(t *testing.T) {
	scenario(t)
	m, records, session := refusingHost(t)
	m.waitEntryOnline("online", isOnline)
	folderServices(t, m, records, "web")
	_, old := liveService(t, m, records, session, "/web")
	m.waitState("web", old, "active")

	m.confirmAtTerminal("restart", "web", "--now")
	var current string
	if !within(onlinePatience, func() bool {
		_, current = liveService(t, m, records, session, "/web")
		return current != old
	}) {
		t.Fatal("the folder's service did not start again")
	}
	m.waitFolderOnline("web")
	m.refusedAndQuiet("web", old, current)
	m.stopSystemService()
}

// After a full stop and start the backend still holds the entry's
// session, and the new service takes it up again (no new session is
// created): the same session, with the same address, is listed once and
// active, the status counts one session, and no event opens.
func TestAfterAFullStopAndStartTheSessionTheServiceTakesUpAgainKeepsItsAddressAndIsActive(t *testing.T) {
	scenario(t)
	m, records, session := readoptingHost(t)
	m.waitEntryOnline("online", isOnline)
	pid, id := liveService(t, m, records, session, "")
	m.waitState("entry", id, "active")
	address := m.addressOf(id)

	m.stopSystemService()
	m.startSystemService()
	m.waitEntryOnline("online", isOnline)
	if !within(onlinePatience, func() bool {
		p, again := liveService(t, m, records, session, "")
		return p != pid && again == id
	}) {
		t.Fatalf("the new service did not take up %s\n%s", id, m.systemServiceOutput())
	}
	states := m.waitState("entry", id, "active")
	// Its SessionEnd of the stop and its SessionStart of the new service have
	// both been taken by now; a later look must still say active.
	if within(10*time.Second, func() bool { return m.sessionStates("entry")[id] != "active" }) {
		t.Fatalf("the session taken up again left active: %v", m.sessionStates("entry"))
	}
	if len(states) != 1 || m.addressOf(id) != address {
		t.Fatalf("after the start: %v, address %s (was %s)", states, m.addressOf(id), address)
	}
	doc, _, _ := m.statusJSON()
	if l, _ := entry(doc)["sessions"].([]any); len(l) != 1 || !strings.Contains(fmt.Sprint(l[0]), address) {
		t.Fatalf("the status's sessions of the entry: %v", entry(doc)["sessions"])
	}
	m.noEventOpen()
	m.stopSystemService()
}

// addressOf is a session's address in the full list.
func (m *host) addressOf(id string) string {
	m.t.Helper()
	r := m.command("sessions", "--all", "--json")
	var l struct {
		Sessions []struct{ ID, Address string } `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &l) != nil {
		m.t.Fatalf("sessions: %s", r)
	}
	for _, s := range l.Sessions {
		if s.ID == id {
			return s.Address
		}
	}
	return ""
}
