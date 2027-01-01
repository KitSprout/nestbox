// Package stored has what the records of the changes of settings hold: the content
// of each kind, which a command, the menu and a session give alike, and the details
// that the module adds to it. The module works with them, and the conversion from an
// earlier form writes them.
package stored

// Module is the module whose changes they are.
const Module = "changes"

// The kinds of change of settings.
const (
	KindSetting       = "setting"
	KindClaudeSetting = "claude_setting"
	KindMany          = "settings"
	KindDirectEdit    = "direct_edit"
)
