// Package stopping says what of an install still runs and waits for its end,
// before the files that its processes write are changed or deleted.
package stopping

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// Waits of the stop. The keeper's own stop waits up to 15 seconds
// for the services before it kills them, and the service manager kills the
// keeper 30 seconds after asking it to stop; stopWait is above both.
const (
	stopWait  = 45 * time.Second
	stopQuiet = time.Second // a wait longer than this is announced
)

// Poll is the time between two looks at what still runs.
const Poll = 100 * time.Millisecond

// Install is one install whose end is waited for.
type Install struct {
	Layout layout.Layout
	// Service says whether the service manager has the system service.
	Service func(context.Context) (bool, error)
	Procs   proc.Proc
	Limit   time.Duration // 0: stopWait
	Warn    io.Writer     // is told of a wait that takes longer than a moment
	// Removed: the install goes, so who works on its stored data is waited for
	// too, an install at work elsewhere among them. EndDriver: such a one is ended
	// where it does not end by itself, since the data goes with the rest.
	Removed, EndDriver bool
}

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
func (r ProcRef) isStart(i proc.Info) bool { return i.Is(r.Start, r.Run) }

// KeeperProcs are the processes of this install that the keeper's state
// names: the warden and each service by its key, whose sessions run in the
// service's process group.
type KeeperProcs struct {
	Warden   *ProcRef
	Services map[string]ProcRef
}

// KeeperRuns says whether a keeper of the install at lay runs, whoever started
// it.
func KeeperRuns(lay layout.Layout) (bool, error) { return held(lay.KeeperLock()) }

// held says whether a process holds the lock at path. It makes no file: in a
// data location that is deleted meanwhile there would be something again.
func held(path string) (bool, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	release, err := fsx.TryLock(path)
	if errors.Is(err, fsx.ErrLocked) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	release()
	return false, nil
}

// StillRunning names what of this install still runs: the system service
// while the service manager has it, the keeper while it holds its lock, the
// warden, and each folder whose service's process group has a process left.
// Who works on the stored data comes first: a process that drives a switch can
// start the system service again before it ends.
func (in Install) StillRunning(ctx context.Context, ps KeeperProcs) ([]string, error) {
	left := in.atWork()
	running, err := in.Service(ctx)
	if err != nil {
		return nil, err
	}
	if running {
		left = append(left, "nestbox's system service")
	}
	keeper, err := KeeperRuns(in.Layout)
	if err != nil {
		return nil, err
	}
	if keeper {
		left = append(left, "the keeper")
	}
	if w := ps.Warden; w != nil && w.alive(in.Procs) {
		left = append(left, fmt.Sprintf("the warden (pid %d)", w.PID))
	}
	if len(ps.Services) == 0 {
		return left, nil
	}
	all, err := in.Procs.List()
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

// driver is the other process that drives a switch of versions, nil for none.
func (in Install) driver() *switchlog.Journal {
	j, err := switchlog.Read(in.Layout.SwitchJournal())
	if err != nil || !j.UnderWay() || j.DrivenBy(in.Procs, switchlog.Self(in.Procs)) != switchlog.Running {
		return nil
	}
	return j
}

// atWork names, for an install that is removed, the process that drives a switch
// and a program that saves the stored data, converts it or puts it back.
func (in Install) atWork() (left []string) {
	if !in.Removed {
		return nil
	}
	if j := in.driver(); j != nil {
		left = append(left, fmt.Sprintf("the switch to nestbox %s (pid %d)", j.To, j.Driver.PID))
	}
	if converts, _ := held(in.Layout.SwitchLock()); converts {
		left = append(left, "a program that converts the stored data")
	}
	return left
}

// ending is a process that was asked to end.
type ending struct {
	ProcRef
	sent syscall.Signal // the signal sent last; 0: none
}

// endDriver ends the process that drives a switch once no keeper runs, which
// ends with the system service. The first signal, sent once, is the one on which
// an install puts everything back and ends; with kill it is killed. One whose
// start is not known for certain is left alone.
func (in Install) endDriver(kill bool, d *ending) {
	if keeper, err := KeeperRuns(in.Layout); !in.EndDriver || keeper || err != nil {
		return
	}
	if d.sent == 0 {
		j := in.driver()
		if j == nil || j.Driver.Run == "" {
			return
		}
		d.ProcRef = ProcRef{PID: j.Driver.PID, Run: j.Driver.Run}
	}
	sig := syscall.SIGTERM
	if kill {
		sig = syscall.SIGKILL
	}
	if i, err := in.Procs.Get(d.PID); d.sent == sig || err != nil || i.Run != d.Run || in.Procs.Signal(d.PID, sig) != nil {
		return
	}
	d.sent = sig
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

// Wait waits until nothing of this install runs, up to the stop
// limit, polling on the real clock: what it waits for is the operating
// system. A wait longer than a moment says so in one line. Past the limit it
// returns an error that names what still runs.
func (in Install) Wait(ctx context.Context, ps KeeperProcs) error {
	limit := in.Limit
	if limit <= 0 {
		limit = stopWait
	}
	rc := clock.Real()
	start := rc.Now()
	told := false
	var driver ending
	for {
		left, err := in.StillRunning(ctx, ps)
		if err != nil {
			return err
		}
		// One that was asked to end writes how the switch ended before it does.
		if driver.sent != 0 && driver.alive(in.Procs) && !slices.ContainsFunc(left, func(l string) bool { return strings.HasPrefix(l, "the switch to ") }) {
			left = append(left, fmt.Sprintf("the install that drove a switch (pid %d)", driver.PID))
		}
		if len(left) == 0 {
			return nil
		}
		waited := rc.Now().Sub(start)
		if waited >= limit {
			return fmt.Errorf("after %s these still run: %s", Seconds(limit), AndList(left))
		}
		in.endDriver(waited >= limit/2, &driver)
		if !told && waited >= stopQuiet {
			fmt.Fprintf(in.Warn, "Waiting for nestbox's services to stop (up to %s).\n", Seconds(limit))
			told = true
		}
		if err := clock.Sleep(ctx, rc, Poll); err != nil {
			return err
		}
	}
}

// AndList joins items as a sentence does: "a", "a and b", "a, b and c".
func AndList(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

// Seconds writes a wait as a person reads it: "45 seconds", "2 minutes".
func Seconds(d time.Duration) string {
	n := int(d.Round(time.Second) / time.Second)
	if n >= 120 && n%60 == 0 {
		return fmt.Sprintf("%d minutes", n/60)
	}
	if n == 1 {
		return "1 second"
	}
	if n == 0 {
		return d.String()
	}
	return fmt.Sprintf("%d seconds", n)
}
