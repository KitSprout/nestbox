package programs

import (
	"slices"

	"nestbox/internal/extform"
	"nestbox/internal/manifest"
)

// Silent says why the extension may not send nor say anything of messages now,
// whatever is kept of it: it rests, or its messages are passed over. "" when it
// may. It is asked by the requests of interface 1.
func Silent(x *extform.Installed) string {
	if x.Rests {
		return x.Problem
	}
	agreed := x.Record.Messages != nil && x.Record.Messages.Interface > 1 // whatever its folder has now
	if why := PassedOver(x, manifest.MessagesCapability.Name); why != "" || !agreed && (x.Manifest == nil || x.Manifest.Interface < 2) {
		return why
	}
	return "it is written for interface 2, and this request is one of interface 1"
}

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
