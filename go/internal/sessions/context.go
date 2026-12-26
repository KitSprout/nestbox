package sessions

// A session's context use: the tokens in use at its last model reply,
// read from Claude Code's own transcript of it (the file the hooks name), and
// what that is against the model's window. Only numbers are read, never the
// text, and no model is called.

import (
	"encoding/json"
	"math"
	"runtime"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/sessions/files"
	"nestbox/internal/textfmt"
)

// What the window of a context is worked out from. Each can be switched off
// where a Claude Code version does not give a service session the source.
const (
	// readLaunchEnv: the variable in the service's launch environment.
	readLaunchEnv = true
	// readFolderSettings: the settings in effect for the folder.
	readFolderSettings = true
)

// ContextUse is a session's context at its last model reply. The window
// is null with the source "unknown" when the model is not in the table.
type ContextUse struct {
	UsedTokens   int64     `json:"used_tokens" doc:"the tokens in use at the last reply"`
	WindowTokens *int64    `json:"window_tokens" doc:"the size of the window it is compacted at; null when not known"`
	WindowSource string    `json:"window_source" doc:"where that size comes from: env, model_setting, setting, default, raised or unknown"`
	Percent      *float64  `json:"percent" doc:"used_tokens as a percentage of the window; above 100 when more is in use than the window set"`
	ResponseAt   time.Time `json:"response_at" doc:"when the last reply came"`
	// CacheUntil is when the prompt cache runs out, estimated from the
	// local records: the last reply's time and the lifetime in use
	// (CacheTTL, in seconds). Null when the lifetime is unknown or the
	// session is not active.
	CacheUntil *time.Time `json:"cache_until" as:"cache_expires_at" doc:"when the prompt cache runs out, estimated"`
	CacheTTL   *int64     `json:"cache_ttl" as:"cache_ttl_seconds" doc:"the cache's lifetime in seconds"`
}

// contextText is the context as the sessions tables write it: the tokens in
// use and, when the window is known, their share of it (102k (51.1%)).
func contextText(u *ContextUse) string {
	s := textfmt.Count(u.UsedTokens)
	if u.Percent != nil {
		s += " (" + strconv.FormatFloat(*u.Percent, 'f', -1, 64) + "%)"
	}
	return s
}

// withCache adds the cache's end for a lifetime ttl; 0 leaves it unknown.
func (u *ContextUse) withCache(ttl time.Duration) *ContextUse {
	if ttl > 0 {
		until, secs := u.ResponseAt.Add(ttl), int64(ttl/time.Second)
		u.CacheUntil, u.CacheTTL = &until, &secs
	}
	return u
}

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
	if sp, ok := m.c.Facts().Spec(folder); ok {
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
func contextUse(c windowConf, model string, used int64, at time.Time) *ContextUse {
	u := &ContextUse{UsedTokens: used, ResponseAt: at.UTC()}
	w := ccsettings.ResolveAutoCompactWindow(ccsettings.WindowInput{Env: c.env, Settings: c.settings, Model: model, Used: used})
	u.WindowSource = w.Source
	if w.Source != ccsettings.WindowUnknown && w.Tokens > 0 {
		tokens := w.Tokens
		p := math.Round(float64(used)*1000/float64(tokens)) / 10
		u.WindowTokens, u.Percent = &tokens, &p
	}
	return u
}

// contextRecord is the latest context as the session's record keeps it:
// raw, with no window resolved.
type contextRecord struct {
	Used  int64
	Model string
	At    time.Time
	// TTL is the prompt cache's lifetime last seen in use; 0 unknown.
	TTL time.Duration `json:",omitempty"`
}

// recordOf is the record of a figure just read; a read that found no
// lifetime keeps the one old had.
func recordOf(fig files.Figure, old *contextRecord) *contextRecord {
	r := &contextRecord{Used: fig.Used, Model: fig.Model, At: fig.At.UTC(), TTL: fig.CacheTTL}
	if r.TTL == 0 && old != nil {
		r.TTL = old.TTL
	}
	return r
}
