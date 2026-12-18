package setup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func TestInstallWritesTheHostNameBeforeTheSystemServiceStarts(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.HostName = "studio-2"
	m.mustRun()
	b, err := os.ReadFile(m.lay.HostSettings())
	if err != nil || !strings.Contains(string(b), `host_name = "studio-2"`) {
		t.Fatalf("host.toml: %q, %v", b, err)
	}
	if m.rows("")[stepHost] != "done" {
		t.Fatalf("the step is not recorded: %v", m.rows(""))
	}
}

func TestARerunKeepsTheHostNameTheUserChose(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.cfg.HostName = "studio-2"
	m.mustRun()
	if err := os.WriteFile(m.lay.HostSettings(), []byte("schema = 1\nhost_name = \"kitchen\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.cfg.HostName = "other-host"
	m.mustRun()
	b, _ := os.ReadFile(m.lay.HostSettings())
	if !strings.Contains(string(b), `"kitchen"`) || strings.Contains(string(b), "other-host") {
		t.Fatalf("the rerun changed the name:\n%s", b)
	}
}

func TestInstallLeavesAHostNameTheFileAlreadyHas(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.HostSettings(), []byte("schema = 1\nhost_name = \"kitchen\"\n\n[usage]\nrecord = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.cfg.HostName = "studio-2"
	m.mustRun()
	b, _ := os.ReadFile(m.lay.HostSettings())
	if !strings.Contains(string(b), `host_name = "kitchen"`) || !strings.Contains(string(b), "record = true") ||
		strings.Contains(string(b), "studio-2") {
		t.Fatalf("host.toml:\n%s", b)
	}
}

func TestInstallWithNoHostNameGivenWritesNone(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	if b, err := os.ReadFile(m.lay.HostSettings()); err == nil && strings.Contains(string(b), "host_name") {
		t.Fatalf("host.toml:\n%s", b)
	}
}

func TestInstallsResultNamesTheHostByTheNameInEffect(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	if err := os.MkdirAll(filepath.Dir(m.lay.HostSettings()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(m.lay.HostSettings(), []byte("schema = 1\nhost_name = \"kitchen\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m.cfg.HostName = "studio-2"
	m.mustRun()
	if !strings.Contains(m.out.String(), "The entry is online as kitchen/entry in the Claude app.") {
		t.Errorf("the result does not name the host by the name host.toml holds:\n%s", m.out)
	}
}
