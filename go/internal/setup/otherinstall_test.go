package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"nestbox/internal/layout"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/sysservice"
)

// actingCalls are the service manager's commands that change a system service.
var actingCalls = []string{"launchctl bootstrap", "launchctl kickstart", "launchctl bootout", "sudo",
	"systemctl --user enable", "systemctl --user disable", "systemctl --user restart"}

func (m *host) acted(from int) []string {
	m.t.Helper()
	m.sh.mu.Lock()
	defer m.sh.mu.Unlock()
	var out []string
	for _, c := range m.sh.calls[from:] {
		for _, p := range actingCalls {
			if strings.HasPrefix(c, p) {
				out = append(out, c)
			}
		}
	}
	return out
}

// heldByOther makes the service manager report the system service of the
// host's name loaded from another install's definition file.
func (m *host) heldByOther(file string) {
	m.sh.mu.Lock()
	defer m.sh.mu.Unlock()
	m.sh.loaded, m.sh.loadedFrom = true, file
}

const otherAgent = "/srv/b/Library/LaunchAgents/nestbox.keeper.plist"

func TestInstallLeavesASystemServiceOfAnotherInstallAlone(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		env        layout.Env
		name, file string
	}{
		{layout.MacOS, "nestbox.keeper", otherAgent},
		{layout.Linux, "nestbox.service", "/home/other/.config/systemd/user/nestbox.service"},
	} {
		m := newHost(t, c.env)
		m.heldByOther(c.file)
		err := m.run()
		want := c.name + " belongs to another nestbox install (" + c.file + "); nothing was changed. " +
			"To install apart from it, set NESTBOX_DATA_HOME."
		if err == nil || err.Error() != want {
			t.Fatalf("%v: %v, want %q", c.env, err, want)
		}
		if a := m.acted(0); len(a) != 0 {
			t.Errorf("%v: acted on the other install: %v", c.env, a)
		}
		if hostswitch.FileExists(m.lay.Data) {
			t.Errorf("%v: the data location was created", c.env)
		}
	}
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestARerunUninstallAndAutostartLeaveASystemServiceOfAnotherInstallAlone(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.MacOS)
	m.mustRun()
	agent := filepath.Join(m.home, "Library", "LaunchAgents", "nestbox.keeper.plist")
	before, _ := os.ReadFile(agent)
	m.setSelf("nestbox program, build 2") // a rerun would restart the system service
	other := filepath.Join(m.home, "elsewhere", "nestbox.keeper.plist")
	m.heldByOther(other)
	from := len(m.sh.calls)
	tail := "nestbox.keeper belongs to another nestbox install (~/elsewhere/nestbox.keeper.plist); nothing was changed. "
	if err := m.run(); err == nil || err.Error() != tail+"To install apart from it, set NESTBOX_DATA_HOME." {
		t.Errorf("rerun: %v", err)
	}
	for _, on := range []bool{true, false} {
		if out, err := m.autostart(on); err == nil || err.Error() != tail+"To act on this install, set its NESTBOX_DATA_HOME." {
			t.Errorf("autostart %v: %v\n%s", on, err, out)
		}
	}
	if out, err := m.uninstall(config.UninstallOptions{Purge: true}, "y"); err == nil ||
		err.Error() != tail+"To act on this install, set its NESTBOX_DATA_HOME." || strings.Contains(out, "Continue?") {
		t.Errorf("uninstall: %v\n%s", err, out)
	}
	if a := m.acted(from); len(a) != 0 {
		t.Errorf("acted on the other install: %v", a)
	}
	if after, _ := os.ReadFile(agent); string(after) != string(before) || !hostswitch.FileExists(m.lay.Data) {
		t.Error("the install's own files changed")
	}
}

// launchdStandIn stands for one account's launchd and systemd: a system
// service is loaded under its name from the file it was loaded from.
type launchdStandIn struct {
	mu      sync.Mutex
	calls   []string
	loaded  map[string]string // name: definition file
	unitDir string            // where systemd reads the account's units
}

