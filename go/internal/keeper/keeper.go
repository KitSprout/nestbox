// Package keeper is nestbox's keeper: the small process that holds every
// service and the warden, so that services outlive warden restarts and updates.
// It starts them from launch specs it does not interpret, restarts them with
// one rule, keeps the desired state (launch specs, services turned off, holds) in
// its state file, and keeps their output in memory. It never interprets
// Claude Code, judges exit codes, uses the network or touches the database;
// beyond which warden executable it starts (wardenstart.go) and the switch of a
// host from one version to another (switch.go), it manages no versions.
package keeper

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/channel"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// The keeper's fixed values.
const (
	// keeperShutdownGrace is how long the keeper's own stop waits for the
	// services and the warden to end before it kills what is left.
	//
	//nestbox:fixed keeper_shutdown_grace
	keeperShutdownGrace = 15 * time.Second
	// keeperLockWait is how long a second keeper waits for the lock before it
	// exits without touching anything.
	//
	//nestbox:fixed keeper_lock_wait
	keeperLockWait = 10 * time.Second
	// keeperStartSpacing spaces the first starts of services that start
	// together.
	//
	//nestbox:fixed keeper_start_spacing
	keeperStartSpacing = 2 * time.Second
	// keeperWardenWait is how long the keeper waits for the warden's desired
	// state before it starts from the one it stored.
	//
	//nestbox:fixed keeper_warden_wait
	keeperWardenWait = 90 * time.Second
)

// Config is what the keeper needs to run.
type Config struct {
	Layout layout.Layout
	// Clock times every wait the keeper decides on: start and restart delays,
	// the stop grace, the warden's waits and trials, the lock wait; nil means
	// clock.Real().
	Clock clock.Clock
	// System times the waits on the operating system and on a program's pipes (a
	// killed group to be gone, the last lines of a channel), also where Clock is a
	// test's; nil means clock.Real().
	System clock.Clock
	// Procs is the process table; nil means proc.System().
	Procs proc.Proc
	// WardenExe is the keeper's own executable: the warden it starts when no
	// known-good one applies (wardenstart.go).
	WardenExe  string
	WardenArgs []string
	WardenEnv  []string
	Version    string
	// Log receives the keeper's records; nil writes nothing. Levels are the
	// debug levels it was made with, which log_debug sets.
	Log    *logx.Logger
	Levels *logx.Levels
	// SetLogFileBytes sets the size at which the keeper's own log file is
	// rotated, when log_debug carries one; nil leaves the size alone.
	SetLogFileBytes func(int64)
	// TimerScale multiplies the waits the keeper times itself before it
	// starts or kills a process: start delays and spacing, the restart delays
	// of the services and of the warden, the stop grace, the wait for the
	// warden's desired state, a new warden's hello timeout and its time to
	// become known-good, a new keeper's time to become healthy, and the waits
	// and new tries of a switch of versions. Only test
	// builds set it, so an end-to-end test whose subject is none of these
	// durations does not wait them out. 0 means 1.
	TimerScale float64
	// Exec replaces the keeper with another version's (switch.go);
	// nil means syscall.Exec. Tests that run the keeper in-process set it,
	// since a real exec would replace the test; Run returns when it returns.
	Exec func(argv0 string, argv, envv []string) error
	// Exit ends the process for the watch on a new version's keeper (healthwatch.go);
	// nil means os.Exit.
	Exit func(code int)
}

// scaled returns d at the timer scale (Config.TimerScale; 0 or less means 1).
func scaled(d time.Duration, scale float64) time.Duration {
	if scale <= 0 {
		return d
	}
	return time.Duration(float64(d) * scale)
}

type keeper struct {
	cfg    Config
	clk    clock.Clock
	os     clock.Clock // the real clock, for waits on the operating system
	procs  proc.Proc
	log    *logx.Logger
	st     statefile.State
	sups   map[ipc.Service]*supervisor
	held   map[ipc.Service]bool // services with at least one hold
	procsS map[ipc.Service]ipc.ServiceProc
	listed map[ipc.Service]bool // services in the current specs
	events chan ipc.ServiceProc

	lines        *channel.Hub // the services' channels (package channel)
	conn         *channel.Link
	wcmd         *exec.Cmd
	wardenMsgs   chan []byte
	wardenGone   chan struct{}
	wardenExit   chan error
	wardenTries  int
	wardenStart  time.Time
	wardenTimer  clock.Timer
	specsSeen    bool
	wardenWait   clock.Timer
	fallback     statefile.Desired // the desired state from the state file at start
	shuttingDown bool
	warden       wardenRun // the running warden's end (wardenstart.go)
	own          string    // the keeper's own executable, resolved once (ownExe)
	ownOnly      bool      // this is the keeper of a switch's new version: its own executable is the warden
	unusable     string    // the known-good warden's executable that the last start could not use, "" where it could
	healthFrom   time.Time // a new version's keeper: its first health answered (switchrolling.go)
	// healthAnswered is set once a health request has been answered; the
	// watch reads it from its own goroutine (healthwatch.go).
	healthAnswered atomic.Bool
	healthWatch    chan struct{} // closed to end the watch (stopHealthWatch)
	groups         serviceGroups // the services' groups, which the watch ends
	noted          *statefile.Started
	owes           bool  // run/keeper.json could not be written, and is still to be
	settle         later // the next try of that, and of what noted owes

	sw        switches                    // switches of versions (switch.go)
	leave     func(context.Context) error // set when the loop is to end in this
	usual     bool                        // the first warden was chosen and started
	helloSeen bool                        // the running warden has said hello
}

