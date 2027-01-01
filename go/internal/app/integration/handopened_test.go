package integration

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// byHand is a session that the user opens with claude under no service: a shell
// that has Claude Code's name, goes to a folder and runs the tool process that
// the plugin of such sessions names.
type byHand struct {
	t   *testing.T
	in  io.Writer
	dir string
	n   int
}

// handTools is how Claude Code starts the tool process of a session opened by hand.
func (m *host) handTools() []string {
	m.t.Helper()
	if _, err := os.Lstat(m.data("bin", "nestbox")); err != nil {
		if err := os.MkdirAll(m.data("bin"), 0o700); err != nil {
			m.t.Fatal(err)
		}
		if err := os.Symlink(m.data("versions", "nestbox", "test", "nestbox"), m.data("bin", "nestbox")); err != nil {
			m.t.Fatal(err)
		}
	}
	var mcp struct {
		Servers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
		} `json:"mcpServers"`
	}
	b, err := os.ReadFile(m.data("plugin-market", "hand-plugin", ".mcp.json"))
	if err != nil || json.Unmarshal(b, &mcp) != nil {
		m.t.Fatalf("the plugin of sessions opened by hand: %s %v", b, err)
	}
	run := mcp.Servers["nestbox"]
	return append([]string{run.Command}, run.Args...)
}

func (m *host) openByHand(dir string) *byHand {
	m.t.Helper()
	run := m.handTools()
	s := &byHand{t: m.t, dir: m.t.TempDir()}
	cmd := exec.Command("/bin/sh", append([]string{"-c", `while read -r to n; do cd "$to" && "$0" "$@" < "` + s.dir + `/$n.in" > "` + s.dir + `/$n.part"; mv "` +
		s.dir + `/$n.part" "` + s.dir + `/$n.out"; done`}, run...)...)
	cmd.Args[0], cmd.Dir, cmd.Env = "claude", dir, m.p.env(m.home)
	in, err := cmd.StdinPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	m.t.Cleanup(func() { in.Close(); _ = cmd.Wait() })
	s.in = in
	return s
}

// stayOpen opens a session in dir whose one tool process runs until the test ends, and
// gives the function that calls a tool of it.
func (m *host) stayOpen(dir string) (tool func(name string) (text string, isErr bool)) {
	m.t.Helper()
	cmd := exec.Command("/bin/sh", append([]string{"-c", `"$0" "$@"; exit $?`}, m.handTools()...)...)
	cmd.Args[0], cmd.Dir, cmd.Env = "claude", dir, m.p.env(m.home)
	in, err := cmd.StdinPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		m.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		m.t.Fatal(err)
	}
	lines := make(chan string, 16)
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer close(lines)
		for r := bufio.NewScanner(out); r.Scan(); {
			lines <- r.Text()
		}
	}()
	m.t.Cleanup(func() { in.Close(); <-read; _ = cmd.Wait() })
	id := 0.0
	ask := func(request string) map[string]any {
		m.t.Helper()
		fmt.Fprintln(in, request)
		limit := realClock.NewTimer(commandTime)
		defer limit.Stop()
		for {
			select {
			case line, open := <-lines:
				var a map[string]any
				if !open || json.Unmarshal([]byte(line), &a) != nil {
					m.t.Fatalf("the tool process ended, or wrote %q", line)
				}
				if a["id"] == id {
					return a
				}
			case <-limit.C():
				m.t.Fatalf("no answer to %s", request)
			}
		}
	}
	ask(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	return func(name string) (string, bool) {
		m.t.Helper()
		id++
		return toolText(m.t, ask(call(int(id), name, map[string]any{})))
	}
}

// at moves the session to dir, as /cd does, and hands its tool process the
// requests there.
func (s *byHand) at(dir string, requests ...string) map[float64]map[string]any {
	s.t.Helper()
	s.n++
	lines := append([]string{`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`}, requests...)
	name := filepath.Join(s.dir, fmt.Sprint(s.n))
	if err := os.WriteFile(name+".in", []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		s.t.Fatal(err)
	}
	fmt.Fprintln(s.in, dir, s.n)
	var out []byte
	if !within(commandTime, func() bool { b, err := os.ReadFile(name + ".out"); out = b; return err == nil }) {
		s.t.Fatalf("no answer in %s", dir)
	}
	answers := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		var a map[string]any
		if err := json.Unmarshal([]byte(line), &a); err != nil {
			s.t.Fatalf("the tool process wrote %q: %v", line, err)
		}
		if id, ok := a["id"].(float64); ok {
			answers[id] = a
		}
	}
	return answers
}

// A session that the user opens with claude acts as the listed folder it is in,
// also below it and after it has gone to another one, and only asks elsewhere;
// nestbox lists it nowhere.
func TestASessionOpenedByHandActsAsTheFolderItIsInNow(t *testing.T) {
	scenario(t)
	m, _, _ := sessionHost(t)
	m.waitEntryOnline("online", isOnline)
	web, other := filepath.Join(m.home, "web"), filepath.Join(m.home, "other")
	for _, d := range []string{filepath.Join(web, "src"), other} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	m.confirmAtTerminal("add", web, "--name", "web")
	m.waitFolderOnline("web")

	s := m.openByHand(web)
	list := `{"jsonrpc":"2.0","id":3,"method":"tools/list"}`
	names := func(a map[string]any) (out []string) {
		tools, _ := a["result"].(map[string]any)["tools"].([]any)
		for _, x := range tools {
			out = append(out, x.(map[string]any)["name"].(string))
		}
		return out
	}
	send := call(2, "inbox_send", map[string]any{"to": "entry", "text": "built"})
	who := call(1, "whoami", map[string]any{})
	inWeb := s.at(filepath.Join(web, "src"), who, send, list)
	if text, isErr := toolText(t, inWeb[1]); isErr || !strings.Contains(text, "Folder:      web\n") || !strings.Contains(text, "Address:     -\n") {
		t.Errorf("whoami below web:\n%s", text)
	}
	if text, isErr := toolText(t, inWeb[2]); isErr {
		t.Errorf("a message from web: %s\n%s", text, m.logLines("core.refuse"))
	}
	if n := names(inWeb[3]); !slices.Contains(n, "folder_restart") || slices.Contains(n, "inbox_claim") || slices.Contains(n, "changes_propose") {
		t.Errorf("offered in web: %v", n)
	}
	outside := s.at(other, who, send, list)
	if text, isErr := toolText(t, outside[1]); isErr || !strings.Contains(text, "Folder:      -\n") {
		t.Errorf("whoami outside:\n%s", text)
	}
	if text, isErr := toolText(t, outside[2]); !isErr || !strings.Contains(text, "outside the folders nestbox lists") {
		t.Errorf("a message from outside: %s", text)
	}
	if n := names(outside[3]); !slices.Contains(n, "status_show") || slices.Contains(n, "folder_restart") || slices.Contains(n, "inbox_send") {
		t.Errorf("offered outside: %v", n)
	}
	if r := m.command("inbox", "--all", "--json"); !strings.Contains(r.stdout, `/web"`) || strings.Contains(r.stdout, "pid:") {
		t.Errorf("the message does not come from web: %s", r)
	}
	if got := m.handSessions(); len(got) != 0 {
		t.Errorf("listed: %v", got)
	}
}
