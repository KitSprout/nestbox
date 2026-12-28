package fakeclaude

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
)

// The captured help defines the options a service is started with; an
// option it does not define, a missing value, or a permission or spawn mode
// it does not list is refused, as the real program refuses them.
func TestRemoteControlAcceptsOnlyTheOptionsItsHelpDefines(t *testing.T) {
	help := DefaultHelp()
	for _, args := range [][]string{
		{"--name", "box-web", "--remote-control-session-name-prefix", "box-web", "--settings", "/s.json",
			"--debug-file", "/d.log", "--permission-mode", "acceptEdits", "--capacity", "4", "--spawn", "session"},
		{"--spawn=worktree", "--no-chrome", "--chrome", "-d", "--debug=api,hooks", "-v", "--verbose", "-c",
			"--no-create-session-in-dir", "--create-session-in-dir", "--session-id", "cse_1"},
	} {
		if why := checkOptions(help, args); why != "" {
			t.Errorf("%q refused: %s", args, why)
		}
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"--remote-control-service-name-prefix", "x"}, "Error: Unknown argument: --remote-control-service-name-prefix"},
		{[]string{"--host-id", "x"}, "Error: Unknown argument: --host-id"},
		{[]string{"--channels", "x"}, "Error: Unknown argument: --channels"},
		{[]string{"--name"}, "Error: --name requires a value"},
		{[]string{"--spawn", "service"}, "Error: --spawn requires one of: "},
		{[]string{"--permission-mode", "skip"}, "Error: --permission-mode requires one of: "},
	} {
		if why := checkOptions(help, c.args); !strings.Contains(why, c.want) {
			t.Errorf("%q: %q, want %q", c.args, why, c.want)
		}
	}
	// Known to the program though its help does not list it, and only beside
	// --no-create-session-in-dir.
	if why := checkOptions(help, []string{"--no-create-session-in-dir", "--keep-environment"}); why != "" {
		t.Errorf("the options that keep an environment refused: %s", why)
	}
	if why := checkOptions(help, []string{"--keep-environment"}); !strings.Contains(why, "cannot be used without --no-create-session-in-dir") {
		t.Errorf("--keep-environment alone: %q", why)
	}
	// An option the control file leaves out of the help, as an older version
	// lacks it, is refused too.
	older := effectiveHelp(Control{HelpOmit: []string{"--spawn"}})
	if why := checkOptions(older, []string{"--spawn", "session"}); why != "Error: Unknown argument: --spawn" {
		t.Errorf("an option the help lacks: %q", why)
	}
}

// A service started with an option it does not know prints the error and
// exits 1 without registering; auth status takes only its two forms.
func TestTheStandInRefusesAnUnknownOptionAtStart(t *testing.T) {
	exe, env := Setup(t, Control{Service: Service{Register: true}})
	cmd := exec.Command(exe, "remote-control", "--name", "box", "--remote-control-service-name-prefix", "box")
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if code := cmd.ProcessState.ExitCode(); code != 1 || !strings.Contains(string(out), "Error: Unknown argument: --remote-control-service-name-prefix") {
		t.Fatalf("exit %d (%v), output %q", code, err, out)
	}
	if strings.Contains(string(out), "Connected") {
		t.Errorf("the refused service registered: %q", out)
	}
	cmd = exec.Command(exe, "auth", "status", "--yaml")
	cmd.Env = env
	if out, _ := cmd.CombinedOutput(); cmd.ProcessState.ExitCode() != 1 || !strings.Contains(string(out), "unknown option '--yaml'") {
		t.Errorf("auth status --yaml: exit %d, %q", cmd.ProcessState.ExitCode(), out)
	}
}

const initRequest = `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"1"}}}`

// The tool process's answers are read as Claude Code's MCP client reads
// them: an initialize result needs protocolVersion, capabilities and
// serverInfo with its name and version; a tool list needs each tool's name
// and object schema; a call's result needs its content.
func TestMCPAnswersAreReadAsClaudeCodeReadsThem(t *testing.T) {
	good := `{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"nestbox","version":"1"}}}`
	in := []byte(initRequest + "\n" + `{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}` + "\n" + `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"x"}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"server/discover"}`)
	list := `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"x","inputSchema":{"type":"object"}}]}}`
	callOK := `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"ok"}],"isError":false}}`
	noMethod := `{"jsonrpc":"2.0","id":3,"error":{"code":-32601,"message":"Method not found"}}`
	if why := checkMCP(in, []byte(strings.Join([]string{good, list, callOK, noMethod}, "\n"))); why != "" {
		t.Errorf("a good exchange refused: %s", why)
	}
	for _, c := range []struct{ out, want string }{
		{`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serviceInfo":{"name":"nestbox","version":"1"}}}`,
			"Invalid result for initialize: path [serverInfo]: expected object, received undefined"},
		{`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"2025-06-18","capabilities":{},"serverInfo":{"name":"nestbox"}}}`,
			"path [serverInfo, version]"},
		{`{"jsonrpc":"2.0","id":0,"result":{"capabilities":{},"serverInfo":{"name":"n","version":"1"}}}`, "path [protocolVersion]"},
		{`{"jsonrpc":"2.0","id":0,"result":{"protocolVersion":"x","serverInfo":{"name":"n","version":"1"}}}`, "path [capabilities]"},
		{good + "\n" + `{"jsonrpc":"2.0","id":1,"result":{"tools":[{"name":"x","input_schema":{"type":"object"}}]}}`,
			"Invalid result for tools/list: path [tools, 0, inputSchema, type]"},
		{good + "\n" + list + "\n" + `{"jsonrpc":"2.0","id":2,"result":{"contents":[]}}`, "Invalid result for tools/call: path [content]"},
		{good + "\n" + `{"jsonrpc":"2.0","id":9,"result":{}}`, "an answer to no request"},
		{`{"id":0,"result":{}}`, "without jsonrpc 2.0"},
	} {
		if why := checkMCP(in, []byte(c.out)); !strings.Contains(why, c.want) {
			t.Errorf("%s: %q, want %q", c.out, why, c.want)
		}
	}
	if why := checkMCP([]byte("hello"), []byte("anything")); why != "" {
		t.Errorf("a request that is no MCP exchange was read as one: %s", why)
	}
}

