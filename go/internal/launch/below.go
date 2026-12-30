package launch

// Whether what a notice shows below an answer can be seen in a service's sessions: the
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

// belowSays names, once a notice was changed, the folders whose sessions show nothing
// below an answer until their service starts again.
func (m *Module) belowSays(key, _ string) string {
	if !ofNotice(key) {
		return ""
	}
	var wait []string
	for _, f := range m.c.Facts().Folders() {
		if st := m.files[f]; records.DeliveryOf(m.c, f).Below && st != nil && st.current != nil && !bytes.Contains(st.current, []byte(`"`+decl.HookMessageDisplay+`"`)) {
			wait = append(wait, f)
		}
	}
	if len(wait) == 0 {
		return ""
	}
	slices.Sort(wait)
	its := "its service starts again its sessions show"
	restart := "nestbox restart " + wait[0]
	if len(wait) > 1 {
		its, restart = "their services start again their sessions show", "nestbox restart --all"
	}
	return "Shown below an answer in " + strings.Join(wait, ", ") + " only from the next start: until " + its + " nothing there. Run '" + restart + "' to start again now."
}
