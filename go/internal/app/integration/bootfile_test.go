package integration

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// plantBootFiles makes what install makes for an Unraid installation whose
// plugin files are under root: the control script, the service.env, and the
// rows that record the spec and the file's digest. It returns the file's
// path and its content. The host has run once, so its database has the
// install table.
func plantBootFiles(t *testing.T, m *host, root, plugin string) (path string, content []byte) {
	t.Helper()
	b := under
	env := map[string]string{"HOME": m.home, "XDG_DATA_HOME": filepath.Join(m.home, "data")}
	lay, err := layout.New(layout.Unraid, m.home, func(k string) string { return env[k] })
	if err != nil {
		t.Fatal(err)
	}
	mgr, err := sysservice.New(sysservice.Config{Layout: lay, Env: layout.Unraid, Plugin: plugin, Root: root})
	if err != nil {
		t.Fatal(err)
	}
	spec := sysservice.Spec{Exe: lay.Bin(), Env: map[string]string{"PATH": "/usr/bin:/bin", "XDG_DATA_HOME": env["XDG_DATA_HOME"]}}
	f := mgr.Files(spec)[0]
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.Path, f.Content, 0o600); err != nil {
		t.Fatal(err)
	}
	text, err := sysservice.EncodeSpec(spec)
	if err != nil {
		t.Fatal(err)
	}
	db, err := store.Open(b.layout(m.home), store.Options{Reader: store.Form, Version: "planted"})
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	err = db.Tx(context.Background(), func(tx *store.Tx) error {
		for name, value := range map[string]string{sysservice.SpecRow: text, sysservice.BootFileRow(f.Path): sysservice.Hash(f.Content)} {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO setup_steps (name, value, at) VALUES (?, ?, 0)`, name, value); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return f.Path, f.Content
}

// bootFileEvents lists what the events of the start-at-boot check say.
func bootFileEvents(t *testing.T, m *host) []string {
	t.Helper()
	r := m.command("events", "--all", "--json")
	var listed struct {
		Events []struct {
			Code string `json:"code"`
			What string `json:"what"`
		} `json:"rows"`
	}
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &listed) != nil {
		t.Fatalf("events --json:\n%s", r)
	}
	var out []string
	for _, e := range listed.Events {
		if e.Code == "boot_file_changed" {
			out = append(out, e.What)
		}
	}
	return out
}

// A start-at-boot file that is missing or edited is put back when the warden
// starts, with an event; with system_service.restore off it is left and the event
// says so. The system service manager of the Unraid plugin is a stand-in folder, so
// the scenario touches nothing outside the host's home. It runs on Linux,
// where the plain layout and the plugin's put the data in the same place.
func TestAMissingOrEditedStartAtBootFileIsPutBackOrLeftByTheSetting(t *testing.T) {
	scenario(t)
	if runtime.GOOS != "linux" {
		t.Skip("the scenario's installation is the Unraid plugin's, whose layout equals the plain one only on Linux")
	}
	m := newHost(t, under)
	root := filepath.Join(m.home, "unraid")
	m.extraEnv = []string{"NESTBOX_SYSTEM_SERVICE=unraid", "NESTBOX_UNRAID_PLUGIN=nestbox-itest", "NESTBOX_TEST_UNRAID_ROOT=" + root}
	m.startSystemService()
	m.waitStatus()
	m.stopSystemService()
	path, want := plantBootFiles(t, m, root, "nestbox-itest")

	fileIs := func(content string) func() bool {
		return func() bool { b, err := os.ReadFile(path); return err == nil && string(b) == content }
	}

	// Missing: put back at the warden's start.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	if !within(patience, fileIs(string(want))) {
		t.Fatalf("the missing file was not put back\n%s", m.systemServiceOutput())
	}
	m.waitStatus()
	// The event is recorded a moment after the file is put back.
	var got []string
	if !within(patience, func() bool {
		got = bootFileEvents(t, m)
		return len(got) > 0 && strings.Contains(got[0], "put it back")
	}) {
		t.Fatalf("events of the check: %v", got)
	}
	m.stopSystemService()

	// Edited: put back too.
	if err := os.WriteFile(path, []byte("edited\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	if !within(patience, fileIs(string(want))) {
		t.Fatalf("the edited file was not put back\n%s", m.systemServiceOutput())
	}
	m.waitStatus()
	m.stopSystemService()

	// With system_service.restore off the file is left as it is, and the event says so.
	if err := os.WriteFile(m.data("config", "host.toml"), []byte("schema = 2\n[system_service]\nrestore = false\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("edited again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.startSystemService()
	m.waitStatus()
	if !within(patience, func() bool {
		for _, o := range bootFileEvents(t, m) {
			if strings.Contains(o, "system_service.restore is off") {
				return true
			}
		}
		return false
	}) {
		t.Fatalf("no event says the file was left: %v\n%s", bootFileEvents(t, m), m.systemServiceOutput())
	}
	if !fileIs("edited again\n")() {
		t.Error("the file was put back with system_service.restore off")
	}
	m.stopSystemService()
}