func newKeeper(cfg Config) *keeper {
	if cfg.Clock == nil {
		cfg.Clock = clock.Real()
	}
	if cfg.System == nil {
		cfg.System = clock.Real()
	}
	if cfg.Procs == nil {
		cfg.Procs = proc.System()
	}
	return &keeper{
		lines: channel.New(cfg.Log.WithComp("keeper"), cfg.System),
		cfg:   cfg, clk: cfg.Clock, os: cfg.System, procs: cfg.Procs, log: cfg.Log.WithComp("keeper"),
		st: statefile.Empty(), sups: map[ipc.Service]*supervisor{}, held: map[ipc.Service]bool{},
		procsS: map[ipc.Service]ipc.ServiceProc{}, events: make(chan ipc.ServiceProc, 64),
		sw: switches{jobs: make(chan func(), 1)}, noted: statefile.NewStarted(cfg.Layout.KeeperStarted()),
	}
}

// Run runs the keeper until ctx ends, then stops every service gracefully.
func Run(ctx context.Context, cfg Config) error {
	k := newKeeper(cfg)
	// One keeper at a time: a second one would read the live state file and
	// end the first one's services and warden as leftovers. The lock is held
	// until Run returns; children do not inherit it (the file is opened
	// close-on-exec).
	release, err := k.lock(ctx)
	if err != nil {
		k.log.WarnErr("keeper.lock", err, "Not starting: the keeper lock is not free.")
		return err
	}
	defer release()
	// Start order: end what the last run left, settle a switch of versions,
	// start the warden, wait for its desired state, then start services. The
	// journal is only looked at here for the state's file; settleSwitch says
	// what cannot be read.
	j, err := switchlog.Read(k.cfg.Layout.SwitchJournal())
	k.sw.blind = switchlog.ForNow(err)
	k.open(j)
	defer k.stopHealthWatch()
	k.settleSwitch()
	return k.loop(ctx)
}

// open takes up the state the last run left, and ends what still runs of it.
func (k *keeper) open(j *switchlog.Journal) {
	k.endListed()
	st, err := k.openState(j)
	if err != nil {
		k.log.WarnErr("keeper.state", logx.Code(err, "state_unreadable"), "The state file is unreadable; starting with an empty state.")
	}
	for i := range st.PendingRecords {
		st.PendingRecords[i].Earlier = true
	}
	k.st = st
	k.fallback = st.Desired
	k.log.Info("keeper.start", "The keeper started.", "version", k.cfg.Version, "pid", os.Getpid())
	k.killLeftovers()
	k.noProcesses()
}

// startAsUsual starts the warden with no switch of versions before it.
func (k *keeper) startAsUsual() {
	k.usual = true
	k.startWarden()
	k.armWardenWait()
}

// stopStarted stops the services that a keeper with no warden has started while
// the journal could not be read, before its process ends or becomes another
// program.
func (k *keeper) stopStarted() {
	if len(k.sups) > 0 {
		k.stopAll()
	}
}

// armWardenWait begins the wait for the warden's desired state, after which the
// services start from the one stored.
func (k *keeper) armWardenWait() {
	if k.wardenWait == nil && !k.specsSeen {
		k.wardenWait = k.clk.NewTimer(scaled(keeperWardenWait, k.cfg.TimerScale))
	}
}

// ErrKeeperRunning is returned by Run when another keeper holds the lock.
var ErrKeeperRunning = errors.New("another keeper is already running")

// lock takes run/keeper.lock, waiting up to keeperLockWait while it is held:
// a lock belongs to the open file, and a process that a keeper forked shares
// that file until its exec (which macOS can delay by seconds under load), so
// the lock of a keeper that was killed can stay held for a moment. A second keeper started while one runs gives up.
func (k *keeper) lock(ctx context.Context) (func(), error) {
	path := k.cfg.Layout.KeeperLock()
	release, err := fsx.LockWithin(ctx, k.clk, path, keeperLockWait)
	if errors.Is(err, fsx.ErrLocked) {
		return nil, logx.Code(fmt.Errorf("%w (%s is held; waited %s); this one exits without ending any process",
			ErrKeeperRunning, path, keeperLockWait), "keeper_running")
	}
	if err != nil {
		return nil, logx.Code(fmt.Errorf("cannot lock the keeper lock file %s: %w", path, err), "lock_failed")
	}
	return release, nil
}

