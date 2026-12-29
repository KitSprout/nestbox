package ipc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ProtocolVersion is the keeper-warden protocol version this build speaks.
const ProtocolVersion = 2

// Message types. Each warden message but hello, health and get_output is
// answered by an ack with its id; get_output by an output with its id, or an
// ack with an error for an unknown service.
const (
	TypeHello          = "hello"           // both ways: versions, protocol versions; the keeper adds its known-good warden, trial, the specs it holds and its services' states
	TypeSetState       = "set_state"       // warden to keeper: the desired state (launch specs, the services turned off, holds)
	TypeStart          = "start"           // warden to keeper: start a service
	TypeStop           = "stop"            // warden to keeper: stop it, graceful or now
	TypeRestart        = "restart"         // warden to keeper: restart it
	TypeGetOutput      = "get_output"      // warden to keeper: recent output
	TypeHealth         = "health"          // warden to keeper: health check
	TypeLogDebug       = "log_debug"       // warden to keeper: debug selectors in effect and when each ends
	TypeUpgradeWarden  = "upgrade_warden"  // warden to keeper: trial a new warden
	TypeUpgradeKeeper  = "upgrade_keeper"  // warden to keeper: trial a new keeper
	TypeWardenEnding   = "warden_ending"   // warden to keeper: the warden asked itself to end; the keeper starts it again and does not count it as a failed start
	TypeSwitch         = "switch"          // warden to keeper: carry out the switch of versions that the journal describes
	TypeSwitchCanary   = "switch_canary"   // warden to keeper: how the first service on the new version did
	TypeSwitchProceed  = "switch_proceed"  // warden to keeper: every service runs the new version and none is at work; the keepers change now
	TypeChannelIn      = "channel_in"      // warden to keeper: a line for the standard input of a service with a channel
	TypeChannelOut     = "channel_out"     // keeper to warden: a line of its standard output
	TypeSwitchState    = "switch_state"    // keeper to warden: the switch under way, at each change, and at its end its result
	TypeServiceState   = "service_state"   // keeper to warden: one service's process state
	TypeHealthReply    = "health_reply"    // keeper to warden: answer to health
	TypePendingRecords = "pending_records" // keeper to warden: what happened while the warden was away
	TypeAck            = "ack"             // keeper to warden: ok, or error with a code and the reason
	TypeOutput         = "output"          // keeper to warden: answer to get_output
)

var knownTypes = map[string]bool{
	TypeHello: true, TypeSetState: true, TypeStart: true, TypeStop: true, TypeRestart: true, TypeGetOutput: true,
	TypeHealth: true, TypeLogDebug: true, TypeUpgradeWarden: true, TypeUpgradeKeeper: true, TypeServiceState: true,
	TypeSwitch: true, TypeSwitchCanary: true, TypeSwitchProceed: true, TypeSwitchState: true, TypeWardenEnding: true, TypeHealthReply: true, TypePendingRecords: true, TypeAck: true, TypeOutput: true,
	TypeChannelIn: true, TypeChannelOut: true,
}

// Known reports whether this build knows a message type; a receiver ignores
// the others.
func Known(typ string) bool { return knownTypes[typ] }

// Stop modes.
const (
	StopGraceful = "graceful" // SIGINT, then the group is killed after the stop grace
	StopNow      = "now"
)

// Keeper process states.
const (
	StateStopped  = "stopped"
	StateStarting = "starting"
	StateRunning  = "running"
	StateExited   = "exited"
	StateBackoff  = "backoff"
	StateHeld     = "held"
)

// ExitStartRefused is the exit code of a start the operating system refused.
const ExitStartRefused = -1

// Record kinds of pending_records.
const (
	RecordServiceExited     = "service_exited"      // a service ended while no warden was listening
	RecordRolledBack        = "nestbox_rolled_back" // a new version failed its trial; Version names it, Detail the role
	RecordWardenFileRefused = "warden_file_refused" // a warden file failed its file check; Detail says why
	RecordChannelLost       = "channel_lost"        // lines of a service's channel that no warden took before the keeper ended; Detail says how many
)

// ChannelStdio is the channel of a service over its standard input and output,
// one line for each message; its standard error stays its output.
const ChannelStdio = "stdio"

// ExtLineMax is the longest line that a program writes on its channel, without its end.
// One for it can be longer: as long as what may wait for it.
//
//nestbox:fixed ext_line_max
const ExtLineMax = 1 << 20

