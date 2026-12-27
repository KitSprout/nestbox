package setup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
)

// lingering is a service manager that still has the system service for a
// number of questions after it was asked to remove it, as launchd does while
// the keeper stops its services.
type lingering struct {
	Platform
	mu      sync.Mutex
	removed bool
	polls   int // Running answers true this many times after Remove
	onPoll  func()
}

func (l *lingering) Remove(ctx context.Context) error {
	l.mu.Lock()
	l.removed = true
	l.mu.Unlock()
	return l.Platform.Remove(ctx)
}

func (l *lingering) Running(context.Context) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if !l.removed {
		return true, nil
	}
	if l.onPoll != nil {
		l.onPoll()
	}
	if l.polls > 0 {
		l.polls--
		return true, nil
	}
	return false, nil
}

// endingProcs is a process table holding the warden and one session process
// in the entry service's group until ended is set.
type endingProcs struct {
	mu    sync.Mutex
	ended bool
	start time.Time
	run   string
}

const (
	wardenPID  = 4100
	servicePID = 4200
	sessionPID = 4201
)

func (p *endingProcs) end() { p.mu.Lock(); p.ended = true; p.mu.Unlock() }

func (p *endingProcs) Get(pid int) (proc.Info, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended || pid != wardenPID {
		return proc.Info{}, proc.ErrNotFound
	}
	return proc.Info{PID: pid, Start: p.start, Run: p.run}, nil
}

func (p *endingProcs) List() ([]proc.Info, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ended {
		return nil, nil
	}
	return []proc.Info{{PID: wardenPID, PGID: 4000}, {PID: sessionPID, PGID: servicePID}}, nil
}

func (p *endingProcs) Signal(int, syscall.Signal) error    { return nil }
func (p *endingProcs) KillGroup(int, syscall.Signal) error { return nil }

// writeKeeperState writes the keeper's state file naming the warden and the
// entry's service.
func writeKeeperState(t *testing.T, lay layout.Layout, start time.Time) {
	t.Helper()
	ref := func(pid, pgid int) map[string]any { return map[string]any{"pid": pid, "pgid": pgid, "start": start} }
	b, _ := json.Marshal(map[string]any{"schema": 1, "warden": ref(wardenPID, 4000),
		"services": map[string]any{"entry": ref(servicePID, servicePID)}})
	if err := os.WriteFile(lay.KeeperState(), b, 0o600); err != nil {
		t.Fatal(err)
	}
}

// The warden is known as the keeper knows it: by the name of its start where
// the record and the system have one, since the start time moves with the
// host's clock on Linux, else by that time.
func TestUninstallKnowsTheWardenByTheNameOfItsStart(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	for _, c := range []struct {
		recorded, live string
		moved          time.Duration
		runs           bool
	}{
		{"b:5", "b:5", 3 * time.Second, true},
		{"b:5", "b:6", 0, false},
		{"", "b:5", 0, true},
		{"", "b:5", 3 * time.Second, false},
		{"b:5", "", 0, true},
		{"b:5", "", 3 * time.Second, false},
	} {
		path := filepath.Join(t.TempDir(), "keeper-state.json")
		b, _ := json.Marshal(map[string]any{"warden": map[string]any{"pid": wardenPID, "pgid": 4000, "start": start, "run": c.recorded}})
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		w := readInstallProcs(path).warden
		if got := w.runs(&endingProcs{start: start.Add(c.moved), run: c.live}); got != c.runs {
			t.Errorf("recorded %q, runs as %q %s apart: %v, want %v", c.recorded, c.live, c.moved, got, c.runs)
		}
	}
}

//gate:slow polls the system service and the processes on the real clock for a few tenths of a second
func TestUninstallDeletesOnlyOnceTheSystemServiceAndEveryProcessOfTheInstallHaveEnded(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	start := time.Unix(1_800_000_000, 0)
	writeKeeperState(t, m.lay, start)
	procs := &endingProcs{start: start}
	keeper, err := fsx.TryLock(m.lay.KeeperLock())
	if err != nil {
		t.Fatal(err)
	}
	polls, dataGoneEarly := 0, false
	// The service manager lets go of the system service first, then the
	// keeper its lock, then the last session process ends.
	svc := &lingering{Platform: m.svc, polls: 1}
	svc.onPoll = func() {
		polls++
		if !fileExists(m.lay.Data) {
			dataGoneEarly = true
		}
		switch polls {
		case 2:
			keeper()
		case 4:
			procs.end()
		}
	}
	m.cfg.Platform, m.cfg.Procs = svc, procs
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err != nil {
		t.Fatalf("uninstall --purge: %v\n%s", err, out)
	}
	if dataGoneEarly {
		t.Error("the data location was deleted while the install still ran")
	}
	if polls < 4 {
		t.Errorf("uninstall looked %d times; it did not wait for the processes to end", polls)
	}
	if fileExists(m.lay.Data) {
		t.Error("the data location is still there")
	}
	contains(t, out, "nestbox and its data are deleted.\n")
}

//gate:slow waits past its stop limit of one and a half seconds on the real clock
func TestUninstallThatOutwaitsItsLimitNamesWhatStillRunsAndDeletesNothing(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	start := time.Unix(1_800_000_000, 0)
	writeKeeperState(t, m.lay, start)
	keeper, err := fsx.TryLock(m.lay.KeeperLock())
	if err != nil {
		t.Fatal(err)
	}
	defer keeper()
	m.cfg.Platform = &lingering{Platform: m.svc, polls: 1 << 30}
	m.cfg.Procs = &endingProcs{start: start}
	m.cfg.StopWait = 1500 * time.Millisecond
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err == nil {
		t.Fatalf("uninstall finished while the install still ran:\n%s", out)
	}
	contains(t, out, "Waiting for nestbox's services to stop (up to 2 seconds).\n")
	contains(t, out, "nestbox's system service, the keeper, the warden (pid 4100) and the service of entry (pid 4201)")
	if strings.Contains(out, "are deleted") {
		t.Errorf("it says the data is deleted:\n%s", out)
	}
	if !fileExists(m.lay.Data) || !m.trusted(m.entryKey()) {
		t.Error("the data location was deleted, or the trust taken back, while the install still ran")
	}
	if !strings.Contains(err.Error(), "uninstall --purge") {
		t.Errorf("the error does not say to run uninstall --purge again: %v", err)
	}
}

func TestUninstallSaysSoWhenTheDataLocationIsBackAfterItsDelete(t *testing.T) {
	t.Parallel()
	m := newHost(t, layout.Linux)
	m.mustRun()
	// A process outside the install's records writes into the data
	// location just after it was deleted.
	m.cfg.afterPurge = func() { _ = os.MkdirAll(m.lay.NestLogs("entry"), 0o700) }
	out, err := m.uninstall(UninstallOptions{Purge: true}, "y")
	if err == nil || strings.Contains(out, "are deleted") {
		t.Fatalf("err %v, out:\n%s", err, out)
	}
	contains(t, out, m.lay.Data+" is there again after it was deleted")
}
