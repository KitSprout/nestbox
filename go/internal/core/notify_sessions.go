package core

// NotifySessionProcesses is sent by the module that keeps the
// sessions after a look at the processes, with a SessionProcesses,
// for each folder whose service runs, when what it saw changed: a module that
// judges a service by its sessions sees one that sends no hook signal.
const NotifySessionProcesses = "session_processes"

// SessionProcesses is the data of NotifySessionProcesses: the
// session processes under one folder's service.
type SessionProcesses struct {
	Folder string
	// Running are the ids of the session processes, sorted.
	Running []string
	// Unsignalled are those of Running whose hooks do not run, sorted: a process that is
	// older than some seconds and never sent a signal, of a session not known, or of a known
	// one that has worked a turn in it.
	Unsignalled []string
}

// NotifyHooksRan is sent by the same module, with a HooksRan, where signals of a folder's
// sessions lie in the spool that nobody may take yet, since a new version of nestbox has not
// passed: what they say is not known, but the hooks run.
const NotifyHooksRan = "hooks_ran"

// HooksRan is its data: the folder whose service, as it runs now, the sessions are of.
type HooksRan struct{ Folder string }

// NotifySessionArchived is sent by the module that keeps the sessions, with
// the session's id, once a session is recorded as archived, or as one that the
// backend has no more. Its end came first: the session's fact may be gone already.
const NotifySessionArchived = "session_archived"

// NotifyTurnEnded is sent by the same module, with the session's id, once a turn counts
// as over that no hook told the end of (SessionRecord.Turns).
const NotifyTurnEnded = "session_turn_ended"

// NotifyOthersGiven is sent, with its id, once a session of a service was given what others
// wrote: the text of messages that nestbox brought into its turn.
const NotifyOthersGiven = "others_given"

// NotifyHandPlaced is sent with the Caller, a tool process of a session opened by
// hand, each time it makes a call: the session may run in another folder than at
// the call before.
const NotifyHandPlaced = "hand_placed"
