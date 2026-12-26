package ccsettings

import (
	"fmt"
	"strings"
)

// The plugin that sessions the user opens by hand load from nestbox's local
// marketplace, as Claude Code's settings key them.
const (
	HandMarket   = "nestbox-local"
	HandPluginID = "nestbox@" + HandMarket
)

// HandPlugin is whether sessions the user opens by hand load nestbox's
// plugin, as Claude Code's user settings say: Registered when its local
// marketplace is known there, On when the plugin from it is enabled too.
type HandPlugin struct {
	Registered, On bool
	// Disabled: the plugin is installed and turned off there, as claude
	// plugin disable leaves it.
	Disabled bool
}

// Value is the state as the setting names it: full or off.
func (s HandPlugin) Value() string {
	if s.On {
		return "full"
	}
	return "off"
}

// ReadHandPlugin reads the state from the user settings file.
func ReadHandPlugin(userSettings string) (HandPlugin, error) {
	c, err := Read(File{Scope: User, Path: userSettings})
	if err != nil || !c.Exists {
		return HandPlugin{}, err
	}
	if c.ParseErr != nil {
		return HandPlugin{}, fmt.Errorf("%s cannot be read: %w", userSettings, c.ParseErr)
	}
	var s HandPlugin
	if v, err := c.Get(Path{"extraKnownMarketplaces", HandMarket}); err == nil {
		s.Registered = v.Present
	}
	if v, err := c.Get(Path{"enabledPlugins", HandPluginID}); err == nil {
		s.On = v.Present && strings.TrimSpace(string(v.Raw)) == "true"
		s.Disabled = v.Present && !s.On
	}
	return s, nil
}
