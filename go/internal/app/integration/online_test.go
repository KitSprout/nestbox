package integration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"nestbox/internal/api"
	"nestbox/internal/clock"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/app"
	"nestbox/internal/docgen"
	"nestbox/internal/fakeclaude"
	"nestbox/internal/status"
)

// claudeHost is a host whose verified Claude Code is the stand-in,
// steered by c: the system service is started once so the warden makes its
// database, stopped, the stand-in recorded as the verified version, and
// started again. The host entry's service then runs the stand-in, and the warden
// answers commands.
func claudeHost(t *testing.T, c fakeclaude.Control, extraEnv ...string) (*host, string) {
	t.Helper()
	m, records, exe := claudeFiles(t, c, extraEnv...)
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	m.startSystemService()
	m.waitStatus()
	return m, records
}

// claudeFiles makes a host with the stand-in Claude Code and its control
// file in place, the system service not started.
func claudeFiles(t *testing.T, c fakeclaude.Control, extraEnv ...string) (m *host, records, exe string) {
	t.Helper()
	return claudeFilesOf(t, under, c, extraEnv...)
}

// claudeFilesOf is claudeFiles for a host that runs p.
func claudeFilesOf(t *testing.T, p program, c fakeclaude.Control, extraEnv ...string) (m *host, records, exe string) {
	t.Helper()
	m = newHost(t, p)
	m.extraEnv = extraEnv
	dir := filepath.Join(m.home, "claude")
	records = filepath.Join(m.home, "records")
	for _, d := range []string{dir, records} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	exe = filepath.Join(dir, "claude")
	placeProgram(t, fakeClaude, exe)
	c.RecordDir = records
	fakeclaude.CheckViolations(t, records)
	if c.Auth == nil && c.AuthRaw == "" {
		// An installed host has a claude.ai login.
		c.Auth = map[string]any{"loggedIn": true, "authMethod": "claude.ai"}
	}
	ctl := m.p.claudeControl(t, c)
	if err := os.WriteFile(filepath.Join(dir, "control.json"), ctl, 0o600); err != nil {
		t.Fatal(err)
	}
	return m, records, exe
}

