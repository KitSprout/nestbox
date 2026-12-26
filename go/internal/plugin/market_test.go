package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	// Its hooks and tool process run bin/nestbox, which an update moves, not the version's own executable.
	mcp, err := os.ReadFile(filepath.Join(lay.PluginMarket(), "hand-plugin", ".mcp.json"))
	if err != nil || !strings.Contains(string(mcp), lay.Bin()) || strings.Contains(string(mcp), lay.NestboxExe("1.1.0")) {
		t.Fatalf("the tool process: %s %v", mcp, err)
	}
}
