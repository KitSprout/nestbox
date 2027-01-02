package launch

// Whether what nestbox shows above or below an answer can be seen in a service's sessions: the
// hook that shows it stands in the service's settings file, which Claude Code reads
// once, at the service's start.

import (
	"bytes"
	"slices"
	"strings"

	"nestbox/internal/core/records"
	"nestbox/internal/decl"
)

// noticeKeys is what the keys of the notices have in their names.
const noticeKeys = ".notice."

// turnsOfNotice says that the setting can have a notice begin turns, or end that.
func turnsOfNotice(key string) bool {
	return ofNotice(key) && (strings.HasSuffix(key, ".way") || strings.HasSuffix(key, ".show_in"))
}

func ofNotice(key string) bool {
	return strings.HasPrefix(key, "inbox"+noticeKeys) || strings.HasPrefix(key, "events"+noticeKeys)
}

// belowSays names, once a notice was changed, the folders whose sessions show nothing below an
// answer until their service starts again.
func (m *Module) belowSays(key, _ string) string {
	if !ofNotice(key) {
		return ""
	}
	return mustRestart(m.unshown(func(d records.Delivery) bool { return d.Below }), "the notice is shown below an answer.")
}

// unshownNow are the folders into whose sessions messages come that the user is not shown.
func (m *Module) unshownNow() []string {
	return m.unshown(func(d records.Delivery) bool { return d.Brings })
}

// unshownSays names those of the folders that still are such.
func (m *Module) unshownSays(folders []string) string {
	wait := slices.DeleteFunc(m.unshownNow(), func(f string) bool { return !slices.Contains(folders, f) })
	return mustRestart(wait, "messages that come in are shown above Claude's answer; until then they are listed below it.")
}

// unshown are the folders that need the hook, by what comes into their sessions, and whose
// service was started without it.
func (m *Module) unshown(needs func(records.Delivery) bool) (out []string) {
	for _, f := range m.c.Facts().Folders() {
		enabled, _ := m.c.Facts().Enabled(f) // else its next start has it
		if st := m.files[f]; enabled && needs(records.DeliveryOf(m.c, f)) && st != nil && st.current != nil && !bytes.Contains(st.current, []byte(`"`+decl.HookMessageDisplay+`"`)) {
			out = append(out, f)
		}
	}
	slices.Sort(out)
	return out
}

// mustRestart says before what the folders must restart, and how; "" without a folder.
func mustRestart(folders []string, before string) string {
	if len(folders) == 0 {
		return ""
	}
	restart := "'nestbox restart " + folders[0] + "'; it restarts once it is idle."
	if len(folders) > 1 {
		restart = "'nestbox restart --all'; each restarts once it is idle."
	}
	return capital(inWords(folders)) + " must restart before " + before + " Run " + restart
}
