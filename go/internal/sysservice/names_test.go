package sysservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

// placeAt is a manager whose data location is put in dataHome (nothing:
// the default) for an account whose home is home.
func placeAt(t *testing.T, env layout.Env, home, dataHome string, run Runner) *Manager {
	t.Helper()
	l, err := layout.New(env, home, func(k string) string {
		if k == layout.DataHomeEnv {
			return dataHome
		}
		return ""
	})
	if err != nil {
		t.Fatal(err)
	}
	if run == nil {
		run = (&fakeRun{reply: map[string]error{}, out: map[string]string{}}).run
	}
	m, err := New(Config{Layout: l, Env: env, Run: run, RunTTY: run, UID: 501, SystemDir: filepath.Join(home, "sys"), AccountHome: home})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func idOf(path string) string {
	sum := sha256.Sum256([]byte(path))
	return hex.EncodeToString(sum[:])[:8]
}

func TestTheDefaultDataLocationKeepsTheDefaultNames(t *testing.T) {
	home := t.TempDir()
	for _, c := range []struct {
		env        layout.Env
		name, file string
	}{
		{layout.MacOS, "nestbox.keeper", filepath.Join(home, "Library", "LaunchAgents", "nestbox.keeper.plist")},
		{layout.Linux, "nestbox.service", filepath.Join(home, ".config", "systemd", "user", "nestbox.service")},
	} {
		m := placeAt(t, c.env, home, "", nil)
		if n, f := m.Definition(); n != c.name || f != c.file {
			t.Errorf("%v: %s at %s, want %s at %s", c.env, n, f, c.name, c.file)
		}
		// A variable that names the default place changes nothing.
		def, _ := layout.DefaultData(c.env, home)
		same := placeAt(t, c.env, home, filepath.Dir(def), nil)
		if n, _ := same.Definition(); n != c.name {
			t.Errorf("%v: the default place named by the variable is %s", c.env, n)
		}
	}
	mac := placeAt(t, layout.MacOS, home, "", nil)
	if got := mac.Names(); got.Boot != "nestbox.boot" {
		t.Errorf("boot label %q", got.Boot)
	}
}

func TestAnotherDataLocationGetsNamesWithItsID(t *testing.T) {
	home := t.TempDir()
	other := filepath.Join(t.TempDir(), "nb")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(other)
	if err != nil {
		t.Fatal(err)
	}
	id := idOf(filepath.Join(real, "nestbox"))
	mac := placeAt(t, layout.MacOS, home, other, nil)
	n := mac.Names()
	if n.Keeper != "nestbox.keeper."+id || n.Boot != "nestbox.boot."+id {
		t.Errorf("macOS names %+v, want the id %s", n, id)
	}
	if _, f := mac.Definition(); f != filepath.Join(home, "Library", "LaunchAgents", "nestbox.keeper."+id+".plist") {
		t.Errorf("agent file %s", f)
	}
	if fs := mac.Files(spec); filepath.Base(fs[1].Path) != "nestbox.boot."+id+".plist" ||
		!strings.Contains(string(fs[1].Content), "<string>nestbox.boot."+id+"</string>") {
		t.Errorf("boot daemon %s:\n%s", fs[1].Path, fs[1].Content)
	}
	if !strings.Contains(string(mac.Files(spec)[0].Content), "<string>nestbox.keeper."+id+"</string>") {
		t.Error("the agent's label is not its name")
	}
	lin := placeAt(t, layout.Linux, home, other, nil)
	if name, f := lin.Definition(); name != "nestbox-"+id+".service" || filepath.Base(f) != name {
		t.Errorf("systemd unit %s at %s", name, f)
	}
}

func TestASymlinkedSpellingOfAPlaceGetsTheSameName(t *testing.T) {
	home := t.TempDir()
	base := t.TempDir()
	place := filepath.Join(base, "place")
	if err := os.MkdirAll(place, 0o755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(place, link); err != nil {
		t.Fatal(err)
	}
	a := placeAt(t, layout.MacOS, home, place, nil).Names()
	b := placeAt(t, layout.MacOS, home, link+"/", nil).Names()
	if a != b {
		t.Errorf("one place, two names: %+v and %+v", a, b)
	}
	// The default place reached through a link is still the default.
	realHome := filepath.Join(base, "home")
	if err := os.MkdirAll(realHome, 0o755); err != nil {
		t.Fatal(err)
	}
	homeLink := filepath.Join(base, "homelink")
	if err := os.Symlink(realHome, homeLink); err != nil {
		t.Fatal(err)
	}
	l, err := layout.New(layout.MacOS, homeLink, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Config{Layout: l, Env: layout.MacOS, AccountHome: realHome})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Names().Keeper; got != KeeperLabel {
		t.Errorf("the default place through a link is named %s", got)
	}
}

func TestUnraidAndTheAddOnKeepTheirNames(t *testing.T) {
	home := t.TempDir()
	for _, env := range []layout.Env{layout.Unraid, layout.HAAddon} {
		m := placeAt(t, env, home, filepath.Join(home, "x"), nil)
		if n := m.Names(); n != defaultNames {
			t.Errorf("%v: %+v", env, n)
		}
	}
}

func TestAServiceLoadedFromAnotherDefinitionBelongsToAnotherInstall(t *testing.T) {
	home := t.TempDir()
	run := &fakeRun{reply: map[string]error{}, out: map[string]string{}}
	m := placeAt(t, layout.MacOS, home, "", run.run)
	ctx := context.Background()
	// Not loaded: nobody's.
	run.reply["launchctl print"] = &ExitError{Code: 113}
	if o, err := m.OtherInstall(ctx); err != nil || o != nil {
		t.Fatalf("not loaded: %+v %v", o, err)
	}
	// Loaded from its own file.
	_, own := m.Definition()
	run.reply["launchctl print"] = nil
	run.out["launchctl print"] = "user/501/nestbox.keeper = {\n\tactive count = 1\n\tpath = " + own +
		"\n\tstdout path = /x/keeper.jsonl\n\tprogram = /x/bin/nestbox\n}\n"
	if o, err := m.OtherInstall(ctx); err != nil || o != nil {
		t.Fatalf("own: %+v %v", o, err)
	}
	// Loaded from another file.
	run.out["launchctl print"] = "user/501/nestbox.keeper = {\n\tstdout path = /x/keeper.jsonl\n\tpath = /srv/b/Library/LaunchAgents/nestbox.keeper.plist\n}\n"
	o, err := m.OtherInstall(ctx)
	if err != nil || o == nil || o.Name != "nestbox.keeper" || o.Definition != "/srv/b/Library/LaunchAgents/nestbox.keeper.plist" {
		t.Fatalf("other: %+v %v", o, err)
	}
	if !run.has("launchctl print user/501/nestbox.keeper") {
		t.Errorf("calls %v", run.calls)
	}

	lrun := &fakeRun{reply: map[string]error{}, out: map[string]string{}}
	lin := placeAt(t, layout.Linux, home, "", lrun.run)
	lrun.reply["systemctl --user show"] = nil
	lrun.out["systemctl --user show"] = "FragmentPath=\n"
	if o, err := lin.OtherInstall(ctx); err != nil || o != nil {
		t.Fatalf("systemd, not loaded: %+v %v", o, err)
	}
	lrun.out["systemctl --user show"] = "FragmentPath=/home/other/.config/systemd/user/nestbox.service\n"
	if o, err := lin.OtherInstall(ctx); err != nil || o == nil || o.Name != "nestbox.service" ||
		o.Definition != "/home/other/.config/systemd/user/nestbox.service" {
		t.Fatalf("systemd, other: %+v %v", o, err)
	}
	if !lrun.has("systemctl --user show -p FragmentPath nestbox.service") {
		t.Errorf("calls %v", lrun.calls)
	}
}
