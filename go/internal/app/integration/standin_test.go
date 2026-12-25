package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/fakeclaude"
)

// The scenarios of this file run the program against parts of the
// stand-in that follow a real service while it runs: the network gone and
// back, its own sign-in refused, another account, and sessions that
// outlive a service killed alone.

// steerAs rewrites the stand-in's control file with c as it is, its login
// included; later runs, and the running services, follow it.
func steerAs(t *testing.T, m *host, records string, c fakeclaude.Control) {
	t.Helper()
	c.RecordDir = records
	b := m.p.claudeControl(t, c)
	path := filepath.Join(m.home, "claude", "control.json")
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		t.Fatal(err)
	}
}

// signedIn is a claude.ai login of the account email.
func signedIn(email string) map[string]any {
	return map[string]any{"loggedIn": true, "authMethod": "claude.ai", "email": email, "orgId": "org-1"}
}

// waitLoginRead waits until the warden has read the login valid: the
// account it records is the one signed in now.
func (m *host) waitLoginRead() {
	m.t.Helper()
	if !eventually(func() bool {
		doc, _, ok := m.statusJSON()
		logins, _ := path(doc, "host", "logins").([]any)
		return ok && len(logins) == 1 && path(logins[0], "state") == "valid"
	}) {
		m.t.Fatalf("the login was never read valid\n%s", m.logLines("login"))
	}
}

// registered: online from the service's own lines, not only from the probe
// while nothing of its text can be read yet.
func registered(e map[string]any) bool { return isOnline(e) && e["limited"] == false }

// fastJudge makes the warden judge the services and probe the backend
// every few seconds rather than every half minute.
var fastJudge = []string{"NESTBOX_TEST_WARDEN_TIMER_SCALE=0.1", "NESTBOX_TEST_KEEPER_TIMER_SCALE=0.1"}

// A running service whose own sign-in the backend refuses writes the 401
// line and stops, and so does each start after it: the line makes the
// warden read the login at once, which is no longer valid, so the entry
// needs action for the login with one event, and the services are held
// rather than started again and again.
func TestAServiceRefusedItsSignInMakesTheLoginReadAndTheEntryNeedsAction(t *testing.T) {
	scenario(t)
	c := fakeclaude.Control{Auth: signedIn("a@example.com"), Service: fakeclaude.Service{Register: true}}
	m, records := claudeHost(t, c, fastJudge...)
	m.waitEntryOnline("online", registered)
	m.waitLoginRead()
	c.Auth = map[string]any{"loggedIn": false, "authMethod": "none"}
	c.Service.AuthFailed = true
	steerAs(t, m, records, c)
	m.waitEntryOnline("needing action for the login", func(e map[string]any) bool {
		return e["state"] == "needs_action" && e["reason"] == "login_invalid"
	})
	if n := len(m.openEvents("login_invalid")); n != 1 {
		t.Fatalf("%d login_invalid events open, want 1\n%s", n, m.logLines("login", "online.cause"))
	}
	runs := len(m.services(records))
	if within(5*time.Second, func() bool { return len(m.services(records)) > runs }) {
		t.Fatalf("a held entry was started again: %d runs, then %d", runs, len(m.services(records)))
	}
	m.stopSystemService()
}

// From 2.1.340 a running service stops with its text when the host signs in
// to another account. The warden reads the login, records the change with
// one account_changed event, holds nothing, and the entry's next service
// runs on the new account.
func TestAnotherAccountStopsTheServiceAndTheNextOneRunsWithTheChangeRecorded(t *testing.T) {
	scenario(t)
	c := fakeclaude.Control{Auth: signedIn("a@example.com"), Service: fakeclaude.Service{Register: true}}
	m, records := claudeHost(t, c, fastJudge...)
	m.waitEntryOnline("online", registered)
	m.waitLoginRead()
	runs := len(m.services(records))
	c.Auth = signedIn("b@example.com")
	steerAs(t, m, records, c)
	if !within(onlinePatience, func() bool { return len(m.services(records)) > runs }) {
		t.Fatalf("the entry's service was not started again after it stopped\n%s", m.systemServiceOutput())
	}
	m.waitEntryOnline("online on the new account", isOnline)
	if !within(onlinePatience, func() bool { return len(m.openEvents("account_changed")) == 1 }) {
		t.Fatalf("no account_changed event: %v\n%s", m.recordedEvents("account_changed"), m.logLines("login"))
	}
	if n := len(m.openEvents("login_invalid")); n != 0 {
		t.Fatalf("an account change opened login_invalid")
	}
	m.stopSystemService()
}

