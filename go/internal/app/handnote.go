package app

import (
	"nestbox/internal/ccsettings"
	"nestbox/internal/layout"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// handToolsSince is the first version whose plugin in sessions opened by hand holds the
// tools and no hook.
const handToolsSince = "0.5.0"

// handNote is the line of a conversion's record that tells the user what the plugin in
// sessions opened by hand does no more, where they had it on in the version from: the
// same keys of their Claude Code settings mean less now. None where it was off, and
// where the settings do not read.
func handNote(lay layout.Layout, from string) []switchlog.Line {
	if releases.ValidVersion(from) && releases.Compare(from, handToolsSince) >= 0 {
		return nil
	}
	if s, err := ccsettings.ReadHandPlugin(lay.UserSettings()); err != nil || !s.On() {
		return nil
	}
	return []switchlog.Line{{What: lay.UserSettings(), Entry: ccsettings.HandPluginID, Tell: true,
		Text: "Sessions you open yourself have nestbox's tools alone now: messages no longer come into them by themselves. " +
			"The setting is plugin.by_hand now; 'nestbox settings' shows it."}}
}
