package statefile

import (
	"encoding/json"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// Schema is the form of run/keeper.json. Within it keys are only added,
// never removed or changed, and a keeper leaves those of the whole that it does not know as they are; a
// changed form gets another file name, so that a version gone back to finds
// its own file as it left it. The first form is run/keeper-state.json
// (statefile.go).
const Schema = 2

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

// Is says whether live, which has the reference's pid, is the process meant.
func (r ProcRef) Is(live proc.Info) bool { return live.Is(r.Start, r.Run) }

// Desired is the state the warden asks for in set_state: every launch spec,
// the services turned off and the holds. The keeper keeps it in its state file,
// so after a restart of either process the two compare states instead of
// replaying requests, and the keeper starts from it when no warden speaks.
type Desired struct {
	Specs    []ipc.LaunchSpec `json:"specs"`
	Disabled []ipc.Service    `json:"disabled"`
	Holds    []ipc.Hold       `json:"holds"`
}

// State is the keeper's own state: the desired state, the running processes,
// and what happened while no warden listened. The file holds it as fileState
// (statefile.go).
type State struct {
	Schema         int
	Desired        Desired
	Warden         *ProcRef // the running warden process
	Services       map[ipc.Service]ProcRef
	PendingRecords []ipc.Record
	// unknown are the file's fields that this version does not know: a later one's,
	// which finds them again.
	unknown map[string]json.RawMessage
}

func Empty() State { return State{Schema: Schema, Services: map[ipc.Service]ProcRef{}} }
