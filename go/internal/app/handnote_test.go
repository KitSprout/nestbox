package app

import (
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/switchlog"
)

// A host whose sessions opened by hand had the plugin is told with the result of the
// update that it holds the tools alone now; another host is told nothing, nor is one
// that comes from a version that had this already.
func TestTheConversionTellsWhatSessionsOpenedByHandNoLongerHave(t *testing.T) {
	t.Parallel()
	const known = `"extraKnownMarketplaces": {"nestbox-local": {"source": {"source": "directory", "path": "/d/plugin-market"}}}`
	for name, c := range map[string]struct {
		holds string
		told  bool
	}{
		"on":               {`{` + known + `, "enabledPlugins": {"nestbox@nestbox-local": true}}`, true},
		"turned off":       {`{` + known + `, "enabledPlugins": {"nestbox@nestbox-local": false}}`, false},
		"never on":         {`{"model": "opus"}`, false},
		"it does not read": {`{broken`, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := releaseLocation(t, "0.4.1")
			lay.ConfigDir = filepath.Join(t.TempDir(), ".claude")
			putFile(t, lay.UserSettings(), c.holds)
			j := convertData(t, newSwitching(lay))
			lines, err := switchlog.ReadRecord(lay, j.ID)
			if err != nil {
				t.Fatal(err)
			}
			n := 0
			for _, l := range switchlog.Told(lines) {
				if strings.HasPrefix(l.Text, "Sessions you open yourself have nestbox's tools alone now") && l.What == lay.UserSettings() {
					n++
				}
			}
			if n != map[bool]int{true: 1}[c.told] {
				t.Errorf("told %d times in %+v", n, lines)
			}
			if readText(t, lay.UserSettings()) != c.holds {
				t.Error("the settings were changed")
			}
			if len(handNote(lay, "0.5.0")) != 0 || (len(handNote(lay, "0.4.1")) == 1) != c.told {
				t.Error("by the version it comes from")
			}
		})
	}
}
