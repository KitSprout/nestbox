package setup

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
)

// Claude Code settings written through nestbox live in Claude Code's own
// files. Taking nestbox off the host leaves them as they are, so a
// session started by hand goes on with them.
func TestUninstallLeavesTheClaudeCodeSettingsNestboxWrote(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	user := `{"model": "opus", "permissions": {"deny": ["SendMessage"]}}` + "\n"
	entry := `{"env": {"A": "1"}}` + "\n"
	for path, text := range map[string]string{m.lay.UserSettings(): user, m.lay.EntryProjectSettings(): entry} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := m.uninstall(config.UninstallOptions{}, "y"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for path, want := range map[string]string{m.lay.UserSettings(): user, m.lay.EntryProjectSettings(): entry} {
		if got, _ := os.ReadFile(path); string(got) != want {
			t.Errorf("%s after uninstall: %q, want %q", path, got, want)
		}
	}
}
