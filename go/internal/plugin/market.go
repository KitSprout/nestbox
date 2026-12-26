package plugin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// The local Claude Code marketplace that sessions opened by hand load the
// plugin from, when the user turns that on: Claude Code's own commands add
// the marketplace by its fixed path and install the plugin from it, which
// writes the user's Claude Code settings. The path is a link to the folder of
// the version in use, which holds the marketplace's file beside the plugin,
// so Claude Code reads the files of the version in use in place and its
// settings never change with an update.
const (
	// MarketName is the marketplace's name, as Claude Code's settings key it.
	MarketName = "nestbox-local"
	// PluginID is the plugin as Claude Code's enabledPlugins keys it.
	PluginID = pluginName + "@" + MarketName
)

// marketFile is the marketplace's file in a version's folder: one plugin,
// the version's plugin folder beside it.
func marketFile() []byte {
	b, _ := json.MarshalIndent(map[string]any{
		"name":  MarketName,
		"owner": map[string]string{"name": "Nestbox"},
		"plugins": []map[string]string{{"name": pluginName, "source": "./" + handPlugin,
			"description": "Nestbox's tools and hooks in the sessions you open yourself"}},
	}, "", "  ")
	return append(b, '\n')
}

// handPlugin is the folder, in a version's folder, of the plugin that
// sessions opened by hand load. Its hooks and tool process run bin/nestbox,
// not the version's own executable: such a session keeps the hook entries it
// started with, and the version it started under may be swept after an
// update while it is still open.
const handPlugin = "hand-plugin"

// WriteMarket writes the plugin of sessions opened by hand and the
// marketplace's file into the folder of version, and points the marketplace's
// fixed path at that folder.
func WriteMarket(lay layout.Layout, version string) error {
	dir := lay.NestboxDir(version)
	if err := Write(filepath.Join(dir, handPlugin), lay.Bin(), version); err != nil {
		return err
	}
	p := filepath.Join(dir, ".claude-plugin", "marketplace.json")
	want := marketFile()
	if have, ok, err := fsx.ReadIfExists(p); err != nil || !ok || !bytes.Equal(have, want) {
		if err := fsx.EnsureDir(filepath.Dir(p)); err != nil {
			return err
		}
		if err := fsx.WriteFile(p, want, fileMode); err != nil {
			return err
		}
	}
	link := lay.PluginMarket()
	if now, err := os.Readlink(link); err == nil && now == dir {
		return nil
	}
	// The link is replaced by renaming a new one over it, never removed first.
	tmp := fmt.Sprintf("%s.new-%d-%d", link, os.Getpid(), time.Now().UnixNano()) // two writers never share it
	defer os.Remove(tmp)
	if err := os.Symlink(dir, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, link)
}

// HandState is whether sessions the user opens by hand load nestbox's
// plugin, as Claude Code's user settings say: Registered when its local
// marketplace is known there, On when the plugin from it is enabled too.
type HandState struct {
	Registered, On bool
	// Disabled: the plugin is installed and turned off there, as claude
	// plugin disable leaves it.
	Disabled bool
}

// Value is the state as the setting names it: full or off.
func (s HandState) Value() string {
	if s.On {
		return "full"
	}
	return "off"
}

// ReadHand reads the state from the user settings file.
func ReadHand(userSettings string) (HandState, error) {
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.User, Path: userSettings})
	if err != nil || !c.Exists {
		return HandState{}, err
	}
	if c.ParseErr != nil {
		return HandState{}, fmt.Errorf("%s cannot be read: %w", userSettings, c.ParseErr)
	}
	var s HandState
	if v, err := c.Get(ccsettings.Path{"extraKnownMarketplaces", MarketName}); err == nil {
		s.Registered = v.Present
	}
	if v, err := c.Get(ccsettings.Path{"enabledPlugins", PluginID}); err == nil {
		s.On = v.Present && strings.TrimSpace(string(v.Raw)) == "true"
		s.Disabled = v.Present && !s.On
	}
	return s, nil
}
