package keeper

import (
	"errors"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/channel"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// groupGoneWait bounds the wait for a killed process group to be gone, and
// outputDrainWait the wait for an ended service's last output to be copied:
// they are waits on the operating system, measured on the real clock.
const (
	groupGoneWait   = 5 * time.Second
	outputDrainWait = time.Second
	osPoll          = 10 * time.Millisecond
	// channelStopWait bounds the wait of a graceful stop for the lines taken
	// before it to be in the program's input.
	channelStopWait = time.Second
)

// supervisor owns one service's process: it starts it from the launch
// spec, restarts it with the one restart rule, stops it gracefully or at
// once, and never lets two processes of one service run together. All its
// fields are touched only by its own goroutine.
type supervisor struct {
	svc    ipc.Service
	clk    clock.Clock // the keeper's clock: start delays, restart delays, the stop grace
	os     clock.Clock // the real clock: waits on the operating system
	procs  proc.Proc
	scale  float64 // Config.TimerScale: start delay, restart delays, stop grace
	log    *logx.Logger
	out    chan<- ipc.ServiceProc
	cmds   chan supCmd
	done   chan struct{}
	stdout *Ring
	stderr *Ring
	groups *serviceGroups
	noted  *statefile.Started
	lines  *channel.Hub // the services' channels

	spec       *ipc.LaunchSpec
	state      string
	held       bool
	disabled   bool
	removing   bool
	p          *running
	restarts   int // index into the restart delays since the last stable run
	total      int // restarts reported to the warden
	startTimer clock.Timer
	graceTimer clock.Timer
	// A graceful stop of a service with a channel interrupts it once written is
	// closed, or once written's timer has passed (beginStop).
	written      <-chan struct{}
	writtenTimer clock.Timer
	stopping     bool
	pendingStart bool
	exitCode     *int
	signal       string
	asked        bool // the last run ended because the keeper was asked to end it
	// runs marks where each recent run's output begins in stdout and stderr
	// (the rings' Written before its start), oldest first, at most
	// ipc.OutputRunsKept: the output reply names them (ipc.OutputRun).
	runs []runMark
}

// runMark is where one run's output begins in the rings.
type runMark struct {
	pid      int
	start    time.Time
	out, err int64
}

type running struct {
	cmd       *exec.Cmd
	pid, pgid int
	osStart   time.Time // the process start time the system reports
	osRun     string    // the name of that start; "" when it could not be read
	startedAt time.Time // the keeper's clock, for the stable-run rule
	exited    chan exitInfo
	copied    chan struct{} // closed once its output is copied to the end
	channel   *channel.Run  // nil without one
}

type exitInfo struct {
	code     *int
	signal   string
	unreaped bool // the process ended and is not reaped yet: onExit reaps it
}

// serviceGroups are the process groups of the services that run. A group is in
// it only while its service is not reaped, so none is another program's.
type serviceGroups struct {
	mu   sync.Mutex
	ids  map[int]bool
	over bool
}

// add notes a group; false once every service has been ended.
func (g *serviceGroups) add(pgid int) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.over {
		return false
	}
	if g.ids == nil {
		g.ids = map[int]bool{}
	}
	g.ids[pgid] = true
	return true
}

func (g *serviceGroups) remove(pgid int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.ids, pgid)
}

func (g *serviceGroups) ended() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.over
}

// end calls kill for every group, whatever the keeper's loop does, and lets no
// service start any more. It returns the groups.
func (g *serviceGroups) end(kill func(pgid int)) []int {
	g.mu.Lock()
	defer g.mu.Unlock() // so that none is reaped, and its id free, before it is killed
	g.over = true
	ids := slices.Collect(maps.Keys(g.ids))
	for _, id := range ids {
		kill(id)
	}
	return ids
}

type supCmd struct {
	kind  string
	spec  *ipc.LaunchSpec
	delay time.Duration // spec: the least wait before a first start (the keeper's start spacing)
	mode  string
	flag  bool
	reply chan supReply
}

type supReply struct {
	stdout, stderr []byte
	runs           []ipc.OutputRun
}

