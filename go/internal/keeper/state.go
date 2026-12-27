package keeper

import (
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// StateSchema is the form of run/keeper.json. Within it keys are only added,
// never removed or changed, and a keeper ignores keys it does not know; a
// changed form gets another file name, so that a version gone back to finds
// its own file as it left it. The first form is run/keeper-state.json
// (statefile.go).
const StateSchema = 2

// ProcRef identifies a process the keeper started: the pid alone is not
// enough, because the system reuses pids.
type ProcRef struct {
	PID   int       `json:"pid"`
	PGID  int       `json:"pgid"`
	Start time.Time `json:"start"`
	// Run names the process's start (proc.Info.Run) and decides where it is
	// known: on Linux Start moves when the host's clock is set.
	Run string `json:"run,omitempty"`
}

// is says whether live, which has the reference's pid, is the process meant.
func (r ProcRef) is(live proc.Info) bool {
	if r.Run != "" && live.Run != "" {
		return r.Run == live.Run
	}
	return proc.SameStart(live.Start, r.Start)
}

// Desired is the state the warden asks for in set_state: every launch spec,
// the disabled folders and the holds. The keeper keeps it in its state file,
// so after a restart of either process the two compare states instead of
// replaying requests, and the keeper starts from it when no warden speaks.
type Desired struct {
	Specs    []ipc.LaunchSpec `json:"specs"`
	Disabled []string         `json:"disabled"`
	Holds    []ipc.Hold       `json:"holds"`
}

// State is the keeper's own state: the desired state, the running processes,
// what happened while no warden listened, which warden executable to start and
// a new keeper on trial. Services are named by the keys of the messages
// (ipc.ExtensionKey), in the file by their kind and name; the tags are those of
// the first form.
type State struct {
	Schema         int                `json:"schema"`
	Desired        Desired            `json:"desired"`
	Warden         *ProcRef           `json:"warden,omitempty"` // the running warden process
	Services       map[string]ProcRef `json:"services"`
	PendingRecords []ipc.Record       `json:"pending_records,omitempty"`
	WardenVersions *WardenVersions    `json:"warden_versions,omitempty"`
	KeeperTrial    *KeeperTrial       `json:"keeper_trial,omitempty"`
}

// WardenVersions says which warden executable the keeper starts: the
// known-good one, a new one on trial, and the versions that failed their
// trial. Bad is the one bad list for both roles: a version that failed a
// trial as warden or as keeper is not tried again in either. Paths are
// recorded resolved: bin/nestbox is a link that moves, and the keeper's own
// executable may be named through it.
type WardenVersions struct {
	KnownGood *KnownGoodWarden `json:"known_good,omitempty"`
	Trial     *WardenTrial     `json:"trial,omitempty"`
	Bad       []string         `json:"bad,omitempty"`
}

// KnownGoodWarden is the warden executable that last proved itself (or the
// keeper's own executable), with the version of the keeper that recorded it:
// a keeper of another version starts its own executable instead.
type KnownGoodWarden struct {
	Exe     string `json:"exe"`
	Version string `json:"version"`
	Keeper  string `json:"keeper"`
}

// WardenTrial is a new warden executable on trial: Attempts is how many
// starts it has had, saved before each start, so a keeper restarted mid-trial
// continues with the next one and never gives it more than the limit;
// Failures says why each failed start failed, for the rollback's record.
type WardenTrial struct {
	Exe      string   `json:"exe"`
	Version  string   `json:"version"`
	Attempts int      `json:"attempts"`
	Failures []string `json:"failures,omitempty"`
	// TrialTime is how long a start must run; absent (written by an older
	// keeper, or asked for by an older warden) is knownGoodAfter.
	TrialTime *ipc.Duration `json:"trial_time,omitempty"`
}

// KeeperTrial is a new keeper on trial: the keeper From replaced itself with
// Exe (exactly versions/nestbox/<Version>/nestbox). Attempts counts the times
// it did so for this version; Failures says why each attempt that ended
// before it was healthy ended, counted by the keeper bin/nestbox starts next;
// Stable says the latest attempt answered health long enough; Ended is why the
// latest attempt ended, when the keeper that made it could tell.
type KeeperTrial struct {
	Exe      string    `json:"exe"`
	Version  string    `json:"version"`
	From     string    `json:"from"`
	Start    time.Time `json:"start"`
	Attempts int       `json:"attempts"`
	Failures []string  `json:"failures,omitempty"`
	Stable   bool      `json:"stable,omitempty"`
	Ended    string    `json:"ended,omitempty"`
	// TrialTime is how long it must answer health, as WardenTrial's.
	TrialTime *ipc.Duration `json:"trial_time,omitempty"`
}

func emptyState() State { return State{Schema: StateSchema, Services: map[string]ProcRef{}} }