// Why the line of a channel_out is not a whole one.
const (
	CutTooLong    = "too_long"   // longer than ExtLineMax: Line is its beginning
	CutUnfinished = "unfinished" // the program ended in it: Line is what there is of it
)

// Message is every keeper-warden message: the envelope and the optional
// fields each type uses. One struct keeps tolerance of unknown fields simple.
// testdata/messages holds one of each type.
type Message struct {
	V    int    `json:"v"`
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	CID  string `json:"cid,omitempty"` // the correlation id of the request that caused it

	// hello: Program ("keeper" or "warden"), Version and the protocol
	// Versions it speaks; health_reply: the keeper's Version; upgrade_*: the
	// new Version and its Exe, always <data>/versions/nestbox/<v>/nestbox.
	Program  string `json:"program,omitempty"`
	Version  string `json:"version,omitempty"`
	Versions []int  `json:"versions,omitempty"`
	Exe      string `json:"exe,omitempty"`
	// Retry, on upgrade_warden and upgrade_keeper: the user asked for the version once more, so
	// the keeper takes it off its bad list before the checks.
	Retry bool `json:"retry,omitempty"`
	// TrialTime, on upgrade_warden and upgrade_keeper: how long the new
	// version must run well; zero turns that wait off. Absent (a warden older
	// than the field) is the keeper's own ten minutes.
	TrialTime *Duration `json:"trial_time,omitempty"`

	// set_state: the whole desired state; the keeper's hello: the specs it
	// holds.
	Specs    []LaunchSpec `json:"specs,omitempty"`
	Disabled []Service    `json:"disabled,omitempty"`
	Holds    []Hold       `json:"holds,omitempty"`

	// start, stop, restart, get_output, output: the service meant.
	Service
	Mode string `json:"mode,omitempty"`

	// log_debug: the selectors in effect, and the size at which the keeper's
	// own log file is rotated (0 turns rotation off); absent leaves it as it is.
	Debug        []DebugSelector `json:"debug,omitempty"`
	LogFileBytes *int64          `json:"log_file_bytes,omitempty"`

	// output: the buffered output and where each recent run begins in it.
	Stdout []byte      `json:"stdout,omitempty"`
	Stderr []byte      `json:"stderr,omitempty"`
	Runs   []OutputRun `json:"runs,omitempty"`

	// channel_in, channel_out: one line of the service's channel without its
	// end, as UTF-8 text; a program's bytes that are none arrive as U+FFFD.
	// PID is the process it is for or from: a channel_in with one that runs no
	// more is refused, so that no line reaches a later run, and one without
	// goes to whichever runs. On channel_out, Cut says why Line is not a whole
	// one, and a Lost above 0 stands in the place of so many lines given up.
	Line string `json:"line,omitempty"`
	PID  int    `json:"pid,omitempty"`
	Cut  string `json:"cut,omitempty"`
	Lost int    `json:"lost,omitempty"`

	// health_reply, service_state; the keeper's hello: its services' states.
	Services []ServiceProc `json:"services,omitempty"`
	Proc     *ServiceProc  `json:"service,omitempty"`

	// hello and health_reply from the keeper.
	KnownGoodWarden string       `json:"known_good_warden,omitempty"`
	KeeperTrial     *KeeperTrial `json:"keeper_trial,omitempty"`
	// WardenTrialEnds is when the warden on trial becomes known-good if it
	// runs on; zero with no trial, or from a keeper older than the field.
	WardenTrialEnds time.Time `json:"warden_trial_ends,omitzero"`

	// pending_records.
	Records []Record `json:"records,omitempty"`

	// switch: the absolute path of the journal; switch_canary; switch_state;
	// switch_proceed: the journal's id.
	Journal  string        `json:"journal,omitempty"`
	Canary   *SwitchCanary `json:"canary,omitempty"`
	Switch   *SwitchState  `json:"switch,omitempty"`
	SwitchID string        `json:"switch_id,omitempty"`

	// ack. Code is the reason a program decides by, one that is declared
	// (Refusal, or a code of a refused switch); Error says it to a person.
	OK    bool   `json:"ok,omitempty"`
	Code  string `json:"code,omitempty"`
	Error string `json:"error,omitempty"`
}

