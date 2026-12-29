package extension

import (
	"cmp"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
)

// KindOfService is the kind of the extensions' background services: it runs a
// program of its own, not Claude Code, so nobody's session is in it and it is
// neither judged online nor ever idle.
var KindOfService = decl.ServiceKind{Name: ipc.KindExtension, Doc: "An extension's background program.", SpecAtOnce: true,
	StatusField: "extensions"}

// Operations of an extension's background service.
const (
	// OpServiceLines answers the last lines a background service printed.
	OpServiceLines = "extension_service_lines"
)

// ServiceStopWait bounds how long a stop before an update waits for the
// service to end: its grace, then a little for the keeper to say so.
const ServiceStopWait = ipc.StopGrace + 10*time.Second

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

// ServiceEnds is how many ends in a row, with no run that reached the
// keeper's stable time, make the extension's state problem.
//
//nestbox:fixed ext_service_ends
const ServiceEnds = 3

// ServiceLinesShown is how many of a running service's last lines
// nestbox extensions -v shows.
const ServiceLinesShown = 5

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
	State    string     `json:"state" doc:"starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (the folder it runs in gained it, and nobody has been asked about it yet, or nestbox runs nothing of the extension) or off (you turned it off or refused it)"`
	Reason   string     `json:"reason" doc:"why it does not run: waiting_environment, the login shell's environment; waiting_preparation, the extension is not ready to run; waiting_settings, no settings are in force; not_allowed, nobody has been asked about it; not_run, nestbox runs nothing of the extension; start_refused, the system could not start its program; or how its last run ended, as exit 1 or signal killed; null for none of these" is:"text or null"`
	Since    *time.Time `json:"since" doc:"since when it is in this state; null when that is not known"`
	Restarts int        `json:"restarts" doc:"how often it was started again after it had ended by itself, since you last added, set or updated it"`
	LastEnd  *RunEnd    `json:"last_end" doc:"how its last run ended; null before any did"`
	MemoryMB *int64     `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB   *int64     `json:"logs_mb" doc:"the size of its log, without the data of the extension"`
	Log      string     `json:"log" doc:"the file with what its runs printed that ended by themselves"`
	NotRead  []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// listedService is nil when the extension has no background service.
func listedService(x *Installed) *ListedService {
	if x.Manifest == nil || x.Manifest.Service == nil {
		return nil
	}
	n := x.Stand.Service
	l := &ListedService{State: n.State, Reason: n.Reason, LastEnd: n.LastEnd, NotRead: []string{}}
	switch { // what the user chose counts, also before its hold is there or gone
	case x.Record.ServiceOff:
		l.State, l.Reason = ipc.HoldOff, ""
	case x.ServiceHeld():
		l.State, l.Reason = ipc.StateHeld, HoldNotAllowed
	case n.State == "", n.State == ipc.HoldOff:
		l.State = ipc.StateStarting
	}
	if l.State == n.State && !n.Since.IsZero() {
		l.Since = &n.Since
	}
	return l
}

// KeepsEnding says whether the extension's background service is a problem: it ended
// ServiceEnds times in a row before the keeper's stable time.
func KeepsEnding(x *Installed) bool {
	return x.Manifest != nil && x.Manifest.Service != nil && !x.Record.ServiceOff && !x.ServiceHeld() &&
		x.Stand.Service.Ends >= ServiceEnds && x.Stand.Service.LastEnd != nil
}

// keepsEnding says so with its last line; "" when it does not.
func keepsEnding(x *Installed) string {
	if !KeepsEnding(x) {
		return ""
	}
	n, last := x.Stand.Service, ""
	if k := len(n.Lines); k > 0 {
		last = n.Lines[k-1]
	}
	switch {
	case n.LastEnd.Refused(): // it printed nothing; the lines are of a run before
		last = "its program could not be started"
	case last != "":
	case n.LastEnd.ExitCode != nil:
		last = fmt.Sprintf("exit code %d", *n.LastEnd.ExitCode)
	default:
		last = "ended by a signal"
	}
	return "its background service keeps ending: " + last
}

// Lines are text's lines, the empty ones left out.
func Lines(text string) []string {
	var out []string
	for l := range strings.SplitSeq(text, "\n") {
		if l = strings.TrimRight(l, "\r \t"); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// ServiceSpec fills in the launch spec of the extension's background service: run
// in its data folder with environ, the environment that services inherit, with the
// folder of the nestbox program first in PATH, as nestbox runs a program for an
// item of the inbox. why says why there is none now.
func ServiceSpec(lay layout.Layout, x *Installed, environ []string, spec *ipc.LaunchSpec) (why string) {
	switch {
	case x.Manifest == nil || x.Manifest.Service == nil:
		return cmp.Or(x.Problem, "it has no background service")
	case x.Problem != "":
		return x.Problem
	}
	environ = FirstInPath(environ, []string{filepath.Dir(lay.Bin())})
	r := Run{Layout: lay, Ext: x, Command: manifest.Command{Run: x.Manifest.Service.Run}, Caller: ByNestbox, Environ: environ}
	env := r.Env()
	args := r.Args()
	exe := args[0]
	if !strings.Contains(exe, "/") {
		p, err := manifest.LookPathIn(env)(exe)
		if err != nil {
			return fmt.Sprintf("its program %s is not found", exe)
		}
		exe = p
	}
	spec.Channel = x.Manifest.Service.Channel
	spec.Exe, spec.Args, spec.Cwd, spec.Env = exe, args[1:], lay.ExtensionData(x.Name), env
	return ""
}
