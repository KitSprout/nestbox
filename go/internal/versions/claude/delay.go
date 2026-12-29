package claudever

import (
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
)

// reasonPluginUpdate is the restart reason of a service waiting to move to
// the plugin of a new nestbox version.
const reasonPluginUpdate = "nestbox_update"

// What a delayed folder waits for, as the event's waits field names it.
const (
	waitsClaude = "claude_code"
	waitsPlugin = "nestbox_plugin"
	waitsBoth   = "both"
)

// pluginWaitSince is when the folder's restart onto a new nestbox plugin
// began to wait; zero when none waits.
func (m *Module) pluginWaitSince(folder string) time.Time {
	for _, w := range m.c.Services().Waits(ipc.Folder(folder)) {
		if w.Kind == whenidle.Restart && w.Reason == reasonPluginUpdate {
			return w.Since
		}
	}
	return time.Time{}
}

// tellDelay keeps the folder's one version_switch_delayed event in step with
// what waits past update.switch_delayed_after: the Claude Code switch the
// rollout told, the restart onto a new nestbox plugin, or both. It closes
// when neither waits.
func (m *Module) tellDelay(folder string) {
	claude := false
	for _, d := range m.ro.Delayed {
		claude = claude || d == folder
	}
	since := m.pluginWaitSince(folder)
	plugin := !since.IsZero() && !m.c.Now().Before(since.Add(keySwitchDelayed.Get(m.c.Settings())))
	waits := ""
	switch {
	case claude && plugin:
		waits = waitsBoth
	case claude:
		waits = waitsClaude
	case plugin:
		waits = waitsPlugin
	}
	// The first look after the warden's start acts in any case, so an
	// event an earlier warden opened is brought in step too.
	if was, ok := m.told[folder]; ok && was == waits {
		return
	}
	m.told[folder] = waits
	if waits == "" {
		m.c.Resolve(codeSwitchDelayed, folder, folder)
		return
	}
	f := map[string]string{"waits": waits}
	if claude {
		f["version"] = m.ro.Version
	}
	m.c.Emit(codeSwitchDelayed, events.Occurrence{Folder: folder, Key: folder, Form: waits, Fields: f})
}

// tellDelays brings every folder's event in step, and arms one timer for the
// next plugin restart that will have waited too long.
func (m *Module) tellDelays() {
	if m.delayTimer != nil {
		m.delayTimer.Stop()
		m.delayTimer = nil
	}
	var next time.Time
	after := keySwitchDelayed.Get(m.c.Settings())
	for _, folder := range m.c.Facts().Folders() {
		m.tellDelay(folder)
		if since := m.pluginWaitSince(folder); !since.IsZero() {
			if due := since.Add(after); due.After(m.c.Now()) && (next.IsZero() || due.Before(next)) {
				next = due
			}
		}
	}
	if !next.IsZero() {
		m.delayTimer = m.c.At(next, core.Act, "claudever.delay", m.tellDelays)
	}
}
