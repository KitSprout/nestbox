package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// pendingDirectEdits lists the ids of the pending direct edits, as the
// changes command shows them.
func (m *host) pendingDirectEdits() []string {
	m.t.Helper()
	r := m.command("changes", "--json")
	if r.code != 0 {
		return nil
	}
	var l struct {
		Changes []struct{ ID, Kind, State string } `json:"rows"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &l); err != nil {
		m.t.Fatalf("changes --json: %v\n%s", err, r)
	}
	var out []string
	for _, c := range l.Changes {
		if c.Kind == "direct_edit" && c.State == "pending" {
			out = append(out, c.ID)
		}
	}
	return out
}

// Drill: a hand edit of host.toml that needs confirmation is held as one
// pending change; the warden is killed; the new warden finds the same
// pending change, proposes no second one and keeps it pending. A change
// command run without a real terminal is refused with exit 3.
func TestAPendingDirectEditOutlivesAWardenRestart(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	m.startSystemService()
	m.waitStatus()
	file := m.data("config", "host.toml")
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("schema = 1\n\n[entry]\ncapacity = 3\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var first []string
	if !eventually(func() bool { first = m.pendingDirectEdits(); return len(first) == 1 }) {
		t.Fatalf("the edit was not held pending: %v\n%s", first, m.systemServiceOutput())
	}
	warden := m.wardenPID()
	if warden == 0 {
		t.Fatal("no warden")
	}
	if err := syscall.Kill(warden, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	if !eventually(func() bool { w := m.wardenPID(); return w != 0 && w != warden }) {
		t.Fatal("the warden was not started again")
	}
	m.waitStatus()
	var again []string
	if !eventually(func() bool { again = m.pendingDirectEdits(); return len(again) >= 1 }) || len(again) != 1 ||
		again[0] != first[0] {
		t.Fatalf("after the restart: %v, before %v", again, first)
	}
	r := m.command("settings", "set", "usage.interval", "20m")
	if r.code != 3 {
		t.Fatalf("a change command without a terminal: %s", r)
	}
	show := m.command("settings", "--folder", "entry")
	if show.code != 0 || !strings.HasPrefix(show.stdout, "entry  ") || !strings.Contains(show.stdout, "\nKEY  VALUE  LEVEL\n") {
		t.Fatalf("settings: %s", show)
	}
	if later := m.pendingDirectEdits(); len(later) != 1 || later[0] != first[0] {
		t.Fatalf("later after the restart: %v, before %v", later, first)
	}
	m.stopSystemService()
}
