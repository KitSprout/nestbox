package ccsettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
)

// The plugin that sessions the user opens by hand load from nestbox's local
// marketplace, as Claude Code's settings key them.
const (
	HandMarket   = "nestbox-local"
	HandPluginID = "nestbox@" + HandMarket
)

// The keys of the user settings that hold the two, and their paths.
const (
	marketsKey = "extraKnownMarketplaces"
	pluginsKey = "enabledPlugins"
)

var (
	handMarketPath = Path{marketsKey, HandMarket}
	handPluginPath = Path{pluginsKey, HandPluginID}
)

// HandPluginPaths are the key paths of the two in the user settings.
func HandPluginPaths() []Path { return []Path{handMarketPath, handPluginPath} }

// HandPlugin is what Claude Code's user settings say of nestbox's plugin in the
// sessions that the user opens by hand: its marketplace and the plugin, each as it is
// written there, and whether the file has the keys that hold them at all.
type HandPlugin struct {
	Market  Value `json:"market"`
	Plugin  Value `json:"plugin"`
	Markets bool  `json:"markets"`
	Plugins bool  `json:"plugins"`
}

// Enabled says that the plugin is there and turned on.
func (s HandPlugin) Enabled() bool {
	return s.Plugin.Present && strings.TrimSpace(string(s.Plugin.Raw)) == "true"
}

// On says that sessions opened by hand load the plugin: it is turned on, and Claude Code
// knows where it comes from.
func (s HandPlugin) On() bool { return s.Market.Present && s.Enabled() }

// Any says that the settings name the plugin or its marketplace.
func (s HandPlugin) Any() bool { return s.Market.Present || s.Plugin.Present }

// Same says that both states hold the same of the two.
func (s HandPlugin) Same(o HandPlugin) bool {
	return s.Market.Equal(o.Market) && s.Plugin.Equal(o.Plugin)
}

// Turned is the state with the plugin on, or with neither it nor its marketplace.
func (s HandPlugin) Turned(on bool) HandPlugin {
	if !on {
		return HandPlugin{Markets: s.Markets, Plugins: s.Plugins}
	}
	out := HandPlugin{Market: s.Market, Plugin: Value{Present: true, Raw: json.RawMessage("true")}, Markets: true, Plugins: true}
	out.Market.Present = true
	return out
}

// ReadHandPlugin reads the state from the user settings file.
func ReadHandPlugin(userSettings string) (HandPlugin, error) {
	c, err := Read(File{Scope: User, Path: userSettings})
	if err == nil {
		err = c.ParseErr
	}
	var s HandPlugin
	for _, x := range []struct {
		path Path
		take func(Value)
	}{{handMarketPath, func(v Value) { s.Market = v }}, {handPluginPath, func(v Value) { s.Plugin = v }},
		{handMarketPath[:1], func(v Value) { s.Markets = v.Present }}, {handPluginPath[:1], func(v Value) { s.Plugins = v.Present }}} {
		if err == nil {
			var v Value
			v, err = c.Get(x.path)
			x.take(v)
		}
	}
	for _, why := range []error{ErrNotJSON, ErrNotObject} {
		if errors.Is(err, why) {
			return HandPlugin{}, fmt.Errorf("%s cannot be read: %w", userSettings, why)
		}
	}
	if err != nil {
		return HandPlugin{}, fmt.Errorf("%s cannot be read: %w", userSettings, err)
	}
	return s, nil
}

// next are the arguments of the claude plugin command that brings the settings one step
// from s towards want, nil where none is left; market is the folder of the marketplace.
func (s HandPlugin) next(want HandPlugin, market string) []string {
	switch {
	case s.Plugin.Present && !want.Plugin.Present:
		return []string{"uninstall", HandPluginID}
	case want.Market.Present && !s.Market.Present:
		return []string{"marketplace", "add", want.folder(market)}
	case s.Market.Present && !want.Market.Present:
		return []string{"marketplace", "remove", HandMarket}
	case !want.Market.Present: // no command adds the plugin alone (Restore)
	case want.Plugin.Present && !s.Plugin.Present:
		return []string{"install", HandPluginID}
	case want.Enabled() && !s.Enabled():
		return []string{"enable", HandPluginID}
	case want.Plugin.Present && !want.Enabled() && s.Enabled():
		return []string{"disable", HandPluginID}
	}
	return nil
}

