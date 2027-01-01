package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logtest"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/switchlog"
)

// Real time in these tests is only ever a bound for a test that would never
// finish, or the wait for a real process: the keeper's own waits run on the
// fake clock.
var realClock = clock.Real()

// raceEnv is in the environment of this test binary's own processes: built
// with race, each would otherwise sleep a second before it ends.
const raceEnv = "GORACE=atexit_sleep_ms=0"

// patience bounds every wait for a real process: generous for a loaded
// host, reached only by a test that would never finish.
const patience = 2 * time.Minute

// eventually polls ok until it holds, failing the test after patience with
// the records of the test's keepers.
func eventually(t testing.TB, what string, ok func() bool) {
	t.Helper()
	for deadline := realClock.Now().Add(patience); !ok(); sleepOS(realClock, 5*time.Millisecond) {
		if !realClock.Now().Before(deadline) {
			t.Fatalf("%s did not happen; log:\n%s", what, logsOf(t))
		}
	}
}

// harnesses are the harnesses of each running test, for failure messages.
var harnesses sync.Map // testing.TB -> []*harness

func logsOf(t testing.TB) string {
	v, _ := harnesses.Load(t)
	hs, _ := v.([]*harness)
	var b strings.Builder
	for _, h := range hs {
		b.WriteString(h.logText())
	}
	return b.String()
}

// pause waits d of real time: only for showing that a real process did not
// do something.
func pause(d time.Duration) { sleepOS(realClock, d) }

// within returns a channel that delivers once d of real time has passed.
func within(d time.Duration) <-chan time.Time { return realClock.NewTimer(d).C() }

var sysProcs = proc.System()

// alive says whether the process of a service, as the keeper told of it, runs still.
func alive(p ipc.ServiceProc) bool { return stillRuns(p.PID, p.Start, p.Run) }

// stillRuns says whether the process that a keeper recorded with start and run is there still:
// by the name of its start, as the keeper itself goes. The keeper that worked the start time
// out can be another process than this one, and the two differ where the host's clock was
// set in between.
func stillRuns(pid int, start time.Time, run string) bool {
	if pid <= 0 {
		return false
	}
	i, err := sysProcs.Get(pid)
	return err == nil && i.Is(start, run)
}

// TestHelperRelay is not a test: it holds the name that the keeper starts this
// binary by as its warden (relayArg, runPlaced).
func TestHelperRelay(*testing.T) {}

// runRelay is the warden of these tests, a process of its own. It relays frames between
// the keeper (file descriptor 3) and the test, which listens on
// NESTBOX_HELPER_RELAY and plays the warden over that connection.
//
// SIGTERM is how the keeper ends a warden it replaces or gives up on, and it
// writes its last frames (an upgrade's ack) before it signals, so at SIGTERM
// they are in the socket already: the relay forwards what it holds, reads what
// is left without waiting, and ends. With NESTBOX_HELPER_IGNORE_TERM set it
// ignores SIGTERM, like a warden that hangs while it ends.
func runRelay() {
	sock := os.Getenv("NESTBOX_HELPER_RELAY")
	ignoreTerm := os.Getenv("NESTBOX_HELPER_IGNORE_TERM") != ""
	term := make(chan os.Signal, 1)
	signal.Notify(term, syscall.SIGTERM)
	keeperEnd, err := net.FileConn(os.NewFile(3, "keeper"))
	if err != nil {
		os.Exit(3)
	}
	test, err := net.Dial("unix", sock)
	if err != nil {
		os.Exit(4)
	}
	var ending atomic.Bool
	done := make(chan struct{}, 2)
	go func() { relayFromKeeper(keeperEnd, test, &ending); done <- struct{}{} }()
	go func() { _, _ = io.Copy(keeperEnd, test); done <- struct{}{} }()
	// With a mark file, it stands for a warden that does not read the link:
	// only SIGTERM ends it.
	markOnly := os.Getenv("NESTBOX_HELPER_TERM_MARK") != ""
	for {
		select {
		case <-done:
			if !markOnly {
				os.Exit(0)
			}
		case <-term:
			if mark := os.Getenv("NESTBOX_HELPER_TERM_MARK"); mark != "" {
				_ = os.WriteFile(mark, []byte("term\n"), 0o600)
			}
			if markOnly {
				os.Exit(0)
			}
			if ignoreTerm {
				continue
			}
			ending.Store(true)
			_ = keeperEnd.SetReadDeadline(realClock.Now()) // wakes relayFromKeeper's read
		}
	}
}

