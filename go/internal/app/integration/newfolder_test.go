package integration

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/fakeclaude"
)

// The host entry is online with no folder designated; a folder is added
// by one confirmation; its service starts in that folder, and Claude Code's
// trust of the folder was written before the start: the stand-in reads the
// trust at its start as Claude Code does and refuses an untrusted folder, so
// a start before the trust would show as an exit and a restart.
func TestAFolderAddedToAnOnlineHostStartsItsServiceWithItsTrustWritten(t *testing.T) {
	scenario(t)
	m, records, exe := claudeFiles(t, fakeclaude.Control{Service: fakeclaude.Service{Register: true, Trust: true}})
	// The entry's trust, as install writes it.
	entryDir := filepath.Join(filepath.Dir(m.p.dataLocation(m.home)), "nestbox-entry")
	if err := os.MkdirAll(entryDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if resolved, err := filepath.EvalSymlinks(entryDir); err == nil {
		entryDir = resolved
	}
	trust, _ := json.Marshal(map[string]any{"projects": map[string]any{entryDir: map[string]any{"hasTrustDialogAccepted": true}}})
	if err := os.WriteFile(filepath.Join(m.home, ".claude.json"), trust, 0o600); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	under.plantVerifiedClaude(t, m.home, exe)
	m.startSystemService()
	m.waitEntry("online", isOnline)
	if doc, _, ok := m.statusJSON(); !ok || len(doc["folders"].([]any)) != 1 {
		t.Fatalf("a folder was designated before any was added: %v", doc["folders"])
	}
	_, folders := folderServices(t, m, records, "web")
	if folders["web"] == 0 {
		t.Fatalf("no service for the folder: %+v", m.services(records))
	}
	b, err := os.ReadFile(filepath.Join(m.home, ".claude.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Projects map[string]struct {
			Trusted bool `json:"hasTrustDialogAccepted"`
		} `json:"projects"`
	}
	if err := json.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(m.home, "web")
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	if !doc.Projects[dir].Trusted {
		t.Fatalf("the folder's trust is not written: %s", b)
	}
	m.waitEntry("online with the folder added", isOnline)
	m.waitFolderOnline("web")
	if n := len(m.services(records)); n != 2 {
		t.Fatalf("%d service starts, want one of the entry and one of the folder: %+v", n, m.services(records))
	}
	if l := m.logLines("online.trust"); l != "" {
		t.Fatalf("a service stopped for an untrusted folder:\n%s", l)
	}
	m.stopSystemService()
}