type supConfig struct {
	svc      ipc.Service
	groups   *serviceGroups
	noted    *statefile.Started
	lines    *channel.Hub
	clk, os  clock.Clock
	procs    proc.Proc
	scale    float64
	log      *logx.Logger
	out      chan<- ipc.ServiceProc
	held     bool
	disabled bool
}

func newSupervisor(c supConfig) *supervisor {
	s := &supervisor{
		svc: c.svc, groups: c.groups, noted: c.noted, lines: c.lines, clk: c.clk, os: c.os, procs: c.procs, scale: c.scale, log: ofService(c.log, c.svc), out: c.out,
		cmds: make(chan supCmd, 16), done: make(chan struct{}),
		stdout: NewRing(keeperOutputBuffer), stderr: NewRing(keeperOutputBuffer),
		state: ipc.StateStopped, held: c.held, disabled: c.disabled,
	}
	go s.loop()
	return s
}

// ofService is log for the records of the service svc: a folder's carry the
// folder, any other's their kind and name.
func ofService(log *logx.Logger, svc ipc.Service) *logx.Logger {
	if short, ok := svc.Folder(); ok {
		return log.WithFolder(short)
	}
	return log.With("kind", svc.Kind, "name", svc.Name)
}

func (s *supervisor) send(c supCmd) {
	select {
	case s.cmds <- c:
	case <-s.done:
	}
}

func (s *supervisor) setSpec(spec ipc.LaunchSpec, delay time.Duration) {
	sp := spec
	s.send(supCmd{kind: "spec", spec: &sp, delay: delay})
}
func (s *supervisor) setDisabled(v bool)  { s.send(supCmd{kind: "disabled", flag: v}) }
func (s *supervisor) setHeld(v bool)      { s.send(supCmd{kind: "held", flag: v}) }
func (s *supervisor) start()              { s.send(supCmd{kind: "start"}) }
func (s *supervisor) stop(mode string)    { s.send(supCmd{kind: "stop", mode: mode}) }
func (s *supervisor) restart(mode string) { s.send(supCmd{kind: "restart", mode: mode}) }
func (s *supervisor) unlist()             { s.send(supCmd{kind: "spec"}) }

// shutdown stops the service gracefully and ends the goroutine.
func (s *supervisor) shutdown() { s.send(supCmd{kind: "shutdown", mode: ipc.StopGraceful}) }

func (s *supervisor) output() supReply {
	r := make(chan supReply, 1)
	s.send(supCmd{kind: "output", reply: r})
	select {
	case v := <-r:
		return v
	case <-s.done:
		return s.snapshot()
	}
}

// snapshot is the service's kept output and where its recent runs begin in
// it.
func (s *supervisor) snapshot() supReply {
	out, outN := s.stdout.Snapshot()
	errB, errN := s.stderr.Snapshot()
	r := supReply{stdout: out, stderr: errB}
	at := func(mark, written int64, kept int) (int, bool) {
		i := int64(kept) - (written - mark)
		if i < 0 {
			return 0, true
		}
		return int(i), false
	}
	for _, m := range s.runs {
		o, oCut := at(m.out, outN, len(out))
		e, eCut := at(m.err, errN, len(errB))
		r.runs = append(r.runs, ipc.OutputRun{PID: m.pid, Start: m.start, Stdout: o, Stderr: e, Cut: oCut || eCut})
	}
	return r
}

func (s *supervisor) emit() {
	sp := ipc.ServiceProc{Service: s.svc, State: s.state, Restarts: s.total, Since: s.clk.Now(), ExitCode: s.exitCode, Signal: s.signal,
		Asked: s.asked}
	if s.spec != nil {
		sp.SpecID = s.spec.SpecID
	}
	if s.p != nil {
		sp.PID, sp.PGID, sp.Start, sp.Run = s.p.pid, s.p.pgid, s.p.osStart, s.p.osRun
	}
	s.out <- sp
}

func (s *supervisor) setState(st string) {
	s.state = st
	s.emit()
}

func timerChan(t clock.Timer) <-chan time.Time {
	if t == nil {
		return nil
	}
	return t.C()
}

func (s *supervisor) exitChan() <-chan exitInfo {
	if s.p == nil {
		return nil
	}
	return s.p.exited
}

