package plugin

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

// The marketplace's file lies in each version's folder beside the plugin,
// and its fixed path follows the version in use.
func TestTheLocalMarketplaceFollowsTheVersionInUse(t *testing.T) {
	lay, err := layout.New(layout.Linux, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.0.0", "1.1.0"} {
		if err := WriteMarket(lay, v); err != nil {
			t.Fatal(err)
		}
		if to, _ := os.Readlink(lay.PluginMarket()); to != lay.NestboxDir(v) {
			t.Fatalf("%s: the link is at %q", v, to)
		}
	}
	b, err := os.ReadFile(filepath.Join(lay.PluginMarket(), ".claude-plugin", "marketplace.json"))
	var m struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name, Source string
		} `json:"plugins"`
	}
	if err != nil || json.Unmarshal(b, &m) != nil || m.Name != MarketName || len(m.Plugins) != 1 || m.Plugins[0].Name != "nestbox" ||
		m.Plugins[0].Source != "./hand-plugin" {
		t.Fatalf("the marketplace's file: %s %v", b, err)
	}
	// Its tool process runs bin/nestbox, which an update moves, not the version's own executable.
	mcp, err := os.ReadFile(filepath.Join(lay.PluginMarket(), "hand-plugin", ".mcp.json"))
	if err != nil || !strings.Contains(string(mcp), lay.Bin()) || strings.Contains(string(mcp), lay.NestboxExe("1.1.0")) {
		t.Fatalf("the tool process: %s %v", mcp, err)
	}
}

// What such a session loads has the tools and the help of the services' plugin
// and no hook, also where an earlier build of the version wrote one.
func TestThePluginOfSessionsOpenedByHandHasNoHook(t *testing.T) {
	lay, err := layout.New(layout.Linux, t.TempDir(), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(lay.NestboxDir("1.0.0"), "hand-plugin")
	if err := Write(dir, lay.Bin(), "1.0.0"); err != nil {
		t.Fatal(err)
	}
	if err := WriteMarket(lay, "1.0.0"); err != nil {
		t.Fatal(err)
	}
	var got []string
	err = filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			rel, _ := filepath.Rel(dir, p)
			got = append(got, rel)
			if b, err := os.ReadFile(p); err != nil || strings.Contains(string(b), "/bin/sh") {
				t.Errorf("%s runs a hook (%v)", rel, err)
			}
		}
		return err
	})
	want := []string{".claude-plugin/plugin.json", ".mcp.json", "skills/help/SKILL.md", "skills/help/events.md", "skills/help/limits.md"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("it holds %v (%v), want %v", got, err, want)
	}
	if _, err := os.Stat(filepath.Join(dir, "hooks")); err == nil {
		t.Error("its folder of hooks is still there")
	}
	var m map[string]string
	readJSON(t, filepath.Join(dir, ".claude-plugin", "plugin.json"), &m)
	if m["name"] != "nestbox" || strings.Contains(m["description"], "hook") {
		t.Errorf("manifest %v", m)
	}
}
