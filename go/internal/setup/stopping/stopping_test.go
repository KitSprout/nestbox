package stopping

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/coretest"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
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
		"an earlier member, clock set on":   {ours, procTable{{PID: 41, PGID: 40, Start: start.Add(muchLater), Run: "boot-b:90"}}, false},
		"a member, the clock set back":      {ours, procTable{{PID: 41, PGID: 40, Start: start.Add(-muchLater), Run: "boot-b:120"}}, true},
		"the leader ended, not yet reaped":  {ours, procTable{{PID: 40, PGID: 40, Start: start, Run: "boot-b:100", Ended: true}}, false},
		"the clock was set since the start": {ours, procTable{{PID: 40, PGID: 40, Start: start.Add(-muchLater), Run: "boot-b:100"}}, true},
	} {
		in := Install{Layout: layout.Layout{Data: t.TempDir()}, Service: func(context.Context) (bool, error) { return false, nil }, Procs: c.procs}
		left, err := in.StillRunning(context.Background(), KeeperProcs{Services: map[ipc.Service]ProcRef{ipc.Folder("web"): c.ref}})
		if err != nil || (len(left) > 0) != c.runs {
			t.Errorf("%s: %v, %v", name, left, err)
		}
	}
}

// What still runs is named by its service, in the order of the names: an
// extension with a folder's name is not taken for the folder.
func TestWhatStillRunsIsNamedByItsService(t *testing.T) {
	t.Parallel()
	services, procs := map[ipc.Service]ProcRef{}, procTable{}
	for i, svc := range []ipc.Service{ipc.Folder("web"), ipc.Extension("notes"), ipc.Folder("notes"), ipc.Folder("entry"), ipc.Folder("api")} {
		pid := 40 + i
		services[svc] = ProcRef{PID: pid, PGID: pid, Start: serviceStart, Run: "boot-b:100"}
		procs = append(procs, proc.Info{PID: pid, PGID: pid, Start: serviceStart, Run: "boot-b:100"})
	}
	in := Install{Layout: layout.Layout{Data: t.TempDir()}, Service: func(context.Context) (bool, error) { return false, nil }, Procs: procs}
	left, err := in.StillRunning(context.Background(), KeeperProcs{Services: services})
	want := []string{"the service of api (pid 44)", "the service of entry (pid 43)", "the background service of the extension notes (pid 41)",
		"the service of notes (pid 42)", "the service of web (pid 40)"}
	if err != nil || !slices.Equal(left, want) {
		t.Errorf("%q, %v; want %q", left, err, want)
	}
}

// A removal waits for who works on the stored data. For a purge an install at
// work elsewhere is asked to end and then killed, since it would go on writing;
// a keeper ends with the system service, and a process that may be another one
// by now is left alone.
//
//gate:slow waits past limits of a few tenths of a second on the real clock
func TestAPurgeEndsWhoStillDrivesASwitch(t *testing.T) {
	t.Parallel()
	const pid = 812
	for name, c := range map[string]struct {
		run       string // as the journal names the start
		purge     bool
		keeper    bool // a keeper runs
		endsAt    syscall.Signal
		wantSent  []syscall.Signal
		wantStops bool
	}{
		"asked":              {"a", true, false, syscall.SIGTERM, []syscall.Signal{syscall.SIGTERM}, true},
		"killed":             {"a", true, false, syscall.SIGKILL, []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL}, true},
		"no purge":           {"a", false, false, syscall.SIGTERM, nil, false},
		"beside a keeper":    {"a", true, true, syscall.SIGTERM, nil, false},
		"an unnamed start":   {"", true, false, syscall.SIGTERM, nil, false},
		"ended, another pid": {"b", true, false, syscall.SIGTERM, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			lay := layout.Layout{Data: t.TempDir()}
			j := &switchlog.Journal{ID: "sw-1", Kind: switchlog.KindConversion, From: "1.0.0", To: "1.1.0", Driver: &switchlog.Driver{PID: pid, Run: c.run}}
			j.Begin(switchlog.StageConvert, serviceStart)
			if err := errors.Join(os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700), switchlog.Write(lay.SwitchJournal(), j)); err != nil {
				t.Fatal(err)
			}
			if c.keeper {
				release, err := fsx.TryLock(lay.KeeperLock())
				if err != nil {
					t.Fatal(err)
				}
				defer release()
			}
			procs := &endedBy{FakeProc: coretest.NewFakeProc(), sig: c.endsAt}
			procs.Add(proc.Info{PID: pid, UID: 1, Run: "a"})
			in := Install{Layout: lay, Service: func(context.Context) (bool, error) { return false, nil }, Procs: procs, Limit: 300 * time.Millisecond,
				Warn: io.Discard, Removed: true, EndDriver: c.purge}
			err := in.Wait(context.Background(), KeeperProcs{})
			if (err == nil) != c.wantStops || err != nil && !strings.Contains(err.Error(), "the switch to nestbox 1.1.0 (pid 812)") {
				t.Errorf("%v", err)
			}
			if !slices.Equal(procs.sent, c.wantSent) {
				t.Errorf("sent %v, want %v", procs.sent, c.wantSent)
			}
		})
	}
}

