package keeper

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"nestbox/internal/ipc"
)

func TestStateRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keeper-state.json")
	st := State{Schema: 1, Services: map[ipc.Service]ProcRef{ipc.Folder("a"): {PID: 12, PGID: 12, Start: time.Unix(1700000000, 0).UTC()}}, Desired: Desired{Disabled: []ipc.Service{ipc.Folder("b")}}}
	if err := saveState(p, st); err != nil {
		t.Fatal(err)
	}
	got, err := loadState(p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Services[ipc.Folder("a")].PID != 12 || len(got.Desired.Disabled) != 1 || got.Desired.Disabled[0] != ipc.Folder("b") {
		t.Fatalf("round trip %+v", got)
	}
	fi, _ := os.Stat(p)
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode().Perm())
	}
}

func TestStateMissingIsEmpty(t *testing.T) {
	got, err := loadState(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(got.Services) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestStateCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(p, []byte("{"), 0o600)
	if _, err := loadState(p); err == nil {
		t.Fatal("corrupt state accepted silently")
	}
}
