package launch

// Whether a service's sessions take nestbox's own line, which starts the turn
// that asks the user about waiting messages. Claude Code lets a line from
// outside into a session by itself, but not where permission questions are
// skipped: there it takes it only with its setting crossSessionInbound at
// accept, which nestbox's settings file gives a service while an item of a
// delivery list has nestbox begin turns there, and neither the user nor a managed file sets a value.

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"nestbox/internal/ccsettings"
	"nestbox/internal/core"
	"nestbox/internal/core/opened"
	"nestbox/internal/core/records"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/textfmt"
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
// at once, and is no reason to restart a service for what stands of it in the file.
// The mode is not asked: a session can be switched to one that skips permission
// questions at any time, and in the others the value changes nothing.
func (m *Module) letsIn(folder, dir string) bool {
	return records.DeliveryOf(m.c, folder).Turns && m.mayLetIn(folder, dir)
}

// mayLetIn reports whether nothing keeps the settings file of the folder's service from
// letting the line in, which the user or a managed file can.
func (m *Module) mayLetIn(folder, dir string) bool {
	set, ok := m.settingsOf(folder, dir)
	if !ok || set.ManagedErr != nil {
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

// takesLine reports whether a session of the folder's running service, or with own the
// one of that number that nestbox opened, takes the
// line now; mode is its permission mode, "" when no hook gave it
// yet and the one it starts in counts.
func (m *Module) takesLine(folder string, own int, mode string) bool {
	set, ok := m.settingsOf(folder, "")
	if !ok {
		return false
	}
	for _, f := range append(slices.Clone(set.Managed), set.User) {
		// Nestbox's file may still have the value of the service's start.
		if c, err := ccsettings.Read(f); err == nil {
			if v, err := c.Get(ccsettings.Path{inboundKey}); err == nil && v.Present && !isAccept(v.Raw) {
				return false
			}
		}
	}
	start := m.modeOf(folder, set)
	if mode == "" {
		mode = start
	}
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())}
	if own > 0 {
		set.Service.Path = m.c.Layout().SessionSettings(folder, own)
	}
	if v, ok := ccsettings.ReadEffective(set, start).Setting(inboundKey); ok {
		return isAccept(v.Value)
	}
	return start != bypassMode && mode != bypassMode
}

// closed reports whether the user's, the folder's or a managed file keeps out what comes from
// outside: a value beside the one that nestbox's own file gives.
func (m *Module) closed(folder string, own int) bool {
	set, ok := m.settingsOf(folder, "")
	if !ok {
		return false
	}
	for _, f := range append(slices.Clone(set.Managed), set.User) {
		if c, err := ccsettings.Read(f); err == nil {
			if v, err := c.Get(ccsettings.Path{inboundKey}); err == nil && v.Present && !isAccept(v.Raw) {
				return true
			}
		}
	}
	set.Service = ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())}
	if own > 0 {
		set.Service.Path = m.c.Layout().SessionSettings(folder, own)
	}
	v, ok := ccsettings.ReadEffective(set, "").Setting(inboundKey)
	return ok && !isAccept(v.Value)
}

func isAccept(value json.RawMessage) bool {
	var s string
	return json.Unmarshal(value, &s) == nil && s == inboundAccept
}

