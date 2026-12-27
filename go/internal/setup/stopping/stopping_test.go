package stopping

import (
	"context"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// serviceStart is when a service started and muchLater a time after it.
var serviceStart = time.Unix(1_800_000_000, 0)

const muchLater = time.Hour

// procTable is a process table that stands still.
type procTable []proc.Info

func (p procTable) Get(pid int) (proc.Info, error) {
	for _, i := range p {
		if i.PID == pid {
			return i, nil
		}
	}
	return proc.Info{}, proc.ErrNotFound
}
func (p procTable) List() ([]proc.Info, error)        { return p, nil }
func (procTable) Signal(int, syscall.Signal) error    { return nil }
func (procTable) KillGroup(int, syscall.Signal) error { return nil }

// What the keeper's state names is matched with what runs now: a number that
// another process has since is none of this install's.
func TestAnOldStateOfTheKeeperNamesNothingThatRunsNow(t *testing.T) {
	t.Parallel()
	start := serviceStart
	ours := ProcRef{PID: 40, PGID: 40, Start: start, Run: "boot-b:100"}
	for name, c := range map[string]struct {
		ref   ProcRef
		procs procTable
		runs  bool
	}{
		"the service":                       {ours, procTable{{PID: 40, PGID: 40, Start: start, Run: "boot-b:100"}}, true},
		"its leader has ended":              {ours, procTable{{PID: 41, PGID: 40, Start: start.Add(muchLater), Run: "boot-b:900"}}, true},
		"a leader of a later boot":          {ours, procTable{{PID: 40, PGID: 40, Start: start.Add(muchLater), Run: "boot-c:100"}, {PID: 41, PGID: 40, Start: start.Add(muchLater)}}, false},
		"a leader without a noted start":    {ProcRef{PID: 40, PGID: 40, Start: start}, procTable{{PID: 40, PGID: 40, Start: start.Add(muchLater), Run: "x"}}, false},
		"a member from before the service":  {ours, procTable{{PID: 41, PGID: 40, Start: start.Add(-muchLater)}}, false},
		"the leader ended, not yet reaped":  {ours, procTable{{PID: 40, PGID: 40, Start: start, Run: "boot-b:100", Ended: true}}, false},
		"the clock was set since the start": {ours, procTable{{PID: 40, PGID: 40, Start: start.Add(-muchLater), Run: "boot-b:100"}}, true},
	} {
		in := Install{Layout: layout.Layout{Data: t.TempDir()}, Service: func(context.Context) (bool, error) { return false, nil }, Procs: c.procs}
		left, err := in.StillRunning(context.Background(), KeeperProcs{Services: map[string]ProcRef{"web": c.ref}})
		if err != nil || (len(left) > 0) != c.runs {
			t.Errorf("%s: %v, %v", name, left, err)
		}
	}
}
