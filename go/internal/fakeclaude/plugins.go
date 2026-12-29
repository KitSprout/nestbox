package fakeclaude

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Plugin does what `claude plugin <args>` does to the user settings file at settings,
// as it was measured with 2.1.339 and 2.1.358: adding and installing again is no error,
// any other thing done again is one; taking the marketplace out takes its plugins out
// too; the two keys stay, empty. The error is what the command prints as it ends with 1.
func Plugin(settings string, args ...string) error {
	doc := map[string]json.RawMessage{}
	b, err := os.ReadFile(settings)
	if err == nil && json.Unmarshal(b, &doc) != nil {
		return errors.New("settings.json is not valid JSON")
	}
	held := func(key string) map[string]any {
		m := map[string]any{}
		_ = json.Unmarshal(doc[key], &m)
		return m
	}
	markets, plugins := held("extraKnownMarketplaces"), held("enabledPlugins")
	keep := func(key string, m map[string]any) { doc[key], _ = json.Marshal(m) }
	marketOf := func(id string) string { _, m, _ := strings.Cut(id, "@"); return m }
	switch {
	case len(args) == 3 && args[0] == "marketplace" && args[1] == "add":
		name := struct{ Name string }{}
		if b, err := os.ReadFile(filepath.Join(args[2], ".claude-plugin", "marketplace.json")); err == nil {
			_ = json.Unmarshal(b, &name)
		}
		if name.Name == "" {
			name.Name = "nestbox-local" // a test without the files
		}
		// One of that name that is there is replaced; the plugins of it stay.
		markets[name.Name] = map[string]any{"source": map[string]any{"source": "directory", "path": args[2]}}
		keep("extraKnownMarketplaces", markets)
	case len(args) == 3 && args[0] == "marketplace" && args[1] == "remove":
		if markets[args[2]] == nil {
			return fmt.Errorf("Marketplace '%s' not found", args[2])
		}
		delete(markets, args[2])
		for id := range plugins {
			if marketOf(id) == args[2] {
				delete(plugins, id)
			}
		}
		keep("extraKnownMarketplaces", markets)
		keep("enabledPlugins", plugins)
	case len(args) == 2:
		id := args[1]
		on, there := plugins[id]
		switch args[0] {
		case "install":
			if markets[marketOf(id)] == nil {
				return fmt.Errorf("Plugin \"%s\" not found in marketplace \"%s\"", id, marketOf(id))
			}
			if there {
				return nil // already installed
			}
			plugins[id] = true
		case "uninstall":
			if !there {
				return fmt.Errorf("Plugin \"%s\" not found in installed plugins", id)
			}
			delete(plugins, id)
		case "enable", "disable":
			if !there || on == (args[0] == "enable") {
				return fmt.Errorf("Plugin \"%s\" is already %sd", id, args[0])
			}
			plugins[id] = args[0] == "enable"
		default:
			return fmt.Errorf("unknown command '%s'", args[0])
		}
		keep("enabledPlugins", plugins)
	default:
		return fmt.Errorf("unknown command '%s'", strings.Join(args, " "))
	}
	b, err = json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(settings), 0o700); err != nil {
		return err
	}
	return os.WriteFile(settings, append(b, '\n'), 0o600)
}
