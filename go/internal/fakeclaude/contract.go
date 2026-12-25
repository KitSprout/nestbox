package fakeclaude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// What the stand-in checks of what it receives, as the real Claude Code does
// where that is known: the options of remote-control, the tool process's
// MCP answers and the hook program's output. A check the real program makes
// is made the same way (an unknown option refuses the start, an MCP answer
// out of shape refuses the server); where the real program only ignores
// something nestbox meant it to read (an unknown key of a hook's output), the
// stand-in records it as a violation, so a test sees what the real program
// would silently drop.
//
// Violations are written to RecordDir as violations-<pid>.txt, one line each;
// Violations reads them. Without a RecordDir they go to standard error only.

// RefusedKey is the one key of the answer file of a request whose MCP
// answers Claude Code would refuse: its value says why.
const RefusedKey = "fakeclaude_refused"

// violation records one thing the real Claude Code would refuse or drop.
func violation(recordDir, what string) {
	fmt.Fprintf(os.Stderr, "fakeclaude: %s\n", what)
	if recordDir == "" {
		return
	}
	f, err := os.OpenFile(filepath.Join(recordDir, fmt.Sprintf("violations-%d.txt", os.Getpid())),
		os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.WriteString(strings.ReplaceAll(what, "\n", " ") + "\n")
}

// Violations lists what the stand-in's runs recorded in dir as refused or
// dropped by the real Claude Code, oldest file first; none is the normal
// case.
func Violations(t testing.TB, dir string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "violations-*.txt"))
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(files)
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
			if l != "" {
				out = append(out, l)
			}
		}
	}
	return out
}

// helpOption matches an option line of the remote-control help: an optional
// short form, the long form (with [no-] for a pair), and its value.
var helpOption = regexp.MustCompile(`^\s+(?:(-[A-Za-z]), )?--(\[no-\])?([A-Za-z0-9-]+)(\[=<[^>]*>\]| <[^>]*>)?`)

// option is one option the help defines.
type option struct {
	value    bool // takes the next argument as its value
	optional bool // takes a value only as --name=value
}

// helpOptions reads the options a remote-control help text defines, by every
// name they are given ("--chrome", "--no-chrome", "-d", "--debug").
func helpOptions(text string) map[string]option {
	out := map[string]option{}
	for _, l := range strings.Split(text, "\n") {
		m := helpOption.FindStringSubmatch(l)
		if m == nil {
			continue
		}
		o := option{value: strings.HasPrefix(m[4], " <"), optional: strings.HasPrefix(m[4], "[=")}
		out["--"+m[3]] = o
		if m[2] != "" {
			out["--no-"+m[3]] = option{}
		}
		if m[1] != "" {
			out[m[1]] = o
		}
	}
	return out
}

// helpModes reads the permission modes the help lists for --permission-mode.
var helpModes = regexp.MustCompile(`\((acceptEdits[^)]*)\)`)

// spawnModes are the --spawn modes the help lists.
var spawnModes = regexp.MustCompile(`Spawn mode: ([a-z, -]+)`)

// The options of a service that starts without a session of its own. The help
// (2.1.352) does not list keepEnvironment; the program's text holds it, with
// the refusal below.
const (
	noFirstSession  = "--no-create-session-in-dir"
	keepEnvironment = "--keep-environment"
)

