package launch

// Whether a service's sessions take nestbox's own line, which starts the turn
// that asks the user about waiting messages. Claude Code lets a line from
// outside into a session by itself, but not where permission questions are
// skipped: there it takes it only with its setting crossSessionInbound at
// accept, which nestbox's settings file gives such a service while an item of its
// delivery list has nestbox begin turns there, and neither the user nor a managed file sets a value.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
)

// Claude Code's setting, and the value that lets a line in.
const (
	inboundKey    = "crossSessionInbound"
	inboundAccept = "accept"
)

// deliveryKeys are the keys of the lists of what comes into the sessions.
var deliveryKeys = []string{"defaults.deliver", "entry.deliver", "folder.deliver"}

// settingsOf reads Claude Code's settings in effect in a folder, less the
// service's own file; dir is the folder's path where no spec holds it yet.
func (m *Module) settingsOf(folder, dir string) (ccsettings.Set, bool) {
	if folder == core.EntryFolder {
		dir = m.c.Layout().Entry
	} else if spec, ok := m.c.Servers().Spec(folder); dir == "" && ok {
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

// startMode is the permission mode the folder's sessions start in; "" when
// Claude Code's settings in effect there cannot be read.
func (m *Module) startMode(folder string) string {
	set, ok := m.settingsOf(folder, "")
	if !ok {
		return ""
	}
	return m.modeOf(folder, set)
}

// letsIn reports whether the settings file of the folder's service is to let
// the line in, by the settings in force: a change of what messages bring in holds
// at once, and is no reason to restart a service for what stands of it in the file. s
// gives the mode that the service starts in.
func (m *Module) letsIn(s *settings.Set, folder, dir string) bool {
	if !records.DeliveryOf(m.c, folder).Turns {
		return false
	}
	set, ok := m.settingsOf(folder, dir)
	if !ok || set.ManagedErr != nil || ccsettings.ReadEffective(set, optionsOf(s, folder).mode).Mode.Value != bypassMode {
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
// line now; mode is its permission mode, "" when no hook gave it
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
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())}
	if v, ok := ccsettings.ReadEffective(set, start).Setting(inboundKey); ok {
		var s string
		return json.Unmarshal(v.Value, &s) == nil && s == inboundAccept
	}
	return start != bypassMode && mode != bypassMode
}

// inboundSays names, once a delivery list was changed, the folders where the line
// waits for the service's next start.
func (m *Module) inboundSays(key, _ string) string {
	if !slices.Contains(deliveryKeys, key) {
		return ""
	}
	var wait []string
	for _, f := range m.c.Facts().Folders() {
		if m.letsIn(m.c.Settings(), f, "") && !m.takesLine(f, "") {
			wait = append(wait, f)
		}
	}
	if len(wait) == 0 {
		return ""
	}
	slices.Sort(wait)
	return fmt.Sprintf("Permission questions are skipped in %s, so until its service starts again nestbox begins no turn there and messages come in "+
		"when you next speak there.", strings.Join(wait, ", "))
}