// A hook's JSON output is read as Claude Code reads it: the keys it knows,
// hookSpecificOutput naming the event, and only the keys that event takes;
// plain text is plain output.
func TestHookOutputIsReadAsClaudeCodeReadsIt(t *testing.T) {
	for _, c := range []struct{ event, out string }{
		{"SessionStart", `{"hookSpecificOutput":{"hookEventName":"SessionStart","additionalContext":"x","sessionTitle":"t"}}`},
		{"UserPromptSubmit", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"x"}}`},
		{"Stop", ``},
		{"Stop", "plain text"},
		{"SessionEnd", `{"systemMessage":"bye","suppressOutput":true}`},
		{"MessageDisplay", `{"hookSpecificOutput":{"hookEventName":"MessageDisplay","displayContent":"x"}}`},
	} {
		if why := checkHookOutput(c.event, []byte(c.out)); why != "" {
			t.Errorf("%s %s refused: %s", c.event, c.out, why)
		}
	}
	for _, c := range []struct{ event, out, want string }{
		{"SessionStart", `{"hookServiceOutput":{"hookEventName":"SessionStart"}}`, `"hookServiceOutput" is not one Claude Code reads`},
		{"SessionStart", `{"hookSpecificOutput":{"hookEventName":"UserPromptSubmit","additionalContext":"x"}}`, "hookEventName is UserPromptSubmit"},
		{"SessionStart", `{"hookSpecificOutput":{"hookEventName":"SessionStart","additional_context":"x"}}`, "hookSpecificOutput.additional_context"},
		{"Stop", `{"hookSpecificOutput":{"hookEventName":"Stop","additionalContext":"x"}}`, "hookSpecificOutput.additionalContext"},
		{"MessageDisplay", `{"hookSpecificOutput":{"hookEventName":"MessageDisplay","display_content":"x"}}`, "hookSpecificOutput.display_content"},
		{"SessionStart", `{"continue":"yes"}`, "continue is string, want boolean"},
		{"SessionStart", `{"hookSpecificOutput":`, "does not parse"},
	} {
		if why := checkHookOutput(c.event, []byte(c.out)); !strings.Contains(why, c.want) {
			t.Errorf("%s %s: %q, want %q", c.event, c.out, why, c.want)
		}
	}
}

// End to end: a session's tool process whose initialize result lacks
// serverInfo gets no answer through; the answer file says why and the
// violation is recorded. A hook whose output the real program would drop is
// recorded too.
func TestASessionRefusesAToolProcessAndRecordsAHookAsClaudeCodeWould(t *testing.T) {
	dir, records := t.TempDir(), t.TempDir()
	script := filepath.Join(t.TempDir(), "tool")
	body := "#!/bin/sh\nif [ \"$1\" = hook ]; then echo '{\"hookSpecificOutput\":{\"hookEventName\":\"Stop\",\"additionalContext\":\"x\"}}'; exit 0; fi\n" +
		"echo '{\"jsonrpc\":\"2.0\",\"id\":0,\"result\":{\"protocolVersion\":\"2025-06-18\",\"capabilities\":{},\"serviceInfo\":{\"name\":\"n\",\"version\":\"1\"}}}'\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	exe, env := Setup(t, Control{RecordDir: records, Service: Service{Register: true, Session: &Session{Dir: dir, Command: []string{script}}}})
	cmd := exec.Command(exe, "remote-control", "--name", "box")
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()
	mine := filepath.Join(dir, strconv.Itoa(cmd.Process.Pid))
	waitForDir(t, mine)
	if err := writeRequest(filepath.Join(mine, "a.in"), []byte(initRequest+"\n")); err != nil {
		t.Fatal(err)
	}
	var answer map[string]string
	if err := json.Unmarshal(waitFor(t, filepath.Join(mine, "a.out")), &answer); err != nil ||
		!strings.Contains(answer[RefusedKey], "path [serverInfo]: expected object, received undefined") {
		t.Fatalf("the answer file %v (%v)", answer, err)
	}
	if err := writeRequest(filepath.Join(mine, "hook.Stop.b.in"), []byte("{}")); err != nil {
		t.Fatal(err)
	}
	waitFor(t, filepath.Join(mine, "hook.Stop.b.out"))
	v := Violations(t, records)
	if len(v) != 2 || !strings.Contains(v[0], "MCP server refused: Invalid result for initialize") ||
		!strings.Contains(v[1], "hook Stop: hookSpecificOutput.additionalContext") {
		t.Fatalf("violations %q", v)
	}
	// Expected here: cleared, so the check at the test's end passes.
	old, _ := filepath.Glob(filepath.Join(records, "violations-*.txt"))
	for _, f := range old {
		_ = os.Remove(f)
	}
}

func waitForDir(t *testing.T, dir string) {
	t.Helper()
	deadline := clock.Real().Now().Add(10 * time.Second)
	for clock.Real().Now().Before(deadline) {
		if _, err := os.Stat(dir); err == nil {
			return
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 10*time.Millisecond)
	}
	t.Fatalf("%s never appeared", dir)
}
