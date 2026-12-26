package setup

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/proc"
)

// Waits of uninstall's stop. The keeper's own stop waits up to 15 seconds
// for the services before it kills them, and the service manager kills the
// keeper 30 seconds after asking it to stop; stopWait is above both.
const (
	stopWait  = 45 * time.Second
	stopPoll  = 100 * time.Millisecond
	stopQuiet = time.Second // a wait longer than this is announced
)

// ProcRef is one process the keeper started, as its state names it. Run names
// its start and decides where it is known; the time of the start can move with
// the host's clock.
type ProcRef struct {
	PID, PGID int
	Start     time.Time
	Run       string
}

// alive says whether the process still runs.
func (r ProcRef) alive(p proc.Proc) bool {
	i, err := p.Get(r.PID)
	return err == nil && !i.Ended && r.PID > 0 && r.isStart(i)
}

// isStart says whether i, which has the process's number, is this start of it.
func (r ProcRef) isStart(i proc.Info) bool {
	if r.Run != "" && i.Run != "" {
		return r.Run == i.Run
	}
	return proc.SameStart(i.Start, r.Start)
}

// KeeperProcs are the processes of this install that the keeper's state
// names: the warden and each service by its key, whose sessions run in the
// service's process group.
type KeeperProcs struct {
	Warden   *ProcRef
	Services map[string]ProcRef
}

// keeperProcs reads them; without a state that can be read there are none:
// the keeper's lock and the service manager are still waited for.
func (st *state) keeperProcs() KeeperProcs {
	if st.cfg.KeeperProcs == nil {
		return KeeperProcs{}
	}
	return st.cfg.KeeperProcs()
}

// stillRunning names what of this install still runs: the system service
// while the service manager has it, the keeper while it holds its lock, the
// warden, and each folder whose service's process group has a process left.
func (st *state) stillRunning(ctx context.Context, ps KeeperProcs) ([]string, error) {
	var left []string
	running, err := st.cfg.Platform.Running(ctx)
	if err != nil {
		return nil, err
	}
	if running {
		left = append(left, "nestbox's system service")
	}
	release, err := fsx.TryLock(st.cfg.Layout.KeeperLock())
	switch {
	case errors.Is(err, fsx.ErrLocked):
		left = append(left, "the keeper")
	case err != nil:
		return nil, err
	default:
		release()
	}
	procs := st.procs()
	if w := ps.Warden; w != nil && w.alive(procs) {
		left = append(left, fmt.Sprintf("the warden (pid %d)", w.PID))
	}
	if len(ps.Services) == 0 {
		return left, nil
	}
	all, err := procs.List()
	if err != nil {
		return nil, err
	}
	// The numbers of an earlier boot can be other processes' by now.
	leaders := map[int]proc.Info{}
	for _, p := range all {
		if p.PID == p.PGID {
			leaders[p.PID] = p
		}
	}
	groups := map[int]string{}
	for folder, r := range ps.Services {
		// A command run in a session of this install is in its service's
		// group; it does not wait for itself.
		if r.PGID <= 1 || r.PGID == ownGroup() {
			continue
		}
		if l, there := leaders[r.PGID]; !there || r.isStart(l) {
			groups[r.PGID] = folder
		}
	}
	pids := map[string][]int{}
	for _, p := range all {
		folder, ok := groups[p.PGID]
		if !ok || p.Ended {
			continue
		}
		if r := ps.Services[folder]; p.PID != p.PGID && !p.Start.IsZero() && p.Start.Before(r.Start) && !proc.SameStart(p.Start, r.Start) {
			continue // from before the service, so of another group of this number
		}
		pids[folder] = append(pids[folder], p.PID)
	}
	folders := make([]string, 0, len(pids))
	for f := range pids {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, f := range folders {
		sort.Ints(pids[f])
		what := "the service of " + f
		if name, ext := ipc.ExtensionOf(f); ext {
			what = "the background service of the extension " + name
		}
		left = append(left, fmt.Sprintf("%s (pid %s)", what, joinInts(pids[f])))
	}
	return left, nil
}

func ownGroup() int {
	g, err := syscall.Getpgid(os.Getpid())
	if err != nil {
		return 0
	}
	return g
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = fmt.Sprint(n)
	}
	return strings.Join(s, ", ")
}

// waitStopped waits until nothing of this install runs, up to the stop
// limit, polling on the real clock: what it waits for is the operating
// system. A wait longer than a moment says so in one line. Past the limit it
// returns an error that names what still runs.
func (st *state) waitStopped(ctx context.Context, ps KeeperProcs) error {
	limit := st.cfg.StopWait
	if limit <= 0 {
		limit = stopWait
	}
	rc := clock.Real()
	start := rc.Now()
	told := false
	for {
		left, err := st.stillRunning(ctx, ps)
		if err != nil {
			return err
		}
		if len(left) == 0 {
			return nil
		}
		waited := rc.Now().Sub(start)
		if waited >= limit {
			return fmt.Errorf("after %s these still run: %s", seconds(limit), andList(left))
		}
		if !told && waited >= stopQuiet {
			fmt.Fprintf(st.warn, "Waiting for nestbox's services to stop (up to %s).\n", seconds(limit))
			told = true
		}
		if err := clock.Sleep(ctx, rc, stopPoll); err != nil {
			return err
		}
	}
}

// seconds writes a wait as a person reads it: "45 seconds".
func seconds(d time.Duration) string {
	n := int(d.Round(time.Second) / time.Second)
	if n == 1 {
		return "1 second"
	}
	if n == 0 {
		return d.String()
	}
	return fmt.Sprintf("%d seconds", n)
}