func (s *supervisor) loop() {
	defer close(s.done)
	for {
		select {
		case c := <-s.cmds:
			if s.handle(c) {
				return
			}
		case ex := <-s.exitChan():
			if s.onExit(ex) {
				return
			}
		case <-timerChan(s.startTimer):
			s.startTimer = nil
			s.launch()
		case <-s.written:
			s.interrupt()
		case <-timerChan(s.writtenTimer):
			s.interrupt()
		case <-timerChan(s.graceTimer):
			s.graceTimer = nil
			if s.p != nil {
				s.log.Warn("service.stop", "stop_grace_passed", "The service still runs after the stop grace; killing its process group.",
					"pid", s.p.pid, "grace", s.graceTime())
				_ = s.procs.KillGroup(s.p.pgid, syscall.SIGKILL)
			}
		}
	}
}

// graceTime is the spec's stop grace (the fixed one if it has none) at the
// timer scale.
func (s *supervisor) graceTime() time.Duration {
	if s.spec != nil && s.spec.StopGrace > 0 {
		return scaled(time.Duration(s.spec.StopGrace), s.scale)
	}
	return scaled(ipc.StopGrace, s.scale)
}

func (s *supervisor) cancelStartTimer() {
	if s.startTimer != nil {
		s.startTimer.Stop()
		s.startTimer = nil
	}
}

func (s *supervisor) mayRun() bool { return s.spec != nil && !s.disabled && !s.held && !s.removing }

// handle applies one command; it returns true when the goroutine should end.
func (s *supervisor) handle(c supCmd) bool {
	switch c.kind {
	case "output":
		c.reply <- s.snapshot()
	case "spec":
		old := s.spec
		s.spec = c.spec
		if c.spec == nil { // the service left the list: stop it, keep the goroutine
			s.pendingStart = false
			s.cancelStartTimer()
			if s.p != nil {
				s.beginStop(ipc.StopGraceful)
			} else if s.state != ipc.StateStopped {
				s.setState(ipc.StateStopped)
			}
			return false
		}
		if old != nil && old.SpecID == c.spec.SpecID {
			return false
		}
		switch {
		case s.p != nil:
			// A changed spec replaces the running service; a service still
			// stopping is replaced once it is gone. Never two at once.
			if !s.disabled && !s.held {
				s.pendingStart = true
			}
			if !s.stopping {
				s.beginStop(ipc.StopGraceful)
			}
		case s.startTimer != nil:
			// keep waiting; the new spec is used at the next start
		case s.mayRun():
			s.scheduleFirstStart(c.delay)
		case s.held && !s.disabled && s.state != ipc.StateHeld:
			s.setState(ipc.StateHeld) // reported, so the warden sees the hold kept
		}
	case "disabled":
		was := s.disabled
		s.disabled = c.flag
		if c.flag {
			s.pendingStart = false
			s.cancelStartTimer()
			if s.p != nil {
				s.beginStop(ipc.StopGraceful)
			} else if s.state != ipc.StateStopped {
				s.setState(ipc.StateStopped)
			}
		} else if was && s.p != nil && s.stopping && s.mayRun() {
			// Enabled again while the disable's stop is still under way: the
			// service starts once it has exited.
			s.pendingStart = true
		} else if was && s.p == nil && s.mayRun() {
			// Only a change from disabled to enabled starts a stopped service.
			// The flag comes with every set_state; a flag that changed nothing
			// must not start a service that was just stopped (the warden stops,
			// then sends the desired state with a new spec).
			s.restarts = 0
			s.launch()
		}
	case "held":
		was := s.held
		s.held = c.flag
		if c.flag {
			if s.p == nil {
				s.cancelStartTimer()
				s.setState(ipc.StateHeld)
			}
		} else if was && s.p == nil {
			// Only the end of a hold starts a stopped service.
			if s.mayRun() {
				s.restarts = 0
				s.launch()
			} else if s.state == ipc.StateHeld {
				s.setState(ipc.StateStopped)
			}
		}
	case "start":
		if s.p == nil && s.mayRun() {
			s.cancelStartTimer()
			s.launch()
		}
	case "stop":
		s.pendingStart = false
		s.cancelStartTimer()
		if s.p != nil {
			s.beginStop(c.mode)
		} else if s.state != ipc.StateStopped {
			s.setState(ipc.StateStopped)
		}
	case "restart":
		s.cancelStartTimer()
		s.restarts = 0
		if s.p != nil {
			s.pendingStart = true
			s.beginStop(c.mode)
		} else if s.mayRun() {
			s.launch()
		}
	case "shutdown":
		s.removing = true
		s.pendingStart = false
		s.cancelStartTimer()
		if s.p == nil {
			s.setState(ipc.StateStopped)
			return true
		}
		s.beginStop(c.mode)
	}
	return false
}