func (k *keeper) save() {
	err := statefile.Save(k.cfg.Layout.KeeperFile(), k.st)
	if err != nil {
		k.log.WarnErr("keeper.state", logx.Code(err, "state_write_failed"), "Writing the state file failed.")
	}
	k.owes = err != nil
	k.settleLater()
}

// settleRetry is the wait before what could not be written is tried again. It is short: a
// keeper that is killed meanwhile leaves services that the next one does not know of, and
// starts beside them.
const settleRetry = 2 * time.Second

// settleLater has run/keeper.json and run/keeper-started.json written again after a wait,
// where one of them is owed.
func (k *keeper) settleLater() {
	if k.settle.timer == nil && (k.owes || k.noted.Owes()) {
		k.settle.set(k.clk, scaled(settleRetry, k.cfg.TimerScale), k.settleOwed)
	}
}

// settleOwed writes what is owed; what cannot be written now either is tried again.
func (k *keeper) settleOwed() {
	started := k.noted.Settle()
	if k.owes {
		k.owes = statefile.Save(k.cfg.Layout.KeeperFile(), k.st) != nil
	}
	if k.owes || started != nil {
		k.settleLater()
		return
	}
	k.log.Info("keeper.state", "What could not be written of the state is written now.")
}

// endListed ends what run/keeper.json lists as running, whichever version wrote
// it, and what run/keeper-started.json has of services that the last keeper had
// started and not yet written there: this keeper holds the lock, so whoever started
// them is gone. Only the lists are read, which every version keeps as they are, and a
// process is ended only when it still has the start noted; an entry without one names none.
func (k *keeper) endListed() {
	for _, in := range []struct{ what, path string }{{"listed", k.cfg.Layout.KeeperFile()}, {"started", k.cfg.Layout.KeeperStarted()}} {
		for _, p := range statefile.ReadProcesses(in.path) {
			k.endLeftover(in.what, k.log, statefile.ProcRef{PID: p.PID, PGID: p.PGID, Run: p.Run})
		}
	}
	k.endStarting(statefile.ReadStarting(k.cfg.Layout.KeeperStarted()))
}

// startSpan is the most between the word of a start and the process's own start time, of
// which the systems say no more than a hundredth or so of a second.
const startSpan = 10 * time.Second

// endStarting ends the services whose start was under way when the last keeper was
// killed, so that nobody wrote down their processes. Each is looked for by what it is:
// the leader of a group of its own, of this user, begun within startSpan of the word of
// its start, with its command and in its folder. One of these names this data location, as
// with every service: another nestbox of the user's runs the same programs. All of that
// has to hold, or the process is left alone: so is an extension's whose program has
// handed over to another, or gone to another folder, by now. None is missed for being half
// started: what a keeper forked holds the keeper's lock until it has become the program,
// and this keeper has the lock.
func (k *keeper) endStarting(starts []statefile.Start) {
	if len(starts) == 0 {
		return
	}
	all, err := k.procs.List()
	if err != nil {
		k.log.WarnErr("keeper.leftover", logx.Code(err, "processes_unreadable"), "The processes could not be looked through for a service whose start was cut off.")
		return
	}
	for _, p := range all {
		if p.PID != p.PGID || p.UID != os.Getuid() || p.Ended {
			continue
		}
		for _, st := range starts {
			if d := p.Start.Sub(st.At); d < -time.Second || d > startSpan {
				continue
			}
			if live, err := k.procs.Get(p.PID); err == nil && live.Is(p.Start, p.Run) && isStart(st, live, k.cfg.Layout.Data, proc.Cwd) {
				k.endLeftover("starting", ofService(k.log, st.Service), statefile.ProcRef{PID: live.PID, PGID: live.PGID, Start: live.Start, Run: live.Run})
				break
			}
		}
	}
}

// isStart says whether live runs the command of st in its folder, of the nestbox whose
// data location is data. A program that is a script stands behind what reads it, and one
// that hands over to another is not named at all: its arguments tell it where they name the
// data location, as a folder's do by its settings file. Else the program has to be named
// too, and the folder has to be in the data location, as an extension's is.
func isStart(st statefile.Start, live proc.Info, data string, cwd func(pid int) (string, error)) bool {
	before := len(live.Args) - len(st.Args)
	if live.ArgsErr != nil || before < 1 || before > 3 || !slices.Equal(live.Args[before:], st.Args) {
		return false
	}
	own := data + string(filepath.Separator)
	if !slices.ContainsFunc(st.Args, func(a string) bool { return strings.HasPrefix(a, own) }) &&
		(live.Args[before-1] != st.Exe || !strings.HasPrefix(st.Cwd+string(filepath.Separator), own)) {
		return false
	}
	at, err := cwd(live.PID)
	if err != nil {
		return false
	}
	want, err := filepath.EvalSymlinks(st.Cwd)
	return err == nil && at == want
}

// killLeftovers ends the processes recorded by the previous run, but only
// those that still run by their pid and start (ProcRef.Is); each with its process
// group when leftoverTarget allows it, else alone.
func (k *keeper) killLeftovers() {
	for svc, r := range k.st.Services {
		k.endLeftover("service", ofService(k.log, svc), r)
	}
	if k.st.Warden != nil {
		k.endLeftover("warden", k.log, *k.st.Warden)
	}
}

