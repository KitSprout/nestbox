package launch

// Whether a service's sessions take nestbox's own line, which starts the turn
// that asks the user about waiting messages. Claude Code lets a line from
// outside into a session by itself, but not where permission questions are
// skipped: there it takes it only with its setting crossSessionInbound at
// accept, which nestbox's settings file gives such a service while the question
// is wanted and neither the user nor a managed file sets a value.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/question"
)

// Claude Code's setting, and the value that lets a line in.
const (
	inboundKey    = "crossSessionInbound"
	inboundAccept = "accept"
	dontAskMode   = "dontAsk"
)

// settingsOf reads Claude Code's settings in effect in a folder, less the
// service's own file; dir is the folder's path where no spec holds it yet.
func (m *Module) settingsOf(folder, dir string) (ccsettings.Set, bool) {
	if folder == core.EntryFolder {
		dir = m.c.Layout().Entry
	} else if spec, ok := m.c.Facts().Spec(folder); dir == "" && ok {
		dir = spec.Cwd
	}
	set, err := m.locator.Files(dir)
	return set, err == nil
}

// modeOf is the permission mode the folder's sessions start in: nestbox's
// setting, else Claude Code's own.
func (m *Module) modeOf(folder string, set ccsettings.Set) string {
	return ccsettings.ReadEffective(set, optionsOf(m.c.Settings(), folder).mode).Mode.Value
}

// letsIn reports whether the settings file of the folder's service is to let
// the line in.
func (m *Module) letsIn(folder, dir string) bool {
	if question.After.Get(m.c.Settings()).Off {
		return false
	}
	set, ok := m.settingsOf(folder, dir)
	if !ok || set.ManagedErr != nil || m.modeOf(folder, set) != bypassMode {
		return false
	}
	// A folder's own value counts beside this one when it is stricter, so only
	// the levels of the host are looked at.
	for _, f := range append(slices.Clone(set.Managed), set.User) {
		c, err := ccsettings.Read(f)
		if err != nil {
			return false
		}
		if v, err := c.Get(ccsettings.Path{inboundKey}); err != nil || v.Present {
			return false
		}
	}
	return true
}

// takesLine reports whether a session of the folder's running service takes the
// line now and can ask; mode is its permission mode, "" when no hook gave it
// yet and the one it starts in counts.
func (m *Module) takesLine(folder, mode string) bool {
	set, ok := m.settingsOf(folder, "")
	if !ok {
		return false
	}
	start := m.modeOf(folder, set)
	if mode == "" {
		mode = start
	}
	if mode == dontAskMode {
		return false // Claude Code denies the question there
	}
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().NestSettings(folder)}
	if v, ok := ccsettings.ReadEffective(set, start).Setting(inboundKey); ok {
		var s string
		return json.Unmarshal(v.Value, &s) == nil && s == inboundAccept
	}
	return start != bypassMode && mode != bypassMode
}

// askingSays names, once inbox.waiting_notice_after was turned on, the folders
// where the question waits for the service's next start.
func (m *Module) askingSays(key, _ string) string {
	if key != question.After.Name() || question.After.Get(m.c.Settings()).Off {
		return ""
	}
	var wait []string
	for _, f := range m.c.Facts().Folders() {
		if m.letsIn(f, "") && !m.takesLine(f, "") {
			wait = append(wait, f)
		}
	}
	if len(wait) == 0 {
		return ""
	}
	slices.Sort(wait)
	return fmt.Sprintf("Where permission questions are skipped it asks only from the service's next start: %s.", strings.Join(wait, ", "))
}
