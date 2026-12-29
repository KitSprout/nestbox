package ipc

// The codes with which a request to the keeper is refused, beside the text
// that says it to a person. What a switch of versions refuses, itself or
// another request while it is under way, has one of the journal's codes instead
// (switchlog). Codes are only ever added.
const (
	CodeUnknownService  = "unknown_service"    // the keeper has no such service
	CodeUnknownMessage  = "unknown_message"    // it does not know the type of the message
	CodeUnproven        = "unproven"           // the warden is on trial and has not said its hello
	CodeBadSelector     = "bad_selector"       // log_debug: not a debug selector
	CodeNoCanaryAwaited = "no_canary_awaited"  // switch_canary: no switch waits for how a first service did
	CodeNoProceed       = "no_proceed_awaited" // switch_proceed: no such switch is in its stage `services`
	CodeShuttingDown    = "shutting_down"      // the keeper is ending
	CodeTrialRunning    = "trial_running"      // a new warden is on trial
	CodeKeeperOnTrial   = "keeper_on_trial"    // the keeper is itself on trial
	CodeSameVersion     = "same_version"       // the version is the one in use
	CodeBadVersion      = "bad_version"        // the version is on the keeper's bad list
	CodeStateNotSaved   = "state_write_failed" // the trial could not be written down
	CodeNoChannel       = "no_channel"         // channel_in: the service has no channel open, or not that process
	CodeBadLine         = "bad_line"           // channel_in: empty, or more than one line
	CodeLineTooLong     = "line_too_long"      // channel_in: longer than what may wait for a program
	CodeChannelFull     = "channel_full"       // channel_in: the program does not read what waits already

	// The checks of a new version's file, which warden_file_refused names too.
	CodeNotVersionPath = "not_version_path"
	CodeOutsideVersion = "outside_version"
	CodeMissing        = "missing"
	CodeNotRegular     = "not_regular"
	CodeNotExecutable  = "not_executable"
	CodeWritable       = "writable"
	CodeNotOwner       = "not_owner"

	// The warden's own answers for a keeper that the request did not reach.
	CodeNoKeeper = "no_keeper" // it has no connection to one
	CodeNotSent  = "not_sent"  // the message could not be written
)

var refusals = map[string]bool{
	CodeUnknownService: true, CodeUnknownMessage: true, CodeUnproven: true, CodeBadSelector: true, CodeNoCanaryAwaited: true, CodeNoProceed: true,
	CodeShuttingDown: true, CodeTrialRunning: true, CodeKeeperOnTrial: true, CodeSameVersion: true, CodeBadVersion: true,
	CodeStateNotSaved: true, CodeNotVersionPath: true, CodeOutsideVersion: true, CodeMissing: true, CodeNotRegular: true,
	CodeNotExecutable: true, CodeWritable: true, CodeNotOwner: true, CodeNoKeeper: true, CodeNotSent: true,
	CodeNoChannel: true, CodeBadLine: true, CodeLineTooLong: true, CodeChannelFull: true,
}

// Refusal reports whether code is one of those declared here.
func Refusal(code string) bool { return refusals[code] }