// inboundSays names, once a delivery list or a notice was changed, the folders where the line
// waits for the service's next start and no hook of nestbox's can wait instead, or the sessions where only they skip permission
// questions, and says what else comes in with it.
func (m *Module) inboundSays(key, folder string) string {
	if !slices.Contains(deliveryKeys, key) && !turnsOfNotice(key) {
		return ""
	}
	of := folder // whose list was changed, "" for the host's and a notice
	if key == "entry.deliver" {
		of = core.EntryFolder
	} else if key != "folder.deliver" {
		of = ""
	}
	var wait, restart, open []string // restart are the folders of wait
	still := ""
	for _, f := range m.c.Facts().Folders() {
		if of != "" && f != of {
			continue
		}
		if !m.letsIn(f, "") {
			if of != "" && m.stillLetsIn(f) {
				still = f
			}
			continue
		}
		if m.startMode(f) == bypassMode {
			// A new session has a settings file of its own, from its beginning.
			if open = append(open, f); !m.takesLine(f, 0, "") && !m.wakes(f) && !records.DeliveryOf(m.c, f).NewOnly {
				wait, restart = append(wait, f), append(restart, f)
			}
			continue
		}
		for _, s := range m.skipping(f) {
			if open = append(open, s); !m.takesLine(f, 0, bypassMode) && !m.wakes(f) {
				wait, restart = append(wait, s), append(restart, f)
			}
		}
	}
	slices.Sort(wait)
	slices.Sort(restart)
	restart = slices.Compact(restart)
	slices.Sort(open)
	var out []string
	if len(wait) > 0 {
		skips, after, instead := "skips", "a restart", "; until then messages come in with your next message there"
		if len(wait) > 1 {
			skips = "skip"
		}
		if !slices.Equal(wait, restart) { // sessions of theirs
			after += " of " + inWords(restart)
		}
		if turnsOfNotice(key) {
			instead = ""
		}
		out = append(out, fmt.Sprintf("%s %s permission questions, so nestbox can begin turns there only after %s%s.", capital(inWords(wait)), skips, after, instead))
	}
	if len(open) > 0 {
		out = append(out, "Letting nestbox begin turns in "+inWords(open)+" also lets in messages that other sessions send there with Claude Code's own tools.")
	}
	if still != "" {
		out = append(out, fmt.Sprintf("Until %s is restarted, other sessions can still write into its sessions that skip permission questions, with Claude Code's own "+
			"tools. To end that, run 'nestbox restart %s'; it restarts once it is idle.", inWords([]string{still}), still))
	}
	return strings.Join(out, " ")
}

// inWords are folders and sessions in a sentence.
func inWords(names []string) string {
	out := slices.Clone(names)
	for i, n := range out {
		if n == core.EntryFolder {
			out[i] = "the entry"
		}
	}
	return textfmt.And(out)
}

// capital begins a sentence with the entry; a folder's name stays as it is written.
func capital(s string) string {
	if rest, is := strings.CutPrefix(s, "the "); is {
		return "The " + rest
	}
	return s
}

// wakes reports whether the folder's service runs with the plugin of this version, whose hook
// that waits needs no setting to begin a turn.
func (m *Module) wakes(folder string) bool {
	spec, ok := m.c.Servers().Spec(folder)
	return ok && slices.Contains(spec.Env, envPluginDirs+"="+m.c.Layout().NestboxPlugin(m.c.Version()))
}

// stillLetsIn reports whether the folder's service runs with the setting that nestbox gave
// it for an item that is there no more, and nothing else keeps other sessions' messages out.
func (m *Module) stillLetsIn(folder string) bool {
	if st, ok := m.c.Servers().State(folder); !ok || st.State != ipc.StateRunning || !m.takesLine(folder, 0, bypassMode) {
		return false
	}
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.Service, Path: m.c.Layout().ServiceSettings(ipc.Folder(folder).Parts())})
	if err != nil {
		return false
	}
	v, err := c.Get(ccsettings.Path{inboundKey})
	return err == nil && v.Present && isAccept(v.Raw)
}

// skipping are the addresses of the folder's open sessions that were switched to the
// mode without permission questions.
func (m *Module) skipping(folder string) (out []string) {
	err := m.c.Tx(func(tx *store.Tx) error {
		all, err := records.Sessions(m.c, tx)
		for _, s := range all {
			if s.Folder == folder && s.Active && s.Mode == bypassMode && s.Address != "" && s.Kind != opened.Kind {
				out = append(out, core.Address(m.c, s.Address))
			}
		}
		return err
	})
	if err != nil && !errors.Is(err, records.ErrNoReader) {
		m.c.Log().WarnErr("launch.inbound", logx.Code(err, "db_read"), "the sessions' permission modes could not be read")
	}
	return out
}