// SwitchCanary is how the first service started on a new version did, as the
// warden judged it: OK for nestbox, ClaudeOK for a Claude Code version that
// came with the switch (nil: none came). Folder is empty when there was none
// to judge; Reason says why one that is not online says nothing against the
// version, or what went wrong.
type SwitchCanary struct {
	Folder   string `json:"folder,omitempty"`
	OK       bool   `json:"ok"`
	ClaudeOK *bool  `json:"claude_ok,omitempty"`
	Reason   string `json:"reason,omitempty"`
}

// SwitchState is the switch of versions under way: the version it goes to, the
// stage begun last and since when, the attempts made, and when the wait of a
// trial ends. Result is set once, when the switch has ended.
type SwitchState struct {
	To       string        `json:"to"`
	Stage    string        `json:"stage"`
	Since    time.Time     `json:"since,omitzero"`
	Attempts int           `json:"attempts,omitempty"`
	EndsAt   time.Time     `json:"ends_at,omitzero"`
	Result   *SwitchResult `json:"result,omitempty"`
}

// SwitchResult is how a switch ended, in the words of its journal.
type SwitchResult struct {
	Outcome string    `json:"outcome"`
	Stage   string    `json:"stage,omitempty"`
	Code    string    `json:"code,omitempty"`
	Detail  string    `json:"detail,omitempty"`
	At      time.Time `json:"at"`
}

// Refused says whether m, the answer to a request, is a refusal.
func (m Message) Refused() bool { return m.Type == TypeAck && !m.OK }

// Hold is one reason that keeps a service from being started.
type Hold struct {
	Service
	Module string `json:"module"`
	Reason string `json:"reason"`
}

// HoldOff is the reason of a hold that the user's choice alone made and ends. The
// keeper takes it as any other; the status calls such a service off, not held.
const HoldOff = "off"

// DebugSelector is a debug selector in effect (a component, folder:<name>
// or *) and when it ends; a zero Until never ends.
type DebugSelector struct {
	Selector string    `json:"selector"`
	Until    time.Time `json:"until,omitzero"`
}

// LaunchSpec is everything the keeper needs to start one service; the keeper
// follows it without interpreting it.
type LaunchSpec struct {
	Service
	Exe        string        `json:"exe"`
	Args       []string      `json:"args"`
	Cwd        string        `json:"cwd"`
	Env        []string      `json:"env"`
	TTY        bool          `json:"tty"`
	Restart    RestartPolicy `json:"restart"`
	StopGrace  Duration      `json:"stop_grace"`
	StartDelay Duration      `json:"start_delay"`
	SpecID     string        `json:"spec_id"`
	// Channel, when ChannelStdio, makes the standard input and output the
	// service's channel; no terminal is given then. Left out where there is
	// none, so that the id of every other spec stays as it is.
	Channel string `json:"channel,omitempty"`
}

// SpecAt is the spec of the service whose folder holds one of dirs, the
// deepest one when folders lie inside each other; false when none does. dirs
// are the ways one place is written: as given, and with its links resolved.
// Every service has a working folder, an extension's too, and only the caller can
// ask what a kind is: "of" says for a kind whether its services count here.
func SpecAt(specs []LaunchSpec, of func(kind string) bool, dirs ...string) (LaunchSpec, bool) {
	var best LaunchSpec
	found := false
	for _, s := range specs {
		if s.Cwd == "" || !of(s.Kind) {
			continue
		}
		root := filepath.Clean(s.Cwd)
		inside := strings.TrimSuffix(root, string(filepath.Separator)) + string(filepath.Separator)
		for _, d := range dirs {
			d = filepath.Clean(d)
			if (d == root || strings.HasPrefix(d, inside)) && (!found || len(root) > len(filepath.Clean(best.Cwd))) {
				best, found = s, true
			}
		}
	}
	return best, found
}

// Respelled are the specs with their working folders as onDisk gives them: a list
// can name a folder in other letters than the disk does.
func Respelled(specs []LaunchSpec, onDisk func(string) (string, error)) []LaunchSpec {
	out := slices.Clone(specs)
	for i := range out {
		if p, err := onDisk(out[i].Cwd); err == nil {
			out[i].Cwd = p
		}
	}
	return out
}

