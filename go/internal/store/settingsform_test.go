package store

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/decl"
	"nestbox/internal/layout"
)

// One confirmed copy ahead of this program decides, whatever the others state;
// else the one furthest behind does.
func TestTheFormOfConfirmedCopiesThatDiffer(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		host, folders string
		want          int
	}{
		"one ahead, one behind": {"schema = 9\n", "schema = 1\n", 9},
		"one behind":            {"schema = 2\n", "schema = 1\n", 1},
		"none behind":           {"schema = 2\n", "", 2},
	} {
		lay := layout.Layout{Data: filepath.Join(t.TempDir(), "nestbox")}
		if err := os.MkdirAll(lay.Confirmed(), 0o700); err != nil {
			t.Fatal(err)
		}
		for f, text := range map[string]string{"host.toml": c.host, "folders.toml": c.folders} {
			if err := os.WriteFile(filepath.Join(lay.Confirmed(), f), []byte(text), 0o600); text != "" && err != nil {
				t.Fatal(err)
			}
		}
		if got, err := SettingsForm(lay, decl.Found{Present: true, Form: Form}); err != nil || got.Form != c.want {
			t.Errorf("%s: %+v, %v", name, got, err)
		}
	}
}
