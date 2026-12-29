package hook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// spoolFormat is the version of a spool file; it only grows.
const spoolFormat = 1

// spoolMaxFiles bounds the spool: with this many signals waiting, a new one
// is dropped (the session counts as busy until it is checked anyway).
const spoolMaxFiles = 4096

// spoolAncestors is how many of the hook's ancestors a spooled signal
// records: the two programs that may stand between it and its session, such as the
// plugin's shell, the session and its service.
const spoolAncestors = 4

// Spooled is one spool file, run/spool/<id>.json, written in one step (a
// temporary file renamed into place, so a reader never sees half of one;
// temporary files start with a dot). The warden reads them when it starts,
// places each by its ancestors, hands it out as a signal and deletes it.
type Spooled struct {
	V            int             `json:"v"`
	ID           string          `json:"id"` // the signal's id, also sent with it when the warden was reached
	Event        string          `json:"event"`
	T            time.Time       `json:"t"`
	PID          int             `json:"pid"`
	PV           int             `json:"pv"`
	LocalSession string          `json:"session_id,omitempty"` // the session id the input claims
	Payload      json.RawMessage `json:"payload,omitempty"`    // the hook input as Claude Code gave it
	// Ancestors are the hook's parent, its parent's parent and so on, as
	// far as they could be read.
	Ancestors []SpoolProc `json:"ancestors,omitempty"`
}

// SpoolProc is one ancestor of a spooled hook: enough to tell, later,
// whether it was a session of a service the keeper held.
type SpoolProc struct {
	PID       int       `json:"pid"`
	PPID      int       `json:"ppid"`
	Start     time.Time `json:"start"`
	Run       string    `json:"run,omitempty"`        // the name of the start (proc.Info.Run)
	BackendID string    `json:"backend_id,omitempty"` // a session's backend id, from its command line
	// Claude marks a Claude Code: the nearest is the session that the hook ran in.
	Claude bool `json:"claude,omitempty"`
}

func ancestors(p proc.Proc, pid int) []SpoolProc {
	if p == nil || pid <= 0 {
		return nil
	}
	anc, _ := proc.Ancestors(p, pid)
	var out []SpoolProc
	for i, a := range anc {
		if i == spoolAncestors || i > 1 && out[i-2].Claude {
			break // the nearest Claude Code and its parent say whose the hook is
		}
		out = append(out, SpoolProc{PID: a.PID, PPID: a.PPID, Start: a.Start, Run: a.Run, BackendID: proc.BackendID(a.Args),
			Claude: proc.IsClaude(a)})
	}
	return out
}

// spool writes the signal to the spool, holding at most max files, and
// returns "" or the reason it could not.
func spool(lay layout.Layout, s Spooled, max int) string {
	dir := lay.Spool()
	if err := fsx.EnsureDir(dir); err != nil {
		return codeSpoolFailed
	}
	if f, err := os.Open(dir); err == nil {
		names, _ := f.Readdirnames(max)
		f.Close()
		if len(names) >= max {
			return codeSpoolFull
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		return codeSpoolFailed
	}
	if err := fsx.WriteFile(filepath.Join(dir, s.ID+".json"), b, layout.FileMode); err != nil {
		return codeSpoolFailed
	}
	return ""
}
