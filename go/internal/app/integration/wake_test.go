package integration

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/fakeclaude"
	"nestbox/internal/proc"
)

// waiting are the processes of the hook that waits, of this host.
func (m *host) waiting() (pids []int) {
	all, _ := proc.System().List()
	for _, p := range all {
		if i, err := proc.System().Get(p.PID); err == nil && !i.Ended && len(i.Args) == 3 && i.Args[1] == "hook" && i.Args[2] == "Wait" &&
			strings.HasPrefix(i.Args[0], m.home+string(filepath.Separator)) {
			pids = append(pids, p.PID)
		}
	}
	return pids
}

// The program's own hook waits in the session and wakes it for a message, idle and again
// after that turn, over a restart of the warden, with no line on the session's socket. One
// waits at a time; a session that is killed leaves none behind, and neither does the stop of
// the service.
func TestTheProgramsOwnHookWakesItsSession(t *testing.T) {
	scenario(t)
	drop := t.TempDir()
	m, records, _ := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns, c.Lines = true, true, true, true },
		nil, "NESTBOX_TEST_INBOX_DROP="+drop, "NESTBOX_TEST_QUESTION_AFTER=2s")
	m.waitEntryOnline("online", isOnline)
	m.waitSession("entry/1")
	m.confirmAtTerminal("settings", "set", "entry.deliver", `[{way = "automatic", session = "entry/1"}]`)
	one := func(when string) int {
		t.Helper()
		if !within(onlinePatience, func() bool { return len(m.waiting()) == 1 }) {
			t.Fatalf("%s: %v wait\n%s", when, m.waiting(), m.logLines("inbox."))
		}
		return m.waiting()[0]
	}
	brings := func(when, body string) {
		t.Helper()
		id := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": body})["id"].(string)
		if !within(onlinePatience, func() bool { return m.inboxState(id) == "read" }) {
			t.Fatalf("%s: the message is %s\n%s", when, m.inboxState(id), m.logLines("inbox."))
		}
	}
	first := one("at the start")
	brings("idle", "the build is red")
	if next := one("after the turn"); next == first {
		t.Error("the hook that woke the session goes on")
	}
	if err := syscall.Kill(m.wardenPID(), syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	m.waitEntryOnline("online with the next warden", isOnline)
	brings("after a restart of the warden", "it is green")
	if lines := m.logLines("was given a line"); strings.Count(lines, `"unseen":true`) != 2 || strings.Contains(lines, `"unseen":false`) {
		t.Errorf("how the lines went:\n%s", lines)
	}

	left := one("before the kill")
	hook, err := proc.System().Get(left)
	if err != nil {
		t.Fatal(err)
	}
	above, err := proc.System().Get(hook.PPID) // the session itself, no shell between
	if srv := m.services(records); err != nil || above.PPID != srv[len(srv)-1].PID {
		t.Fatalf("the hook is below %d %q (%v)", above.PID, above.Args, err)
	}
	if err := syscall.Kill(above.PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !within(onlinePatience, func() bool { return !alive(left) }) {
		t.Errorf("the hook of a session that was killed waits on: %v", m.waiting())
	}
	if !within(onlinePatience, func() bool { // a look at the processes finds the session's gone
		id := dropMessage(t, drop, map[string]any{"nestbox": true, "to": "entry", "body": "to nobody"})["id"].(string)
		return strings.Contains(m.command("inbox", "read", id, "--json").stdout, `"when_open"`)
	}) {
		t.Errorf("a message for the killed session does not wait until it is open:\n%s", m.command("inbox").stdout)
	}
	m.stopSystemService()
	if !within(commandTime, func() bool { return len(m.waiting()) == 0 }) {
		t.Errorf("after the stop of the service %v wait", m.waiting())
	}
}