func (k *keeper) endLeftover(what string, log *logx.Logger, r statefile.ProcRef) {
	if !leftoverCandidate(r) {
		return
	}
	live, err := k.procs.Get(r.PID)
	if err != nil || !r.Is(live) {
		return
	}
	target, group := leftoverTarget(r, live, syscall.Getpgrp())
	if group {
		log.Info("keeper.leftover", "Ending a process left by the previous run, with its group.", "what", what, "pid", r.PID, "pgid", target)
		_ = k.procs.KillGroup(target, syscall.SIGKILL)
		waitGroupGone(k.os, target, groupGoneWait)
		return
	}
	log.Info("keeper.leftover", "Ending a process left by the previous run, alone: its recorded group is not its group now.",
		"what", what, "pid", r.PID, "recorded_pgid", r.PGID, "live_pgid", live.PGID)
	_ = k.procs.Signal(target, syscall.SIGKILL)
	k.waitPidGone(r, groupGoneWait)
}

// leftoverCandidate says whether a recorded process may be ended at all: never
// a pid of 1 or less, whatever the state file says; kill(0) would signal the
// keeper's own group, kill(-1) every process of the user, and pid 1 is launchd
// or init.
func leftoverCandidate(r statefile.ProcRef) bool { return r.PID > 1 }

// leftoverTarget says what to signal for a leftover whose pid and start time
// match: its recorded process group only when that group is more than 1, the
// live process is still in it, and it is not the keeper's own group (own);
// otherwise only the pid. A group read from a state file that does not hold
// for the live process may be another program's by now.
func leftoverTarget(r statefile.ProcRef, live proc.Info, own int) (target int, group bool) {
	if r.PGID > 1 && live.PGID == r.PGID && r.PGID != own {
		return r.PGID, true
	}
	return r.PID, false
}

// waitPidGone waits up to max, on the real clock, for the process r to be
// gone.
func (k *keeper) waitPidGone(r statefile.ProcRef, max time.Duration) {
	for deadline := k.os.Now().Add(max); k.os.Now().Before(deadline); sleepOS(k.os, osPoll) {
		if live, err := k.procs.Get(r.PID); err != nil || !r.Is(live) {
			return
		}
	}
}

// socketPair are the two ends of the connection to a warden. No program that is started
// meanwhile, as a service is, inherits one: it would hold the connection open.
func socketPair() (mine, theirs *os.File, err error) {
	syscall.ForkLock.RLock()
	defer syscall.ForkLock.RUnlock()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return nil, nil, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	return os.NewFile(uintptr(fds[0]), "keeper-end"), os.NewFile(uintptr(fds[1]), "warden-end"), nil
}

// launchWarden starts exe as the warden on a new socket pair (file
// descriptor 3) and says hello, naming the known-good warden's version; the
// caller decides what a failed start means (startWarden). The warden's own
// output goes to the keeper's log, line by line.
func (k *keeper) launchWarden(exe string) (int, error) {
	mine, theirs, err := socketPair()
	if err != nil {
		return 0, fmt.Errorf("socketpair: %w", err)
	}
	conn, err := net.FileConn(mine)
	mine.Close()
	if err != nil {
		theirs.Close()
		return 0, fmt.Errorf("socket setup: %w", err)
	}
	cmd := exec.Command(exe, k.cfg.WardenArgs...)
	cmd.Env = k.cfg.WardenEnv
	cmd.ExtraFiles = []*os.File{theirs} // file descriptor 3 in the warden
	outR, outW, perr := os.Pipe()
	if perr == nil {
		cmd.Stdout, cmd.Stderr = outW, outW
	}
	if err := cmd.Start(); err != nil {
		if perr == nil {
			outR.Close()
			outW.Close()
		}
		theirs.Close()
		conn.Close()
		return 0, err
	}
	theirs.Close()
	pid := cmd.Process.Pid
	if perr == nil {
		outW.Close()
		go k.copyWardenOutput(outR, pid)
	}
	k.conn, k.wcmd = k.lines.Link(conn), cmd
	k.warden.askedEnd, k.helloSeen = false, false
	k.wardenStart = k.clk.Now()
	if info, err := k.procs.Get(pid); err == nil {
		k.st.Warden = &statefile.ProcRef{PID: info.PID, PGID: info.PGID, Start: info.Start, Run: info.Run}
		k.save()
	}
	msgs, gone, exit := make(chan []byte, 64), make(chan struct{}), make(chan error, 1)
	k.wardenMsgs, k.wardenGone, k.wardenExit = msgs, gone, exit
	go func() {
		defer close(gone)
		for {
			b, err := ipc.ReadFrame(conn)
			if err != nil {
				return
			}
			msgs <- b
		}
	}()
	go func() { exit <- cmd.Wait() }()
	// The known-good warden's version: a warden of another version is on
	// trial and proves its hooks before it answers. The specs it holds: the
	// new warden keeps them for any service whose spec it cannot build yet, so
	// its desired state never drops a service it does not know enough about.
	// The services' states: from the hello on the new warden knows which
	// processes are services, and so who calls it.
	var services []ipc.ServiceProc
	for _, svc := range k.reported() {
		services = append(services, k.procsS[svc])
	}
	k.write(ipc.Message{Type: ipc.TypeHello, Versions: []int{ipc.ProtocolVersion}, Program: "keeper", Version: k.cfg.Version,
		KnownGoodWarden: k.knownGoodVersion(), Specs: slices.Clone(k.st.Desired.Specs),
		Services: services})
	k.log.Info("warden.start", "The warden started.", "pid", pid, "exe", exe)
	return pid, nil
}

