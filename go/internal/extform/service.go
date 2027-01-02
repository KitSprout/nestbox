package extform

import (
	"time"

	"nestbox/internal/ipc"
)

// Operations of an extension's background service.
const (
	// OpServiceLines answers the last lines a background service printed.
	OpServiceLines = "extension_service_lines"
)

// ServiceArgs name the extension.
type ServiceArgs struct {
	Extension string `json:"extension"`
}

// ServiceLines are the last lines a background service printed: the run under
// way, or the last one that ended by itself.
type ServiceLines struct {
	Lines []string `json:"lines" doc:"its last lines, oldest first"`
}

// HoldNotAllowed is the reason of the hold on a background service that the folder of
// an extension gained and that the user has not been asked about.
const HoldNotAllowed = "not_allowed"

// ServiceHeld says the extension's folder gained a background service that
// the user has not allowed yet: it does not run.
func (x *Installed) ServiceHeld() bool {
	return x.Record.Source.Kind == FromFolder && !x.Record.ServiceAsked && x.Manifest != nil && x.Manifest.Service != nil
}

// HasChannel says whether its background service has a channel, on which Nestbox hands it
// what is for the extension.
func (x *Installed) HasChannel() bool {
	return x.Manifest != nil && x.Manifest.Service != nil && x.Manifest.Service.Channel == ipc.ChannelStdio
}

// OverChannel says whether that takes what is for it now: not while the user keeps the
// service off, or was not asked about it.
func (x *Installed) OverChannel() bool {
	return x.HasChannel() && !x.Record.ServiceOff && !x.ServiceHeld()
}

// RunEnd is when and how a run of a background service ended.
type RunEnd struct {
	At       time.Time `json:"at" doc:"when it ended"`
	ExitCode *int      `json:"exit_code" doc:"its exit code, -1 when the system could not start its program; null when a signal ended it"`
}

// Refused says the operating system refused to start the program: the run
// printed nothing, and the lines of an earlier run are not its.
func (e *RunEnd) Refused() bool {
	return e.ExitCode != nil && *e.ExitCode == ipc.ExitStartRefused
}

// ServiceNote is how an extension's background service stands: what the keeper says of
// it and what the record of the service holds.
type ServiceNote struct {
	// State is its state in the words that all kinds of service share, Reason why it is
	// in it, a reason code, and Since since when.
	State, Reason string
	Since         time.Time
	// Ends are the runs in a row that ended before the keeper's stable time.
	Ends    int
	LastEnd *RunEnd
	// Lines are the last lines of the last run that ended by itself, where they are
	// asked for.
	Lines []string
	// Mute says that it has a channel and did not answer on it in time, Loud that it writes
	// there without a pause, so that nestbox holds it back.
	Mute, Loud bool
}

// ListedService is an extension's background service in nestbox extensions
// --json.
type ListedService struct {
	State    string     `json:"state" doc:"starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (the folder it runs in gained it, and nobody has been asked about it yet, or nestbox runs nothing of the extension) or off (you turned it off or refused it, or it is off at first)"`
	Reason   string     `json:"reason" doc:"why it does not run: waiting_environment, the login shell's environment; waiting_preparation, the extension is not ready to run; waiting_settings, no settings are in force; not_allowed, nobody has been asked about it; not_run, nestbox runs nothing of the extension; start_refused, the system could not start its program; or how its last run ended, as exit 1 or signal killed; null for none of these" is:"text or null"`
	Since    *time.Time `json:"since" doc:"since when it is in this state; null when that is not known"`
	Restarts int        `json:"restarts" doc:"how often it was started again after it had ended by itself, since you last added, set or updated it"`
	LastEnd  *RunEnd    `json:"last_end" doc:"how its last run ended; null before any did"`
	MemoryMB *int64     `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB   *int64     `json:"logs_mb" doc:"the size of its log, without the data of the extension"`
	Log      string     `json:"log" doc:"the file with what its runs printed that ended by themselves"`
	NotRead  []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}