// While the network is gone the service prints its Reconnecting line and
// the probe fails: the entry is down as unreachable and its service is not
// restarted. Once both are back the service prints its Reconnected line
// and the entry is online again with the same service, and no event opened
// for so short a loss.
func TestWhileTheNetworkIsGoneTheEntryIsDownAndItsServiceIsKeptUntilItReconnects(t *testing.T) {
	scenario(t)
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(probe, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := fakeclaude.Control{Service: fakeclaude.Service{Register: true}}
	m, records := claudeHost(t, c, append([]string{"NESTBOX_TEST_PROBE=file:" + probe}, fastJudge...)...)
	m.waitEntryOnline("online", registered)
	runs := m.services(records)
	pid := runs[len(runs)-1].PID

	if err := os.WriteFile(probe, []byte("fail\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Service.Offline = true
	steer(t, m, records, c)
	m.waitEntryOnline("down as unreachable", func(e map[string]any) bool {
		return e["state"] == "down" && e["reason"] == "unreachable"
	})
	// Several judgements while it is down: the service is kept.
	if within(10*time.Second, func() bool { return len(m.services(records)) > len(runs) }) || syscall.Kill(pid, 0) != nil {
		t.Fatalf("the service was restarted while the network was gone\n%s", m.systemServiceOutput())
	}

	if err := os.WriteFile(probe, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Service.Offline = false
	steer(t, m, records, c)
	m.waitEntryOnline("online again", isOnline)
	if n := len(m.services(records)); n != len(runs) || syscall.Kill(pid, 0) != nil {
		t.Fatalf("the service that reconnected by itself was replaced: %d runs, %d before", n, len(runs))
	}
	m.noEventOpen()
	m.stopSystemService()
}

// A network loss longer than Claude Code waits: the stand-in gives up the way
// that drops its environment (Claude Code 2.1.345), after which its next
// start is a new computer. The warden stops it normally before that, by the
// time its own status line gives, holds it with no start while the probe
// fails, and starts it once the probe
// succeeds: it registers again as the same environment, the restart is
// network_recovered, and no folder_new_computer is recorded.
func TestALongNetworkLossKeepsTheEntryTheSameComputer(t *testing.T) {
	scenario(t)
	probe := filepath.Join(t.TempDir(), "probe")
	if err := os.WriteFile(probe, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := fakeclaude.Control{Service: fakeclaude.Service{Register: true, Pointer: true}}
	m, records := claudeHost(t, c, append([]string{"NESTBOX_TEST_PROBE=file:" + probe}, fastJudge...)...)
	// The probe every 5 s, from the warden's next start.
	m.confirmAtTerminal("settings", "set", "online.probe_interval", "5s")
	m.stopSystemService()
	m.startSystemService()
	m.waitEntryOnline("online", registered)

	// At fastJudge's scale the warden stops it once its Reconnecting line says
	// about 50 s disconnected, the probe failing; the stand-in would give up
	// after 90 s.
	if err := os.WriteFile(probe, []byte("fail\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Service.Offline, c.Service.GiveUpAfterMS, c.Service.GiveUpDrops = true, 90_000, true
	steer(t, m, records, c)
	var runs int
	if !within(80*time.Second, func() bool {
		rs := m.services(records)
		runs = len(rs)
		return syscall.Kill(rs[len(rs)-1].PID, 0) != nil
	}) {
		t.Fatalf("the entry's service was not stopped while the network was gone\n%s", m.logLines("online"))
	}
	m.waitEntryOnline("down as unreachable", func(e map[string]any) bool {
		return e["state"] == "down" && e["reason"] == "unreachable"
	})
	if within(10*time.Second, func() bool { return len(m.services(records)) > runs }) {
		t.Fatalf("started while the network was gone\n%s", m.systemServiceOutput())
	}

	if err := os.WriteFile(probe, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c.Service.Offline, c.Service.GiveUpAfterMS, c.Service.GiveUpDrops = false, 0, false
	steer(t, m, records, c)
	m.waitEntryOnline("online again after the network came back", func(e map[string]any) bool {
		return registered(e) && path(e, "last_restart", "reason") == "network_recovered"
	})
	if ev := m.recordedEvents("folder_new_computer"); len(ev) != 0 {
		t.Fatalf("the entry came back as a new computer: %v", ev)
	}
	m.stopSystemService()
}

// A service killed alone, not its group, leaves its session running, as a
// real one does; the keeper ends the service's whole group, so the
// session does not outlive it, and starts the service again.
func TestASessionLeftByAServiceKilledAloneIsEndedWithItsGroup(t *testing.T) {
	scenario(t)
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Outlive = true, true }, nil)
	m.waitEntryOnline("online", registered)
	pid, id := liveService(t, m, records, session, "")
	var child int
	if !within(commandTime, func() bool { child = sessionProcess(id); return child != 0 }) {
		t.Fatalf("no session process of %s", id)
	}
	runs := len(m.services(records))
	_ = syscall.Kill(pid, syscall.SIGKILL)
	if !within(commandTime, func() bool { return syscall.Kill(child, 0) != nil || zombie(child) }) {
		t.Fatalf("the session %d of the killed service %d still runs", child, pid)
	}
	if !within(onlinePatience, func() bool { return len(m.services(records)) > runs }) {
		t.Fatalf("the killed service was not started again\n%s", m.systemServiceOutput())
	}
	m.waitEntryOnline("online again", isOnline)
	m.stopSystemService()
}

// sessionProcess is the process id of the stand-in session with the
// backend id id, 0 when none runs.
func sessionProcess(id string) int {
	out, err := exec.Command("ps", "-A", "-o", "pid=,args=").Output()
	if err != nil {
		return 0
	}
	for _, l := range strings.Split(string(out), "\n") {
		f := strings.Fields(l)
		if len(f) > 2 && strings.Contains(l, "--session-id "+id) && !strings.Contains(l, "remote-control") {
			pid, _ := strconv.Atoi(f[0])
			return pid
		}
	}
	return 0
}

// A turn that is interrupted fires no Stop; its end shows only in the
// transcript copy the service names in its debug log. A start option
// confirmed during it waits while the entry is busy, and the entry's
// service restarts with it once the copy shows the turn's end.
func TestARestartWaitsForAnInterruptedTurnWhoseEndShowsOnlyInTheTranscriptCopy(t *testing.T) {
	scenario(t)
	m, records, session := turnsHost(t)
	m.waitEntryOnline("online", registered)
	pid, _ := liveService(t, m, records, session, "")
	runs := len(m.services(records))
	ask(t, session, pid, "interrupted.cut", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	m.confirmAtTerminal("settings", "set", "defaults.capacity", "3")
	restarted := func() bool {
		r := m.services(records)
		return len(r) > runs && hasArgs(r[len(r)-1], "--capacity", "3")
	}
	if within(3*time.Second, restarted) {
		t.Fatal("the entry restarted while its turn was under way")
	}
	if !within(onlinePatience, restarted) {
		t.Fatalf("the entry was not restarted after the interrupted turn: %+v\n%s", m.services(records),
			m.logLines("core.wait", "sessions."))
	}
	m.waitEntryOnline("online with the new option", isOnline)
	m.stopSystemService()
}

// Where Claude Code says itself what its sessions do, that decides: the entry
// whose turn was interrupted stays busy while it says so, although the
// transcript copy shows the turn's end, and restarts once it says idle.
func TestARestartWaitsUntilClaudeCodeSaysThatTheInterruptedTurnIsOver(t *testing.T) {
	scenario(t)
	var shape *fakeclaude.Session
	m, records, session := sessionHostShaped(t, func(c *fakeclaude.Session) {
		c.IDs, c.Hooks, c.Turns = true, true, true
		shape = c
	}, nil)
	m.waitEntryOnline("online", registered)
	pid, id := liveService(t, m, records, session, "")
	child := sessionProcess(id)
	says := func(status string) {
		steerAs(t, m, records, fakeclaude.Control{Auth: map[string]any{"loggedIn": true, "authMethod": "claude.ai"},
			Service: fakeclaude.Service{Register: true, Session: shape},
			Agents:  `[{"pid":` + strconv.Itoa(child) + `,"kind":"interactive","status":"` + status + `"}]`})
	}
	says("busy")
	runs := len(m.services(records))
	ask(t, session, pid, "interrupted.cut", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`)
	m.confirmAtTerminal("settings", "set", "defaults.capacity", "3")
	restarted := func() bool {
		r := m.services(records)
		return len(r) > runs && hasArgs(r[len(r)-1], "--capacity", "3")
	}
	if within(20*time.Second, restarted) {
		t.Fatal("the entry restarted while Claude Code said that its session is busy")
	}
	says("idle")
	if !within(onlinePatience, restarted) {
		t.Fatalf("the entry was not restarted once its session was idle: %+v\n%s", m.services(records),
			m.logLines("core.wait", "sessions."))
	}
	m.waitEntryOnline("online with the new option", isOnline)
	m.stopSystemService()
}