// scheduleFirstStart starts the service after its spec's start delay, or the
// keeper's start spacing when that is longer.
func (s *supervisor) scheduleFirstStart(spacing time.Duration) {
	d := spacing
	if s.spec != nil {
		d = max(d, time.Duration(s.spec.StartDelay))
	}
	if d <= 0 {
		s.launch()
		return
	}
	s.startTimer = s.clk.NewTimer(scaled(d, s.scale))
	s.setState(ipc.StateStarting)
}

func (s *supervisor) beginStop(mode string) {
	if s.p == nil {
		return
	}
	// A service already stopping gracefully is interrupted once: a second
	// interrupt is not a graceful stop, and the stop grace already runs. Only
	// a stop now goes further.
	if s.stopping && mode != ipc.StopNow {
		return
	}
	s.stopping = true
	if mode == ipc.StopNow {
		s.dropWritten()
		_ = s.procs.KillGroup(s.p.pgid, syscall.SIGKILL)
		return
	}
	if s.graceTimer == nil {
		s.graceTimer = s.clk.NewTimer(s.graceTime())
	}
	// What the program was told before the stop is in its input before the
	// interrupt, as far as it reads.
	if s.p.channel != nil {
		if s.written = s.lines.InputWritten(s.p.channel); s.written != nil {
			s.writtenTimer = s.os.NewTimer(channelStopWait)
			return
		}
	}
	s.interrupt()
}

// dropWritten ends the wait before an interrupt.
func (s *supervisor) dropWritten() {
	s.written = nil
	if s.writtenTimer != nil {
		s.writtenTimer.Stop()
		s.writtenTimer = nil
	}
}

// interrupt is the graceful stop's signal.
func (s *supervisor) interrupt() {
	s.dropWritten()
	if s.p == nil {
		return
	}
	// The documented way to stop a service is Ctrl+C; it ends its
	// sessions itself and stays resumable. Through its os.Process,
	// which signals nothing once it is reaped; and the supervisor reaps it
	// only in onExit, after this.
	_ = s.p.cmd.Process.Signal(syscall.SIGINT)
}

