package keeper

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

// TestMain lets this test binary run as a keeper when it is started the way
// the system service definition starts nestbox, "<exe> keeper", with helperKeeperEnv
// set (runHelperKeeper): a switch of versions replaces the
// keeper process by exec, so its tests run the keeper as a child process.
// A test only ever starts this binary by a link named nestbox, and a process
// named so has a role or exits at once (runPlaced): it must never run the test
// suite itself, which would start the next one.
//
// The test binary is the known-good warden and the new version's keeper (as
// hard links, keptLinks), and the keeper refuses an executable writable by group or
// others: its mode is set here, so a umask of 002 at build time does not make
// the switches fail.
func TestMain(m *testing.M) {
	if isPlaced() {
		os.Exit(runPlaced())
	}
	if fi, err := os.Stat(os.Args[0]); err == nil && fi.Mode().Perm()&0o022 != 0 {
		if err := os.Chmod(os.Args[0], fi.Mode().Perm()&^0o022); err != nil {
			fmt.Fprintf(os.Stderr, "making the test binary writable by its owner only: %v\n", err)
			os.Exit(2)
		}
	}
	// Made before any test runs: from here on only links start it.
	if _, err := selfLinkPath(); err != nil {
		fmt.Fprintf(os.Stderr, "linking the test binary: %v\n", err)
		os.Exit(2)
	}
	keepGivenFiles()
	limitParallel()
	code := m.Run()
	removeKeptLayouts()
	os.Exit(code)
}

// keepGivenFiles has no program that a test starts inherit what this process was given
// open beside its three files: whoever runs the tests, a build host's runner for one,
// can have left a file open to them, and the tests judge what the keeper leaves open.
func keepGivenFiles() {
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		return
	}
	for _, f := range fds {
		if fd, err := strconv.Atoi(f.Name()); err == nil && fd > 2 {
			syscall.CloseOnExec(fd)
		}
	}
}

// isPlaced says whether this process was started by a link that a test placed,
// by the name it was called by or by the file it runs.
func isPlaced() bool {
	exe, _ := os.Executable()
	return filepath.Base(os.Args[0]) == "nestbox" || filepath.Base(exe) == "nestbox"
}

// runPlaced is a process that a test started, in the role its arguments and its
// environment give it: the relay as a warden, the helper keeper, or another
// version's `nestbox switch`. With any others it says what they were and exits
// with status 3. It ends when the test that started it is gone.
func runPlaced() int {
	endWithParent()
	placedWarden()
	args := os.Args[1:]
	switch {
	case slices.Equal(args, []string{relayArg}) && os.Getenv("NESTBOX_HELPER_RELAY") != "":
		runRelay()
		return 0
	case slices.Equal(args, []string{"keeper"}) && os.Getenv(helperKeeperEnv) != "":
		return runHelperKeeper()
	case len(args) > 0 && args[0] == "switch":
		return standIn()
	}
	fmt.Fprintf(os.Stderr, "%s was started with the arguments %q and no role in its environment: not running the tests\n", os.Args[0], args)
	return 3
}

// endWithParent ends this process once the one that started it is gone, which a
// test binary that was killed or timed out is: a keeper first stops what it
// runs. A keeper that replaces its program keeps its parent.
func endWithParent() {
	const look, grace = 200 * time.Millisecond, 10 * time.Second
	parent := os.Getppid()
	go func() {
		for parent > 1 && os.Getppid() == parent {
			sleepOS(realClock, look)
		}
		_ = syscall.Kill(os.Getpid(), syscall.SIGTERM)
		sleepOS(realClock, grace)
		os.Exit(4)
	}()
}

// testParallel is how many of these tests run at once unless -test.parallel
// says otherwise. They mostly wait for processes, but each starts many, and
// the other packages' tests run on the same host at the same time: more at
// once makes this package little faster and the others slower.
const testParallel = 6

func limitParallel() {
	flag.Parse()
	set := false
	flag.Visit(func(f *flag.Flag) { set = set || f.Name == "test.parallel" })
	if !set {
		_ = flag.Set("test.parallel", strconv.Itoa(testParallel))
	}
}

