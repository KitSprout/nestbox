package core_test

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"nestbox/internal/core"
	"nestbox/internal/coretest"
)

func TestEveryContributorSaysWhatAChangeAffects(t *testing.T) {
	a := &testModule{name: "a", start: func(c core.Core) error {
		c.Contribute(core.ImpactPart(func(folder string, k core.ImpactKind) []string {
			return []string{"3 messages for " + folder + " on " + string(k)}
		}))
		return nil
	}}
	b := &testModule{name: "b", start: func(c core.Core) error {
		c.Contribute(core.ImpactPart(func(folder string, k core.ImpactKind) []string {
			if k == core.ImpactDisable {
				return nil
			}
			return []string{"1 rule"}
		}))
		return nil
	}}
	h := coretest.New(t, coretest.Options{}, a, b)
	_ = h
	c := a.c
	if got := c.Impact("web", core.ImpactRemove); !slices.Equal(got, []string{"3 messages for web on remove", "1 rule"}) {
		t.Fatalf("remove: %v", got)
	}
	if got := c.Impact("web", core.ImpactDisable); !slices.Equal(got, []string{"3 messages for web on disable"}) {
		t.Fatalf("disable: %v", got)
	}
}

func TestReloadingTheSettingsTakesUpAFileAModuleWrote(t *testing.T) {
	m := &testModule{name: "m"}
	h := coretest.New(t, coretest.Options{}, m)
	var seen int
	m.c.On(core.OnNotify(core.NotifySettings, core.Report, func(any) { seen++ }))
	if err := os.MkdirAll(filepath.Dir(h.Layout.FolderSettings()), 0o755); err != nil {
		t.Fatal(err)
	}
	file := "schema = 1\n\n[[folder]]\nshort = \"web\"\npath = \"/srv/web\"\n"
	if err := os.WriteFile(h.Layout.FolderSettings(), []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	set, err := m.c.SettingsFiles().Reload()
	if err != nil {
		t.Fatal(err)
	}
	h.Settle()
	if !set.HasFolder("web") || !m.c.Settings().HasFolder("web") {
		t.Fatalf("the reading in force does not list web")
	}
	if seen != 1 {
		t.Fatalf("the settings notification came %d times", seen)
	}
	if err := os.WriteFile(h.Layout.FolderSettings(), []byte("not = [toml"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.c.SettingsFiles().Reload(); err == nil {
		t.Fatal("a file that does not parse was taken")
	}
	if !m.c.Settings().HasFolder("web") {
		t.Fatal("a failed reload dropped the reading in force")
	}
}
