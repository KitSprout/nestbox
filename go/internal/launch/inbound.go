package launch

// Whether a service's sessions take nestbox's own line, which starts the turn
// that asks the user about waiting messages. Claude Code lets a line from
// outside into a session by itself, but not where permission questions are
// skipped: there it takes it only with its setting crossSessionInbound at
// accept, which nestbox's settings file gives such a service while the question
// is wanted, or a subscription brings messages in by itself or asks first, and
// neither the user nor a managed file sets a value.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/question"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/settings"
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
	if question.After.Get(m.c.Settings()).Off && !bySelf(m.c.Settings(), folder) {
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
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())}
	if v, ok := ccsettings.ReadEffective(set, start).Setting(inboundKey); ok {
		var s string
		return json.Unmarshal(v.Value, &s) == nil && s == inboundAccept
	}
	return start != bypassMode && mode != bypassMode
}

// bySelf reports whether the folder's subscription, its own or the one it
// takes, has an item that brings messages in by itself or asks first.
func bySelf(set *settings.Set, folder string) bool {
	_, subs, err := events.EffectiveSubscriptions(set, folder, core.EntryFolder)
	return err == nil && slices.ContainsFunc(subs, func(s events.Subscription) bool {
		return s.When == events.WhenAuto || s.When == events.WhenAsk
	})
}

// askingSays names, once inbox.waiting_notice_after was turned on or a
// subscription that brings messages in by itself was set, the folders where
// the line waits for the service's next start.
func (m *Module) askingSays(key, _ string) string {
	what := ""
	switch key {
	case question.After.Name():
		if question.After.Get(m.c.Settings()).Off {
			return ""
		}
		what = "it asks"
	case events.KeyFolder.Name(), events.KeyEntry.Name(), events.KeyDefaults.Name():
		what = "messages come in by themselves or are asked about"
	default:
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
	return fmt.Sprintf("Where permission questions are skipped %s only from the service's next start: %s.", what, strings.Join(wait, ", "))
}