// placeProgram puts the executable src at dst: a hard link where it can,
// else a copy. macOS checks each new executable file the first time it
// runs, one at a time; on a loaded machine with every scenario running its
// own copies that check delayed a service's start by 30 to 40 s, past the
// scenarios' patience. A link is the same file, checked once.
func placeProgram(t *testing.T, src, dst string) {
	t.Helper()
	if os.Link(src, dst) == nil {
		return
	}
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// services lists the stand-in's service runs, oldest first by pid order of
// their records, and adopts their process groups, so the host ends them
// if the keeper did not.
func (m *host) services(records string) []fakeclaude.Record {
	var out []fakeclaude.Record
	for _, r := range m.p.claudeRecords(m.t, records) {
		if len(r.Args) > 0 && r.Args[0] == "remote-control" && !slices.Contains(r.Args, "--help") {
			out = append(out, r)
			m.mu.Lock()
			if !slices.Contains(m.pgids, r.PGID) {
				m.pgids = append(m.pgids, r.PGID)
			}
			m.mu.Unlock()
		}
	}
	return out
}

// entry is the host entry's folder in a status document.
func entry(doc map[string]any) map[string]any { return folderStatus(doc, "entry") }

// folderStatus is the status of the folder with the short name short.
func folderStatus(doc map[string]any, short string) map[string]any {
	folders, _ := doc["folders"].([]any)
	for _, f := range folders {
		if m, ok := f.(map[string]any); ok && m["folder"] == short {
			return m
		}
	}
	return nil
}

// waitFolderOnline waits until the folder is online in the status. A
// session of a real service begins only after the service registered;
// the stand-in starts its session at once, so a scenario that hands a
// folder's session a hook or a tool call waits for this first: before
// it, the warden may not yet know the service the keeper just started.
func (m *host) waitFolderOnline(short string) {
	m.t.Helper()
	var last map[string]any
	if !eventually(func() bool {
		doc, _, ok := m.statusJSON()
		last = folderStatus(doc, short)
		return ok && last != nil && isOnline(last)
	}) {
		m.t.Fatalf("the folder %s was never online; last %v\n%s", short, last, m.systemServiceOutput())
	}
}

// waitEntry waits until the entry's status satisfies cond and returns it.
func (m *host) waitEntry(what string, cond func(map[string]any) bool) map[string]any {
	m.t.Helper()
	var last map[string]any
	if !eventually(func() bool {
		doc, _, ok := m.statusJSON()
		last = entry(doc)
		return ok && last != nil && cond(last)
	}) {
		m.t.Fatalf("the entry was never %s; last %v\n%s", what, last, m.systemServiceOutput())
	}
	return last
}

func isOnline(e map[string]any) bool { return e["state"] == "online" }

// A service is force-quit; the keeper starts it again at once, it registers
// and the entry is online again, the restart recorded as exited.
func TestACrashedServiceIsOnlineAgainWithTheRestartRecorded(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	first := m.services(records)
	if len(first) != 1 {
		t.Fatalf("service runs %d", len(first))
	}
	if err := syscall.Kill(first[0].PID, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	e := m.waitEntry("online after the crash, with the restart recorded", func(e map[string]any) bool {
		return isOnline(e) && path(e, "last_restart", "reason") == "exited"
	})
	_ = e
	if runs := m.services(records); len(runs) != 2 || runs[1].PID == first[0].PID {
		t.Fatalf("service runs %+v", runs)
	}
	m.stopSystemService()
}

// The warden is killed while the entry is online; its service keeps running,
// and the new warden finds it online without restarting it.
func TestServicesStayUpWhileTheWardenRestarts(t *testing.T) {
	scenario(t)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	var warden int
	if !eventually(func() bool { warden = m.wardenPID(); return warden != 0 }) {
		t.Fatal("no warden")
	}
	if err := syscall.Kill(warden, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !eventually(func() bool { w := m.wardenPID(); return w != 0 && w != warden }) {
		t.Fatal("the warden was not started again")
	}
	m.waitEntry("online after the warden restart", isOnline)
	if runs := m.services(records); len(runs) != 1 {
		t.Fatalf("the service was restarted: %d runs", len(runs))
	}
	m.stopSystemService()
}

// Drill: a service that fails at once, again and again. The keeper's delays
// space the retries (here shortened a hundredfold), never two services run
// at once, and the entry is down with the exit code as its reason.
func TestACrashLoopIsRetriedWithGrowingDelays(t *testing.T) {
	scenario(t)
	since := realClock.Now()
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{ExitAfterMS: 50, ExitCode: 1}},
		"NESTBOX_TEST_KEEPER_TIMER_SCALE=0.01")
	m.waitEntry("down with its exit code", func(e map[string]any) bool { return e["state"] == "down" && e["reason"] == "exit 1" })
	if !eventually(func() bool { return len(m.services(records)) >= 4 }) {
		t.Fatalf("the keeper retried %d times", len(m.services(records)))
	}
	m.toldAs(t, fault{since: since, folder: "entry", logged: []string{`"op":"service.exit"`, `"exit":"exit 1"`}, state: "down", reason: "exit 1"})
	// Delays of 0, 0.1, 0.3, 0.6, 1.2 and 3 s: from the fourth run on, the
	// next 3 s hold at most the fifth and the sixth (about 0.7 and 1.3 s
	// later) and perhaps the seventh. Without delays a run of 50 ms would
	// come back dozens of times in that window.
	before := len(m.services(records))
	_ = clock.Sleep(context.Background(), realClock, 3*time.Second)
	runs := m.services(records)
	if n := len(runs) - before; n > 4 {
		t.Fatalf("%d runs within 3 s after the fourth: the retries are not spaced by growing delays", n)
	}
	// Each run had ended before the next began: no run's process is alive
	// beside a later one.
	for _, r := range runs[:len(runs)-1] {
		if syscall.Kill(r.PID, 0) == nil && alive(r.PID) {
			t.Errorf("an earlier service run %d still runs", r.PID)
		}
	}
	// The record of the entry's service counts each start after the first once, also
	// those of the time in which one warden was killed and the next came up. While the
	// keeper waits for a start, that one is counted already.
	warden := m.wardenPID()
	if err := syscall.Kill(warden, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	var restarts, short, exit int
	var due bool
	if !eventually(func() bool {
		if w := m.wardenPID(); w == 0 || w == warden || len(m.services(records)) < len(runs)+1 {
			return false
		}
		before := len(m.services(records))
		restarts, short, exit, due = serviceRecord(t, m, "entry", "entry")
		return restarts >= before-1 && restarts <= len(m.services(records))
	}) {
		t.Fatalf("the record says %d restarts of %d runs", restarts, len(m.services(records)))
	}
	// The keeper tells the end of a run first and counts the restart for it then: in between
	// the record has that run as a short one, and says that its restart is due.
	counted := restarts
	if due {
		counted++
	}
	if counted-short < 0 || counted-short > 1 || exit != 1 {
		t.Errorf("%d restarts, one more due: %v, %d short runs in a row, exit code %d", restarts, due, short, exit)
	}
	// The service's log has each run once, those included that ended under the warden
	// that was killed.
	text, err := os.ReadFile(under.layout(m.home).ServiceLog("entry", "entry"))
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range m.services(records) {
		n := strings.Count(string(text), fmt.Sprintf(" pid %d ended (exit 1)\n", r.PID))
		if n > 1 || n == 0 && i < len(runs)-1 {
			t.Errorf("run %d is in the service's log %d times", i, n)
		}
	}
	m.stopSystemService()
}

// serviceRecord is what the record of a service says of its runs.
func serviceRecord(t *testing.T, m *host, kind, name string) (restarts, short, exit int, due bool) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+under.layout(m.home).DB()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.QueryRow(`SELECT restarts, short_ends, coalesce(exit_code, 0), next_start = 'due' FROM services WHERE service_kind = ? AND service_name = ?`,
		kind, name).Scan(&restarts, &short, &exit, &due); err != nil {
		t.Fatal(err)
	}
	return restarts, short, exit, due
}

// alive reports whether pid is a live process, not one waiting to be
// reaped.
func alive(pid int) bool { return syscall.Kill(pid, 0) == nil && !zombie(pid) }

// A fresh install starts the system service first and verifies Claude Code after it:
// the entry comes online without the system service being restarted.
func TestTheEntryComesOnlineWhenClaudeCodeIsVerifiedAfterTheSystemServiceStarted(t *testing.T) {
	scenario(t)
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.startSystemService()
	m.waitStatus()
	under.plantVerifiedClaude(t, m.home, exe)
	m.waitEntry("online", isOnline)
	if runs := m.services(records); len(runs) != 1 {
		t.Fatalf("service runs %d", len(runs))
	}
	m.stopSystemService()
}

// Each field of the status has a place in the default text, and each is given by the
// module it belongs to: one that is left out would read as none, or as no.
func TestEveryStatusFieldIsGivenAndHasAPlaceInTheDefaultText(t *testing.T) {
	scenario(t)
	m, _ := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}})
	m.waitEntry("online", isOnline)
	var reply struct {
		Host    map[string]any
		Folders []map[string]any
		Sources map[string]status.Source
	}
	req, err := api.NewRequest("status_show", "test", map[string]bool{"verbose": true})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.answer(req).DecodeData(&reply); err != nil {
		t.Fatal(err)
	}
	r := m.command("status", "--json", "--verbose")
	var answer map[string]any
	if err := json.Unmarshal([]byte(r.stdout), &answer); r.code != 0 || err != nil {
		t.Fatalf("%v: %s", err, r)
	}
	if out := status.Unplaced(answer); len(out) > 0 {
		t.Errorf("fields with no place in the default text: %q", out)
	}
	for _, d := range app.Declarations() {
		for _, c := range d.Commands() {
			if c.Name == "status" {
				if err := docgen.CheckJSON(c, []byte(r.stdout), true); err != nil {
					t.Error(err)
				}
			}
		}
	}
	made := map[string]bool{"schema": true, "sources": true, "events": true, "folders": true}
	for field, v := range answer {
		given, there := reply.Host[field]
		if !there && !made[field] {
			t.Errorf("no module gives %s", field)
		}
		of, isObject := v.(map[string]any)
		if in, _ := given.(map[string]any); isObject && !made[field] {
			for member := range of {
				if _, there := in[member]; !there && (member != "not_read" || field != "keeper") {
					t.Errorf("no module gives %s.%s", field, member)
				}
				_, own := reply.Sources[field+"."+member]
				if _, whole := reply.Sources[field]; !own && !whole && member != "not_read" {
					t.Errorf("%s.%s has no source", field, member)
				}
			}
		} else if _, has := reply.Sources[field]; !has && field != "schema" && field != "sources" && field != "folders" && field != "not_read" {
			t.Errorf("%s has no source", field)
		}
	}
	for i, f := range answer["folders"].([]any) {
		for field := range f.(map[string]any) {
			if _, there := reply.Folders[i][field]; !there {
				t.Errorf("no module gives %s of the folder %v", field, reply.Folders[i]["folder"])
			}
		}
	}
	// The file has the same, whole.
	if out := status.Unplaced(m.statusFile()); len(out) > 0 {
		t.Errorf("in the file: %q", out)
	}
}
