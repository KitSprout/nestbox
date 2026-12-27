package changes_test

import (
	"reflect"
	"strings"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/changes/view"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/ipc"
)

func (w *world) menu() view.Menu {
	w.T.Helper()
	r := w.Call(coretest.Terminal(), true, changes.OpMenu, struct{}{})
	if !r.OK {
		w.T.Fatalf("%+v", r.Error)
	}
	var m view.Menu
	w.Decode(r, &m)
	return m
}

// setting is one setting of the menu: the host's, or the folder's.
func settingIn(t *testing.T, m view.Menu, folder, key string) view.MenuSetting {
	t.Helper()
	list := m.Settings
	for _, f := range m.Folders {
		if f.Folder == folder {
			list = f.Settings
		}
	}
	for _, s := range list {
		if s.Key == key {
			return s
		}
	}
	t.Fatalf("no %s for %q in the menu", key, folder)
	return view.MenuSetting{}
}

func TestTheMenuSaysEachValueAndWhereItComesFrom(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "[usage]\ninterval = \"24h\"\n[defaults.messaging]\nscope = \"folder\"\n")
	writeFile(t, w.Layout.UserSettings(), `{"model": "opus", "permissions": {"defaultMode": "plan"}}`)
	writeFile(t, w.local(), `{"sandbox": {"enabled": true}, "model": "sonnet"}`)
	w.o.c.Publish(facts.SetClaudeVersion(ipc.Folder("web"), "2.1.351"))
	w.Settle()
	m := w.menu()
	for _, c := range []struct {
		folder, key                        string
		own, value, from, under, underFrom string
		form                               string
	}{
		{"", "usage.interval", `"24h"`, "1d", "", "10m", "default", "text"},
		{"", "update.claude", "", "auto", "default", "auto", "default", "choice"},
		{"", "blacklist.flags", "", "", "default", "", "default", "list"},
		{"web", "folder.messaging.scope", "", "folder", "host default", "folder", "host default", "choice"},
		{"web", "folder.capacity", "", "", "default", "", "default", "text"},
		{"web", "folder.permission_mode", "", "plan", "user settings", "plan", "user settings", "choice"},
		{"web", "model", `"sonnet"`, "sonnet", "", "opus", "user settings", "text"},
		{"web", "sandbox.enabled", "true", "true", "", "false", "default", "switch"},
		{"entry", "model", "", "opus", "user settings", "opus", "user settings", "text"},
		{"entry", "sandbox.enabled", "", "false", "default", "false", "default", "switch"},
	} {
		s := settingIn(t, m, c.folder, c.key)
		got := []string{s.Own, s.Value, s.From, s.Under, s.UnderFrom, s.Form}
		if want := []string{c.own, c.value, c.from, c.under, c.underFrom, c.form}; !reflect.DeepEqual(got, want) {
			t.Errorf("%s of %q: %q, not %q", c.key, c.folder, got, want)
		}
		if s.About == "" {
			t.Errorf("%s says nothing about itself", c.key)
		}
	}
	for key, says := range map[string]string{"folder.capacity": "Claude Code's own", "folder.service.extra_flags": "none", "model": "Claude Code's own"} {
		if s := settingIn(t, m, "web", key); s.Nothing != says {
			t.Errorf("no value of %s means %q", key, s.Nothing)
		}
	}
	if s := settingIn(t, m, "web", "folder.permission_mode"); len(s.Choices) != 6 {
		t.Errorf("the modes are not those of the version: %q", s.Choices)
	}
	if s := settingIn(t, m, "web", "folder.messaging.scope"); s.Parent != "defaults.messaging.scope" {
		t.Errorf("its host default is %q", s.Parent)
	}
	if s := settingIn(t, m, "web", "model"); !s.Claude || !strings.Contains(s.About, "settings.local.json") {
		t.Errorf("%+v", s)
	}
	if s := settingIn(t, m, "entry", "model"); !strings.Contains(s.About, ".claude/settings.json") {
		t.Errorf("%+v", s)
	}
}

func TestTheMenuHasEverySettingOnceAndNoneWithACommandOfItsOwn(t *testing.T) {
	t.Parallel()
	m := newWorld(t, "").menu()
	if m.Settings[0].Key != "host_name" && m.Settings[0].Key != "update.claude" || m.Settings[0].Group != "" {
		t.Errorf("the first is %+v", m.Settings[0])
	}
	group, seen := "", map[string]bool{}
	for _, s := range m.Settings {
		if s.Group != group && seen["group "+s.Group] {
			t.Errorf("the group %q is in two places", s.Group)
		}
		group = s.Group
		if seen[s.Key] || strings.HasPrefix(s.Key, "folder.") || strings.HasPrefix(s.Key, "entry.") || s.Key == "rules.schema" {
			t.Errorf("%s is out of place", s.Key)
		}
		seen[s.Key], seen["group "+group] = true, true
	}
	if len(m.Folders) != 2 || m.Folders[0].Folder != "entry" || m.Folders[1].Folder != "web" {
		t.Fatalf("folders %+v", m.Folders)
	}
	for _, s := range m.Folders[1].Settings {
		if s.Key == "folder.path" || s.Key == "folder.short" {
			t.Errorf("%s has a command of its own", s.Key)
		}
	}
}

func TestTheMenuOnlyShowsWhatItCannotChange(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	writeFile(t, w.local(), `{"model": `)
	s := settingIn(t, w.menu(), "web", "model")
	if !strings.Contains(s.Fixed, "not valid JSON") {
		t.Errorf("%+v", s)
	}
}

// Whether sessions opened by hand load nestbox's plugin is one host row, read
// from Claude Code's user settings at each request and only shown, with the
// command that changes it.
func TestTheMenuShowsThePluginOfSessionsOpenedByHandFromTheUserSettings(t *testing.T) {
	t.Parallel()
	w := newWorld(t, "")
	s := settingIn(t, w.menu(), "", "nestbox plugin")
	if s.Value != "off" || s.From != "user settings" || !s.Claude || s.Group != "Other" ||
		!strings.Contains(s.Fixed, "nestbox plugin full | off") || !strings.Contains(s.Fixed, "/plugin") {
		t.Fatalf("off: %+v", s)
	}
	writeFile(t, w.Layout.UserSettings(), `{"extraKnownMarketplaces": {"nestbox-local": {}}, "enabledPlugins": {"nestbox@nestbox-local": true}}`)
	if s := settingIn(t, w.menu(), "", "nestbox plugin"); s.Value != "full" {
		t.Fatalf("full: %+v", s)
	}
}