// copyWardenOutput writes each line the warden prints (a crash trace, say)
// into the keeper's log.
func (k *keeper) copyWardenOutput(r io.ReadCloser, pid int) {
	defer r.Close()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		k.log.Info("warden.output", "The warden wrote a line to its output.", "pid", pid, "line", sc.Text())
	}
}

func (k *keeper) scheduleWarden() {
	if k.shuttingDown {
		return
	}
	r := ipc.DefaultRestart()
	if !k.wardenStart.IsZero() && k.clk.Now().Sub(k.wardenStart) >= time.Duration(r.StableAfter) {
		k.wardenTries = 0
	}
	// One run counts once: a warden that cannot be started has none.
	k.wardenStart = time.Time{}
	d := r.DelayFor(k.wardenTries)
	k.wardenTries++
	if d <= 0 {
		k.startWarden()
		return
	}
	d = scaled(d, k.cfg.TimerScale)
	k.log.Info("warden.restart", "The warden restarts after a delay.", "delay", d)
	k.wardenTimer = k.clk.NewTimer(d)
}

// write sends the warden a message; unsent is what to note for the next one if
// it stays behind lines of a channel and this one goes.
func (k *keeper) write(m ipc.Message, unsent ...ipc.Record) {
	if k.conn == nil {
		return
	}
	if err := k.lines.Say(k.conn, m, unsent...); err != nil {
		k.log.WarnErr("warden.write", logx.Code(err, "warden_write_failed"), "Writing to the warden failed.", "type", m.Type)
	}
}

// cutWarden closes the connection to the warden.
func (k *keeper) cutWarden() {
	if k.conn != nil {
		if unsent := k.lines.Cut(k.conn); len(unsent) > 0 {
			k.st.PendingRecords = append(unsent, k.st.PendingRecords...)
			k.save()
		}
		k.conn = nil
	}
}

func (k *keeper) loop(ctx context.Context) error {
	for {
		if k.leave != nil {
			return k.leave(ctx)
		}
		var wardenWaitC, wardenTimerC <-chan time.Time
		if k.wardenWait != nil {
			wardenWaitC = k.wardenWait.C()
		}
		if k.wardenTimer != nil {
			wardenTimerC = k.wardenTimer.C()
		}
		select {
		case <-ctx.Done():
			k.stopSwitch()
			k.shutdown()
			return nil
		case follow := <-k.sw.jobs:
			follow()
		case <-k.sw.wait.c():
			k.sw.wait.fire()
		case <-k.sw.save.c():
			k.sw.save.fire()
		case <-k.settle.c():
			k.settle.fire()
		case ev := <-k.events:
			k.onServiceState(ev)
			k.settleLater() // a start that was refused changes nothing in the state, but may be owed
		case b := <-k.wardenMsgs:
			k.onWardenMessage(b)
		case <-k.wardenGone:
			k.wardenGone = nil
			k.cutWarden()
		case err := <-k.wardenExit:
			k.wardenEnded(err)
		case <-wardenTimerC:
			k.wardenTimer = nil
			k.startWarden()
		case <-k.wardenGrace():
			k.onWardenGrace()
		case <-wardenWaitC:
			k.wardenWait = nil
			if !k.specsSeen {
				k.log.Info("keeper.fallback", "No desired state from the warden in time; starting from the stored one.",
					"wait", scaled(keeperWardenWait, k.cfg.TimerScale), "specs", len(k.fallback.Specs))
				k.applyDesired(k.fallback)
			}
		}
	}
}

// wardenEnded follows the end of the warden's process. A message it sent just
// before is read first, and until then the warden counts as there: what such a
// message begins waits for its end and starts no second one beside it.
func (k *keeper) wardenEnded(err error) {
	for drained := false; !drained; {
		select {
		case b := <-k.wardenMsgs:
			k.onWardenMessage(b)
		default:
			drained = true
		}
	}
	k.cutWarden()
	k.wardenExit, k.wardenGone, k.wardenMsgs = nil, nil, nil
	k.log.Info("warden.exit", "The warden exited.", "exit", exitErrText(err))
	k.st.Warden = nil
	k.save()
	if !k.switchWardenExited(err) {
		k.onWardenExited()
	}
}

