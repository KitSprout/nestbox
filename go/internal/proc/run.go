package proc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"

	"nestbox/internal/clock"
)

// Command is one run of a program that nestbox waits for. Run starts it; what
// is left out takes the zero value's meaning.
type Command struct {
	// Path is the program; a name without a slash is looked up in this
	// process's PATH.
	Path string
	Args []string // without the program's name
	Dir  string   // "": the caller's working folder
	Env  []string // nil: the caller's environment

	Group Group

	// Input is what the program reads: nil gives it nothing, a file is handed
	// to the program itself, anything else is copied to it. A reader that
	// blocks is not waited for once the program has ended.
	Input io.Reader
	// HoldInput keeps the input open, after what Input gives, until the
	// program has ended: only this process holds the other end, so the program
	// sees the end of its input when this process is gone.
	HoldInput bool

	Stdout, Stderr Output
	// Joined sends the standard error where Stdout says, in the order in which
	// the program writes the two; Stderr is not used.
	Joined bool

	// Limit is how long the program may take; 0 is without a limit. A deadline
	// of the context holds beside it.
	Limit time.Duration
	// LimitSignal is sent first when Limit has passed, CancelSignal when the
	// context has ended, for either reason; Grace later everything is killed. 0
	// is no first signal: it is killed at once.
	LimitSignal, CancelSignal syscall.Signal
	Grace                     time.Duration
	// EndGroup ends what the program has started and left in its group also
	// when it ended by itself; else that goes on. At the limit and when the
	// context ends the group is ended always.
	EndGroup bool

	// OutputWait is how long the output is still read once the program has
	// ended, for one that a program it left running holds open; 0 is two
	// seconds.
	OutputWait time.Duration

	// Started, where given, is told the process id as soon as the program runs.
	Started func(pid int)

	// Clock times Limit and Grace and tells how long the run took; it must be
	// given. What waits for the system, whatever the time in nestbox is, waits
	// on the real clock: a further try to start an executable that is still open
	// for writing, the last read of the output, the end of a killed group.
	Clock clock.Clock

	start func(*exec.Cmd) error // tests put something before the start
}

// Group is the process group a program runs in.
type Group int

const (
	// OwnGroup makes the program the leader of a new process group.
	OwnGroup Group = iota
	// OwnSession makes it the leader of a new session, and so of a group of its
	// own: neither it nor what it starts has a terminal.
	OwnSession
	// CallersGroup leaves it in the group of this process, where it hears
	// Ctrl+C and can ask at the terminal. Only the program itself is signalled
	// then, never what it has started.
	CallersGroup
)

// All as Keep keeps the whole of an output.
const All = math.MaxInt

// Output is what is done with one of a program's outputs; each part may be
// left out, and an Output of nothing drops all of it. The two outputs are read
// side by side, so what they are given to may be called for both at once.
type Output struct {
	// Keep is how many bytes are kept for Ended, the first ones, or the last
	// ones with Tail; the rest is read and dropped.
	Keep int
	Tail bool
	// To gets everything as it comes. A file, with no other part given, is
	// handed to the program itself. When it does not take what it is given the
	// output is closed, as a pipe is whose reader is gone.
	To io.Writer
	// Line is called with each line, without its end; also with a last one that
	// has none. A line of more than 1 MiB is cut to that.
	Line func(string)
}

// lineMax is the most of one line that Output.Line is given.
const lineMax = 1 << 20

// outputWait is OutputWait where a command gives none.
const outputWait = 2 * time.Second

// groupWait is how long a killed group may take to be gone, and groupPoll how
// often it is looked at.
const (
	groupWait = 5 * time.Second
	groupPoll = 5 * time.Millisecond
)

// ErrOutputHeld is Ended.OutputErr when something the program left running
// still held an output open at the end of OutputWait.
var ErrOutputHeld = exec.ErrWaitDelay

// Why says what brought a program's end about.
type Why int