func (s *launchdStandIn) run(_ context.Context, name string, args ...string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	line := strings.Join(append([]string{name}, args...), " ")
	s.calls = append(s.calls, line)
	last := args[len(args)-1]
	label := filepath.Base(last)
	switch {
	case strings.HasPrefix(line, "launchctl bootstrap user/"):
		s.loaded[strings.TrimSuffix(label, ".plist")] = last
	case strings.HasPrefix(line, "launchctl print"), strings.HasPrefix(line, "launchctl kickstart"):
		file, ok := s.loaded[label]
		if !ok {
			return nil, &sysservice.ExitError{Code: 113}
		}
		return []byte("\tpath = " + file + "\n"), nil
	case strings.HasPrefix(line, "launchctl bootout"):
		delete(s.loaded, label)
	case strings.HasPrefix(line, "systemctl --user enable --now"):
		s.loaded[label] = filepath.Join(s.unitDir, label)
	case strings.HasPrefix(line, "systemctl --user show"):
		return []byte("FragmentPath=" + s.loaded[label] + "\n"), nil
	case strings.HasPrefix(line, "systemctl --user is-"):
		if _, ok := s.loaded[label]; !ok {
			return nil, &sysservice.ExitError{Code: 3}
		}
	case strings.HasPrefix(line, "systemctl --user disable"):
		delete(s.loaded, label)
	}
	return nil, nil
}

// apart is a second install of the host's account at its own data location,
// on the same service manager.
func apart(t *testing.T, m *host, sm *launchdStandIn, env layout.Env) *host {
	t.Helper()
	dataHome, err := os.MkdirTemp("/tmp", "nbap")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dataHome) })
	b := newHost(t, env)
	lay, err := layout.New(env, m.home, func(k string) string {
		if k == layout.DataHomeEnv {
			return dataHome
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	b.home, b.lay, b.cfg.Layout = m.home, lay, lay
	b.svc, err = sysservice.New(sysservice.Config{Layout: lay, Env: env, Run: sm.run, RunTTY: sm.run, UID: 501,
		SystemDir: m.sh.sysDir, AccountHome: m.home})
	if err != nil {
		t.Fatal(err)
	}
	b.cfg.Platform = b.svc
	return b
}

//gate:slow two or three installs in one test, each recording and fsyncing its steps; the time follows the host's load
func TestTwoInstallsAtTwoDataLocationsEachStartRestartAndUninstallTheirOwn(t *testing.T) {
	t.Parallel()
	for _, env := range []layout.Env{layout.MacOS, layout.Linux} {
		sm := &launchdStandIn{loaded: map[string]string{}}
		a := newHost(t, env)
		sm.unitDir = filepath.Join(a.home, ".config", "systemd", "user")
		var err error
		a.svc, err = sysservice.New(sysservice.Config{Layout: a.lay, Env: env, Run: sm.run, RunTTY: sm.run, UID: 501,
			SystemDir: a.sh.sysDir, AccountHome: a.home})
		if err != nil {
			t.Fatal(err)
		}
		a.cfg.Platform = a.svc
		b := apart(t, a, sm, env)
		nameA, fileA := a.svc.Definition()
		nameB, fileB := b.svc.Definition()
		if nameA == nameB || fileA == fileB {
			t.Fatalf("%v: one name for two installs: %s %s", env, nameA, fileA)
		}
		if !strings.Contains(nameB, ".") || !strings.HasPrefix(nameB, "nestbox") {
			t.Fatalf("%v: name %s", env, nameB)
		}
		// The variable reaches the second install's definition.
		b.mustRun()
		def, _ := os.ReadFile(fileB)
		contains(t, string(def), layout.DataHomeEnv)
		contains(t, string(def), filepath.Dir(b.lay.Data))
		a.mustRun()
		if len(sm.loaded) != 2 {
			t.Fatalf("%v: loaded %v, want both installs", env, sm.loaded)
		}
		// A rerun with a new program restarts each install's own only.
		for _, h := range []*host{a, b} {
			h.setSelf("nestbox program, build 2")
			from := len(sm.calls)
			h.mustRun()
			own, _ := h.svc.Definition()
			other := map[bool]string{true: nameB, false: nameA}[h == a]
			for _, c := range sm.calls[from:] {
				if strings.Contains(c, other) && !strings.Contains(c, own) {
					t.Errorf("%v: %s's rerun named the other install: %s", env, own, c)
				}
			}
		}
		from := len(sm.calls)
		if out, err := b.uninstall(config.UninstallOptions{}, "y"); err != nil {
			t.Fatalf("%v: uninstall: %v\n%s", env, err, out)
		}
		for _, c := range sm.calls[from:] {
			if strings.Contains(c, nameA+" ") || strings.HasSuffix(c, nameA) {
				t.Errorf("%v: the second install's uninstall named the first: %s", env, c)
			}
		}
		if _, ok := sm.loaded[filepath.Base(nameA)]; !ok {
			t.Errorf("%v: the first install's system service is gone: %v", env, sm.loaded)
		}
		if len(sm.loaded) != 1 || !hostswitch.FileExists(fileA) || hostswitch.FileExists(fileB) {
			t.Errorf("%v: after uninstall loaded %v", env, sm.loaded)
		}
	}
}