func (k *keeper) onServiceState(ev ipc.ServiceProc) {
	k.procsS[ev.Service] = ev
	changed := false
	ended := k.st.Services[ev.Service]
	if ev.State == ipc.StateRunning && ev.PID > 0 {
		k.st.Services[ev.Service] = statefile.ProcRef{PID: ev.PID, PGID: ev.PGID, Start: ev.Start, Run: ev.Run}
		changed = true
	} else if _, ok := k.st.Services[ev.Service]; ok {
		delete(k.st.Services, ev.Service)
		changed = true
	}
	if changed {
		k.save()
	}
	var end []ipc.Record
	if ev.State == ipc.StateExited {
		p := ev
		p.PID, p.PGID, p.Start, p.Run = ended.PID, ended.PGID, ended.Start, ended.Run
		end = []ipc.Record{{At: k.clk.Now(), Kind: ipc.RecordServiceExited,
			Service: &ev.Service, Detail: ev.Name + " " + exitText(ev.ExitCode, ev.Signal), Proc: &p}}
	}
	// A warden gets the lines of a channel from its hello on, so the word of an
	// end waits for it too: it comes after the last of them.
	if k.wardenListens() && (k.helloSeen || !k.lines.Has(ev.Service)) {
		e := ev
		k.lines.LinesFirst(k.conn, ev.Service)
		k.write(ipc.Message{Type: ipc.TypeServiceState, Proc: &e}, end...)
	} else if end != nil {
		k.st.PendingRecords = append(k.st.PendingRecords, end...)
		k.save()
	}
	k.lines.Tell(ev.Service, ev.PID)
}

func exitText(code *int, signal string) string {
	if signal != "" {
		return "signal " + signal
	}
	if code != nil {
		return "exit " + strconv.Itoa(*code)
	}
	return "exit"
}

// errUnknownService refuses a request about a service the keeper does not have.
func errUnknownService(svc ipc.Service) error {
	return logx.Code(fmt.Errorf("unknown service: %s %s", svc.Kind, svc.Name), ipc.CodeUnknownService)
}

func (k *keeper) onWardenMessage(b []byte) {
	m, err := ipc.Decode(b)
	if err != nil {
		k.log.WarnErr("warden.message", logx.Code(err, "message_unreadable"), "An unreadable message from the warden.")
		return
	}
	log := k.log.WithCID(m.CID)
	ack := func(err error) {
		r := ipc.Message{Type: ipc.TypeAck, ID: m.ID, CID: m.CID, OK: err == nil}
		if err != nil {
			r.Error, r.Code = err.Error(), logx.CodeOf(err)
		}
		k.write(r)
	}
	if k.switchUnproven() && m.Type != ipc.TypeHello {
		// An unproven warden cannot stop, restart or re-spec a service.
		log.Warn("warden.trial", ipc.CodeUnproven, "A message from the new version's warden is refused: no hello yet.", "type", m.Type)
		if m.Type == ipc.TypeSwitch { // a refused switch always has one of the journal's codes
			k.keepJournal()
			ack(logx.Code(errUnproven, switchlog.CodeRunning))
			return
		}
		ack(errUnproven)
		return
	}
	switch m.Type {
	case ipc.TypeHello:
		if !k.switchHello(m) {
			return
		}
		log.Info("warden.hello", "The warden said hello.", "program", m.Program, "version", m.Version)
		if k.conn == nil { // it has gone since: what is noted stays for the next one
			k.greeted()
			return
		}
		staying := k.warden.grace == nil // it is not being ended
		if staying {
			k.lines.Greet(k.conn)
		}
		if len(k.st.PendingRecords) > 0 {
			k.write(ipc.Message{Type: ipc.TypePendingRecords, Records: k.st.PendingRecords}, k.st.PendingRecords...)
			k.st.PendingRecords = nil
			k.save()
		}
		// Tell the new warden what runs now; it compares with its desired
		// state.
		for _, svc := range k.reported() {
			ev := k.procsS[svc]
			k.write(ipc.Message{Type: ipc.TypeServiceState, Proc: &ev})
		}
		if staying {
			k.lines.OpenLines(k.conn)
		}
		k.greeted()
	case ipc.TypeSetState:
		k.specsSeen = true
		if k.wardenWait != nil {
			k.wardenWait.Stop()
			k.wardenWait = nil
		}
		k.applyDesired(statefile.Desired{Specs: m.Specs, Disabled: m.Disabled, Holds: m.Holds})
		ack(nil)
	case ipc.TypeStart, ipc.TypeStop, ipc.TypeRestart:
		s := k.sups[m.Service]
		if s == nil {
			ack(errUnknownService(m.Service))
			return
		}
		mode := m.Mode
		if mode == "" {
			mode = ipc.StopGraceful
		}
		ofService(log, m.Service).Info("service.request", "The warden asked for a service change.", "type", m.Type, "mode", mode)
		switch m.Type {
		case ipc.TypeStart:
			s.start()
		case ipc.TypeStop:
			s.stop(mode)
		default:
			s.restart(mode)
		}
		ack(nil)
	case ipc.TypeGetOutput:
		s := k.sups[m.Service]
		if s == nil {
			ack(errUnknownService(m.Service))
			return
		}
		out := s.output()
		k.write(ipc.Message{Type: ipc.TypeOutput, ID: m.ID, CID: m.CID, Service: m.Service, Stdout: out.stdout, Stderr: out.stderr, Runs: out.runs})
	case ipc.TypeChannelIn:
		if k.sups[m.Service] == nil {
			ack(errUnknownService(m.Service))
			return
		}
		ack(k.lines.Put(m.Service, m.PID, m.Line))
	case ipc.TypeChannelTaken:
		k.lines.Taken(k.conn, m.Service, m.Lines)
	case ipc.TypeHealth:
		var services []ipc.ServiceProc
		for _, svc := range k.reported() {
			services = append(services, k.procsS[svc])
		}
		k.keepsAnswering()
		// Marked before the reply goes: the watch may look as soon as the
		// warden has the reply.
		k.healthAnswered.Store(true)
		k.write(ipc.Message{Type: ipc.TypeHealthReply, ID: m.ID, CID: m.CID, Version: k.cfg.Version, Services: services,
			KnownGoodWarden: k.knownGoodVersion()})
	case ipc.TypeLogDebug:
		ack(k.onLogDebug(m.Debug, m.LogFileBytes))
	case ipc.TypeSwitch:
		k.onSwitch(m, ack)
	case ipc.TypeSwitchCanary:
		k.onSwitchCanary(m, ack)
	case ipc.TypeSwitchProceed:
		k.onSwitchProceed(m, ack)
	case ipc.TypeWardenEnding:
		k.warden.askedEnd = true
		ack(nil)
	default:
		// A message this keeper does not know is not acted on; it is answered,
		// as every warden message is, so the warden does not wait for it.
		log.Debug("warden.message", "A message of an unknown type is not acted on.", "type", m.Type)
		ack(logx.Code(errors.New("unknown message type "+m.Type), ipc.CodeUnknownMessage))
	}
}