// placedWarden runs this test binary as a new version's file placed by a
// test (placeWarden: a hard link at <data>/versions/nestbox/<ver>/nestbox,
// so macOS, which checks a newly written executable at its first run, has
// nothing new to check). The run's own link (selfLink) is named nestbox too:
// with no mode file beside it, it goes on as the relay or the helper keeper. It notes each start in launches beside it, then does
// what the mode file beside it says: "exit" exits at once (status 7); anything else goes on as the
// test relay or the helper keeper, as the arguments say.
func placedWarden() {
	if filepath.Base(os.Args[0]) != "nestbox" {
		return
	}
	d := filepath.Dir(os.Args[0])
	mode, _ := os.ReadFile(filepath.Join(d, "mode"))
	m := strings.TrimSpace(string(mode))
	if f, err := os.OpenFile(filepath.Join(d, "launches"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintln(f, filepath.Base(d))
		f.Close()
	}
	if m == "exit" {
		os.Exit(7)
	}
}

const helperKeeperEnv = "NESTBOX_HELPER_KEEPER"

// relayArg is the one argument a keeper starts the test's relay with, its
// warden; TestHelperRelay is that relay's place among the tests.
const relayArg = "-test.run=^TestHelperRelay$"

// helperKeeperConf is a child keeper's setup, as JSON in helperKeeperEnv. The
// keeper's exec keeps its environment, so a new keeper is set up the same way.
type helperKeeperConf struct {
	Data, Entry, Home, ConfigDir string
	Relay                        string // the test's relay socket, for the warden (TestHelperRelay)
	Version                      string // the keeper's version, unless its path names one (versionOfPath)
	Clock                        string // the file that moves its clock (steeredClock); "" for the real one
	Starts                       string // each keeper start appends "<pid> <version>" here
}

// runHelperKeeper is the keeper role (its own executable as the warden, Run
// until SIGTERM or SIGINT, exit 1 on an error), with the test relay as the
// warden, the clock that its setup names and its records in keeper.jsonl.
func runHelperKeeper() int {
	var c helperKeeperConf
	if err := json.Unmarshal([]byte(os.Getenv(helperKeeperEnv)), &c); err != nil {
		fmt.Fprintf(os.Stderr, "helper keeper: %v\n", err)
		return 2
	}
	l := layout.Layout{Data: c.Data, Entry: c.Entry, Home: c.Home, ConfigDir: c.ConfigDir}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper keeper: %v\n", err)
		return 1
	}
	ver := c.Version
	if v, ok := versionOfPath(l, exe); ok {
		ver = v
	}
	if f, err := os.OpenFile(c.Starts, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
		fmt.Fprintf(f, "%d %s\n", os.Getpid(), ver)
		f.Close()
	}
	sink, err := logx.OpenFile(l.KeeperLog(), clock.Real(), 0)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper keeper: %v\n", err)
		return 1
	}
	defer sink.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	clk := realClock
	if c.Clock != "" {
		clk = steeredClock(c.Clock)
	}
	err = Run(ctx, Config{Layout: l, Clock: clk, WardenExe: exe, WardenArgs: []string{relayArg},
		WardenEnv: []string{"NESTBOX_HELPER_RELAY=" + c.Relay, "HOME=" + c.Home, "PATH=/usr/bin:/bin", raceEnv},
		Version:   ver, Log: logx.New(sink, clock.Real(), nil, "keeper")})
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper keeper: %v\n", err)
		return 1
	}
	return 0
}

// versionOfPath is the version a link to this test binary stands for: ver
// when it is <data>/versions/nestbox/<ver>/nestbox (a real build has its
// version compiled in).
func versionOfPath(l layout.Layout, exe string) (string, bool) {
	abs, err := filepath.Abs(exe)
	if err != nil || filepath.Base(abs) != "nestbox" {
		return "", false
	}
	dir := filepath.Dir(abs)
	root, err1 := filepath.EvalSymlinks(filepath.Dir(dir))
	want, err2 := filepath.EvalSymlinks(l.NestboxVersions())
	if err1 != nil || err2 != nil || root != want {
		return "", false
	}
	return filepath.Base(dir), true
}

// systemService stands in for launchd or systemd: it starts "bin/nestbox keeper"
// in a process group of its own, as a system service runs, and the test starts it
// again after it exits (KeepAlive, Restart=always).
type systemService struct {
	t   *testing.T
	l   layout.Layout
	env []string
	out io.Writer

	mu  sync.Mutex
	run *systemServiceRun // the latest keeper process
}

type systemServiceRun struct {
	cmd  *exec.Cmd
	done chan struct{} // closed when the process has exited
	err  error         // its exit, once done
}

// start starts bin/nestbox keeper and returns its pid.
func (s *systemService) start() int {
	s.t.Helper()
	cmd := exec.Command(s.l.Bin(), "keeper")
	cmd.Env = s.env
	cmd.Stdout, cmd.Stderr = s.out, s.out
	cmd.SysProcAttr = proc.NewGroup(nil)
	if err := cmd.Start(); err != nil {
		s.t.Fatal(err)
	}
	r := &systemServiceRun{cmd: cmd, done: make(chan struct{})}
	go func() { r.err = cmd.Wait(); close(r.done) }()
	s.mu.Lock()
	s.run = r
	s.mu.Unlock()
	return cmd.Process.Pid
}

func (s *systemService) latest() *systemServiceRun {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.run
}

// pid is the latest keeper process's pid.
func (s *systemService) pid() int {
	if r := s.latest(); r != nil {
		return r.cmd.Process.Pid
	}
	return 0
}

// kill sends SIGKILL to the latest keeper process through its process
// handle, which signals nothing once the process is reaped (its pid may be
// another program's by then).
func (s *systemService) kill() error {
	r := s.latest()
	if r == nil {
		return errors.New("no keeper process was started")
	}
	return r.cmd.Process.Kill()
}