const (
	// ByItself: no signal was sent by Run before it ended. A signal in Ended is
	// then another's.
	ByItself Why = iota
	// AtLimit: Limit had passed.
	AtLimit
	// AtDeadline: the deadline of the context had passed.
	AtDeadline
	// Cancelled: the context was cancelled.
	Cancelled
)

// Ended is how a program that was started ended.
type Ended struct {
	Why Why
	// Code is the exit status, -1 when a signal ended the program; Signal is
	// that signal, else 0. Where Why is not ByItself the signal may be Run's
	// own.
	Code   int
	Signal syscall.Signal

	Stdout, Stderr       []byte // what Keep asked for
	StdoutCut, StderrCut bool   // there was more than Keep

	// OutputErr is ErrOutputHeld, or the error of an Output.To; the program's
	// own end is not changed by it.
	OutputErr error
	// KillErr says why the program's group, which was to end, could not be
	// ended; nil when nothing is left of it.
	KillErr error

	Took time.Duration

	err error
}

// Err is nil when the program ended with exit status 0, and else says how it
// ended: "exit status 1", "signal: killed".
func (e Ended) Err() error { return e.err }

// Run starts c and waits for its end, which is the only way for it to return
// once the program runs. The error is that of a program that did not start; how
// one ended that did is in Ended alone.
//
// Every signal is sent before the program is reaped: until then neither its
// process id nor its group's can be another's.
func Run(ctx context.Context, c Command) (Ended, error) {
	if err := ctx.Err(); err != nil {
		return Ended{}, err
	}
	if c.EndGroup && c.Group == CallersGroup {
		return Ended{}, errors.New("a program in the caller's process group has no group to end")
	}
	s, err := openStreams(c)
	defer s.close()
	if err != nil {
		return Ended{}, err
	}
	began := c.Clock.Now()
	var limit <-chan time.Time
	if c.Limit > 0 {
		t := c.Clock.NewTimer(c.Limit)
		defer t.Stop()
		limit = t.C()
	}
	start := c.start
	if start == nil {
		start = (*exec.Cmd).Start
	}
	var cmd *exec.Cmd
	err = RetryBusy(ctx, clock.Real(), func() error {
		cmd = exec.Command(c.Path, c.Args...)
		cmd.Dir, cmd.Env = c.Dir, c.Env
		// Files alone: exec.Cmd then copies nothing itself, so its Wait reaps
		// the program and waits for nothing else.
		if s.stdin != nil {
			cmd.Stdin = s.stdin
		}
		if s.stdout != nil {
			cmd.Stdout = s.stdout
		}
		if s.stderr != nil {
			cmd.Stderr = s.stderr
		}
		switch c.Group {
		case OwnGroup:
			cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
		case OwnSession:
			cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
		}
		return start(cmd)
	})
	if err != nil {
		return Ended{}, err
	}
	s.copy(c)
	pid := cmd.Process.Pid
	if c.Started != nil {
		c.Started(pid)
	}
	exited := make(chan struct{})
	go func() { untilExited(pid); close(exited) }()

	var e Ended
	var first syscall.Signal
	select {
	case <-exited:
	case <-limit:
		e.Why, first = AtLimit, c.LimitSignal
	case <-ctx.Done():
		e.Why, first = whyDone(ctx), c.CancelSignal
	}
	if e.Why != ByItself && hasExited(pid) { // before anything was sent
		e.Why = ByItself
	}
	if e.Why != ByItself {
		if first != 0 {
			signalRun(c.Group, pid, first)
			grace := c.Clock.NewTimer(c.Grace)
			select {
			case <-exited:
			case <-grace.C():
			}
			grace.Stop()
		}
		signalRun(c.Group, pid, syscall.SIGKILL)
		<-exited
	}
	if c.Group != CallersGroup && (c.EndGroup || e.Why != ByItself) {
		e.KillErr = endGroup(pid)
	}
	e.err = cmd.Wait()
	e.Code = -1
	if ps := cmd.ProcessState; ps != nil {
		e.Code = ps.ExitCode()
		if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			e.Signal = ws.Signal()
		}
	}
	wait := c.OutputWait
	if wait <= 0 {
		wait = outputWait
	}
	s.finish(&e, wait)
	e.Took = c.Clock.Now().Sub(began)
	return e, nil
}

