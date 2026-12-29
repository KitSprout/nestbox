package nestbox

import (
	"nestbox/internal/decl"
	"nestbox/internal/switchlog"
)

// The operations by which nestbox update stays with an update it asked for.
const (
	OpUpdateFollow = "update_follow"
	OpUpdateCancel = "update_cancel"
)

// FollowArgs name the last state the command has seen; the answer comes once
// there is a later one, or after a wait.
type FollowArgs struct {
	After int `json:"after"`
}

// Where an update that was asked for stands.
const (
	runChecking = "checking" // which release there is, and which update it needs, is being read
	runNone     = "none"     // there is nothing to update to
	runGoing    = "going"    // the update is being prepared
	runEnded    = "ended"    // Outcome says how
)

// How the preparation of an update ended.
const (
	outcomeStarted   = "started" // the keeper has the switch
	outcomeCancelled = "cancelled"
	outcomeFailed    = "failed"
)

// Progress is where the update that was asked for last stands; State is ""
// when none was asked for since the warden started.
type Progress struct {
	Seq   int      `json:"seq"`
	State string   `json:"state"`
	Lines []string `json:"lines"` // what is told of it, in order
	// Begun: a service was stopped for it, or is about to be; it can no
	// longer be cancelled.
	Begun bool `json:"begun"`
	// To is the version updated to, Extensions the installed ones it cannot
	// run and Interrupts the folders whose turns it interrupts.
	To string `json:"to"`
	// Switch is the id of the switch's journal, "" until it is written: from there on that
	// says how far the update is and how it ended.
	Switch     string                `json:"switch"`
	Extensions []switchlog.Extension `json:"extensions"`
	Interrupts []string              `json:"interrupts"`
	// Outcome is started, cancelled or failed; Code and Error are a failure's.
	Outcome string `json:"outcome"`
	Code    string `json:"code"`
	Error   string `json:"error"`
	Stage   string `json:"stage"` // of the switch, in which it failed; "" before the first
	// ClaudeChecking: Claude Code is still being checked, or a version of it fetched.
	ClaudeChecking bool `json:"claude_checking"`
	// ClaudeStuck is why the version of it that is being tried gets no verdict for now.
	ClaudeStuck string `json:"claude_stuck"`
}

// CancelReply says whether the update was cancelled; false when a service
// was stopped for it already, or when there is none.
type CancelReply struct {
	Cancelled bool `json:"cancelled"`
}

// A program that may ask for the update may stay with it too.
var progressOps = []decl.Op{
	{Name: OpUpdateFollow, Kind: decl.Action, Unattended: true, Args: FollowArgs{}, Reply: Progress{},
		Doc: "Say where the update asked for last stands, once there is something new or after a wait."},
	{Name: OpUpdateCancel, Kind: decl.Action, Unattended: true, Args: struct{}{}, Reply: CancelReply{},
		Doc: "End the update asked for while no service was stopped for it."},
}