// checkOptions reads remote-control's arguments as the real program does:
// an option its help does not define, a value missing, or a permission or
// spawn mode it does not list refuses the start. It returns the error the
// stand-in prints, "" when the arguments are accepted. The real messages are
// not captured; these follow the form of Claude Code's option parser (from
// memory, not verified).
func checkOptions(help string, args []string) string {
	opts := helpOptions(help)
	if contains(args, keepEnvironment) {
		if !contains(args, noFirstSession) {
			return "Error: --keep-environment cannot be used without --no-create-session-in-dir.\nRemove it from the command."
		}
		opts[keepEnvironment] = option{}
	}
	var modes, spawns []string
	if m := helpModes.FindStringSubmatch(help); m != nil {
		modes = strings.Split(strings.ReplaceAll(m[1], " ", ""), ",")
	}
	if m := spawnModes.FindStringSubmatch(help); m != nil {
		spawns = strings.Split(strings.ReplaceAll(m[1], " ", ""), ",")
	}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			continue
		}
		name, value, inline := strings.Cut(a, "=")
		o, ok := opts[name]
		if !ok {
			return fmt.Sprintf("error: unknown option '%s'", name)
		}
		if o.value && !inline {
			if i+1 >= len(args) {
				return fmt.Sprintf("error: option '%s' argument missing", name)
			}
			i++
			value = args[i]
		}
		switch {
		case name == "--permission-mode" && len(modes) > 0 && !contains(modes, value):
			return fmt.Sprintf("error: option '--permission-mode <mode>' argument '%s' is invalid. Allowed choices are %s.",
				value, strings.Join(modes, ", "))
		case name == "--spawn" && len(spawns) > 0 && !contains(spawns, value):
			return fmt.Sprintf("error: option '--spawn <mode>' argument '%s' is invalid. Allowed choices are %s.",
				value, strings.Join(spawns, ", "))
		}
	}
	return ""
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// checkAuthStatus reads auth status's arguments: --json and --text are the
// forms it has (the forms nestbox reads; others are not checked).
func checkAuthStatus(args []string) string {
	for _, a := range args[2:] {
		if a != "--json" && a != "--text" {
			return fmt.Sprintf("error: unknown option '%s'", a)
		}
	}
	return ""
}

// rpc is one JSON-RPC message.
type rpc struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

// checkMCP reads a tool process's answers to the requests of input as
// Claude Code's MCP client reads them, when input is an MCP exchange (it
// holds an initialize request). It returns why Claude Code would refuse the
// server, "" when it would not or input is no MCP exchange. Shapes from the
// MCP specification (2025-06-18); Claude Code's own wording for a refused
// initialize was seen in a live run.
func checkMCP(input, output []byte) string {
	methods := map[string]string{} // request id -> method
	isMCP := false
	for _, l := range bytes.Split(input, []byte("\n")) {
		var m rpc
		if json.Unmarshal(l, &m) != nil || m.Method == "" || len(m.ID) == 0 {
			continue
		}
		methods[string(m.ID)] = m.Method
		if m.Method == "initialize" {
			isMCP = true
		}
	}
	if !isMCP {
		return ""
	}
	for _, l := range bytes.Split(bytes.TrimSpace(output), []byte("\n")) {
		if len(bytes.TrimSpace(l)) == 0 {
			continue
		}
		var m rpc
		if err := json.Unmarshal(l, &m); err != nil {
			return fmt.Sprintf("the server wrote a line that is not JSON-RPC: %q", l)
		}
		if m.JSONRPC != "2.0" {
			return fmt.Sprintf("a message without jsonrpc 2.0: %s", l)
		}
		if len(m.ID) == 0 || m.Method != "" {
			continue // a notification or a request of the server's own
		}
		method, asked := methods[string(m.ID)]
		if !asked {
			return fmt.Sprintf("an answer to no request: %s", l)
		}
		if (len(m.Result) == 0) == (len(m.Error) == 0) {
			return fmt.Sprintf("an answer to %s needs either a result or an error: %s", method, l)
		}
		if len(m.Error) > 0 {
			if why := checkError(m.Error); why != "" {
				return fmt.Sprintf("Invalid error for %s: %s", method, why)
			}
			continue
		}
		if why := checkResult(method, m.Result); why != "" {
			return fmt.Sprintf("Invalid result for %s: %s", method, why)
		}
	}
	return ""
}

func checkError(raw json.RawMessage) string {
	var e map[string]any
	if json.Unmarshal(raw, &e) != nil {
		return "the error is not an object"
	}
	if _, ok := e["code"].(float64); !ok {
		return "path [code]: expected number"
	}
	if _, ok := e["message"].(string); !ok {
		return "path [message]: expected string"
	}
	return ""
}

