package setup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/setup/records"
	"nestbox/internal/store"
)

// userSettings reads the user settings file of the host; nil when there is none.
func (m *host) userSettings() map[string]any {
	m.t.Helper()
	b, err := os.ReadFile(m.lay.UserSettings())
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		m.t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		m.t.Fatal(err)
	}
	return doc
}

// stableSite makes the stable channel name claudeVersion and the latest one a
// newer version, so the channel that was followed shows in what is installed.
func stableSite(m *host) {
	m.site.SetChannel("latest", "2.9.9")
	m.site.SetChannel("stable", claudeVersion)
}

// putRow records a setup_steps row, as an earlier install would have.
func (m *host) putRow(name, value string) {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Migrate(records.Module()); err != nil {
		m.t.Fatal(err)
	}
	if err := (records.Table{DB: db, Clk: m.clk}).Put(context.Background(), name, value); err != nil {
		m.t.Fatal(err)
	}
}

// writeJSON writes a JSON file the way a user's own edit would leave it.
func writeJSON(t *testing.T, path string, doc map[string]any) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(path, append(b, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
}
