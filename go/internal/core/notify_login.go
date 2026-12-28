package core

import "time"

// Notifications about the login. The module that owns the login's state
// listens to the first and sends the second; the module that reads usage
// sends the third.
const (
	// NotifyLoginCheck asks for a read of the login at once, with a
	// LoginCheck: a service's output or debug log said the login cannot be
	// used, or that the account changed, or a service was started.
	NotifyLoginCheck = "login_check"
	// NotifyLoginRead is sent, with a LoginRead, when a read of the login ended,
	// however it did.
	NotifyLoginRead = "login_read"
	// NotifyUsageRead is sent with true when a usage read through Claude
	// Code starts and false when it ended, so a login renewal does not begin
	// while a read that may rewrite the login runs.
	NotifyUsageRead = "usage_read"
	// NotifyUsageKept is sent when a reading of the usage was recorded.
	NotifyUsageKept = "usage_kept"
)

// LoginRead is the data of NotifyLoginRead. A read that did not work says nothing of
// the login. What began before something happened may tell of the time before it.
type LoginRead struct {
	Began  time.Time
	Worked bool
	// Organization is the hash of the organisation that a claude.ai login names; ""
	// where the login is none, or names none, or changed while it was read.
	Organization string
}

// LoginCheck is the data of NotifyLoginCheck.
type LoginCheck struct {
	Folder string // the folder whose service said it
	Reason string // what it said, as a reason code ("login_invalid", "account_changed"), or ServiceStarted
}

// ServiceStarted is the Reason of a LoginCheck for the account a service was started under.
const ServiceStarted = "service_started"