// launch starts the service process now: in a process group of its own, with
// its output in the rings, on a pseudo-terminal when the spec asks for one.
func (s *supervisor) launch() {
	if !s.mayRun() || s.p != nil || s.groups.ended() {
		return
	}
	spec := s.spec
	cmd := exec.Command(spec.Exe, spec.Args...)
	cmd.Dir = spec.Cwd
	cmd.Env = spec.Env
	s.exitCode, s.signal, s.asked = nil, "", false
	mark := runMark{out: s.stdout.Written(), err: s.stderr.Written()}
	var readers []outputReader
	var in, out *os.File
	// The next keeper finds the service of one that is killed from here on: first by its
	// start, as far as endStarting can tell it, then by its process.
	err := s.noted.Begin(spec, s.os.Now())
	s.noteFailed(err)
	if spec.Channel == ipc.ChannelStdio {
		readers, in, out, err = s.startWithChannel(cmd)
	} else {
		readers, err = s.startCmd(cmd, spec.TTY)
	}
	if err != nil {
		s.noteFailed(s.noted.Failed(s.svc))
		s.log.WarnErr("service.start", logx.Code(err, "start_refused"), "The service could not be started.")
		code := ipc.ExitStartRefused
		s.exitCode = &code
		s.state = ipc.StateExited
		s.emit()
		s.scheduleRestart()
		return
	}
	r := &running{cmd: cmd, pid: cmd.Process.Pid, pgid: cmd.Process.Pid, startedAt: s.clk.Now(), exited: make(chan exitInfo, 1),
		copied: make(chan struct{})}
	if !s.groups.add(r.pgid) { // the keeper is ending: the service with it
		_ = s.procs.KillGroup(r.pgid, syscall.SIGKILL)
	}
	r.osStart = s.os.Now()
	if info, err := s.procs.Get(r.pid); err == nil {
		r.osStart, r.osRun = info.Start, info.Run
	}
	if r.osRun != "" { // without it the start under way still tells the process
		s.noteFailed(s.noted.Runs(s.svc, statefile.Process{PID: r.pid, Run: r.osRun, PGID: r.pgid}))
	}
	if in != nil {
		r.channel = s.lines.Start(s.svc, r.pid, in, out, s.log)
	}
	var wg sync.WaitGroup
	for _, rd := range readers {
		wg.Add(1)
		go func() { copyInto(rd.ring, rd.f); wg.Done() }()
	}
	go func() { wg.Wait(); close(r.copied) }()
	mark.pid, mark.start = r.pid, r.osStart
	s.runs = append(s.runs, mark)
	if len(s.runs) > ipc.OutputRunsKept {
		s.runs = s.runs[len(s.runs)-ipc.OutputRunsKept:]
	}
	// The end is noticed without reaping the process (proc.WaitExited): onExit
	// ends its group while its pid, and so the group's id, still cannot be
	// another process's, then reaps it.
	go func() {
		if err := proc.WaitExited(r.pid); err != nil {
			err := cmd.Wait()
			r.exited <- toExitInfo(cmd, err)
			return
		}
		r.exited <- exitInfo{unreaped: true}
	}()
	s.p = r
	s.log.Info("service.start", "The service started.", "pid", r.pid, "spec_id", spec.SpecID, "tty", spec.TTY)
	s.setState(ipc.StateRunning)
}

func (s *supervisor) noteFailed(err error) {
	if err != nil {
		s.log.WarnErr("service.start", logx.Code(err, "state_write_failed"), "Writing down the start failed.")
	}
}

// outputReader is one stream of a service's output and the ring it goes to.
type outputReader struct {
	f    *os.File
	ring *Ring
}