// checkResult checks the result of the methods whose result has a shape.
func checkResult(method string, raw json.RawMessage) string {
	var r map[string]any
	if json.Unmarshal(raw, &r) != nil {
		return "the result is not an object"
	}
	switch method {
	case "initialize":
		if _, ok := r["protocolVersion"].(string); !ok {
			return "path [protocolVersion]: expected string, received " + kind(r["protocolVersion"])
		}
		if _, ok := r["capabilities"].(map[string]any); !ok {
			return "path [capabilities]: expected object, received " + kind(r["capabilities"])
		}
		info, ok := r["serverInfo"].(map[string]any)
		if !ok {
			return "path [serverInfo]: expected object, received " + kind(r["serverInfo"])
		}
		for _, k := range []string{"name", "version"} {
			if _, ok := info[k].(string); !ok {
				return "path [serverInfo, " + k + "]: expected string, received " + kind(info[k])
			}
		}
	case "tools/list":
		tools, ok := r["tools"].([]any)
		if !ok {
			return "path [tools]: expected array, received " + kind(r["tools"])
		}
		for i, x := range tools {
			t, _ := x.(map[string]any)
			if _, ok := t["name"].(string); !ok {
				return fmt.Sprintf("path [tools, %d, name]: expected string", i)
			}
			s, ok := t["inputSchema"].(map[string]any)
			if !ok || s["type"] != "object" {
				return fmt.Sprintf("path [tools, %d, inputSchema, type]: expected \"object\"", i)
			}
		}
	case "tools/call":
		content, ok := r["content"].([]any)
		if !ok {
			return "path [content]: expected array, received " + kind(r["content"])
		}
		for i, x := range content {
			c, _ := x.(map[string]any)
			if _, ok := c["type"].(string); !ok {
				return fmt.Sprintf("path [content, %d, type]: expected string", i)
			}
		}
		if v, ok := r["isError"]; ok {
			if _, ok := v.(bool); !ok {
				return "path [isError]: expected boolean"
			}
		}
	}
	return ""
}

func kind(v any) string {
	switch v.(type) {
	case nil:
		return "undefined"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case []any:
		return "array"
	}
	return "object"
}

// hookTopLevel are the keys of a hook's JSON output Claude Code reads, with
// their kinds (Claude Code's hooks reference).
var hookTopLevel = map[string]string{
	"continue": "boolean", "suppressOutput": "boolean", "stopReason": "string", "decision": "string",
	"reason": "string", "systemMessage": "string", "hookSpecificOutput": "object",
}

// hookSpecific are the keys of hookSpecificOutput each event takes, beside
// hookEventName (the hooks reference; sessionTitle from 2.1.336 for
// SessionStart and from 2.1.329 for UserPromptSubmit). An event not listed
// takes none that the stand-in knows of.
var hookSpecific = map[string][]string{
	"SessionStart":     {"additionalContext", "sessionTitle"},
	"UserPromptSubmit": {"additionalContext", "sessionTitle"},
	"PreToolUse":       {"permissionDecision", "permissionDecisionReason", "updatedInput", "additionalContext"},
	"PostToolUse":      {"additionalContext", "updatedMCPToolOutput"},
}

// checkHookOutput reads what a hook of event that exited 0 wrote, as Claude
// Code does: output that starts as a JSON object is its JSON output and must
// have its shape; other text is plain output. It returns what the real
// program would refuse or drop, "" when nothing.
func checkHookOutput(event string, stdout []byte) string {
	s := bytes.TrimSpace(stdout)
	if len(s) == 0 || s[0] != '{' {
		return ""
	}
	var out map[string]any
	if err := json.Unmarshal(s, &out); err != nil {
		return fmt.Sprintf("hook %s: its output starts as JSON but does not parse: %v", event, err)
	}
	for k, v := range out {
		want, known := hookTopLevel[k]
		if !known {
			return fmt.Sprintf("hook %s: the output key %q is not one Claude Code reads; it would be dropped", event, k)
		}
		if kind(v) != want {
			return fmt.Sprintf("hook %s: %s is %s, want %s", event, k, kind(v), want)
		}
	}
	spec, ok := out["hookSpecificOutput"].(map[string]any)
	if !ok {
		return ""
	}
	if spec["hookEventName"] != event {
		return fmt.Sprintf("hook %s: hookSpecificOutput.hookEventName is %v, want %s", event, spec["hookEventName"], event)
	}
	allowed := hookSpecific[event]
	for k, v := range spec {
		if k == "hookEventName" {
			continue
		}
		if !contains(allowed, k) {
			return fmt.Sprintf("hook %s: hookSpecificOutput.%s is not one this event takes; it would be dropped", event, k)
		}
		if (k == "additionalContext" || k == "sessionTitle") && kind(v) != "string" {
			return fmt.Sprintf("hook %s: hookSpecificOutput.%s is %s, want string", event, k, kind(v))
		}
	}
	return ""
}
