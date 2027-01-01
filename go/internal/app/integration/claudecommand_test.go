package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/api"
	"nestbox/internal/fakeclaude"
)

// openedRuns are the stand-in's runs as a session in a terminal.
func (m *host) openedRuns(records string) []fakeclaude.Record {
	m.t.Helper()
	var out []fakeclaude.Record
	for _, r := range m.p.claudeRecords(m.t, records) {
		if slices.Contains(r.Args, "--remote-control") {
			out = append(out, r)
		}
	}
	return out
}

// unwrapped is a terminal's output with its lines joined.
func unwrapped(s string) string { return strings.Join(strings.Fields(s), " ") }

// handSessions are the sessions opened by hand, of every state.
func (m *host) handSessions() []map[string]any {
	m.t.Helper()
	r := m.command("sessions", "--all", "--json", "--verbose")
	var doc struct {
		Sessions []map[string]any `json:"rows"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); r.code != 0 || err != nil {
		m.t.Fatalf("sessions: %v\n%s", err, r)
	}
	return slices.DeleteFunc(doc.Sessions, func(s map[string]any) bool { return s["kind"] != "by_hand" })
}

// nestbox claude opens Claude Code in a listed folder only: the session is
// listed while its process runs and ended after. A disabled folder is still
// listed, and with nestbox stopped the command opens Claude Code all the
// same. A command that only the version's help lists is handed on as typed,
// and no session is listed for it.
func TestNestboxClaudeOpensClaudeCodeInAListedFolder(t *testing.T) {
	scenario(t)
	open := filepath.Join(t.TempDir(), "open")
	// The help of this version lists a command that no built-in list has.
	const command = "frobnicate"
	help := strings.Replace(string(fakeclaude.CheckOutput("--help")), "Commands:\n", "Commands:\n  "+command+"  Frobnicate\n", 1)
	m, records := claudeHost(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true}, OpenWhile: open, ClaudeHelpText: help})
	m.termEnv = []string{fakeclaude.EnvControl + "=" + filepath.Join(m.home, "claude", "control.json")}
	m.waitEntryOnline("online", registered)
	web := filepath.Join(m.home, "web")
	src := filepath.Join(web, "src")
	if err := os.MkdirAll(src, 0o700); err != nil {
		t.Fatal(err)
	}
	m.termDir = src
	if out, code := m.onTerminal("claude"); code != exitError || !strings.Contains(unwrapped(out), "nestbox add") {
		t.Fatalf("in a folder never added: exit %d\n%s", code, out)
	}
	if n := len(m.openedRuns(records)); n != 0 {
		t.Fatal("Claude Code started in a folder never added")
	}
	m.confirmAtTerminal("add", web, "--name", "web")
	m.waitFolderOnline("web")

	// The warden reads the help beside its other work.
	ask := api.Request{V: api.Version, Op: "claude_here", Args: json.RawMessage(`{"dir":"` + src + `"}`)}
	if !eventually(func() bool {
		var here struct {
			Commands []string `json:"commands"`
		}
		return m.answer(ask).DecodeData(&here) == nil && slices.Contains(here.Commands, command)
	}) {
		t.Fatalf("the warden never read %s in the help\n%s", command, m.logLines("capabilities"))
	}
	if out, code := m.onTerminal("claude", command); code != 0 || out != "" {
		t.Fatalf("%s: exit %d\n%s", command, code, out)
	}
	if !slices.ContainsFunc(m.p.claudeRecords(t, records), func(r fakeclaude.Record) bool { return slices.Equal(r.Args, []string{command}) }) ||
		len(m.openedRuns(records)) != 0 || len(m.handSessions()) != 0 {
		t.Fatalf("%s was not handed on as typed, with nothing listed: %v", command, m.handSessions())
	}

	if err := os.WriteFile(open, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	type ended struct {
		out  string
		code int
	}
	done := make(chan ended, 1)
	go func() {
		out, code := m.onTerminal("claude", "hello")
		done <- ended{out, code}
	}()
	var listed []map[string]any
	if !eventually(func() bool { listed = m.handSessions(); return len(listed) == 1 && len(m.openedRuns(records)) == 1 }) {
		t.Fatalf("not listed: %v\n%s", listed, m.logLines("sessions"))
	}
	run := m.openedRuns(records)[0]
	if s := listed[0]; s["folder"] != "web" || s["state"] != "active" || s["activity"] != nil || s["turns"] != nil || s["address"] != nil ||
		!slices.Contains(run.Args, s["id"].(string)) {
		t.Errorf("listed as %v, opened with %q", s, run.Args)
	}
	if got, _ := filepath.EvalSymlinks(run.Cwd); filepath.Base(got) != "src" || run.Args[len(run.Args)-1] != "hello" ||
		slices.ContainsFunc(run.Env, func(kv string) bool { return strings.HasPrefix(kv, "NESTBOX_") }) ||
		!slices.Contains(run.Env, "DISABLE_UPDATES=1") {
		t.Errorf("opened in %s with %q and %q", run.Cwd, run.Args, run.Env)
	}
	if err := os.Remove(open); err != nil {
		t.Fatal(err)
	}
	if e := <-done; e.code != 0 || e.out != "" {
		t.Errorf("the closed session: exit %d, %q", e.code, e.out)
	}
	if !eventually(func() bool { listed = m.handSessions(); return len(listed) == 1 && listed[0]["state"] == "ended" }) {
		t.Fatalf("after it was closed: %v", listed)
	}

	m.confirmAtTerminal("disable", "web", "--now")
	m.stopSystemService()
	out, code := m.onTerminal("claude")
	if code != 0 || !strings.Contains(unwrapped(out), "nestbox is not running") || len(m.openedRuns(records)) != 2 {
		t.Errorf("with nestbox stopped: exit %d, %d opened\n%s", code, len(m.openedRuns(records)), out)
	}
	m.termDir = m.home
	if out, code := m.onTerminal("claude"); code != exitError || !strings.Contains(unwrapped(out), "nestbox add") {
		t.Errorf("with nestbox stopped, in a folder never added: exit %d\n%s", code, out)
	}
}
