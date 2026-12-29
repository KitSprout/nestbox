package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/setup/records"
	"nestbox/internal/store"
)

// plantEntryPlace records the entry's place as install does for --entry.
func plantEntryPlace(t *testing.T, m *host, dir string) {
	t.Helper()
	lay := under.layout(m.home)
	if err := os.MkdirAll(filepath.Dir(lay.DB()), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(lay, store.Options{Reader: store.Form, Version: "planted"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(records.Module()); err != nil {
		t.Fatal(err)
	}
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps (name, value, at) VALUES ('entry_dir', ?, 0)`,
			`{"path":"`+dir+`","created":false}`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// Install gave the entry another place: the warden makes the entry there,
// and the command line lists it there; nothing is made at the default place.
func TestTheEntryIsWhereInstallRecordedItForTheWardenAndTheCommandLine(t *testing.T) {
	scenario(t)
	m := newHost(t, under)
	dir := filepath.Join(m.home, "projects", "my-entry")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("mine\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	plantEntryPlace(t, m, dir)
	m.startSystemService()
	m.waitStatus()
	r := m.command("folders", "--json")
	var listed struct {
		Folders []struct {
			Folder string `json:"folder"`
			Path   string `json:"path"`
		} `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &listed) != nil {
		t.Fatalf("folders --json:\n%s", r)
	}
	found := false
	for _, f := range listed.Folders {
		if f.Folder == "entry" {
			found = true
			if f.Path != dir {
				t.Errorf("the entry is listed at %s, want %s", f.Path, dir)
			}
		}
	}
	if !found {
		t.Fatalf("no entry in folders --json:\n%s", r)
	}
	if !eventually(func() bool { _, err := os.Stat(filepath.Join(dir, "CLAUDE.md")); return err == nil }) {
		t.Error("the warden wrote no CLAUDE.md at the recorded place")
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "notes.txt")); string(b) != "mine\n" {
		t.Error("a file of the folder changed")
	}
	if _, err := os.Stat(under.layout(m.home).DefaultEntry()); !os.IsNotExist(err) {
		t.Errorf("something was made at the default place: %v", err)
	}
}