// onLogDebug sets the debug selectors in effect, each with its end, as the
// warden sends them.
func (k *keeper) onLogDebug(sel []ipc.DebugSelector, fileBytes *int64) error {
	for _, s := range sel {
		if err := logx.CheckSelector(s.Selector); err != nil {
			return logx.Code(err, ipc.CodeBadSelector)
		}
	}
	if k.cfg.Levels != nil {
		k.cfg.Levels.Set(nil, sel)
	}
	if fileBytes != nil && k.cfg.SetLogFileBytes != nil {
		k.cfg.SetLogFileBytes(*fileBytes)
	}
	k.log.Info("keeper.log_debug", "The debug selectors changed.", "selectors", len(sel))
	return nil
}

// reported lists the services worth reporting: listed ones and any still
// running.
func (k *keeper) reported() []ipc.Service {
	return slices.DeleteFunc(statefile.SortedServices(k.procsS), func(svc ipc.Service) bool {
		return !k.listed[svc] && k.procsS[svc].State != ipc.StateRunning
	})
}

// applyDesired makes the running set match a desired state: the specs, the
// services turned off and the holds. A service with at least one hold is not
// started; a hold does not stop one that runs. Services seen for the first
// time start keeperStartSpacing apart.
func (k *keeper) applyDesired(d statefile.Desired) {
	dis := map[ipc.Service]bool{}
	for _, svc := range d.Disabled {
		dis[svc] = true
	}
	held := map[ipc.Service]bool{}
	for _, h := range d.Holds {
		held[h.Service] = true
	}
	want := map[ipc.Service]bool{}
	fresh := 0
	for i := range d.Specs {
		sp := d.Specs[i]
		if sp.SpecID == "" {
			sp.SpecID = sp.ComputeID()
		}
		want[sp.Service] = true
		// One supervisor per service for the keeper's lifetime, so a service
		// that leaves and comes back can never have two processes.
		s := k.sups[sp.Service]
		if s == nil {
			s = newSupervisor(supConfig{svc: sp.Service, lines: k.lines, groups: &k.groups, noted: k.noted, clk: k.clk, os: k.os, procs: k.procs, scale: k.cfg.TimerScale,
				log: k.log, out: k.events, held: held[sp.Service], disabled: dis[sp.Service]})
			k.sups[sp.Service] = s
			spacing := time.Duration(0)
			if !held[sp.Service] && !dis[sp.Service] {
				spacing = time.Duration(fresh) * keeperStartSpacing
				fresh++
			}
			s.setSpec(sp, spacing)
			continue
		}
		hold, wasHeld := held[sp.Service], k.held[sp.Service]
		if hold && !wasHeld {
			s.setHeld(true) // first, so nothing below starts it
		}
		if dis[sp.Service] {
			s.setDisabled(true)
			s.setSpec(sp, 0)
		} else {
			// The new spec goes in before the service is enabled, so a
			// disabled one enabled in the same message starts once, with
			// the new spec, and a stopped one is not started with the old.
			s.setSpec(sp, 0)
			s.setDisabled(false)
		}
		if !hold && wasHeld {
			s.setHeld(false) // last, so it starts with the new spec
		}
	}
	for svc, s := range k.sups {
		if !want[svc] {
			s.unlist()
			if !held[svc] && k.held[svc] {
				s.setHeld(false)
			}
		}
	}
	k.held = held
	k.listed = want
	k.st.Desired = statefile.Desired{Specs: slices.Clone(d.Specs), Disabled: slices.Clone(d.Disabled), Holds: slices.Clone(d.Holds)}
	k.save()
}

