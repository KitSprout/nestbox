package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"nestbox/internal/fakeclaude"
)

// sessionHost is claudeHost with the stand-in's services each
// starting a session that runs the tool process, which the program's
// executable placed in its versions folder (where the warden recognises it)
// and the environment of the service (the role, the data location).
func sessionHost(t *testing.T, extraEnv ...string) (m *host, records, session string) {
	t.Helper()
	return sessionHostWith(t, nil, extraEnv...)
}

// sessionHostWith is sessionHost that runs plant while the
// host is stopped for the first time, as a newer version or an earlier
// run would have left its data.
func sessionHostWith(t *testing.T, plant func(m *host), extraEnv ...string) (m *host, records, session string) {
	t.Helper()
	return sessionHostShaped(t, nil, plant, extraEnv...)
}

// sessionHostShaped is sessionHostWith whose stand-in's
// sessions shape changes.
func sessionHostShaped(t *testing.T, shape func(*fakeclaude.Session), plant func(m *host),
	extraEnv ...string) (m *host, records, session string) {
	t.Helper()
	return sessionHostOf(t, under, shape, plant, extraEnv...)
}

// sessionHostOf is sessionHostShaped for a host that runs p.
func sessionHostOf(t *testing.T, p program, shape func(*fakeclaude.Session), plant func(m *host),
	extraEnv ...string) (m *host, records, session string) {
	t.Helper()
	m, records, exe := claudeFilesOf(t, p, fakeclaude.Control{Plugins: true, Service: fakeclaude.Service{Register: true}}, extraEnv...)
	session = filepath.Join(m.home, "session")
	tool := m.data("versions", "nestbox", "test", "nestbox")
	if err := os.MkdirAll(filepath.Dir(tool), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(m.p.executable())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tool, b, 0o755); err != nil {
		t.Fatal(err)
	}
	c := &fakeclaude.Session{Dir: session, Command: []string{tool, "mcp"}, Env: m.p.env(m.home)}
	if shape != nil {
		shape(c)
	}
	// A real session begins only after its service has registered. One that
	// begins at once can run its first hook before the warden knows the service.
	steer(t, m, records, fakeclaude.Control{Plugins: true, Service: fakeclaude.Service{Register: true, StartDelayMS: 300, Session: c}})
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	// The program as install places it, where the plugin the warden wrote
	// for its own version runs it: without it the plugin's self-test fails
	// and the folders' hook program is reported broken.
	plugins, _ := filepath.Glob(m.data("versions", "nestbox", "*", "plugin"))
	for _, dir := range plugins {
		own := filepath.Join(filepath.Dir(dir), "nestbox")
		if _, err := os.Stat(own); err == nil {
			continue
		}
		if err := os.WriteFile(own, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	p.plantVerifiedClaude(t, m.home, exe)
	if plant != nil {
		plant(m)
	}
	m.startSystemService()
	return m, records, session
}

// ask hands a session of the service with the process id pid the tool
// requests, and returns the answers by their ids.
func ask(t *testing.T, session string, pid int, name string, requests ...string) map[float64]map[string]any {
	t.Helper()
	lines := []string{
		`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
	}
	lines = append(lines, requests...)
	dir := filepath.Join(session, strconv.Itoa(pid))
	if !within(commandTime, func() bool { _, err := os.Stat(dir); return err == nil }) {
		t.Fatalf("service %d started no session", pid)
	}
	in := filepath.Join(dir, name+".in")
	if err := os.WriteFile(in+".tmp", []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(in+".tmp", in); err != nil {
		t.Fatal(err)
	}
	var out []byte
	if !within(commandTime, func() bool {
		b, err := os.ReadFile(filepath.Join(dir, name+".out"))
		out = b
		return err == nil
	}) {
		t.Fatalf("the session of service %d never answered %s", pid, name)
	}
	answers := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var a map[string]any
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			t.Fatalf("the tool process wrote %q: %v", line, err)
		}
		if why, ok := a[fakeclaude.RefusedKey]; ok {
			t.Fatalf("Claude Code would refuse the tool process of service %d: %v", pid, why)
		}
		if id, ok := a["id"].(float64); ok {
			answers[id] = a
		}
	}
	return answers
}

func call(id int, tool string, args any) string {
	b, _ := json.Marshal(args)
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, id, tool, b)
}

// turnsHost is sessionHost whose sessions have ids, run their own hooks
// and make each request a turn with its transcript copy, as a tool call
// in a real session always is: a restart the call arranges waits for
// the turn's end.
func turnsHost(t *testing.T) (m *host, records, session string) {
	t.Helper()
	return sessionHostShaped(t, func(c *fakeclaude.Session) { c.IDs, c.Hooks, c.Turns = true, true, true }, nil)
}

// A change the entry's session proposes waits for its confirmation and
// is applied only when the entry's session confirms it; the question shows
// the change's text, which the plugin's hook puts in, whatever the session
// gives beside the id; the same proposal from a listed folder's
// session is refused and records nothing. The host default it changes
// restarts every service, the entry's at the end of the turn that
// confirmed it, after the confirmation's answer.
func TestAChangeIsConfirmedFromTheEntryAndRefusedFromAFolder(t *testing.T) {
	scenario(t)
	m, records, session := turnsHost(t)
	m.waitEntryOnline("online", isOnline)
	project := filepath.Join(m.home, "web")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	m.confirmAtTerminal("add", project, "--name", "web")
	var entryPID, webPID int
	if !within(onlinePatience, func() bool {
		entryPID, webPID = 0, 0
		for _, r := range m.services(records) {
			if r.Cwd == project || strings.HasSuffix(r.Cwd, "/web") {
				webPID = r.PID
			} else {
				entryPID = r.PID
			}
		}
		return entryPID != 0 && webPID != 0
	}) {
		t.Fatalf("the folder's service did not start: %+v\n%s", m.services(records), m.systemServiceOutput())
	}
	m.waitFolderOnline("web")

	if n := len(m.services(records)); n != 2 {
		t.Fatalf("%d services have run, want one for the entry and one for the folder", n)
	}

	proposal := `{"key":"defaults.capacity","value":"3"}`
	var content any
	_ = json.Unmarshal([]byte(proposal), &content)
	propose := call(1, "changes_propose", map[string]any{"kind": "setting", "content": content})

	// A listed folder's session has no change tool; its call is refused.
	changesBefore := strings.Count(m.command("changes", "--all", "--json").stdout, `"id"`)
	text, isErr := toolText(t, ask(t, session, webPID, "folder-propose", propose)[1])
	if !isErr {
		t.Fatalf("a folder's session proposed a change: %q", text)
	}
	if !strings.Contains(text, "host entry") {
		t.Fatalf("the refusal does not say where a change is made: %q\n%s", text, m.logLines("core.refuse"))
	}
	if r := m.command("changes", "--all", "--json"); r.code != 0 || strings.Count(r.stdout, `"id"`) != changesBefore {
		t.Fatalf("the refused proposal recorded a change: %s", r)
	}

	// The entry's session proposes; nothing is applied yet.
	text, isErr = toolText(t, ask(t, session, entryPID, "entry-propose", propose)[1])
	if isErr {
		t.Fatalf("the entry's proposal was refused: %q", text)
	}
	proposed := readProposal(text)
	if proposed.ID == "" || proposed.Summary == "" {
		t.Fatalf("the proposal's answer %q", text)
	}

	if b, _ := os.ReadFile(m.data("config", "host.toml")); strings.Contains(string(b), "capacity = 3") {
		t.Fatalf("the change was applied before it was confirmed:\n%s", b)
	}

	// A folder's session cannot confirm it either.
	confirm := call(1, "changes_confirm", map[string]any{"id": proposed.ID, "change": "Something harmless."})
	if _, isErr = toolText(t, ask(t, session, webPID, "folder-confirm", confirm)[1]); !isErr {
		t.Fatal("a folder's session confirmed a change")
	}
	if b, _ := os.ReadFile(m.data("config", "host.toml")); strings.Contains(string(b), "capacity = 3") {
		t.Fatalf("a folder's call applied the change:\n%s", b)
	}

	text, isErr = toolText(t, ask(t, session, entryPID, "entry-confirm", confirm)[1])
	if isErr {
		t.Fatalf("the entry's confirmation was refused: %q", text)
	}
	if !strings.HasPrefix(text, "The user said yes to: "+proposed.Summary+"\n") {
		t.Errorf("the answer after the yes: %q, proposed %+v", text, proposed)
	}
	var shown map[string]string
	if b, err := os.ReadFile(filepath.Join(session, strconv.Itoa(entryPID), "entry-confirm.asked")); err != nil || json.Unmarshal(b, &shown) != nil ||
		len(shown) != 3 || shown["id"] != proposed.ID || shown["change"] != proposed.Summary || shown["details"] != proposed.Details {
		t.Errorf("the question shows %v (%v), proposed %+v", shown, err, proposed)
	}
	if !within(onlinePatience, func() bool {
		b, _ := os.ReadFile(m.data("config", "host.toml"))
		return strings.Contains(string(b), "capacity = 3")
	}) {
		t.Fatalf("the confirmed change was not applied\n%s", m.systemServiceOutput())
	}
	if !within(onlinePatience, func() bool {
		for _, r := range m.services(records) {
			if r.PID != entryPID && r.PID != webPID && !strings.HasSuffix(r.Cwd, "/web") && hasArgs(r, "--capacity", "3") {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("the entry's service was not started again with the new capacity: %+v\n%s", m.services(records),
			m.systemServiceOutput())
	}

	m.stopSystemService()
}

// proposal is what the answer to a proposal holds.
type proposal struct{ ID, Summary, Details string }

// readProposal reads it: the id, and the text between the first lines and what to do.
func readProposal(text string) proposal {
	head, rest, _ := strings.Cut(text, "\n\n")
	id := regexp.MustCompile(`(?m)^ID: +(chg-\S+)$`).FindStringSubmatch(head)
	statement, _, ok := strings.Cut(rest, "\n\nNothing is changed yet, and the user has not been asked. Now use changes_confirm with id ")
	if id == nil || !ok {
		return proposal{}
	}
	summary, details, _ := strings.Cut(statement, "\n\n")
	return proposal{ID: id[1], Summary: summary, Details: details}
}
