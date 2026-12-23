package resources

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/layout"
)

// With the config folder elsewhere the copies of sessions are still counted,
// from the home's .claude, and the path names both folders.
func TestTheSessionCopiesAreCountedWhereTheConfigFolderIsElsewhere(t *testing.T) {
	home, config := t.TempDir(), t.TempDir()
	lay := layout.Layout{Home: home, ConfigDir: config}
	for path, size := range map[string]int{
		filepath.Join(home, ".claude", "child-logs", "copy.jsonl"): 300,
		filepath.Join(config, "bridge-spawn", "s1", "work"):        50,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	o := measureOutside(lay, time.Time{})
	if o.Err || o.Bytes != 350 || o.Path != config+" and "+filepath.Join(home, ".claude") {
		t.Errorf("measured %+v", o)
	}
}
