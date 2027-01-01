package coredecl

import (
	"strconv"
	"time"
)

// Fixed values that several modules share. One that a front end needs too
// stands in the api package.
const (
	// RecheckInterval is the time between the warden's periodic re-checks: of a
	// service's settings file, a held folder's cause, a login that is not valid,
	// the expiries, the free disk and memory, and the plugin.
	//
	//nestbox:fixed recheck_interval
	RecheckInterval = 60 * time.Second
	// DeliveryAckWait is how long what nestbox brings to a session waits for the
	// session's word that it came, and a session that nestbox opens for its own.
	//
	//nestbox:fixed delivery_ack_wait
	DeliveryAckWait = 30 * time.Second
	// ReleaseCheckRetry is the retry of a check for a new version that did not
	// reach the site. The interval is a day, and a host that has just woken may
	// be without its network for a moment.
	//
	//nestbox:fixed release_check_retry
	ReleaseCheckRetry = time.Hour
	// RepairCheckInterval is the time between checks of the executables the host
	// relies on, and the retry of an unfinished repair.
	//
	//nestbox:fixed repair_check_interval
	RepairCheckInterval = time.Hour
	// ResumeWindow is how long after a service run's end Claude Code still
	// resumes its sessions, with the box that stood in one.
	//
	//nestbox:fixed resume_window
	ResumeWindow = 4 * time.Hour
	// ListRows is how many rows a list that grows gives without a limit.
	//
	//nestbox:fixed list_rows
	ListRows = 50
	// ListMaxRows is the largest limit a tool call may give for such a list.
	//
	//nestbox:fixed list_max_rows
	ListMaxRows = 500
)

// RowsText is ListRows as the texts of a list name it.
var RowsText = strconv.Itoa(ListRows)

// SharedLogin names the login of the config folder that all services share, in the
// records and the answers.
const SharedLogin = "default"