// ComputeID is the SHA-256 of the spec's content without SpecID and
// StartDelay. The keeper replaces a running service only when it changes; the
// start delay only spaces out starts, so reordering the list restarts nothing.
func (s LaunchSpec) ComputeID() string {
	s.SpecID = ""
	s.StartDelay = 0
	b, _ := json.Marshal(s)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// WithID returns the spec with SpecID filled in.
func (s LaunchSpec) WithID() LaunchSpec {
	s.SpecID = s.ComputeID()
	return s
}

// keeperRestartBackoff are the keeper's restart delays: 0, 10, 30, 60, 120 and
// 300 seconds, then every 300 seconds, back to the first after 10 minutes of
// normal running.
//
//nestbox:fixed keeper_restart_backoff
var keeperRestartBackoff = []time.Duration{0, 10 * time.Second, 30 * time.Second, 60 * time.Second,
	120 * time.Second, 300 * time.Second}

// keeperBackoffReset is the normal running after which the delays begin anew.
//
//nestbox:fixed keeper_backoff_reset
const keeperBackoffReset = 10 * time.Minute

// StopGrace is the wait of a graceful stop before the service's group is
// killed.
//
//nestbox:fixed stop_grace
const StopGrace = 30 * time.Second

// RestartPolicy is the keeper's restart rule for one service.
type RestartPolicy struct {
	Delays      []Duration `json:"delays"`
	StableAfter Duration   `json:"stable_after"`
}

// DefaultRestart is the keeper's restart rule.
func DefaultRestart() RestartPolicy {
	r := RestartPolicy{StableAfter: Duration(keeperBackoffReset)}
	for _, d := range keeperRestartBackoff {
		r.Delays = append(r.Delays, Duration(d))
	}
	return r
}

// DelayFor returns the wait before restart number n (0-based since the last
// stable run); past the list the last delay repeats.
func (r RestartPolicy) DelayFor(n int) time.Duration {
	if len(r.Delays) == 0 {
		return 0
	}
	n = max(0, min(n, len(r.Delays)-1))
	return time.Duration(r.Delays[n])
}

// ServiceProc is one service process as the keeper sees it.
type ServiceProc struct {
	Service
	State string    `json:"state"`
	PID   int       `json:"pid,omitempty"`
	PGID  int       `json:"pgid,omitempty"`
	Start time.Time `json:"start,omitzero"`
	// Run names the start of the process (proc.Info.Run): with it Start is what
	// the host's clock said then. An earlier keeper never gives it, and its Start
	// can be off by as much as the clock was set.
	Run      string    `json:"run,omitempty"`
	ExitCode *int      `json:"exit_code,omitempty"`
	Signal   string    `json:"signal,omitempty"`
	Restarts int       `json:"restarts"`
	Since    time.Time `json:"since,omitzero"`
	SpecID   string    `json:"spec_id,omitempty"`
	// Asked: the last run ended because the keeper was asked to end it (a
	// stop, a restart, a changed spec, a disable or a removal), not by
	// itself. An earlier keeper never sets it.
	Asked bool `json:"asked,omitempty"`
}

// ReasonStartRefused is the reason code of a service whose start the operating
// system refused: its program is gone, may not be run or is for another machine.
const ReasonStartRefused = "start_refused"

// EndReason is how the last run ended as a reason code: start_refused, "exit <n>"
// or "signal <s>"; "" when the state tells of no end.
func (p ServiceProc) EndReason() string {
	switch {
	case p.ExitCode != nil && *p.ExitCode == ExitStartRefused:
		return ReasonStartRefused
	case p.ExitCode != nil:
		return fmt.Sprintf("exit %d", *p.ExitCode)
	case p.Signal != "":
		return "signal " + p.Signal
	}
	return ""
}

// OutputRunsKept is how many recent runs of a service the output reply marks.
//
//nestbox:fixed output_runs_kept
const OutputRunsKept = 4

// OutputRun is where one service run's output begins in an output message's
// Stdout and Stderr. Cut: the run's first bytes were overwritten in the ring
// buffer, so its output begins before the offsets, which are then 0.
type OutputRun struct {
	PID    int       `json:"pid"`
	Start  time.Time `json:"start,omitzero"`
	Stdout int       `json:"stdout"`
	Stderr int       `json:"stderr"`
	Cut    bool      `json:"cut,omitempty"`
}

// KeeperTrial is a new keeper's trial as the keeper reports it: the version
// on trial, how often it was started, how many of those ended before it was
// stable, and whether the latest one is stable.
type KeeperTrial struct {
	Version  string `json:"version"`
	Attempts int    `json:"attempts"`
	Failures int    `json:"failures"`
	Stable   bool   `json:"stable"`
	// Ends is when the keeper on trial is healthy if it goes on answering;
	// zero once it is, or from a keeper older than the field.
	Ends time.Time `json:"ends,omitzero"`
}

// Record is something the keeper noted while the warden was away.
type Record struct {
	At      time.Time `json:"at"`
	Kind    string    `json:"kind"`
	Service *Service  `json:"service,omitempty"` // service_exited: the one that ended
	Detail  string    `json:"detail,omitempty"`
	Version string    `json:"version,omitempty"`
	// Proc, of service_exited, is the state the service was reported with, and
	// beside it the process that ended and its start.
	Proc *ServiceProc `json:"proc,omitempty"`
	// Earlier: a keeper before this one noted it, so its count of restarts is not
	// this keeper's.
	Earlier bool `json:"earlier,omitempty"`
}

// outputEndBytes is how much of the end of a run's output OutputEnd keeps.
//
//nestbox:fixed output_tail
const outputEndBytes = 1000

// OutputEnd is the end of a run's output in an output message: standard
// error when it has any, else standard output, at most 1,000 bytes cut at a
// line. The run is the one of pid, the last one when pid is 0 or not among
// them; the output of the runs after it is left out.
func OutputEnd(out Message, pid int) string {
	stdout, stderr := out.Stdout, out.Stderr
	if n := len(out.Runs); n > 0 {
		i := n - 1
		for j, r := range out.Runs {
			if pid != 0 && r.PID == pid {
				i = j
			}
		}
		if i+1 < n {
			next := out.Runs[i+1]
			stdout = stdout[:min(max(next.Stdout, 0), len(stdout))]
			stderr = stderr[:min(max(next.Stderr, 0), len(stderr))]
		}
		run := out.Runs[i]
		stdout = stdout[min(max(run.Stdout, 0), len(stdout)):]
		stderr = stderr[min(max(run.Stderr, 0), len(stderr)):]
	}
	text := strings.TrimSpace(string(stderr))
	if text == "" {
		text = strings.TrimSpace(string(stdout))
	}
	if len(text) > outputEndBytes {
		text = text[len(text)-outputEndBytes:]
		if i := strings.IndexByte(text, '\n'); i >= 0 {
			text = text[i+1:]
		}
	}
	return text
}

// RunOutput is the output of the run of pid in an output message: its
// standard output and standard error, from where the run begins to where the
// next one does.
func RunOutput(out Message, pid int) []byte {
	part := func(b []byte, from, to int) []byte {
		from, to = min(max(from, 0), len(b)), min(max(to, 0), len(b))
		if to < from {
			to = from
		}
		return b[from:to]
	}
	for i, r := range out.Runs {
		if r.PID != pid {
			continue
		}
		oEnd, eEnd := len(out.Stdout), len(out.Stderr)
		if i+1 < len(out.Runs) {
			oEnd, eEnd = out.Runs[i+1].Stdout, out.Runs[i+1].Stderr
		}
		b := slices.Clone(part(out.Stdout, r.Stdout, oEnd))
		return append(append(b, '\n'), part(out.Stderr, r.Stderr, eEnd)...)
	}
	if len(out.Runs) > 0 {
		return nil // the run's output is no longer kept
	}
	return append(slices.Clone(out.Stdout), out.Stderr...)
}

// Encode returns a message's JSON with V set to this build's protocol
// version.
func Encode(m Message) ([]byte, error) {
	if m.Type == "" {
		return nil, errors.New("message without a type")
	}
	m.V = ProtocolVersion
	return json.Marshal(m)
}

// Decode reads a message's JSON. Unknown fields are ignored; an unknown type
// is returned for the receiver to ignore.
func Decode(body []byte) (Message, error) {
	var m Message
	if err := json.Unmarshal(body, &m); err != nil {
		return Message{}, fmt.Errorf("message: %w", err)
	}
	if m.Type == "" {
		return Message{}, errors.New("message without a type")
	}
	return m, nil
}

// WriteMessage writes one message as a frame.
func WriteMessage(w io.Writer, m Message) error {
	body, err := Encode(m)
	if err != nil {
		return err
	}
	return writeBody(w, body)
}

// ReadMessage reads one frame and decodes it.
func ReadMessage(r io.Reader) (Message, error) {
	body, err := ReadFrame(r)
	if err != nil {
		return Message{}, err
	}
	return Decode(body)
}

// Duration is a time.Duration written in JSON as a Go duration string.
type Duration time.Duration

func (d Duration) MarshalJSON() ([]byte, error) {
	return json.Marshal(time.Duration(d).String())
}

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("duration: %w", err)
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}