// shutdown stops every service gracefully and ends the warden (its link
// closed and SIGTERM to its pid; it runs in the keeper's process group), and
// kills what is left after keeperShutdownGrace, as the system service manager's SIGTERM
// asks for.
func (k *keeper) shutdown() {
	k.shuttingDown = true
	k.stopHealthWatch()
	k.log.Info("keeper.stop", "Stopping: ending every service gracefully and the warden.")
	k.endProcesses(true)
	k.noteUnsent()
	k.noProcesses()
	k.save()
}

// noProcesses notes that nothing of this keeper's runs.
func (k *keeper) noProcesses() {
	k.st.Services = map[ipc.Service]statefile.ProcRef{}
	k.st.Warden = nil
}

// endProcesses ends every service, and with warden the warden at the same time,
// and kills what is left after the shutdown grace.
func (k *keeper) endProcesses(warden bool) {
	done := make(chan struct{})
	go func() {
		for _, s := range k.sups {
			s.shutdown()
		}
		for _, s := range k.sups {
			<-s.done
		}
		close(done)
	}()
	if warden && k.conn != nil {
		for drained := false; !drained; { // a start not noted yet would keep its lines back
			select {
			case ev := <-k.events:
				k.noteState(ev)
			default:
				drained = true
			}
		}
		k.lines.LastWords(k.conn, true)
	}
	wardenRuns := warden && k.wcmd != nil && k.wcmd.Process != nil && k.wardenExit != nil
	if wardenRuns {
		_ = k.wcmd.Process.Signal(syscall.SIGTERM)
	}
	if warden {
		k.cutWarden()
	}
	grace := k.clk.NewTimer(scaled(keeperShutdownGrace, k.cfg.TimerScale))
	defer grace.Stop()
	servicesDone := false
	for !servicesDone || wardenRuns {
		select {
		case <-done:
			servicesDone, done = true, nil
		case <-k.settle.c(): // what still runs is to be known until it has ended
			k.settle.fire()
		case ev := <-k.events:
			k.noteState(ev)
		case err := <-k.wardenExit:
			k.wardenExit, wardenRuns = nil, false
			k.log.Info("warden.exit", "The warden exited.", "exit", exitErrText(err))
		case <-grace.C():
			killed := k.groups.end(func(pgid int) { _ = k.procs.KillGroup(pgid, syscall.SIGKILL) })
			k.log.Warn("keeper.stop", "shutdown_grace_passed", "Services or the warden still ran after the shutdown grace; killed them.",
				"services", len(killed), "warden", wardenRuns)
			if wardenRuns {
				_ = k.wcmd.Process.Kill()
			}
			// A kill takes a moment. The keeper goes only once what it killed
			// is gone and reaped, so neither a new keeper nor the program
			// that takes its place in this process finds any of it.
			drain := k.os.NewTimer(groupGoneWait)
			defer drain.Stop()
			for !servicesDone || wardenRuns {
				select {
				case <-done:
					servicesDone, done = true, nil
				case ev := <-k.events:
					k.noteState(ev)
				case <-k.wardenExit:
					k.wardenExit, wardenRuns = nil, false
				case <-drain.C():
					if wardenRuns {
						k.wardenExit = nil // no longer waited for
					}
					return
				}
			}
		}
	}
}

// noteState notes a service's state while the services end.
func (k *keeper) noteState(ev ipc.ServiceProc) {
	k.procsS[ev.Service] = ev
	if ev.State != ipc.StateRunning {
		delete(k.st.Services, ev.Service)
	}
	k.lines.Tell(ev.Service, ev.PID)
}

// noteUnsent notes for the next warden, whichever keeper starts it, what the
// programs of this one wrote and nobody has taken: it goes with this process.
func (k *keeper) noteUnsent() {
	lost := k.lines.Unsent()
	for _, svc := range statefile.SortedServices(lost) {
		n := lost[svc]
		ofService(k.log, svc).Warn("channel.lost", "keeper_ends", "The keeper ends with lines of a service's channel that no warden took.", "lines", n)
		detail := fmt.Sprintf("%d lines", n)
		if n == 1 {
			detail = "1 line"
		}
		// Of two ends of this keeper's in a row, the later one knows all.
		k.st.PendingRecords = slices.DeleteFunc(k.st.PendingRecords, func(r ipc.Record) bool {
			return r.Kind == ipc.RecordChannelLost && !r.Earlier && *r.Service == svc
		})
		k.st.PendingRecords = append(k.st.PendingRecords, ipc.Record{At: k.clk.Now(), Kind: ipc.RecordChannelLost, Service: &svc, Detail: detail})
	}
}
