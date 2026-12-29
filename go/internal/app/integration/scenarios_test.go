package integration

import (
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"testing"

	"nestbox/internal/proc"
)

// The system service starts the keeper, the keeper the warden, and status answers
// in text and in JSON, with what the status file holds.
func TestTheSystemServiceStartsTheWardenAndStatusAnswersInTextJSONAndTheStatusFile(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	doc := m.waitStatus()
	host, _ := doc["host"].(string)
	if host == "" {
		t.Fatalf("status names no host: %v", doc["host"])
	}
	if _, ok := doc["summary"].(string); !ok {
		t.Errorf("status has no summary: %v", doc)
	}
	if _, ok := doc["folders"].([]any); !ok {
		t.Errorf("status has no folder list: %v", doc)
	}

	text := m.command("status")
	if text.code != 0 || !strings.Contains(text.stdout, host) || !strings.Contains(text.stdout, "FOLDER") ||
		strings.Contains(text.stdout+text.stderr, "more:") {
		t.Errorf("status in text:\n%s", text)
	}
	if full := m.command("status", "-v"); full.code != 0 || !strings.Contains(full.stdout, "keeper") {
		t.Errorf("the full status in text:\n%s", full)
	}

	// The status file is the answer with --verbose; it is written at start.
	var whole map[string]any
	if r := m.command("status", "--json", "--verbose"); r.code != 0 || json.Unmarshal([]byte(r.stdout), &whole) != nil {
		t.Fatalf("status --json --verbose: %s", r)
	}
	file := m.statusFile()
	if got, want := keys(file), keys(whole); !slices.Equal(got, want) {
		t.Errorf("the status file has %q, the answer %q", got, want)
	}
	for _, k := range []string{"schema", "host", "nestbox_version", "zone"} {
		if file[k] != whole[k] || whole[k] == nil {
			t.Errorf("%s: the status file says %v, the answer %v", k, file[k], whole[k])
		}
	}
	fi, err := os.Stat(m.data("run", "status.json"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("status file mode %v, %v; want 0600", fi.Mode().Perm(), err)
	}
}

// The warden is killed; the keeper starts it again, the system service process
// stays, and status answers again.
func TestTheKeeperStartsTheWardenAgainWhenItIsKilled(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	var first int
	if !eventually(func() bool { first = m.wardenPID(); return first != 0 }) {
		t.Fatal("no warden process under the system service")
	}
	keeper := m.systemServicePID()
	if err := syscall.Kill(first, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	var second int
	if !eventually(func() bool { second = m.wardenPID(); return second != 0 && second != first }) {
		t.Fatalf("the warden was not started again\n%s", m.systemServiceOutput())
	}
	m.waitStatus()
	if m.systemServicePID() != keeper || !slices.ContainsFunc(m.group(), func(p proc.Info) bool { return p.PID == keeper }) {
		t.Error("the system service process did not stay")
	}
}

// The system service is stopped with SIGTERM (launchd, systemd) or SIGINT; the
// keeper stops the warden and exits cleanly, nothing of the host is left
// running, and a command then says the warden is not running.
func TestTheSystemServiceStopsOnASignalAndLeavesNothingRunning(t *testing.T) {
	scenario(t)
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			t.Parallel()
			m := newHost(t, under)
			m.startSystemService()
			m.waitStatus()
			var warden int
			if !eventually(func() bool { warden = m.wardenPID(); return warden != 0 }) {
				t.Fatal("no warden process under the system service")
			}
			if err := m.signalSystemService(sig); err != nil {
				t.Fatalf("the system service process exited with %v\n%s", err, m.systemServiceOutput())
			}
			if !eventually(func() bool { return len(m.group()) == 0 }) {
				t.Fatalf("still running after the system service stopped: %v", pids(m.group()))
			}
			r := m.command("status")
			if r.code != 4 || !strings.Contains(r.stderr, "not running") {
				t.Errorf("status with the system service stopped:\n%s", r)
			}
		})
	}
}

// A hook event with no warden is spooled and the session goes on; once
// the warden is up, it takes the spooled signal (and removes the file once
// handed on) and the hook program reaches it directly, spooling nothing.
func TestAHookEventWithNoWardenIsSpooledAndReachesTheWardenOnceItIsUp(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	r := m.run(`{"session_id":"s-1","hook_event_name":"Stop"}`, nil, "hook", "Stop")
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("the hook with no warden:\n%s", r)
	}
	spooled := m.spooled()
	if len(spooled) != 1 || !strings.HasSuffix(spooled[0], ".json") {
		t.Fatalf("spool %q; want the one signal", spooled)
	}
	b, err := os.ReadFile(m.data("run", "spool", spooled[0]))
	var sig map[string]any
	if err != nil || json.Unmarshal(b, &sig) != nil || sig["event"] != "Stop" || sig["id"] == "" {
		t.Fatalf("spooled signal %s (%v)", b, err)
	}

	m.startSystemService()
	m.waitStatus()
	if !eventually(func() bool { return len(m.spooled()) == 0 }) {
		t.Fatalf("the warden did not take the spooled signal: %q", m.spooled())
	}
	r = m.run(`{"session_id":"s-1","hook_event_name":"Stop"}`, nil, "hook", "Stop")
	if r.code != 0 || r.stdout != "" {
		t.Fatalf("the hook with the warden up:\n%s", r)
	}
	if got := m.spooled(); len(got) != 0 {
		t.Errorf("the hook spooled again with the warden up: %q", got)
	}
}