// running says whether the latest keeper process has not exited.
func (s *systemService) running() bool {
	r := s.latest()
	if r == nil {
		return false
	}
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

// waitExit waits for the latest keeper process to exit and returns how.
func (s *systemService) waitExit() error {
	s.t.Helper()
	r := s.latest()
	if r == nil {
		s.t.Fatal("no keeper process was started")
	}
	select {
	case <-r.done:
		return r.err
	case <-within(patience):
		s.t.Fatal("the keeper process did not exit")
	}
	return nil
}

// stop ends the latest keeper process the way the system service manager stops it
// (SIGTERM; if it is still there after patience, the test fails and kills its
// group) and returns how it exited, then ends whatever the state file says is
// still running (the keeper's own leftover rule), so no process outlives the
// test.
func (s *systemService) stop() error {
	var err error
	if r := s.latest(); r != nil {
		select {
		case <-r.done:
		default:
			_ = r.cmd.Process.Signal(syscall.SIGTERM)
			deadline := within(patience)
		wait:
			for {
				select {
				case <-r.done:
					break wait
				case <-within(100 * time.Millisecond):
					// Its shutdown grace runs on the clock that stands still (harness.stop).
					if err := moveClock(s.l, keeperShutdownGrace); err != nil {
						s.t.Error(err)
					}
				case <-deadline:
					s.t.Error("the keeper did not stop in time; killing its group")
					_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
					<-r.done
					break wait
				}
			}
			err = r.err
		}
	}
	killLeftoversOf(s.l)
	return err
}

// exitCode is the exit status in a process's exit (0 for none, -1 for a
// signal).
func exitCode(err error) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	if err != nil {
		return -1
	}
	return 0
}

// steeredClock is a child keeper's clock. It stands still, so that no wait of the keeper ends
// because the test, which plays its warden, or the host is slow; it goes on by what the test
// passes (harness.pass), a second for each byte of the file at path. The keeper that takes the
// place of this one starts where this one stands, or later. Only a wait of up to shortWait, for
// a lock or a busy file to be tried again, ends by itself.
func steeredClock(path string) clock.Clock {
	passed := func() time.Duration {
		fi, err := os.Stat(path)
		if err != nil {
			return 0
		}
		return time.Duration(fi.Size()) * time.Second
	}
	before := passed()
	clk := clocktest.New(realClock.Now().Add(before))
	go func() {
		for {
			sleepOS(realClock, time.Millisecond)
			if next, ok := clk.Next(); ok && next.Sub(clk.Now()) <= shortWait {
				clk.AdvanceTo(next)
			}
			if now := passed(); now > before {
				clk.Advance(now - before)
				before = now
			}
		}
	}()
	return clk
}

const shortWait = 100 * time.Millisecond

// clockFile moves the clocks of the child keepers on l.
func clockFile(l layout.Layout) string { return filepath.Join(l.Home, "clock") }

// pass moves the clock of the child keeper by d, whole seconds.
func (h *harness) pass(d time.Duration) {
	h.t.Helper()
	if err := moveClock(h.layout, d); err != nil {
		h.t.Fatal(err)
	}
}

func moveClock(l layout.Layout, d time.Duration) error {
	f, err := os.OpenFile(clockFile(l), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(make([]byte, d/time.Second))
	return errors.Join(err, f.Close())
}

// startChildHarness runs the keeper as a child process, started by a system service
// stand-in through bin/nestbox, a link to this test binary: the known-good
// keeper, version harnessVersion. The test plays its warden through the relay,
// as with startHarness; the harness has no fake clock of its own (the child keeper's
// goes on by pass) and reads the keeper's records from its log file.
func startChildHarness(t *testing.T, l layout.Layout) (*harness, *systemService) {
	t.Helper()
	h := newHarness(t, l)
	h.records = func() []logx.Record { return readLogFile(l.KeeperLog()) }
	if err := os.MkdirAll(filepath.Dir(l.Bin()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(selfLink(t), l.Bin()); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(helperKeeperConf{Data: l.Data, Entry: l.Entry, Home: l.Home, ConfigDir: l.ConfigDir, Relay: h.ln.Addr().String(),
		Version: harnessVersion, Clock: clockFile(l), Starts: keeperStartsFile(l)})
	if err != nil {
		t.Fatal(err)
	}
	svc := &systemService{t: t, l: l, out: io.Discard, env: []string{helperKeeperEnv + "=" + string(b), "HOME=" + l.Home, "PATH=/usr/bin:/bin", raceEnv}}
	h.cancel = func() { h.done <- svc.stop() }
	t.Cleanup(h.stop)
	svc.start()
	return h, svc
}

// readLogFile reads the records of a keeper's log file.
func readLogFile(path string) []logx.Record {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []logx.Record
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for sc.Scan() {
		if r, err := logx.Decode(sc.Bytes()); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// keeperStartsFile is where child keepers note each start (helperKeeperConf).
func keeperStartsFile(l layout.Layout) string { return filepath.Join(l.Home, "keeper-starts") }

// keeperStarts lists the child keepers' starts, "<pid> <version>" each.
func keeperStarts(t *testing.T, l layout.Layout) []string {
	t.Helper()
	b, err := os.ReadFile(keeperStartsFile(l))
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}
