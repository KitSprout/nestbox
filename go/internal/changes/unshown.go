package changes

// Which folders must restart before the user is shown the messages that come in: kept with the
// change that has them come in there, so that its answer alone tells of them.

import (
	"encoding/json"
	"slices"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/core/confirm"
)

// keepUnshown is called before the settings are written, and what it gives once they are: that
// records the folders which came to be such by it, with those of an earlier try of the change.
func (m *Module) keepUnshown(a *change.Applying) func() {
	before := core.UnshownOf(m.c).Now()
	return func() {
		all := unshownIn(a.Change)
		for _, f := range core.UnshownOf(m.c).Now() {
			if !slices.Contains(before, f) && !slices.Contains(all, f) {
				all = append(all, f)
			}
		}
		if len(all) > 0 {
			a.Add("unshown", all)
		}
	}
}

func unshownIn(r confirm.Record) []string {
	var d struct{ Unshown []string }
	_ = json.Unmarshal([]byte(r.Details), &d)
	return d.Unshown
}

// unshownSays names those of the change's folders that did not restart since.
func (m *Module) unshownSays(r confirm.Record) string {
	return core.UnshownOf(m.c).Says(unshownIn(r))
}

// withUnshown is a sentence on what is true once the change was made, with that one.
func (m *Module) withUnshown(says string, r confirm.Record) string {
	if more := m.unshownSays(r); more != "" {
		return says + " " + more
	}
	return says
}
