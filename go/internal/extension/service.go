package extension

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/decl"
	"nestbox/internal/fsx"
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
	// OpServiceStop stops an extension's background service and answers once
	// it has ended, before its data is copied or swapped.
	OpServiceStop = "extension_service_stop"
	// OpServiceLines answers the last lines a background service printed.
	OpServiceLines = "extension_service_lines"
)

// ServiceStopWait bounds how long a stop before an update waits for the
// service to end: its grace, then a little for the keeper to say so. A
// command waits for the answer longer than this.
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

// The service's states, as nestbox extensions shows them.
const (
	ServiceRunning    = "running"
	ServiceStarting   = "starting"
	ServiceRestarting = "restarting" // between a run that ended and the next
	ServiceOff        = "off"        // turned off by hand
	ServiceHeld       = "held"       // gained by its folder, not yet allowed
)

// ServiceHeld says the extension's folder gained a background service that
// the user has not allowed yet: it does not run.
func (x *Installed) ServiceHeld() bool {
	return x.Record.Source.Kind == FromFolder && !x.Record.ServiceAsked && x.Manifest != nil && x.Manifest.Service != nil
}

// heldText says why a held background service does not run.
func (x *Installed) heldText() string {
	return fmt.Sprintf("its folder gained a background service, which runs once you allow it: run 'nestbox extensions set %s'", x.Name)
}

const (
	// ServiceEnds is how many ends in a row, with no run that reached the
	// keeper's stable time, make the extension's state problem.
	//
	//nestbox:fixed ext_service_ends
	ServiceEnds = 3
	// ServiceLinesShown is how many of a running service's last lines
	// nestbox extensions -v shows.
	ServiceLinesShown = 5
)

// RunEnd is when and how a run of a background service ended.
type RunEnd struct {
	At       time.Time `json:"at" doc:"when it ended"`
	ExitCode *int      `json:"exit_code" doc:"its exit code, -1 when the system could not start its program; null when a signal ended it"`
}

// ServiceEnd is how the last run of a background service that ended by
// itself ended, with the end of what it printed, at most 1,000 bytes.
type ServiceEnd struct {
	RunEnd
	Lines []string `json:"lines"`
}

// Refused says the operating system refused to start the program: the run
// printed nothing, and the lines of an earlier run are not its.
func (e *RunEnd) Refused() bool {
	return e.ExitCode != nil && *e.ExitCode == ipc.ExitStartRefused
}

// ServiceNote is what the warden keeps beside an extension's record of its
// background service, which the keeper's output buffer does not keep across
// a restart of the keeper or of the computer.
type ServiceNote struct {
	// State is the keeper's state of its process (ipc.StateRunning and the
	// others); Since when it began.
	State string    `json:"state"`
	Since time.Time `json:"since,omitzero"`
	// Ends are the runs in a row that ended before the keeper's stable time.
	Ends    int         `json:"ends"`
	LastEnd *ServiceEnd `json:"last_end"`
	// WaitsFor is what its launch spec waits for while it does not run, a reason
	// code; "" when it waits for nothing.
	WaitsFor string `json:"waits_for,omitempty"`
	// Record is the digest of the extension's record the spec the keeper
	// holds was built from (RecordDigest).
	Record string `json:"record,omitempty"`
}

