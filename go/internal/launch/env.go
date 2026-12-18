package launch

import (
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"nestbox/internal/layout"
)

// Variables nestbox sets in a service's environment.
const (
	envPluginDirs  = "CLAUDE_CODE_PLUGIN_DIRS"
	envNoAutoUpd   = "DISABLE_AUTOUPDATER"
	envNoUpdates   = "DISABLE_UPDATES"
	envPluginsUpd  = "FORCE_AUTOUPDATE_PLUGINS"
	envRole        = "NESTBOX_ROLE"
	envDataHome    = "XDG_DATA_HOME"
	envConfigDir   = "CLAUDE_CONFIG_DIR"
	envSettingsGen = "NESTBOX_SERVICE_SETTINGS"
	envPrefix      = "NESTBOX_"
)

// nestboxVars are the names the login shell's environment never brings:
// nestbox sets or removes each itself.
var nestboxVars = []string{envPluginDirs, envNoAutoUpd, envNoUpdates, envPluginsUpd, envDataHome, envConfigDir}

// envInput is what a service's environment is made from.
type envInput struct {
	login       []string // NAME=value entries from the login shell, or its fallback
	exclude     []string // env.exclude
	lay         layout.Layout
	environment string // the kind of installation, as layout.Env names it
	version     string // nestbox's version, which names the plugin folder
	role        string // "entry" or "folder"
}

// serviceEnv is a service's environment.
type serviceEnv struct {
	// Process is the whole environment the service starts with, sorted.
	Process []string
	// Block is nestbox's variables that also go into the service settings
	// file's env block, which overrides the process environment and the
	// folder's and the user's own env: everything nestbox sets but the config
	// folder, which stays in the process environment only.
	Block map[string]string
}

// buildServiceEnv is the environment of a service: what the user's login shell
// gives minus env.exclude, with nestbox's own variables set or removed. The
// data location (by the variable that chose it) and the config folder are
// given as install had them, so the hook and tool processes find the same
// places.
func buildServiceEnv(in envInput) serviceEnv {
	set := map[string]string{
		envPluginDirs: in.lay.NestboxPlugin(in.version),
		envNoAutoUpd:  "1",
		envNoUpdates:  "1",
		envPluginsUpd: "1",
		envRole:       in.role,
	}
	if in.lay.DataVar != "" {
		set[in.lay.DataVar] = filepath.Dir(in.lay.Data)
	}
	// The hook, tool and command processes of a session work out the data
	// location from the kind of installation, which only the add-on and the
	// plugin cannot tell from the host.
	switch in.environment {
	case layout.HAAddon.String():
		set[layout.SystemServiceEnvVar] = "s6"
	case layout.Unraid.String():
		set[layout.SystemServiceEnvVar] = "unraid"
	}
	block := map[string]string{}
	for k, v := range set {
		block[k] = v
	}
	remove := map[string]bool{}
	for _, n := range nestboxVars {
		remove[n] = true
	}
	if in.lay.ConfigDirFromEnv {
		set[envConfigDir] = in.lay.ConfigDir
	}
	if in.environment == layout.MacOS.String() || in.lay.DataVar == layout.DataHomeEnv {
		// The data location did not follow XDG_DATA_HOME (macOS never does,
		// and nestbox's own variable comes first), so the user's own value is
		// theirs.
		delete(remove, envDataHome)
	}
	env := map[string]string{}
	for _, kv := range in.login {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || k == "" || remove[k] || strings.HasPrefix(k, envPrefix) || slices.Contains(in.exclude, k) {
			continue
		}
		env[k] = v
	}
	for k, v := range set {
		env[k] = v
	}
	return serviceEnv{Process: sorted(env), Block: block}
}

func sorted(env map[string]string) []string {
	out := make([]string, 0, len(env))
	for k, v := range env {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return out
}

// setEnv sets one variable of a spec's environment, replacing an earlier
// value of the same name.
func setEnv(env []string, name, value string) []string {
	prefix := name + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + value
			return env
		}
	}
	return append(env, prefix+value)
}
