package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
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

// procRef is one process the keeper started, as its state file names it.
type procRef struct {
	PID   int       `json:"pid"`
	PGID  int       `json:"pgid"`
	Start time.Time `json:"start"`
	Run   string    `json:"run"` // names the start; absent in an earlier keeper's file
}

// runs says whether the process the keeper recorded still runs.
func (r procRef) runs(procs proc.Proc) bool {
	live, err := procs.Get(r.PID)
	return r.PID > 0 && err == nil && live.Is(r.Start, r.Run)
}

// installProcs are the processes of this install the keeper's state file
// names: the warden and each folder's service, whose sessions run in the
// service's process group.
type installProcs struct {
	warden   *procRef
	services map[string]procRef // by folder
}

// readInstallProcs reads the keeper's state file (run/keeper-state.json,
// whose format only grows). A missing or unreadable file names none: the
// keeper's lock and the service manager are still waited for.
func readInstallProcs(path string) installProcs {
	var doc struct {
		Warden   *procRef           `json:"warden"`
		Services map[string]procRef `json:"services"`
	}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &doc)
	}
	return installProcs{warden: doc.Warden, services: doc.Services}
}

// stillRunning names what of this install still runs: the system service
// while the service manager has it, the keeper while it holds its lock, the
// warden, and each folder whose service's process group has a process left.
func (st *state) stillRunning(ctx context.Context, ps installProcs) ([]string, error) {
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
	procs := st.cfg.procs()
	if j, driven := switchUnder(st.cfg); driven { // an install of another version may drive it
		left = append(left, fmt.Sprintf("the switch to %s (pid %d)", j.To, j.Driver.PID))
	}
	if w := ps.warden; w != nil && w.runs(procs) {
		left = append(left, fmt.Sprintf("the warden (pid %d)", w.PID))
	}
	if len(ps.services) == 0 {
		return left, nil
	}
	groups := map[int]string{}
	for folder, r := range ps.services {
		// A command run in a session of this install is in its service's
		// group; it does not wait for itself.
		if r.PGID > 1 && r.PGID != ownGroup() {
			groups[r.PGID] = folder
		}
	}
	all, err := procs.List()
	if err != nil {
		return nil, err
	}
	pids := map[string][]int{}
	for _, p := range all {
		if folder, ok := groups[p.PGID]; ok {
			pids[folder] = append(pids[folder], p.PID)
		}
	}
	folders := make([]string, 0, len(pids))
	for f := range pids {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	for _, f := range folders {
		sort.Ints(pids[f])
		left = append(left, fmt.Sprintf("the service of %s (pid %s)", f, joinInts(pids[f])))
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
func (st *state) waitStopped(ctx context.Context, ps installProcs) error {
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
