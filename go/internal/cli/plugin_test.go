package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/decl"
)

// nestbox plugin reads its value from Claude Code's user settings, as text and
// as JSON.
func TestPluginShowsWhatClaudeCodesUserSettingsSay(t *testing.T) {
	t.Parallel()
	env := demo(t, nil)
	env.Layout.ConfigDir = t.TempDir()
	d := decl.New("install")
	d.Command(decl.Command{Name: "plugin", JSON: PluginForm{}, Synopsis: "nestbox plugin", Kind: decl.CommandQuery, NoFields: true})
	env.Decls = append(extensionDecls(), d)
	write := func(doc string) {
		if err := os.WriteFile(filepath.Join(env.Layout.ConfigDir, "settings.json"), []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if code, out, errOut := runDemo(env, "plugin"); code != 0 || out != "Sessions you open yourself: off\n" {
		t.Fatalf("without a settings file: %d %q %q", code, out, errOut)
	}
	write(`{"extraKnownMarketplaces": {"nestbox-local": {"source": {"source": "directory", "path": "/x"}}},
		"enabledPlugins": {"nestbox@nestbox-local": false}}`)
	if _, out, _ := runDemo(env, "plugin"); !strings.Contains(out, "off (Claude Code knows nestbox's marketplace") {
		t.Fatalf("turned off there: %q", out)
	}
	write(`{"extraKnownMarketplaces": {"nestbox-local": {}}, "enabledPlugins": {"nestbox@nestbox-local": true}}`)
	if _, out, _ := runDemo(env, "plugin"); out != "Sessions you open yourself: full (nestbox's tools and hooks)\n" {
		t.Fatalf("on: %q", out)
	}
	var f PluginForm
	if _, out, _ := runDemo(env, "plugin", "--json"); json.Unmarshal([]byte(out), &f) != nil || f.Value != "full" || !f.Registered {
		t.Fatalf("JSON: %q", out)
	}
}
