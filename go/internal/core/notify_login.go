package core

// Notifications about the login. The module that owns the login's state
// listens to the first; the module that reads usage sends the second.
const (
	// NotifyLoginCheck asks for a read of the login at once, with a
	// LoginCheck: a service's output or debug log said the login cannot be
	// used, or that the account changed.
	NotifyLoginCheck = "login_check"
	// NotifyUsageRead is sent with true when a usage read through Claude
	// Code starts and false when it ended, so a login renewal does not begin
	// while a read that may rewrite the login runs.
	NotifyUsageRead = "usage_read"
)

// LoginCheck is the data of NotifyLoginCheck.
type LoginCheck struct {
	Folder string // the folder whose service said it
	Reason string // what it said, as a reason code ("login_invalid", "account_changed")
}
