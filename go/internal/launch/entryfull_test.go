package launch_test

import (
	"strings"
	"testing"

	"nestbox/internal/core"
)

// The entry's service is a full Claude Code: nothing in its command line,
// settings file or environment takes away a built-in tool, the cross-session
// and account tools, the connectors or the user's plugins. Its file only turns
// nestbox's own plugin on and protects the login data and the data location.
func TestTheEntryIsStartedAsAFullClaudeCodeAndNothingIsTakenAwayFromIt(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "alpha")
	for _, folder := range []string{core.EntryFolder, "alpha"} {
		s := w.spec(folder)
		for _, a := range s.Args {
			if !strings.HasPrefix(a, "--") {
				continue // a value or a path, which may hold any word
			}
			switch {
			case strings.Contains(a, "allowed"), strings.Contains(a, "disallowed"), strings.Contains(a, "tools"),
				strings.Contains(a, "bare"), strings.Contains(a, "strict"), strings.Contains(a, "disable"),
				strings.Contains(a, "mcp-config"), strings.Contains(a, "append-system-prompt"),
				strings.Contains(a, "plugin-dir"), strings.Contains(a, "model"):
				t.Errorf("%s: the command line limits or replaces something: %q", folder, s.Args)
			}
		}
		if s.TTY {
			t.Errorf("%s: a service has no terminal", folder)
		}
		for name := range w.env(folder) {
			if strings.HasPrefix(name, "CLAUDE_CODE_DISABLE") || strings.HasPrefix(name, "CLAUDE_CODE_SIMPLE") ||
				name == "ENABLE_CLAUDEAI_MCP_SERVERS" || strings.Contains(name, "ALLOWED_TOOLS") {
				t.Errorf("%s: the environment holds %s", folder, name)
			}
		}
		doc := w.file(folder)
		for k := range doc {
			switch k {
			case "disableAllHooks", "enabledPlugins", "permissions", "env":
			default:
				t.Errorf("%s: the settings file holds %q", folder, k)
			}
		}
		// No plugin of the user's is turned off, but nestbox's own for sessions opened by hand.
		if p := doc["enabledPlugins"].(map[string]any); len(p) != 2 || p["nestbox@inline"] != true || p["nestbox@nestbox-local"] != false {
			t.Errorf("%s: plugins %v", folder, doc["enabledPlugins"])
		}
		for _, r := range w.denyRules(folder) {
			rule := r.(string)
			if !strings.HasPrefix(rule, "Read(") && !strings.HasPrefix(rule, "Edit(") {
				t.Errorf("%s: a deny rule on something else than the protected files: %s", folder, rule)
			}
		}
	}
}
