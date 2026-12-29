package statefile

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
	if err := Save(p, st); err != nil {
		t.Fatal(err)
	}
	got, err := Load(p)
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
	got, err := Load(filepath.Join(t.TempDir(), "none.json"))
	if err != nil || len(got.Services) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestStateCorrupt(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.json")
	_ = os.WriteFile(p, []byte("{"), 0o600)
	if _, err := Load(p); err == nil {
		t.Fatal("corrupt state accepted silently")
	}
}

// A key that this version reads whatever its case is no unknown one: written back beside
// the real one it would take its place.
func TestAKeyInAnotherCaseIsNotKeptBesideItsOwn(t *testing.T) {
	p := filepath.Join(t.TempDir(), "keeper.json")
	if err := os.WriteFile(p, []byte(`{"schema": 2, "Desired": {"disabled": [{"kind": "folder", "name": "old"}]}, "later": 1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	st.Desired.Disabled = []ipc.Service{ipc.Folder("new")}
	if err := Save(p, st); err != nil {
		t.Fatal(err)
	}
	if st, err = Load(p); err != nil || len(st.Desired.Disabled) != 1 || st.Desired.Disabled[0] != ipc.Folder("new") || string(st.unknown["later"]) != "1" {
		t.Fatalf("%+v, %v", st, err)
	}
}