// startCmd starts cmd as the leader of a new process group. Without a
// terminal its standard input is the null device and its standard output and
// error are pipes of the keeper's own: with an io.Writer, exec.Cmd.Wait
// would also wait for every child holding the pipe, and a crashed service's
// sessions do. With a terminal both streams arrive on the terminal and
// go to the standard output ring.
func (s *supervisor) startCmd(cmd *exec.Cmd, tty bool) ([]outputReader, error) {
	if tty {
		master, err := proc.StartPTY(cmd)
		if err != nil {
			return nil, err
		}
		return []outputReader{{master, s.stdout}}, nil
	}
	cmd.SysProcAttr = proc.NewGroup(nil)
	if devnull, err := os.Open(os.DevNull); err == nil {
		cmd.Stdin = devnull
		defer devnull.Close()
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd.Stdout, cmd.Stderr = outW, errW
	err = cmd.Start()
	outW.Close()
	errW.Close()
	if err != nil {
		outR.Close()
		errR.Close()
		return nil, err
	}
	return []outputReader{{outR, s.stdout}, {errR, s.stderr}}, nil
}

// startWithChannel starts cmd as startCmd does without a terminal, but its
// standard input and output are pipes for its channel, whose ends here it returns.
func (s *supervisor) startWithChannel(cmd *exec.Cmd) (readers []outputReader, in, out *os.File, err error) {
	cmd.SysProcAttr = proc.NewGroup(nil)
	var ours, theirs []*os.File
	for range 3 {
		r, w, perr := os.Pipe() // closed in every other program, as each os.Pipe is
		if err = perr; err != nil {
			break
		}
		if len(ours) == 0 {
			ours, theirs = append(ours, w), append(theirs, r)
		} else {
			ours, theirs = append(ours, r), append(theirs, w)
		}
	}
	if err == nil {
		cmd.Stdin, cmd.Stdout, cmd.Stderr = theirs[0], theirs[1], theirs[2]
		err = cmd.Start()
	}
	for _, f := range theirs {
		f.Close()
	}
	if err != nil {
		for _, f := range ours {
			f.Close()
		}
		return nil, nil, nil, err
	}
	return []outputReader{{ours[2], s.stderr}}, ours[0], ours[1], nil
}

func copyInto(r *Ring, f *os.File) {
	_, _ = io.Copy(r, f)
	f.Close()
}

func toExitInfo(cmd *exec.Cmd, err error) exitInfo {
	var ee *exec.ExitError
	if err != nil && !errors.As(err, &ee) {
		return exitInfo{}
	}
	ps := cmd.ProcessState
	if ps == nil {
		return exitInfo{}
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return exitInfo{signal: ws.Signal().String()}
	}
	code := ps.ExitCode()
	return exitInfo{code: &code}
}

// onExit handles the end of the service process; it returns true when the
// goroutine should end (the keeper is stopping).
func (s *supervisor) onExit(ex exitInfo) bool {
	r := s.p
	// Whatever ended the service, its sessions must not outlive it: end
	// the whole process group, while the service is not reaped yet (its
	// group's id cannot be another's), then reap it and wait until the group
	// is gone.
	_ = s.procs.KillGroup(r.pgid, syscall.SIGKILL)
	s.groups.remove(r.pgid)
	if ex.unreaped {
		err := r.cmd.Wait()
		ex = toExitInfo(r.cmd, err)
	}
	waitGroupGone(s.os, r.pgid, groupGoneWait)
	// Its last output is copied before anything else may start: the next
	// run's output then begins after it (runs).
	left := outputDrainWait
	if r.channel != nil {
		began := s.os.Now()
		s.lines.End(r.channel, outputDrainWait)
		left = max(osPoll, left-s.os.Now().Sub(began)) // one wait for both
	}
	drain := s.os.NewTimer(left)
	select {
	case <-r.copied:
	case <-drain.C():
	}
	drain.Stop()
	s.dropWritten()
	s.p = nil
	if s.graceTimer != nil {
		s.graceTimer.Stop()
		s.graceTimer = nil
	}
	s.exitCode, s.signal, s.asked = ex.code, ex.signal, s.stopping
	ranFor := s.clk.Now().Sub(r.startedAt)
	if s.spec != nil && ranFor >= time.Duration(s.spec.Restart.StableAfter) {
		s.restarts = 0
	}
	s.log.Info("service.exit", "The service ended.", "pid", r.pid, "exit", exitText(ex.code, ex.signal), "stopping", s.stopping)
	if s.stopping {
		s.stopping = false
		if s.removing {
			s.setState(ipc.StateStopped)
			return true
		}
		if s.pendingStart {
			s.pendingStart = false
			s.restarts = 0
			s.state = ipc.StateExited
			s.emit()
			if s.mayRun() {
				s.launch()
				return false
			}
			// Held (or disabled) while it was stopping: it is not started,
			// and says so.
		}
		if s.held {
			s.setState(ipc.StateHeld)
		} else {
			s.setState(ipc.StateStopped)
		}
		return false
	}
	s.state = ipc.StateExited
	s.emit()
	switch {
	case s.removing:
		s.setState(ipc.StateStopped)
		return true
	case s.disabled || s.spec == nil:
		s.setState(ipc.StateStopped)
	case s.held:
		s.setState(ipc.StateHeld)
	default:
		s.scheduleRestart()
	}
	return false
}

func (s *supervisor) scheduleRestart() {
	if !s.mayRun() {
		return
	}
	d := s.spec.Restart.DelayFor(s.restarts)
	s.restarts++
	s.total++
	if d <= 0 {
		s.launch()
		return
	}
	s.startTimer = s.clk.NewTimer(scaled(d, s.scale))
	s.setState(ipc.StateBackoff)
}

// waitGroupGone polls, on the real clock, until no process is left in group
// pgid or max has passed.
func waitGroupGone(os clock.Clock, pgid int, max time.Duration) {
	deadline := os.Now().Add(max)
	for os.Now().Before(deadline) {
		if err := syscall.Kill(-pgid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		sleepOS(os, osPoll)
	}
}

// sleepOS waits d on the real clock.
func sleepOS(os clock.Clock, d time.Duration) {
	t := os.NewTimer(d)
	<-t.C()
}