// whyDone tells a context that was cancelled from one whose deadline passed,
// one of its parents' too.
func whyDone(ctx context.Context) Why {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(context.Cause(ctx), context.DeadlineExceeded) {
		return AtDeadline
	}
	return Cancelled
}

// untilExited returns once the child pid has ended; it does not reap it.
func untilExited(pid int) {
	if WaitExited(pid) != nil { // as when no file can be opened
		lookUntilExited(pid)
	}
}

// lookUntilExited is untilExited where the end cannot be waited for.
func lookUntilExited(pid int) {
	for !hasExited(pid) {
		pause(groupPoll)
	}
}

func hasExited(pid int) bool {
	i, err := System().Get(pid)
	return errors.Is(err, ErrNotFound) || err == nil && i.Ended
}

func pause(d time.Duration) { _ = clock.Sleep(context.Background(), clock.Real(), d) }

// signalRun signals the program pid, not reaped yet, with its group where it
// has one of its own. One that has ended meanwhile takes no notice.
func signalRun(g Group, pid int, sig syscall.Signal) {
	if g == CallersGroup {
		_ = System().Signal(pid, sig)
		return
	}
	_ = System().KillGroup(pid, sig)
}

// endGroup kills what is left of the group of pid, which has ended and is not
// reaped yet, and returns when it is gone.
func endGroup(pid int) error {
	// macOS refuses the signal when all that is left has ended or is ending, so
	// an error alone says nothing: what counts is whether something stays.
	err := System().KillGroup(pid, syscall.SIGKILL)
	clk := clock.Real()
	for late := clk.Now().Add(groupWait); groupLeft(pid); pause(groupPoll) {
		if clk.Now().Before(late) {
			continue
		}
		if err == nil {
			err = fmt.Errorf("process group %d was still there %s after it was killed", pid, groupWait)
		}
		return err
	}
	return nil
}

// groupLeft reports whether a process of the group of pid, but pid, still runs.
// One that has ended and that nobody has reaped, as in a container without an
// init process, does not count.
func groupLeft(pid int) bool {
	all, err := System().List()
	if err != nil {
		return false
	}
	for _, i := range all {
		if i.PGID == pid && i.PID != pid && !i.Ended {
			return true
		}
	}
	return false
}

// streams are the input and the outputs of one run.
type streams struct {
	stdin, stdout, stderr *os.File // the program's ends; nil is the null device
	in                    *os.File // this end of the input; nil without a pipe
	out, err              *sink    // nil: nothing is read here
	opened                []*os.File
	theirs                []*os.File // those opened for the program: not needed once it runs
	readers               sync.WaitGroup
}

// openStreams opens what c asks for; what it opened is to be closed also when it
// fails.
func openStreams(c Command) (*streams, error) {
	s := &streams{}
	if f, ok := c.Input.(*os.File); ok && !c.HoldInput {
		s.stdin = f
	} else if c.Input != nil || c.HoldInput {
		r, w, err := s.pipe()
		if err != nil {
			return s, err
		}
		s.stdin, s.in, s.theirs = r, w, append(s.theirs, r)
	}
	var err error
	if s.stdout, s.out, err = s.output(c.Stdout); err != nil {
		return s, err
	}
	if c.Joined {
		s.stderr = s.stdout
		return s, nil
	}
	s.stderr, s.err, err = s.output(c.Stderr)
	return s, err
}

func (s *streams) pipe() (r, w *os.File, err error) {
	if r, w, err = os.Pipe(); err == nil {
		s.opened = append(s.opened, r, w)
	}
	return r, w, err
}

