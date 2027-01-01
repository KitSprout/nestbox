package programs

import (
	"slices"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// PassedOver says that a capability it asks for was passed over; "" when it was
// not.
func PassedOver(x *extform.Installed, capability string) string {
	if x.Manifest == nil || !slices.Contains(x.Manifest.Skipped, capability) {
		return ""
	}
	return "it asks for " + manifest.SkippedText([]string{capability})
}

// Sends is what the user chose for the extension's messages, by its record
// alone; false when that cannot be read or it was given no credential.
func Sends(x *extform.Installed) (extform.Sending, bool) {
	if x.Unread || x.Record.Messages == nil || x.Record.Messages.Credential == "" {
		return extform.Sending{}, false
	}
	return x.Record.Sending(), true
}
