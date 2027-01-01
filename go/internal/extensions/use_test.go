package extensions

import (
	"testing"
	"time"

	"nestbox/internal/proc"
)

// numbers are the processes by their numbers, each with its start.
type numbers struct {
	proc.Proc
	starts map[int]time.Time
}

func (n numbers) Get(pid int) (proc.Info, error) {
	if at, ok := n.starts[pid]; ok {
		return proc.Info{PID: pid, Start: at}, nil
	}
	return proc.Info{}, proc.ErrNotFound
}

// A command says nothing of its end: its process is gone, and its number may be another's.
func TestARunEndsWithItsProcessAndNotWithTheNumber(t *testing.T) {
	t.Parallel()
	u, at := newUse(), time.Unix(1000, 0)
	n := numbers{starts: map[int]time.Time{7: at, 8: at}}
	u.procs = n
	u.begin("notes", &run{runID: runID{"a", 7}, what: "one"})
	u.begin("notes", &run{runID: runID{"b", 8}, what: "two"})
	if got := u.under("notes"); len(got) != 2 {
		t.Fatalf("%v", got)
	}
	n.starts[7] = at.Add(time.Hour)
	if got := u.under("notes"); len(got) != 1 || got[0] != "two" {
		t.Errorf("a number that another process has: %v", got)
	}
	for i := range 5000 {
		delete(n.starts, 8)
		n.starts[8] = at.Add(time.Duration(i+2) * time.Hour)
		u.begin("notes", &run{runID: runID{"c", 8}})
		u.told("notes", runID{"refused", i})
	}
	if len(u.runs["notes"]) != 1 || len(u.over) > overMax {
		t.Errorf("%d runs and %d ends are kept", len(u.runs["notes"]), len(u.over))
	}
}
