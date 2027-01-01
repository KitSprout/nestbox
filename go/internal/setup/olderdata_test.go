package setup

import (
	"context"
	"errors"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/store"
)

// asEarlierBuild marks the host's database as an earlier build under other
// names left it: the store's own row at its first form.
func (m *host) asEarlierBuild() {
	m.t.Helper()
	db, err := store.Open(m.lay, store.Options{Reader: 1, Version: "1.0.0", Clock: m.clk})
	if err != nil {
		m.t.Fatal(err)
	}
	defer db.Close()
	if err := db.Tx(context.Background(), func(tx *store.Tx) error {
		_, err := tx.Exec(`UPDATE schema SET version = 1, written_by = '0.1.0' WHERE module = 'store'`)
		return err
	}); err != nil {
		m.t.Fatal(err)
	}
}

func TestInstallOverAnEarlierBuildsDataRefusesInOneLineThatSaysWhatToDo(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.asEarlierBuild()
	err := m.run()
	var older *store.OlderError
	if !errors.As(err, &older) {
		t.Fatalf("install over an earlier build's data: %v", err)
	}
	if msg := err.Error(); strings.Contains(msg, "\n") ||
		!strings.Contains(msg, "no release converts this data") || strings.Contains(msg, "purge") {
		t.Errorf("the error is not one line that says how it stands: %q", msg)
	}
}

func TestUninstallPurgeRemovesAnEarlierBuildsData(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	m.asEarlierBuild()
	key := m.entryKey()
	out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y")
	if err != nil {
		t.Fatalf("uninstall --purge: %v\n%s", err, out)
	}
	if hostswitch.FileExists(m.lay.Data) || hostswitch.FileExists(m.lay.Entry) {
		t.Error("the data location or the entry's folder is still there after --purge")
	}
	if doc := m.globalDoc(); doc["remoteDialogSeen"] != nil || m.trusted(key) {
		t.Errorf("the consent or the trust install wrote is still there: %v", doc)
	}
}
