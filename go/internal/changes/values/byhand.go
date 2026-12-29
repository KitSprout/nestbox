package values

import "nestbox/internal/ccsettings"

// The setting whose value Claude Code's user settings hold, and its two values.
const (
	KeyByHand = "plugin.by_hand"
	ByHandOn  = "on"
	ByHandOff = "off"
)

// ByHand is its value as what the user settings hold says it.
func ByHand(s ccsettings.HandPlugin) string {
	if s.On() {
		return ByHandOn
	}
	return ByHandOff
}
