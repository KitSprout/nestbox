package sessions

// A session's context use: the tokens in use at its last model reply,
// read from Claude Code's own transcript of it (the file the hooks name), and
// what that is against the model's window. Only numbers are read, never the
// text, and no model is called.

import (
	"encoding/json"
	"math"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/ipc"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/history"
)

// What the window of a context is worked out from. Each can be switched off
// where a Claude Code version does not give a service session the source.
const (
	// readLaunchEnv: the variable in the service's launch environment.
	readLaunchEnv = true
	// readFolderSettings: the settings in effect for the folder.
	readFolderSettings = true
)

// windowConf is what a folder's windows are resolved from: the variable in
// its service's launch environment and the settings in effect for it.
type windowConf struct {
	env      string
	settings ccsettings.Effective
}

// windowConfs holds the conf of each folder read during one request.
type windowConfs map[string]windowConf

// confOf reads a folder's conf once per request: the variable from the launch
// spec the keeper holds, and the settings files now.
func (m *Module) confOf(cache windowConfs, folder string) windowConf {
	if c, ok := cache[folder]; ok {
		return c
	}
	var c windowConf
	if sp, ok := m.c.Facts().Spec(ipc.Folder(folder)); ok {
		if readLaunchEnv {
			c.env = envValue(sp.Env, ccsettings.WindowEnvVar)
		}
		if readFolderSettings && sp.Cwd != "" {
			if set, err := ccsettings.NewLocator(m.c.Layout(), runtime.GOOS).Files(sp.Cwd); err == nil {
				c.settings = ccsettings.ReadEffective(set, "")
			}
		}
	}
	c.env = windowEnv(c.env, c.settings)
	cache[folder] = c
	return c
}

// windowEnv is the window variable of a service: its launch spec's value, else
// the one an env block of the settings in effect gives (Claude Code applies
// those blocks to its process).
func windowEnv(launch string, eff ccsettings.Effective) string {
	if launch != "" {
		return launch
	}
	if s, ok := eff.Setting("env." + ccsettings.WindowEnvVar); ok {
		var v string
		if json.Unmarshal(s.Value, &v) == nil {
			return v
		}
		return strings.Trim(string(s.Value), `"`)
	}
	return ""
}

// envValue is the value of name in a NAME=value list; the last entry wins, as
// in a process environment.
func envValue(env []string, name string) string {
	v := ""
	for _, kv := range env {
		if k, val, ok := strings.Cut(kv, "="); ok && k == name {
			v = val
		}
	}
	return v
}

// contextUse shows tokens used at a reply of model against the window in
// effect. The window is null with the source "unknown" when none can be
// resolved.
func contextUse(c windowConf, model string, used int64, at time.Time) *history.ContextUse {
	u := &history.ContextUse{UsedTokens: used, ResponseAt: at.UTC()}
	w := ccsettings.ResolveAutoCompactWindow(ccsettings.WindowInput{Env: c.env, Settings: c.settings, Model: model, Used: used})
	u.WindowSource = w.Source
	if w.Source != ccsettings.WindowUnknown && w.Tokens > 0 {
		tokens := w.Tokens
		p := math.Round(float64(used)*1000/float64(tokens)) / 10
		u.WindowTokens, u.Percent = &tokens, &p
	}
	return u
}

// recordOf is the record of a figure just read; a read that found no
// lifetime keeps the one old had.
func recordOf(fig files.Figure, old *activity.ContextRecord) *activity.ContextRecord {
	r := &activity.ContextRecord{Used: fig.Used, Model: fig.Model, At: fig.At.UTC(), TTL: fig.CacheTTL}
	if r.TTL == 0 && old != nil {
		r.TTL = old.TTL
	}
	return r
}