// The tool process lists nestbox's tools by the service's role, the one that
// proposes changes only in the entry and the rest alike, those that answer a
// session's own change among them; started outside any
// session of a service it relays a call and answers with the warden's
// refusal and where it can be done; with no warden it answers why.
func TestTheToolProcessListsToolsByRoleAndAnswersEveryCallWithAReason(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`
	call := `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"status_show","arguments":{}}}`

	entry := toolNames(t, m.toolSession("entry", list)[1])
	folder := toolNames(t, m.toolSession("folder", list)[1])
	const propose = "changes_propose"
	if !slices.Contains(entry, propose) || slices.Contains(folder, propose) {
		t.Errorf("%s: in the entry %v, in a folder %v; want the entry only", propose, slices.Contains(entry, propose), slices.Contains(folder, propose))
	}
	rest := slices.DeleteFunc(slices.Clone(entry), func(n string) bool { return n == propose })
	if !slices.Equal(rest, folder) {
		t.Errorf("the entry's other tools %v, a folder's %v; want the same", rest, folder)
	}
	for _, n := range []string{"status_show", "changes_confirm", "changes_reject"} {
		if !slices.Contains(folder, n) {
			t.Errorf("a folder has no %s: %v", n, folder)
		}
	}

	// No data location yet: the call is answered, not failed.
	text, isErr := toolText(t, m.toolSession("folder", call)[2])
	if !isErr || !strings.Contains(text, "not installed") {
		t.Errorf("a call with nothing installed: error %v, %q", isErr, text)
	}

	m.startSystemService()
	m.waitStatus()
	text, isErr = toolText(t, m.toolSession("entry", call)[2])
	if !isErr || !strings.Contains(text, "session nestbox started") {
		t.Errorf("a call from outside any session of a service: error %v, %q", isErr, text)
	}

	m.stopSystemService()
	text, isErr = toolText(t, m.toolSession("folder", call)[2])
	if !isErr || !strings.Contains(text, "not running") {
		t.Errorf("a call with the warden stopped: error %v, %q", isErr, text)
	}
}

// An event of a code a newer nestbox stored (as after a rollback) is shown
// by the events listing and status as it is stored, and nothing fails.
func TestAnEventOfACodeANewerVersionStoredIsShownByTheCommands(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantForeignEvent(t, m.home, "future_thing", "Something new happened.")
	m.startSystemService()
	doc := m.waitStatus()

	r := m.command("events", "--json", "--verbose")
	var listed struct {
		Events []map[string]any `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &listed) != nil {
		t.Fatalf("events --json:\n%s", r)
	}
	// The host may raise events of its own (a nearly full disk, say): only
	// the planted one is looked at.
	var planted []map[string]any
	for _, e := range listed.Events {
		if e["code"] == "future_thing" {
			planted = append(planted, e)
		}
	}
	if len(planted) != 1 || planted[0]["kind"] != "action" || planted[0]["what"] != "Something new happened." {
		t.Fatalf("events %v", listed.Events)
	}
	inStatus := 0
	evs, _ := doc["events"].([]any)
	for _, e := range evs {
		if path(e, "code") == "future_thing" {
			inStatus++
		}
	}
	if inStatus != 1 {
		t.Errorf("status events %v", doc["events"])
	}
	// The status shows the code and its words; the events list its text.
	if text := m.command("status"); text.code != 0 || !strings.Contains(text.stdout, "future_thing  future thing") {
		t.Errorf("status in text:\n%s", text)
	}
	if text := m.command("events"); text.code != 0 || !strings.Contains(text.stdout, "Something new happened") {
		t.Errorf("events in text:\n%s", text)
	}
}

// toolNames are the names of a tools/list answer, sorted.
func toolNames(t *testing.T, answer map[string]any) []string {
	t.Helper()
	tools, ok := path(answer, "result", "tools").([]any)
	if !ok {
		t.Fatalf("tools/list answered %v", answer)
	}
	var names []string
	for _, tool := range tools {
		if n, ok := path(tool, "name").(string); ok {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	return names
}

// toolText is a tools/call answer's text and whether it is an error.
func toolText(t *testing.T, answer map[string]any) (string, bool) {
	t.Helper()
	content, ok := path(answer, "result", "content").([]any)
	if !ok || len(content) == 0 {
		t.Fatalf("tools/call answered %v", answer)
	}
	text, _ := path(content[0], "text").(string)
	isErr, _ := path(answer, "result", "isError").(bool)
	return text, isErr
}

// keys are a JSON object's member names, sorted.
func keys(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