// relayFromKeeper copies the keeper's bytes to the test until the keeper's end
// closes or, once the relay is ending, until nothing is left in the socket.
func relayFromKeeper(keeper, test net.Conn, ending *atomic.Bool) {
	buf := make([]byte, 64<<10)
	for {
		n, err := keeper.Read(buf)
		if n > 0 {
			if _, werr := test.Write(buf[:n]); werr != nil {
				return
			}
		}
		if err == nil {
			continue
		}
		if !ending.Load() || !errors.Is(err, os.ErrDeadlineExceeded) {
			return
		}
		// Ending: read what is in the socket without waiting (one read
		// attempt per call on the non-blocking descriptor), then stop.
		_ = keeper.SetReadDeadline(time.Time{})
		sc, ok := keeper.(syscall.Conn)
		if !ok {
			return
		}
		raw, rerr := sc.SyscallConn()
		if rerr != nil {
			return
		}
		for {
			var m int
			var e error
			if cerr := raw.Read(func(fd uintptr) bool { m, e = unix.Read(int(fd), buf); return true }); cerr != nil || e != nil || m <= 0 {
				return
			}
			if _, werr := test.Write(buf[:m]); werr != nil {
				return
			}
		}
	}
}

// harnessVersion is the harness keeper's version (Config.Version), and so the
// version of its own executable, the first known-good warden.
const harnessVersion = "0.1.0-test"

// harness runs a keeper whose warden is the test itself.
type harness struct {
	t      *testing.T
	clk    *clocktest.Fake
	layout layout.Layout
	ln     *net.UnixListener
	cancel context.CancelFunc
	done   chan error
	sink   *logtest.Sink
	levels *logx.Levels
	// records reads the keeper's records: from sink in-process, from the log
	// file for a keeper run as a child process.
	records func() []logx.Record

	stopOnce sync.Once

	returned atomic.Bool // the keeper's Run returned by itself (runReturned)

	mu      sync.Mutex
	conn    net.Conn
	events  chan ipc.Message // service_state and other unsolicited messages
	pending []ipc.Message    // events seen while waiting for another one
	replys  chan ipc.Message // replies to requests (ack, output, health_reply)
	hellos  chan ipc.Message

	nextID int        // of the lines given (channel_test.go)
	deaf   sync.Mutex // held while the warden reads nothing (deafen)
}

