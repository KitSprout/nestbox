package extensions

import (
	"slices"
	"sync"
	"syscall"
)

// use is what runs of each extension by nestbox's order, and which extensions may not be
// run now, since their data is being moved. It is asked in the loop and in workers.
type use struct {
	mu     sync.Mutex
	closed map[string]bool
	runs   map[string][]*run
	// alive says whether a process is there; one that ended runs nothing any more.
	alive func(pid int) bool
}

// run is one program of an extension that runs, or may.
type run struct {
	id   string
	what string // the command, as the user knows it
	pid  int    // of the nestbox process that started it and waits for it; 0 for the warden itself
}

func newUse() *use {
	return &use{closed: map[string]bool{}, runs: map[string][]*run{}, alive: func(pid int) bool { return syscall.Kill(pid, 0) != syscall.ESRCH }}
}

// begin notes a run of the extension name; false while it may not be run.
func (u *use) begin(name string, r *run) bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed[name] {
		return false
	}
	u.runs[name] = append(u.runs[name], r)
	return true
}

// end notes that a run is over; which is found by its process and id too, for one that
// is told of from outside.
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

// under is what still runs of the extension name.
func (u *use) under(name string) []string {
	u.end(name, func(r *run) bool { return r.pid != 0 && !u.alive(r.pid) })
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []string
	for _, r := range u.runs[name] {
		out = append(out, r.what)
	}
	return out
}
