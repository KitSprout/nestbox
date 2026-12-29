package extensions

import (
	"slices"
	"sync"
	"time"

	"nestbox/internal/proc"
)

// use is what runs of each extension by nestbox's order, and which extensions may not be
// run now, since their data is being moved. It is asked in the loop and in workers.
type use struct {
	mu     sync.Mutex
	closed map[string]bool
	// sweeps are the extensions of which versions that nothing needs are being deleted.
	sweeps map[string]bool
	runs   map[string][]*run
	// over are the runs of which the end was told before they were noted.
	over  map[runID]bool
	procs proc.Proc
}

// run is one program of an extension that runs, or may.
type run struct {
	runID
	what  string    // the command, as the user knows it
	start time.Time // of the process: its number is given to another once it has ended
}

// runID names a run: by the request for it, and by the nestbox process that started it
// and waits for it, 0 for the warden itself.
type runID struct {
	id  string
	pid int
}

// overMax is how many ends are kept that belong to no run, such as one that was refused.
const overMax = 1000

func newUse() *use {
	return &use{closed: map[string]bool{}, sweeps: map[string]bool{}, runs: map[string][]*run{}, over: map[runID]bool{}, procs: proc.System()}
}

// begin notes a run of the extension name; false while it may not be run. What was noted
// before and has ended is forgotten: a command line says nothing of its end.
func (u *use) begin(name string, r *run) bool {
	if r.pid != 0 {
		if p, err := u.procs.Get(r.pid); err == nil {
			r.start = p.Start
		}
	}
	u.prune(name)
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed[name] {
		return false
	}
	if u.over[r.runID] {
		delete(u.over, r.runID)
		return true
	}
	u.runs[name] = append(u.runs[name], r)
	return true
}

// told notes that the run of the extension name is over, by what its process says, which
// can come before the run is noted where the process gave it up.
func (u *use) told(name string, of runID) {
	found := false
	u.end(name, func(r *run) bool { found = found || r.runID == of; return r.runID == of })
	u.mu.Lock()
	defer u.mu.Unlock()
	if !found {
		if len(u.over) >= overMax {
			clear(u.over)
		}
		u.over[of] = true
	}
}

// prune forgets the runs of the extension name whose process has ended.
func (u *use) prune(name string) {
	u.end(name, func(r *run) bool { return r.pid != 0 && !proc.Alive(u.procs, r.pid, r.start) })
}

// end forgets the runs that are over.
func (u *use) end(name string, over func(*run) bool) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.runs[name] = slices.DeleteFunc(u.runs[name], over)
	if len(u.runs[name]) == 0 {
		delete(u.runs, name)
	}
}

// close keeps the extension from being run until open.
func (u *use) close(name string) { u.mu.Lock(); u.closed[name] = true; u.mu.Unlock() }
func (u *use) open(name string)  { u.mu.Lock(); delete(u.closed, name); u.mu.Unlock() }

func (u *use) isClosed(name string) bool { u.mu.Lock(); defer u.mu.Unlock(); return u.closed[name] }

// sweep notes that versions of the extension are being deleted; false while they are
// already. swept notes the end, which a worker tells.
func (u *use) sweep(name string) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sweeps[name] {
		return false
	}
	u.sweeps[name] = true
	return true
}
func (u *use) swept(name string) { u.mu.Lock(); delete(u.sweeps, name); u.mu.Unlock() }

func (u *use) sweeping(name string) bool { u.mu.Lock(); defer u.mu.Unlock(); return u.sweeps[name] }

// under is what still runs of the extension name.
func (u *use) under(name string) []string {
	u.prune(name)
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, r := range u.runs[name] {
		out = append(out, r.what)
	}
	return out
}