// output is the program's end of o, and what reads the other one.
func (s *streams) output(o Output) (*os.File, *sink, error) {
	if o.Keep <= 0 && o.Line == nil {
		if o.To == nil {
			return nil, nil, nil
		}
		if f, ok := o.To.(*os.File); ok {
			return f, nil, nil
		}
	}
	r, w, err := s.pipe()
	if err != nil {
		return nil, nil, err
	}
	s.theirs = append(s.theirs, w)
	return w, &sink{o: o, r: r}, nil
}

// copy begins to give the program its input and to read its outputs.
func (s *streams) copy(c Command) {
	for _, f := range s.theirs {
		f.Close()
	}
	if s.in != nil && c.Input != nil {
		go func() {
			_, _ = io.Copy(s.in, c.Input) // a program need not read all of it
			if !c.HoldInput {
				s.in.Close()
			}
		}()
	}
	for _, k := range []*sink{s.out, s.err} {
		if k != nil {
			s.readers.Go(k.read)
		}
	}
}

// finish reads the outputs of the ended program to their end, but no longer than
// wait, and puts them into e.
func (s *streams) finish(e *Ended, wait time.Duration) {
	read := make(chan struct{})
	go func() { s.readers.Wait(); close(read) }()
	t := clock.Real().NewTimer(wait)
	defer t.Stop()
	held := false
	select {
	case <-read:
	case <-t.C():
		held = true
		for _, k := range []*sink{s.out, s.err} {
			if k != nil {
				k.r.Close()
			}
		}
		<-read
	}
	if s.out != nil {
		e.Stdout, e.StdoutCut = s.out.result()
		e.OutputErr = s.out.err
	}
	if s.err != nil {
		e.Stderr, e.StderrCut = s.err.result()
		if e.OutputErr == nil {
			e.OutputErr = s.err.err
		}
	}
	if held && e.OutputErr == nil {
		e.OutputErr = ErrOutputHeld
	}
}

func (s *streams) close() {
	for _, f := range s.opened {
		f.Close()
	}
}

// sink reads one output of a program and does what its Output says.
type sink struct {
	o    Output
	r    *os.File
	kept []byte
	cut  bool
	line []byte
	some bool  // a line has begun
	err  error // of o.To
}

func (k *sink) read() {
	buf := make([]byte, 32<<10)
	for {
		n, err := k.r.Read(buf)
		if n > 0 && !k.take(buf[:n]) {
			k.r.Close()
			break
		}
		if err != nil {
			break
		}
	}
	if k.some {
		k.lineEnds()
	}
}

// take gives p on; false when o.To does not take it.
func (k *sink) take(p []byte) bool {
	k.keep(p)
	if k.o.Line != nil {
		k.lines(p)
	}
	if k.o.To == nil {
		return true
	}
	n, err := k.o.To.Write(p)
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	k.err = err
	return err == nil
}

func (k *sink) keep(p []byte) {
	most := k.o.Keep
	if most <= 0 {
		return
	}
	if !k.o.Tail {
		room := most - len(k.kept)
		if len(p) > room {
			k.cut, p = true, p[:room]
		}
		k.kept = append(k.kept, p...)
		return
	}
	k.kept = append(k.kept, p...)
	if len(k.kept)-most > most { // only now and then, not with every read
		k.shorten()
	}
}

// shorten drops what is before the last bytes to keep.
func (k *sink) shorten() {
	if over := len(k.kept) - k.o.Keep; over > 0 {
		k.cut, k.kept = true, append(k.kept[:0], k.kept[over:]...)
	}
}

func (k *sink) result() (kept []byte, cut bool) {
	if k.o.Tail {
		k.shorten()
	}
	return k.kept, k.cut
}

func (k *sink) lines(p []byte) {
	for len(p) > 0 {
		part, rest, whole := bytes.Cut(p, []byte{'\n'})
		k.line = append(k.line, part[:min(len(part), lineMax-len(k.line))]...)
		k.some = true
		if whole {
			k.lineEnds()
		}
		p = rest
	}
}

func (k *sink) lineEnds() {
	k.o.Line(string(bytes.TrimSuffix(k.line, []byte{'\r'})))
	k.line, k.some = k.line[:0], false
}