// folder is the folder that the state's marketplace names, else market.
func (s HandPlugin) folder(market string) string {
	var m struct {
		Source struct{ Path string } `json:"source"`
	}
	if json.Unmarshal(s.Market.Raw, &m) == nil && m.Source.Path != "" {
		return m.Source.Path
	}
	return market
}

// Commands are the claude plugin commands that lead from s to want, in their order.
func (s HandPlugin) Commands(want HandPlugin, market string) [][]string {
	var out [][]string
	for args := s.next(want, market); args != nil; args = s.next(want, market) {
		out = append(out, args)
		on := func(yes string) Value { return Value{Present: true, Raw: json.RawMessage(yes)} }
		switch args[0] {
		case "uninstall":
			s.Plugin = Value{}
		case "install", "enable":
			s.Plugin = on("true")
		case "disable":
			s.Plugin = on("false")
		default:
			s.Market = Value{Present: args[1] == "add"}
			if !s.Market.Present {
				s.Plugin = Value{} // it goes with its marketplace
			}
		}
	}
	return out
}

// HandPluginChange brings the user settings to a state of the plugin by Claude Code's
// own commands, which keep records of their own beside the settings.
type HandPluginChange struct {
	UserSettings string
	Market       string // the folder of the marketplace
	Run          func(ctx context.Context, args ...string) error
}

// Apply runs the commands that lead to want and gives those that did their work. The
// settings are read before each: a command that does a thing again ends with an error,
// and one that was cut off may have done it. So it goes on from wherever an earlier try
// ended, and an error of a command counts only where the settings do not show its work.
func (h HandPluginChange) Apply(ctx context.Context, want HandPlugin) (ran []string, err error) {
	var last []string
	var failed error
	for {
		now, err := ReadHandPlugin(h.UserSettings)
		if err != nil {
			return ran, errors.Join(failed, err)
		}
		args := now.next(want, h.Market)
		command := "claude plugin " + strings.Join(last, " ")
		switch {
		case last == nil:
		case !slices.Equal(args, last):
			ran = append(ran, command)
		case failed != nil:
			return ran, failed
		default:
			return ran, fmt.Errorf("%s ended without an error, and %s does not show what it does", command, h.UserSettings)
		}
		if args == nil {
			return ran, nil
		}
		if err := ctx.Err(); err != nil {
			return ran, err
		}
		last, failed = args, h.Run(ctx, args...)
	}
}

// Restore writes what the commands leave otherwise than it was in the state was: a
// marketplace that had more in it than they write, a plugin that was named without one,
// and a key that is empty now and was not there.
func (was HandPlugin) Restore(ctx context.Context, clk clock.Clock, log *logx.Logger, userSettings string) error {
	for _, key := range []struct {
		path  Path
		value Value
		held  bool
	}{{handMarketPath, was.Market, was.Markets}, {handPluginPath, was.Plugin, was.Plugins}} {
		c, err := Read(File{Scope: User, Path: userSettings})
		if err != nil {
			return err
		}
		now, err := c.Get(key.path)
		if err != nil {
			return err
		}
		holder, err := c.Get(key.path[:1])
		if err != nil {
			return err
		}
		ch := Change{Path: key.path, Op: OpSet, Value: key.value.Raw}
		switch {
		case key.value.Present && !now.Equal(key.value):
		case !key.held && holder.Equal(Value{Present: true, Raw: json.RawMessage("{}")}):
			ch = Change{Path: key.path[:1], Op: OpRemove}
		default:
			continue
		}
		w, err := Plan(c, ch)
		if err == nil {
			err = Apply(ctx, clk, log, w)
		}
		if err != nil {
			return err
		}
	}
	return nil
}
