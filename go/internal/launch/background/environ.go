package background

import (
	"bytes"
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// forStart are the variables that Claude Code needs to start, with every LC_ one.
var forStart = []string{"HOME", "USER", "LOGNAME", "SHELL", "PATH", "LANG", "TMPDIR", "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_PLUGIN_DIRS"}

// ofShell are those by which a shell knows itself; to a session, which runs in another
// folder, they say what is wrong.
var ofShell = []string{"PWD", "OLDPWD", "SHLVL", "_"}

// Environ divides the environment of a folder's sessions. call is what a command of
// Claude Code's gets that has to do with its supervisor: the supervisor keeps the
// environment of whoever started it and gives it to every session under it, those that
// the user opens by hand among them. rest is what stands in the session's own settings
// file instead, which counts for that session alone.
func Environ(env []string) (call []string, rest map[string]string) {
	rest = map[string]string{}
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		switch {
		case slices.Contains(forStart, name) || strings.HasPrefix(name, "LC_"):
			call = append(call, kv)
		case !slices.Contains(ofShell, name):
			rest[name] = value
		}
	}
	return call, rest
}

// IsolationKey is Claude Code's setting of where a background session edits in a git
// repository: in a worktree and on a branch of its own, which it pushes, or, with "none",
// in the folder itself as a session of a service does.
const IsolationKey = "worktree.bgIsolation"

// Settings is the settings file of one session: file, that of its folder's service, with
// rest in its env beside what stands there, which goes first. With shared the session
// edits the folder's own files.
func Settings(file []byte, rest map[string]string, shared bool) ([]byte, error) {
	var doc map[string]any
	if err := json.Unmarshal(file, &doc); err != nil {
		return nil, err
	}
	env := map[string]any{}
	for name, value := range rest {
		env[name] = value
	}
	if has, ok := doc["env"].(map[string]any); ok {
		maps.Copy(env, has)
	}
	doc["env"] = env
	if shared {
		of, name, _ := strings.Cut(IsolationKey, ".")
		doc[of] = map[string]any{name: "none"}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	err := enc.Encode(doc)
	return b.Bytes(), err
}
