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
	// Unsignalled are those of Running older than the age after which a
	// process that never sent a hook signal counts as having none, sorted.
	Unsignalled []string
}

// NotifySessionArchived is sent by the module that keeps the sessions, with
// the session's id, once a session is recorded as archived. Its end came
// first: the session's fact may be gone already.
const NotifySessionArchived = "session_archived"

// NotifyHandPlaced is sent by the module that keeps the sessions once a session
// opened by hand has got another place: it was recorded in a listed folder, it
// ended, or its folder was taken off the list. It has no data.
const NotifyHandPlaced = "hand_placed"
