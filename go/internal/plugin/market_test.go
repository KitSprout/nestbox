package plugin

import (
	"encoding/json"
	"os"
	"path/filepath"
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
		m.Plugins[0].Source != "./plugin" || filepath.Base(lay.NestboxPlugin("1.1.0")) != "plugin" {
		t.Fatalf("the marketplace's file: %s %v", b, err)
	}
}
