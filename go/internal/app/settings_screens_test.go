package app

import (
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/changes"
	"nestbox/internal/clitest"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/coretest"
	"nestbox/internal/decl"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
)

// programKeys stands in for the modules that declare the settings keys the
// settings screens read, with the program's own keys: every key of the
// program that the core and the changes module do not declare themselves.
type programKeys struct{ versions map[string]string }

func (programKeys) Name() string { return "keys" }

func (programKeys) Declare(d *decl.Decl) {
	own := map[string]bool{}
	for _, od := range core.Decls(changes.New()) {
		for _, k := range od.Keys() {
			own[k.Name()] = true
		}
	}
	for _, pd := range programDecls() {
		for _, k := range pd.Keys() {
			if !own[k.Name()] {
				d.Key(k)
				own[k.Name()] = true
			}
		}
	}
}

func (p programKeys) Start(c core.Core) error {
	c.Contribute(core.BootReader(func(answer func(string)) { answer("on") }))
	c.Contribute(core.DeliveryReader(func(folder string) core.Delivery {
		items, _, _ := events.EffectiveSubscriptions(c.Settings(), folder, core.EntryFolder)
		return core.Delivery{Items: items}
	}))
	for f, v := range p.versions {
		c.Publish(facts.SetClaudeVersion(ipc.Folder(f), v))
	}
	return nil
}

func writeText(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// The settings overview, a folder's screen and the entry's print what their
// expected files hold word for word, on a host whose folders' values come
// from several levels: the user settings, a folder's local and shared files,
// the service settings file nestbox writes and nestbox's own files.
func TestTheSettingsScreensPrintTheirExpectedTexts(t *testing.T) {
	var home, journal string
	keys := programKeys{versions: map[string]string{core.EntryFolder: "2.1.345", "journal": "2.1.345"}}
	mods := []core.Module{changes.New(changes.WithManagedDir(filepath.Join(os.TempDir(), "nestbox-no-managed-settings"))), keys}
	h := coretest.New(t, coretest.Options{Folders: []string{"journal"}, Before: func(l layout.Layout) {
		home = filepath.Dir(l.ConfigDir)
		journal = filepath.Join(home, "git", "journal")
		writeText(t, l.HostSettings(), "schema = 2\nhost_name = \"studio\"\n")
		writeText(t, l.FolderSettings(), "schema = 2\n\n[[folder]]\nshort = \"journal\"\npath = \""+journal+
			"\"\nsubscribe = [\"messages\"]\n\n  [folder.messaging]\n  scope = \"folder\"\n")
		// The user settings as a real one holds them: beside the keys the
		// screens show, keys of no kind they are for (the theme, the status
		// line, notifications, the update channel), which they only count.
		writeText(t, l.UserSettings(), `{"model":"opus",
  "enabledPlugins":{"a@m":true,"b@m":true,"c@m":true,"d@m":true,"e@m":false},
  "hooks":{"Stop":[{"hooks":[{"type":"command","command":"say done"}]}]},
  "modelSettings":{"opus":{"effort":"high"}},
  "extraKnownMarketplaces":{"m":{"source":{"source":"github","repo":"o/r"}}},
  "pluginConfigs":{"a@m":{"level":1}},
  "theme":"dark","statusLine":{"type":"command","command":"status.sh"},
  "agentPushNotifEnabled":true,"autoMemoryEnabled":true,"autoMode":{"enabled":false},
  "autoUpdatesChannel":"stable","minimumVersion":"2.1.340"}`)
		// The service settings file as nestbox writes it: its allow rules,
		// plugin, hooks switch and variables are its own; its deny rules
		// are the file protections.
		for _, f := range []string{core.EntryFolder, "journal"} {
			writeText(t, l.ServiceSettings(ipc.Folder(f).Parts()), `{"disableAllHooks":false,"enabledPlugins":{"nestbox@inline":true},
  "env":{"NESTBOX_FOLDER":"`+f+`"},
  "permissions":{"allow":["mcp__plugin_nestbox_nestbox__status_show"],"deny":["Read(//c/.credentials.json)","Edit(//d/**)"]}}`)
		}
		writeText(t, filepath.Join(journal, ".claude", "settings.json"),
			`{"model":"sonnet","crossSessionInbound":"accept","permissions":{"deny":["Bash(rm *)"]}}`)
		writeText(t, filepath.Join(journal, ".claude", "settings.local.json"),
			`{"permissions":{"defaultMode":"acceptEdits","allow":["Bash(go test *)","Read"]}}`)
		// The entry's own file sets a mode Claude Code does not take from a
		// folder's files.
		writeText(t, filepath.Join(l.Entry, ".claude", "settings.json"), `{"permissions":{"defaultMode":"auto"}}`)
	}}, mods...)
	t.Setenv("HOME", home) // paths under it are written with ~
	h.Settle()
	decls := core.Decls(mods...)
	clitest.Expected(t, "settings.txt", clitest.AtTerminal(t, decls, harnessTerminal{h}, "", "settings"), nil)
	clitest.Expected(t, "settings-folder.txt", clitest.AtTerminal(t, decls, harnessTerminal{h}, "", "settings", "--folder", "journal"), nil)
	clitest.Expected(t, "settings-entry.txt", clitest.AtTerminal(t, decls, harnessTerminal{h}, "", "settings", "--folder", "entry"), nil)
}