// An install that was asked to end writes how its switch ended first and is at
// work a little longer: it is waited for by its own process.
//
//gate:slow polls on the real clock for a few tenths of a second
func TestAnInstallThatWasAskedToEndIsWaitedForUntilItHas(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: t.TempDir()}
	j := &switchlog.Journal{ID: "sw-1", Kind: switchlog.KindConversion, To: "1.1.0", Driver: &switchlog.Driver{PID: 812, Run: "a"}}
	j.Begin(switchlog.StageConvert, serviceStart)
	if err := errors.Join(os.MkdirAll(filepath.Dir(lay.SwitchJournal()), 0o700), switchlog.Write(lay.SwitchJournal(), j)); err != nil {
		t.Fatal(err)
	}
	procs := &goesBack{FakeProc: coretest.NewFakeProc(), looks: 4, begun: func() {
		j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", serviceStart)
		if err := switchlog.Write(lay.SwitchJournal(), j); err != nil {
			t.Error(err)
		}
	}}
	procs.Add(proc.Info{PID: 812, UID: 1, Run: "a"})
	in := Install{Layout: lay, Service: func(context.Context) (bool, error) { return false, nil }, Procs: procs, Limit: 5 * time.Second,
		Warn: io.Discard, Removed: true, EndDriver: true}
	if err := in.Wait(context.Background(), KeeperProcs{}); err != nil {
		t.Fatal(err)
	}
	if _, err := procs.FakeProc.Get(812); err == nil {
		t.Error("the wait ended while the install was still at work")
	}
}

// goesBack is a process table whose process ends some looks after its signal.
type goesBack struct {
	*coretest.FakeProc
	begun func()
	asked bool
	looks int
}

func (p *goesBack) Signal(int, syscall.Signal) error {
	if !p.asked {
		p.asked = true
		p.begun()
	}
	return nil
}

func (p *goesBack) Get(pid int) (proc.Info, error) {
	if p.asked && pid == 812 {
		if p.looks--; p.looks <= 0 {
			p.Remove(812)
		}
	}
	return p.FakeProc.Get(pid)
}

// endedBy is a process table whose processes end by one signal.
type endedBy struct {
	*coretest.FakeProc
	sig  syscall.Signal
	sent []syscall.Signal
}

func (p *endedBy) Signal(pid int, sig syscall.Signal) error {
	p.sent = append(p.sent, sig)
	if sig == p.sig {
		p.Remove(pid)
	}
	return nil
}

// Whoever converts the stored data, or puts it back, is waited for by the lock
// it holds.
func TestARemovalWaitsForTheLockOnTheStoredData(t *testing.T) {
	t.Parallel()
	lay := layout.Layout{Data: t.TempDir()}
	release, err := fsx.TryLock(lay.SwitchLock())
	if err != nil {
		t.Fatal(err)
	}
	in := Install{Layout: lay, Service: func(context.Context) (bool, error) { return false, nil }, Procs: coretest.NewFakeProc()}
	if left, err := in.StillRunning(context.Background(), KeeperProcs{}); err != nil || len(left) != 0 {
		t.Errorf("an install that goes on: %v, %v", left, err)
	}
	in.Removed = true
	if left, err := in.StillRunning(context.Background(), KeeperProcs{}); err != nil || !slices.Equal(left, []string{"a program that converts the stored data"}) {
		t.Errorf("a removal: %v, %v", left, err)
	}
	release()
	if left, err := in.StillRunning(context.Background(), KeeperProcs{}); err != nil || len(left) != 0 {
		t.Errorf("once it is let go: %v, %v", left, err)
	}
}

// A wait that is cancelled while the service manager is asked has not seen the end
// of anything. The shell stands in for the service manager.
func TestAWaitThatIsCancelledAtItsQuestionIsNoEnd(t *testing.T) {
	t.Parallel()
	home := t.TempDir()
	pipe := filepath.Join(home, "begun")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(pipe, os.O_RDWR, 0) // both ways, so that neither end waits for the other to open it
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lay, err := layout.New(layout.MacOS, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m, err := sysservice.New(sysservice.Config{Layout: lay, Env: layout.MacOS, UID: 501, SystemDir: home, AccountHome: home,
		Run: func(ctx context.Context, _ string, _ ...string) ([]byte, error) {
			return sysservice.RealRunner(ctx, "/bin/sh", "-c", "echo >'"+pipe+"'; exec sleep 60")
		}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() { _, _ = f.Read(make([]byte, 1)); cancel() }()
	in := Install{Layout: lay, Service: m.Running, Procs: procTable{}, Warn: io.Discard}
	if err := in.Wait(ctx, KeeperProcs{}); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
}

func TestAWaitIsWrittenAsAPersonReadsIt(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{time.Second: "1 second", 45 * time.Second: "45 seconds", 2 * time.Minute: "2 minutes",
		90 * time.Second: "90 seconds", 20 * time.Minute: "20 minutes", 100 * time.Millisecond: "100ms"} {
		if got := Seconds(d); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
}
