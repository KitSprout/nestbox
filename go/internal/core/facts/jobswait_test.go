package facts

import (
	"path/filepath"
	"testing"

	"nestbox/internal/switchlog"
)

// A renewal, a backup and a usage read asked for while an update waits for idle
// folders, which can take days, do not wait for its end; in its other stages they
// do. The journals are the samples of what the keeper writes.
func TestNoJobWaitsForAnUpdateThatWaitsForIdleFolders(t *testing.T) {
	t.Parallel()
	for name, waits := range map[string]bool{"switch-services.json": false, "switch-warden.json": true, "switch.json": true} {
		j, err := switchlog.Read(filepath.Join("..", "..", "switchlog", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		f := NewTable()
		f.Set(FactSwitch, "", SwitchRecord{Journal: j, Taken: true})
		if got := f.JobsWait(); got != waits {
			t.Errorf("%s: a job waits: %v, want %v", name, got, waits)
		}
	}
}