func newLayout(t *testing.T) layout.Layout {
	t.Helper()
	// Under /tmp, on every platform: the relay socket's path must stay short.
	dir, err := os.MkdirTemp("/tmp", "nbk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeLayout(dir) })
	l := layout.Layout{Data: filepath.Join(dir, "d"), Entry: filepath.Join(dir, "e"), Home: dir, ConfigDir: filepath.Join(dir, "cfg")}
	if err := os.MkdirAll(filepath.Join(l.Data, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	return l
}

// Every start of this test binary in these tests goes through a hard link
// named nestbox, and every such link stays at its path until the run ends.
// macOS checks a program as it starts: the system policy service reads the
// file by a path the kernel gives it, and for a file with several links that
// path can be any link's, or even one link's directory joined with another
// link's name. When that path does not exist (a link removed or renamed
// meanwhile, or such a mixed path), the check fails and the system kills the
// new process with SIGKILL, whichever path started it: a warden of another
// test dies at its start. So:
//
//   - each in-process keeper starts selfLink as its warden, a link in a
//     directory of its own, and the tests' links (linkTestBinary) are made
//     from it, all named nestbox; the test binary's own name is not used
//     after the run starts, so no mixed path can carry it;
//   - a layout that holds a link is removed only after the run
//     (removeKeptLayouts), and a link is replaced only by renaming a new file
//     over it (fakeWarden.replace), never removed first.
var keptLinks struct {
	sync.Mutex
	links []string
	dirs  []string
}

// self is the run's link to this test binary (see keptLinks), made once.
var self struct {
	once      sync.Once
	dir, path string
	err       error
}

func selfLinkPath() (string, error) {
	self.once.Do(func() {
		exe, err := filepath.Abs(os.Args[0])
		if err != nil {
			self.err = err
			return
		}
		dir, err := os.MkdirTemp("/tmp", "nbkbin")
		if err != nil {
			self.err = err
			return
		}
		self.dir = dir
		p := filepath.Join(dir, "nestbox")
		if self.err = os.Link(exe, p); self.err == nil {
			self.path = p
		}
	})
	return self.path, self.err
}

// selfLink is selfLinkPath for a test.
func selfLink(t *testing.T) string {
	t.Helper()
	p, err := selfLinkPath()
	if err != nil {
		t.Fatalf("linking the test binary: %v", err)
	}
	return p
}

// linkTestBinary makes path a hard link to this test binary, kept until the
// run ends.
func linkTestBinary(path string) error {
	src, err := selfLinkPath()
	if err != nil {
		return err
	}
	if err := os.Link(src, path); err != nil {
		return err
	}
	keptLinks.Lock()
	keptLinks.links = append(keptLinks.links, path)
	keptLinks.Unlock()
	return nil
}

// removeLayout removes a test's layout directory, or leaves it until the run
// ends when it holds a link to this test binary.
func removeLayout(dir string) {
	keptLinks.Lock()
	defer keptLinks.Unlock()
	for _, l := range keptLinks.links {
		if strings.HasPrefix(l, dir+string(filepath.Separator)) {
			keptLinks.dirs = append(keptLinks.dirs, dir)
			return
		}
	}
	os.RemoveAll(dir)
}

// removeKeptLayouts removes the layouts left by removeLayout and the run's
// link to this test binary, once no test runs.
func removeKeptLayouts() {
	keptLinks.Lock()
	defer keptLinks.Unlock()
	for _, d := range keptLinks.dirs {
		os.RemoveAll(d)
	}
	keptLinks.dirs = nil
	if self.dir != "" {
		os.RemoveAll(self.dir)
	}
}

func startHarness(t *testing.T, l layout.Layout) *harness {
	t.Helper()
	return startHarnessWith(t, l, nil)
}

// startHarnessWith is startHarness with tweak applied to the keeper's Config
// (its version, its timer scale) before the keeper starts.
func startHarnessWith(t *testing.T, l layout.Layout, tweak func(*Config)) *harness {
	t.Helper()
	h := newHarness(t, l)
	h.clk = clocktest.New(time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC))
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	cfg := Config{
		Layout: l, Clock: h.clk, WardenExe: selfLink(t),
		WardenArgs: []string{relayArg},
		WardenEnv:  []string{"NESTBOX_HELPER_RELAY=" + h.ln.Addr().String(), "HOME=" + l.Home, "PATH=/usr/bin:/bin", raceEnv},
		Version:    harnessVersion, Log: logx.New(h.sink, h.clk, h.levels, "keeper"), Levels: h.levels,
		// A real exec would replace the test process: an in-process keeper
		// that tries one fails the test, unless the test sets its own.
		Exec: func(argv0 string, argv, envv []string) error {
			t.Errorf("the keeper tried to exec %s %q; this test does not expect it", argv0, argv)
			return errors.New("exec is not expected in this test")
		},
		// Likewise an exit (the watch on a new keeper's health).
		Exit: func(code int) { t.Errorf("the keeper tried to exit with %d; this test does not expect it", code) },
	}
	if tweak != nil {
		tweak(&cfg)
	}
	go func() { h.done <- Run(ctx, cfg) }()
	go h.passLock()
	t.Cleanup(h.stop)
	return h
}

// passLock moves the fake clock while the keeper waits for its lock. The
// lock wait runs on the keeper's clock, and in a test process that starts
// processes all the time a lock just released can stay held for a moment by
// a child that has not yet started its program.
//
// It moves the clock only to a timer due within lockRetryAtMost, the lock
// wait's own retry: a keeper that took its lock between this loop's check of
// the log and its move has armed only longer timers (the watch on health, the
// wait for the warden), and moving the clock then would shift every deadline
// a test measures from the keeper's start.
func (h *harness) passLock() {
	for len(h.findRecords("keeper.start", nil)) == 0 && len(h.findRecords("keeper.lock", nil)) == 0 {
		if next, ok := h.clk.Next(); ok && next.Sub(h.clk.Now()) <= lockRetryAtMost {
			h.clk.AdvanceTo(next)
		}
		pause(time.Millisecond)
	}
}

// lockRetryAtMost bounds the wait between two tries of the keeper's lock.
const lockRetryAtMost = 10 * time.Millisecond

// newHarness listens for the relay and reads its messages.
func newHarness(t *testing.T, l layout.Layout) *harness {
	t.Helper()
	sock := filepath.Join(filepath.Dir(l.Data), "relay.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: sock, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		t: t, layout: l, ln: ln, done: make(chan error, 1), sink: &logtest.Sink{}, levels: logx.NewLevels(),
		events: make(chan ipc.Message, 256), replys: make(chan ipc.Message, 64), hellos: make(chan ipc.Message, 8),
	}
	h.records = h.sink.Records
	v, _ := harnesses.Load(t)
	hs, _ := v.([]*harness)
	harnesses.Store(t, append(hs, h))
	t.Cleanup(func() { harnesses.Delete(t) })
	go h.acceptLoop()
	return h
}

// runReturned waits for the in-process keeper's Run to return (after a test's
// Config.Exec returned) and gives its result; stop finds it again.
func (h *harness) runReturned() error {
	h.t.Helper()
	select {
	case err := <-h.done:
		h.done <- err
		h.returned.Store(true)
		return err
	case <-within(patience):
		h.t.Fatalf("the keeper's Run did not return; log:\n%s", h.logText())
	}
	return nil
}

func (h *harness) acceptLoop() {
	for {
		c, err := h.ln.Accept()
		if err != nil {
			return
		}
		h.mu.Lock()
		h.conn = c
		h.mu.Unlock()
		go h.readLoop(c)
	}
}

func (h *harness) readLoop(c net.Conn) {
	for {
		h.deaf.Lock()
		h.deaf.Unlock() //nolint:staticcheck // passed only while the warden reads
		m, err := ipc.ReadMessage(c)
		if err != nil {
			return
		}
		switch m.Type {
		case ipc.TypeHello:
			h.hellos <- m
		case ipc.TypeAck, ipc.TypeOutput, ipc.TypeHealthReply:
			h.replys <- m
		default:
			if m.Type == ipc.TypeChannelOut { // as the warden says it, to a keeper that may be gone
				_ = ipc.WriteMessage(c, ipc.Message{Type: ipc.TypeChannelTaken, Service: m.Service, Lines: 1})
			}
			h.events <- m
		}
	}
}

// deafen makes the warden read nothing until the returned function is called.
func (h *harness) deafen() (hear func()) {
	h.deaf.Lock()
	return h.deaf.Unlock
}

// waitNewWarden ends the warden and does do before the next one says its hello.
func (h *harness) waitNewWarden(do func()) {
	h.t.Helper()
	h.endWarden()
	h.waitRecord("warden.exit", nil)
	do()
}

// stop stops the keeper. Its shutdown grace runs on the fake clock, so the
// clock is moved past it while the keeper still stops.
func (h *harness) stop() {
	h.stopOnce.Do(func() {
		h.cancel()
		deadline := within(patience)
	wait:
		for {
			select {
			case err := <-h.done:
				h.done <- err
				break wait
			case <-within(100 * time.Millisecond):
				if h.clk != nil {
					h.clk.Advance(keeperShutdownGrace)
				}
			case <-deadline:
				h.t.Error("keeper did not stop in time")
				break wait
			}
		}
		h.ln.Close()
		if h.returned.Load() {
			// Run returned by itself (a test's Exec): if it did so without
			// stopping what it ran (a bug), nothing outlives the test.
			killLeftoversOf(h.layout)
		}
	})
}

// stopAfter is stop for a test that needs what a process of the keeper does at its end:
// it writes mark then, and no time passes for the keeper before. Under stop the
// shutdown grace is over within moments, and a slow process is killed on the way.
func (h *harness) stopAfter(mark string) {
	h.t.Helper()
	h.cancel()
	eventually(h.t, filepath.Base(mark)+", written at the stop,", func() bool { _, err := os.Stat(mark); return err == nil })
	h.stop()
}

// killLeftoversOf ends whatever the state file says still runs, by the
// keeper's own leftover rule.
func killLeftoversOf(l layout.Layout) {
	if st, err := statefile.Load(l.KeeperFile()); err == nil {
		k := newKeeper(Config{Layout: l})
		k.st = st
		k.killLeftovers()
	}
}

// logText is the keeper's records, one per line, for a failure message.
func (h *harness) logText() string {
	var b strings.Builder
	for _, r := range h.records() {
		b.Write(logx.Encode(r))
		b.WriteByte('\n')
	}
	return b.String()
}

// hello waits for the keeper's hello and answers it as the warden.
func (h *harness) hello() ipc.Message {
	h.t.Helper()
	m := h.keeperHello()
	h.send(ipc.Message{Type: ipc.TypeHello, Versions: []int{ipc.ProtocolVersion}, Program: "warden", Version: "test"})
	return m
}

func (h *harness) send(m ipc.Message) {
	h.t.Helper()
	h.mu.Lock()
	c := h.conn
	h.mu.Unlock()
	if c == nil {
		h.t.Fatal("no warden connection")
	}
	noteReporting(m.Specs)
	if err := ipc.WriteMessage(c, m); err != nil {
		h.t.Fatal(err)
	}
}

// declared says whether a refusal may have the code: one of ipc's, or one that a
// refused switch has.
func declared(code string) bool {
	return ipc.Refusal(code) || slices.Contains([]string{switchlog.CodeRunning, switchlog.CodeNotRecorded, switchlog.CodeFileRefused,
		switchlog.CodeNoSpace}, code)
}

func (h *harness) request(m ipc.Message) ipc.Message {
	h.t.Helper()
	h.send(m)
	deadline := within(patience)
	for {
		select {
		case r := <-h.replys:
			if r.ID != m.ID { // an earlier request's ack (set_state is sent without waiting)
				continue
			}
			if r.Refused() && !declared(r.Code) {
				h.t.Errorf("%s is refused with the code %q, which is not declared: %s", m.Type, r.Code, r.Error)
			}
			return r
		case <-deadline:
			h.t.Fatalf("no reply to %s; log:\n%s", m.Type, h.logText())
		}
	}
}

// setState sends the desired state, with the folders disabled, without waiting
// for its ack.
func (h *harness) setState(id string, specs []ipc.LaunchSpec, disabled []string, holds ...ipc.Hold) {
	h.t.Helper()
	var off []ipc.Service
	for _, short := range disabled {
		off = append(off, ipc.Folder(short))
	}
	h.send(ipc.Message{Type: ipc.TypeSetState, ID: id, Specs: specs, Disabled: off, Holds: holds})
}

// startAll sends specs of folders new to the keeper and waits until each
// runs: the keeper spaces their first starts keeperStartSpacing apart, on the
// fake clock.
func (h *harness) startAll(id string, specs ...ipc.LaunchSpec) []ipc.ServiceProc {
	h.t.Helper()
	h.setState(id, specs, nil)
	// Each service sets its own timer: the clock moves once all are set, since one set
	// later would count from the time that it was moved to.
	for _, sp := range specs[1:] {
		h.waitStateOf(sp.Service, ipc.StateStarting)
	}
	var out []ipc.ServiceProc
	for i, sp := range specs {
		if i > 0 {
			h.clk.Advance(keeperStartSpacing)
		}
		out = append(out, h.waitStateOf(sp.Service, ipc.StateRunning))
	}
	return out
}

// waitState waits for a service_state of folder in state. Events of other
// folders are kept for later waits: two folders' supervisors report in any
// order. A service of idleTrap that runs can be interrupted then (waitTrap).
func (h *harness) waitState(folder, state string) ipc.ServiceProc {
	h.t.Helper()
	return h.waitStateOf(ipc.Folder(folder), state)
}

// waitStateOf is waitState for the service svc.
func (h *harness) waitStateOf(svc ipc.Service, state string) ipc.ServiceProc {
	h.t.Helper()
	m := h.waitFor(svc.Kind+" "+svc.Name+"/"+state+" state", func(m ipc.Message) bool {
		return m.Type == ipc.TypeServiceState && m.Proc != nil && m.Proc.Service == svc && m.Proc.State == state
	})
	return *m.Proc
}

// waitRun waits until the service of sp runs with the spec sp. Another state `running`
// of it can come before: the keeper answers a warden's hello with all that runs, so
// what started before it took the hello is told twice.
func (h *harness) waitRun(sp ipc.LaunchSpec) {
	h.t.Helper()
	h.waitFor(sp.Service.Kind+" "+sp.Service.Name+" running with the spec "+sp.SpecID, func(m ipc.Message) bool {
		return m.Type == ipc.TypeServiceState && m.Proc != nil && m.Proc.Service == sp.Service && m.Proc.State == ipc.StateRunning && m.Proc.SpecID == sp.SpecID
	})
}

// waitMsg waits for a message of type typ; others are kept for later waits.
func (h *harness) waitMsg(typ string) ipc.Message {
	h.t.Helper()
	return h.waitFor(typ+" message", func(m ipc.Message) bool { return m.Type == typ })
}

func (h *harness) waitFor(what string, match func(ipc.Message) bool) ipc.Message {
	h.t.Helper()
	m := h.nextOf(what, match)
	h.waitTrap(m)
	return m
}

func (h *harness) nextOf(what string, match func(ipc.Message) bool) ipc.Message {
	h.t.Helper()
	for i, m := range h.pending {
		if match(m) {
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			return m
		}
	}
	deadline := within(patience)
	for {
		select {
		case m := <-h.events:
			if match(m) {
				return m
			}
			h.pending = append(h.pending, m)
		case <-deadline:
			h.t.Fatalf("no %s; log:\n%s", what, h.logText())
		}
	}
}

func (h *harness) drainEvents() {
	h.pending = nil
	for {
		select {
		case <-h.events:
		default:
			return
		}
	}
}

// noState fails if a service_state of folder in state arrives within d of
// real time; other events are kept.
func (h *harness) noState(folder, state string, d time.Duration) {
	h.t.Helper()
	if n := h.countStates(folder, state, d); n != 0 {
		h.t.Fatalf("%d %s/%s states, want none", n, folder, state)
	}
}

// countStates counts the service_states of folder in state that arrive within
// d of real time (each running one is a launch), keeping the other events.
func (h *harness) countStates(folder, state string, d time.Duration) int {
	n := 0
	for i := 0; i < len(h.pending); i++ {
		if m := h.pending[i]; m.Type == ipc.TypeServiceState && m.Proc.Service == ipc.Folder(folder) && m.Proc.State == state {
			n++
			h.pending = append(h.pending[:i], h.pending[i+1:]...)
			i--
		}
	}
	end := within(d)
	for {
		select {
		case m := <-h.events:
			if m.Type == ipc.TypeServiceState && m.Proc != nil && m.Proc.Service == ipc.Folder(folder) && m.Proc.State == state {
				n++
			} else {
				h.pending = append(h.pending, m)
			}
		case <-end:
			return n
		}
	}
}

// keeperHello waits for the keeper's hello on a new warden connection,
// leaves it unanswered and returns it.
func (h *harness) keeperHello() ipc.Message {
	h.t.Helper()
	select {
	case m := <-h.hellos:
		return m
	case <-within(patience):
		h.t.Fatalf("no hello from the keeper; log:\n%s", h.logText())
	}
	return ipc.Message{}
}

// sayHello answers as program of version on the current connection.
func (h *harness) sayHello(program, version string) {
	h.t.Helper()
	h.send(ipc.Message{Type: ipc.TypeHello, Versions: []int{ipc.ProtocolVersion}, Program: program, Version: version})
}

// endWarden makes the warden behind the harness's current connection end (the
// relay exits when its link to the test closes).
func (h *harness) endWarden() {
	h.mu.Lock()
	c := h.conn
	h.mu.Unlock()
	c.Close()
}

// stillWaiting fails unless n timers of the fake clock are waiting: a timer
// that has fired is no longer counted, so this shows, without waiting any
// real time, that a wait has not ended.
func (h *harness) stillWaiting(n int, what string) {
	h.t.Helper()
	if got := h.clk.Waiters(); got != n {
		h.t.Fatalf("%s: %d timers waiting, want %d; log:\n%s", what, got, n, h.logText())
	}
}

// findRecords returns the keeper's records of op that satisfy ok (nil: all).
func (h *harness) findRecords(op string, ok func(logx.Record) bool) []logx.Record {
	var out []logx.Record
	for _, r := range h.records() {
		if r.Op == op && (ok == nil || ok(r)) {
			out = append(out, r)
		}
	}
	return out
}

// waitRecord waits for a keeper record of op that satisfies ok and returns
// it.
func (h *harness) waitRecord(op string, ok func(logx.Record) bool) logx.Record {
	h.t.Helper()
	var found []logx.Record
	for deadline := realClock.Now().Add(patience); ; sleepOS(realClock, 5*time.Millisecond) {
		if found = h.findRecords(op, ok); len(found) > 0 {
			return found[0]
		}
		if !realClock.Now().Before(deadline) {
			h.t.Fatalf("no %s record; log:\n%s", op, h.logText())
		}
	}
}

// attrs matches a record whose attributes have the given values.
func attrs(kv ...string) func(logx.Record) bool {
	return func(r logx.Record) bool {
		for i := 0; i+1 < len(kv); i += 2 {
			if r.Attr(kv[i]) != kv[i+1] {
				return false
			}
		}
		return true
	}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func shSpec(folder, script string) ipc.LaunchSpec {
	return ipc.LaunchSpec{
		Service: ipc.Folder(folder), Exe: "/bin/sh", Args: []string{"-c", script}, Cwd: "/",
		Env: []string{"PATH=/usr/bin:/bin", trapsEnv + "=" + trapsDir()}, Restart: ipc.DefaultRestart(), StopGrace: ipc.Duration(ipc.StopGrace),
	}.WithID()
}

// putJSON writes what a test finds on the disk, without the flush to the disk
// of the program's own writes, which takes longer than most of a test.
func putJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err == nil {
		err = putFile(path, string(b))
	}
	if err != nil {
		t.Fatal(err)
	}
}

// putFile writes text to path, with its folder.
func putFile(path, text string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(text), 0o600)
}

// resolved is path with its links resolved, as the keeper records it.
func resolved(t *testing.T, path string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(path)
	if err == nil {
		r, err = filepath.Abs(r) // the test binary may be run by a relative path
	}
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// ownExe is the harness keeper's own executable, resolved.
func ownExe(t *testing.T) string { t.Helper(); return resolved(t, selfLink(t)) }

func readState(t *testing.T, l layout.Layout) statefile.State {
	t.Helper()
	st, err := statefile.Load(l.KeeperFile())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func writeState(t *testing.T, l layout.Layout, st statefile.State) {
	t.Helper()
	noteReporting(st.Desired.Specs)
	putJSON(t, l.KeeperFile(), statefile.ToFile(st))
}

// waitStateFile waits until the keeper's state file satisfies ok.
func waitStateFile(t *testing.T, l layout.Layout, what string, ok func(statefile.State) bool) statefile.State {
	t.Helper()
	var st statefile.State
	for deadline := realClock.Now().Add(patience); realClock.Now().Before(deadline); sleepOS(realClock, 5*time.Millisecond) {
		if s, err := statefile.Load(l.KeeperFile()); err == nil {
			st = s
			if ok(st) {
				return st
			}
		}
	}
	b, _ := json.MarshalIndent(statefile.ToFile(st), "", "  ")
	t.Fatalf("state file never had %s:\n%s", what, b)
	return st
}

func mustAlive(t *testing.T, what string, ps ...ipc.ServiceProc) {
	t.Helper()
	for _, p := range ps {
		if !alive(p) {
			t.Fatalf("%s: service %s (pid %d) is gone", what, p.Name, p.PID)
		}
	}
}

// writeExecutable writes an executable file with mode set explicitly, so the
// test does not depend on the umask: the keeper refuses a warden file
// writable by group or others, and a umask of 002 would make it so.
func writeExecutable(t *testing.T, path string, content []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, content, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

// idle is the waiting loop of the service scripts: a background sleep the shell
// waits for, so SIGINT runs the trap at once while the script starts a process
// only once a second (many services run at a time, and the host is shared
// with other tests). The trap ends the sleep, which a shell's background
// command would otherwise outlive, as it ignores SIGINT. The loop ends 20 s
// after the keeper is gone, for a run of the tests that was killed; the keeper
// that starts next in a test ends the service long before.
//
// Once the trap is set the script says so, by a file with its pid as the name
// (waitTrap): a shell can pass over a SIGINT that comes before.
const (
	idleTrap = "trap 'kill $! 2>/dev/null; exit 0' INT; " + sayTrap
	sayTrap  = `echo > "$` + trapsEnv + `/$$"; `
	idle     = "n=0; while [ $n -lt 20 ]; do kill -0 $PPID 2>/dev/null || n=$((n+1)); sleep 1 & wait $!; done"
)

// trapsEnv names the run's folder in which the services say that their trap is set.
const trapsEnv = "NBK_TRAPS"

// trapsDir is that folder, made once in a run; removeKeptLayouts removes it.
var trapsDir = sync.OnceValue(func() string {
	dir, err := os.MkdirTemp("/tmp", "nbktraps")
	if err != nil {
		panic(err)
	}
	keptLinks.Lock()
	keptLinks.dirs = append(keptLinks.dirs, dir)
	keptLinks.Unlock()
	return dir
})

// reporting are the IDs of the specs given to a keeper whose script says that
// its trap is set.
var reporting sync.Map // string -> true

func noteReporting(specs []ipc.LaunchSpec) {
	for _, sp := range specs {
		if slices.ContainsFunc(sp.Args, func(a string) bool { return strings.Contains(a, sayTrap) }) {
			reporting.Store(sp.SpecID, true)
		}
	}
}

// waitTrap waits, where m tells of a service that runs and says when its trap is
// set, until it is set or the service has ended. A stop sent before can be passed
// over, and the keeper then kills the service only after the stop grace, which
// never ends on a clock that stands still.
func (h *harness) waitTrap(m ipc.Message) {
	h.t.Helper()
	if m.Type != ipc.TypeServiceState || m.Proc == nil || m.Proc.State != ipc.StateRunning {
		return
	}
	if _, says := reporting.Load(m.Proc.SpecID); !says {
		return
	}
	file := filepath.Join(trapsDir(), itoa(m.Proc.PID))
	eventually(h.t, "the trap of service "+m.Proc.Name, func() bool {
		// A file from long before is of another process that had the pid.
		i, err := os.Stat(file)
		return err == nil && i.ModTime().After(m.Proc.Start.Add(-time.Second)) || !alive(*m.Proc)
	})
}

// sleepy runs until SIGINT, like a service stopped with Ctrl+C.
const sleepy = idleTrap + idle

// launchLog is a service script that installs its SIGINT trap, then appends its
// tag to a file, so the file lists every launch in order and a tag in it means
// the service is ready to be stopped, also for a test that heard of no start.
func launchLog(file, tag string) string {
	return idleTrap + "echo " + tag + " >> " + file + "; " + idle
}

// waitLaunches waits until the launch file holds n tags.
func waitLaunches(t *testing.T, file string, n int) {
	t.Helper()
	eventually(t, "launch "+itoa(n)+" in "+file, func() bool { return len(readLaunches(t, file)) >= n })
}

func readLaunches(t *testing.T, file string) []string {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Fields(string(b))
}