// RecordDigest is a digest of the extension's record as it is on disk; ""
// when it cannot be read.
func RecordDigest(lay layout.Layout, name string) string {
	b, err := os.ReadFile(lay.ExtensionRecord(name))
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// NoteService writes what the warden keeps of the extension name's
// background service.
func NoteService(lay layout.Layout, name string, n ServiceNote) error {
	if manifest.CheckName(name) != nil {
		return nil
	}
	if _, err := os.Stat(lay.ExtensionRecord(name)); err != nil {
		return nil // removed meanwhile
	}
	b, err := json.Marshal(n)
	if err != nil {
		return err
	}
	return fsx.WriteFile(lay.ExtensionService(name), append(b, '\n'), layout.FileMode)
}

// ReadServiceNote is what NoteService kept; the zero note when nothing was.
func ReadServiceNote(lay layout.Layout, name string) ServiceNote {
	var n ServiceNote
	if manifest.CheckName(name) != nil {
		return n
	}
	b, ok, err := fsx.ReadIfExists(lay.ExtensionService(name))
	if !ok || err != nil || json.Unmarshal(b, &n) != nil {
		return ServiceNote{}
	}
	return n
}

// ListedService is an extension's background service in nestbox extensions
// --json.
type ListedService struct {
	State    string     `json:"state" doc:"running; starting; restarting, between a run that ended and the next; off, turned off by hand; or held, gained by the folder it runs in and not yet allowed"`
	Reason   string     `json:"reason" doc:"why it does not run: waiting_environment, the login shell's environment; waiting_preparation, the extension is not ready to run; waiting_settings, no settings are in force; start_refused, the system could not start its program; null for none of these" is:"text or null"`
	Since    *time.Time `json:"since" doc:"since when it runs; null while it does not"`
	Restarts int        `json:"restarts" doc:"how often it was started again after it had ended by itself, since you last added, set or updated it"`
	LastEnd  *RunEnd    `json:"last_end" doc:"how its last run that ended by itself ended; null before any did"`
	MemoryMB *int64     `json:"memory_mb" doc:"the memory its processes use"`
	LogsMB   *int64     `json:"logs_mb" doc:"the size of its log, without the data of the extension"`
	Log      string     `json:"log" doc:"the file with what its runs printed that ended by themselves"`
	NotRead  []string   `json:"not_read" doc:"the names of the fields of this object that could not be read"`
}

// listedService is nil when the extension has no background service.
func (x *Installed) listedService() *ListedService {
	if x.Manifest == nil || x.Manifest.Service == nil {
		return nil
	}
	n := ReadServiceNote(x.lay, x.Name)
	l := &ListedService{State: ServiceShown(n.State, x.Record.ServiceOff), NotRead: []string{}}
	if n.LastEnd != nil {
		l.LastEnd = &n.LastEnd.RunEnd
	}
	if x.ServiceHeld() {
		l.State = ServiceHeld
	}
	switch {
	case l.State == ServiceStarting:
		l.Reason = n.WaitsFor
	case l.State == ServiceRestarting && n.LastEnd != nil && n.LastEnd.Refused():
		l.Reason = ipc.ReasonStartRefused
	}
	if l.State == ServiceRunning && !n.Since.IsZero() {
		since := n.Since
		l.Since = &since
	}
	return l
}

// ServiceShown is a background service's state in the keeper's words as
// nestbox extensions shows it; off when the user turned it off.
func ServiceShown(state string, off bool) string {
	switch {
	case off:
		return ServiceOff
	case state == ipc.StateRunning:
		return ServiceRunning
	case state == ipc.StateExited || state == ipc.StateBackoff:
		return ServiceRestarting
	}
	return ServiceStarting
}

// keepsEnding says why the extension's background service is a problem: it
// ended ServiceEnds times in a row before the keeper's stable time; "" when
// it is not.
func (x *Installed) keepsEnding() string {
	if x.Manifest == nil || x.Manifest.Service == nil || x.Record.ServiceOff || x.ServiceHeld() {
		return ""
	}
	n := ReadServiceNote(x.lay, x.Name)
	if n.Ends < ServiceEnds || n.LastEnd == nil {
		return ""
	}
	last := ""
	if k := len(n.LastEnd.Lines); k > 0 {
		last = n.LastEnd.Lines[k-1]
	}
	switch {
	case last != "":
	case n.LastEnd.Refused():
		last = "its program could not be started"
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
func (x *Installed) ServiceSpec(environ []string, spec *ipc.LaunchSpec) (why string) {
	switch {
	case x.Manifest == nil || x.Manifest.Service == nil:
		return cmp.Or(x.Problem, "it has no background service")
	case x.Problem != "":
		return x.Problem
	}
	environ = FirstInPath(environ, []string{filepath.Dir(x.lay.Bin())})
	r := Run{Ext: x, Command: manifest.Command{Run: x.Manifest.Service.Run}, Caller: ByNestbox, Environ: environ}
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
	spec.Exe, spec.Args, spec.Cwd, spec.Env = exe, args[1:], x.lay.ExtensionData(x.Name), env
	return ""
}
