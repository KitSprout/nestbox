package extension

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/coretest/extdir"
	"nestbox/internal/manifest"
	"nestbox/internal/proc"
)

// fifo is a named pipe a program tells the test something through: line gives
// its next line, once there is one. It is open for both ways from the start, so
// that neither end waits for the other to open it.
func fifo(t *testing.T) (path string, line func() string) {
	t.Helper()
	path = filepath.Join(t.TempDir(), "said")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Skip(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	return path, reading(t, f)
}

// reading gives the lines of f one by one, each once it is there.
func reading(t *testing.T, f *os.File) func() string {
	r := bufio.NewReader(f)
	return func() string {
		t.Helper()
		s, err := r.ReadString('\n')
		if err != nil {
			t.Fatalf("after %q: %v", s, err)
		}
		return strings.TrimSuffix(s, "\n")
	}
}

// shell is a run of body with /bin/sh as the program of an extension's command,
// apart, on a clock that stands still until the test moves it.
func shell(t *testing.T, body string) (Run, *clocktest.Fake) {
	t.Helper()
	dir := t.TempDir()
	m := extdir.Head("demo", "1.0.0", "b") + `, "commands": [
		{"name": "go", "kind": "query", "brief": "b", "run": ["sh"]}]}`
	if err := os.WriteFile(filepath.Join(dir, manifest.File), []byte(m), 0o600); err != nil {
		t.Fatal(err)
	}
	r := run(install(t, "demo", dir, nil), "go", manifest.Values{})
	clk := clocktest.New(time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC))
	r.Command.Run, r.Clock = []string{"/bin/sh", "-c", body}, clk
	return r, clk
}

// said is a pipe a program tells the test something with: next gives its next
// line, once there is one.
func said(t *testing.T) (w *os.File, next func() string) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return w, reading(t, r)
}

// child reads the process id a program told; what has it is killed when the test
// ends.
func child(t *testing.T, line string) int {
	t.Helper()
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || pid <= 1 {
		t.Fatalf("no process id: %q", line)
	}
	t.Cleanup(func() {
		if runs(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid
}

func runs(pid int) bool {
	i, err := proc.System().Get(pid)
	return err == nil && !i.Ended
}

// gone waits until pid has ended.
func gone(t *testing.T, what string, pid int) {
	t.Helper()
	for range 1000 {
		if !runs(pid) {
			return
		}
		_ = clock.Sleep(context.Background(), clock.Real(), 5*time.Millisecond)
	}
	t.Errorf("%s still runs", what)
}

// during gives what is a value for a test, which is not a parallel one.
func during[T any](t *testing.T, what *T, value T) {
	was := *what
	t.Cleanup(func() { *what = was })
	*what = value
}

// short is a wait that a test waits out.
const short = 50 * time.Millisecond

// interruptible lets the programs the test starts be interrupted also where the
// tests themselves run with SIGINT ignored, as in the background of a script:
// a shell that inherits that can neither be ended by it nor trap it.
func interruptible(t *testing.T) {
	c := make(chan os.Signal, 1)
	signal.Notify(c, os.Interrupt)
	t.Cleanup(func() { signal.Stop(c) })
}

type did struct {
	res Result
	err error
}

func doing(ctx context.Context, r Run) <-chan did {
	got := make(chan did, 1)
	go func() { res, err := r.Do(ctx); got <- did{res, err} }()
	return got
}

// At its limit a program is asked with SIGTERM, when its caller is gone with
// SIGINT, and killed once the grace is over; apart with what it started, else
// alone.
func TestAProgramIsAskedToEndAndThenKilled(t *testing.T) {
	t.Parallel()
	interruptible(t)
	// It does not wait for the sleep: a shell can miss a signal that comes just
	// before it waits, and would hear it only when that sleep is over.
	const body = `trap 'echo TERM' TERM; trap 'echo INT' INT
sleep 300 2>/dev/null >&2 & echo $!; i=0; while [ $i -lt 1000 ]; do i=$((i+1)); sleep 0.05; done`
	for _, apart := range []bool{true, false} {
		for _, limit := range []bool{true, false} {
			t.Run(fmt.Sprintf("apart %v, limit %v", apart, limit), func(t *testing.T) {
				t.Parallel()
				r, clk := shell(t, body)
				w, next := said(t)
				r.Stdout, r.Apart = w, apart
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				want := "INT"
				if limit {
					r.Timeout, want = time.Minute, "TERM"
				}
				got := doing(ctx, r)
				left := child(t, next())
				if limit {
					clk.BlockUntil(1)
					clk.Advance(r.Timeout)
				} else {
					cancel()
				}
				if sig := next(); sig != want {
					t.Errorf("got %s first, want %s", sig, want)
				}
				clk.BlockUntil(1)
				select {
				case d := <-got:
					t.Errorf("ended before the grace was over: %+v", d)
				default:
				}
				clk.Advance(StopGrace)
				d := <-got
				if d.err != nil || d.res.TimedOut != limit || d.res.Stopped == limit || d.res.Code != 1 {
					t.Errorf("%+v", d)
				}
				if apart {
					gone(t, "what it started", left)
				} else if !runs(left) {
					t.Error("what it started was ended with it")
				}
			})
		}
	}
}

// A program that ends when it is asked is not waited for longer, and what it
// started and left ends with it; past its caller's time it was stopped.
func TestAProgramThatEndsWhenAskedLeavesNothing(t *testing.T) {
	t.Parallel()
	interruptible(t)
	r, clk := shell(t, "sleep 300 >/dev/null 2>&1 & echo $!; wait")
	w, next := said(t)
	r.Stdout = w
	ctx, cancel := clock.WithTimeout(context.Background(), clk, time.Minute)
	defer cancel()
	got := doing(ctx, r)
	left := child(t, next())
	clk.Advance(time.Minute)
	if d := <-got; d.err != nil || !d.res.Stopped || d.res.TimedOut || d.res.Code != 1 {
		t.Errorf("%+v", d)
	}
	gone(t, "what it started", left)
}

// A terminal is handed to the program itself, on all three streams.
func TestAProgramGetsTheTerminal(t *testing.T) {
	t.Parallel()
	master, tty, err := proc.OpenPTY()
	if err != nil {
		t.Fatal(err)
	}
	defer master.Close()
	defer tty.Close()
	r, _ := shell(t, "test -t 0 && test -t 1 && test -t 2")
	r.Apart, r.Stdin, r.Stdout, r.Stderr = false, tty, tty, tty
	if res, err := r.Do(context.Background()); err != nil || res.Code != 0 {
		t.Errorf("%+v %v", res, err)
	}
}

// A program that ends by itself has ended as it says, and what it left running
// goes on, whether that holds its output or not.
func TestWhatAProgramLeavesRunningGoesOn(t *testing.T) {
	during(t, &pipeGrace, short)
	together(t, func(t *testing.T, code int, body string) {
		for _, apart := range []bool{true, false} {
			r, _ := shell(t, body)
			r.Apart = apart
			res, err := r.Do(context.Background())
			if err != nil || res.Code != code || res.TimedOut || res.Stopped {
				t.Errorf("apart %v: %+v %v, want %d", apart, res, err, code)
			}
			if left := child(t, string(res.Stdout)); !runs(left) {
				t.Errorf("apart %v: what it left running was ended", apart)
			}
		}
	})
}

// together tries, side by side and before the test goes on, a script that leaves
// a program running that holds its output and one that leaves one that does not.
// Each prints that one's process id and ends with code.
func together(t *testing.T, try func(t *testing.T, code int, body string)) {
	t.Run("leaves", func(t *testing.T) {
		for code, quiet := range map[int]string{0: "", 3: " >/dev/null 2>&1"} {
			t.Run(fmt.Sprintf("exit %d", code), func(t *testing.T) {
				t.Parallel()
				try(t, code, fmt.Sprintf("sleep 300%s & echo $!; exit %d", quiet, code))
			})
		}
	})
}

func TestAProgramApartHasAGroupOfItsOwn(t *testing.T) {
	t.Parallel()
	for _, apart := range []bool{true, false} {
		r, _ := shell(t, "echo $$; ps -o pgid= -p $$")
		r.Apart = apart
		res, err := r.Do(context.Background())
		var pid, group int
		if _, serr := fmt.Sscan(string(res.Stdout), &pid, &group); err != nil || serr != nil {
			t.Fatalf("%+v %v %v", res, err, serr)
		}
		if want := map[bool]int{true: pid, false: syscall.Getpgrp()}[apart]; group != want {
			t.Errorf("apart %v: group %d, want %d (program %d)", apart, group, want, pid)
		}
	}
}

// More than nestbox keeps is an error of a program that succeeded; one that
// failed has failed, and what it says on its error output is only cut.
func TestAProgramThatPrintsMoreThanIsKept(t *testing.T) {
	if s := (&OutputError{}).Error(); s != "it printed more than 32 MB" {
		t.Errorf("the reason: %q", s)
	}
	during(t, &outputMax, 1000)
	for body, want := range map[string]struct {
		code, kept int
		over       bool
	}{
		"head -c %d /dev/zero":               {0, outputMax, false},
		"head -c %d /dev/zero; echo":         {1, outputMax, true},
		"head -c %d /dev/zero; echo; exit 3": {3, outputMax, false},
		"head -c %d /dev/zero >&2; echo >&2": {0, 0, false},
	} {
		r, _ := shell(t, fmt.Sprintf(body, outputMax))
		res, err := r.Do(context.Background())
		var over *OutputError
		if errors.As(err, &over) != want.over || !want.over && err != nil || res.Code != want.code || len(res.Stdout) != want.kept || len(res.Stderr) > outputMax {
			t.Errorf("%s: code %d, %d and %d bytes, %v", body, res.Code, len(res.Stdout), len(res.Stderr), err)
		}
	}
}

type refusing struct{}

func (refusing) Write([]byte) (int, error) { return 0, errors.New("full") }

// Where its output cannot be passed on a program that ends well has failed.
func TestAProgramWhoseOutputIsNotTakenFailed(t *testing.T) {
	t.Parallel()
	for body, code := range map[string]int{"echo x": 1, "echo x; exit 3": 3} {
		r, _ := shell(t, body)
		r.Stdout = refusing{}
		if res, err := r.Do(context.Background()); err != nil || res.Code != code {
			t.Errorf("%s: %+v %v, want %d", body, res, err, code)
		}
	}
}

// One writer for both outputs gets them in the order written.
func TestAProgramsOutputsIntoOneWriterKeepTheirOrder(t *testing.T) {
	t.Parallel()
	r, _ := shell(t, "for i in 1 2 3; do echo o$i; echo e$i >&2; done")
	var both strings.Builder
	r.Stdout, r.Stderr = &both, &both
	if res, err := r.Do(context.Background()); err != nil || res.Code != 0 || both.String() != "o1\ne1\no2\ne2\no3\ne3\n" {
		t.Errorf("%q %+v %v", both.String(), res, err)
	}
}

func TestAProgramGetsWhatItIsGivenToRead(t *testing.T) {
	t.Parallel()
	f, err := os.CreateTemp(t.TempDir(), "in")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := io.WriteString(f, "a file"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	for want, in := range map[string]io.Reader{"": nil, "bytes": bytes.NewReader([]byte("bytes")), "a file": f} {
		r, _ := shell(t, "cat")
		r.Stdin = in
		if res, err := r.Do(context.Background()); err != nil || res.Code != 0 || string(res.Stdout) != want {
			t.Errorf("%q: %+v %v", want, res, err)
		}
	}
}

func TestAProgramThatDoesNotStart(t *testing.T) {
	t.Parallel()
	r, _ := shell(t, "")
	r.Command.Run = []string{"/no/such/program"}
	if res, err := r.Do(context.Background()); err == nil || err.Error() != "/no/such/program could not be started: no such file or directory" || res.Code != 1 {
		t.Errorf("a file that is not there: %+v %v", res, err)
	}
	r.Command.Run = []string{"no-such-program-here"}
	if _, err := r.Do(context.Background()); err == nil ||
		err.Error() != `no-such-program-here could not be started: exec: "no-such-program-here": executable file not found in $PATH` {
		t.Errorf("a name that is not in PATH: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r, _ = shell(t, "sleep 300")
	if res, err := r.Do(ctx); err != nil || !res.Stopped || res.Code != 1 {
		t.Errorf("stopped before it began: %+v %v", res, err)
	}
}

// gitShell runs body with /bin/sh in git's place.
func gitShell(ctx context.Context, body string) (string, error) {
	g := Git{Env: []string{"PATH=/usr/bin:/bin", "MARK=given"}, LookPath: func(string) (string, error) { return "/bin/sh", nil }}
	return g.run(ctx, "-c", body)
}

func TestGitRunsWithoutATerminalAndSaysItsLastLine(t *testing.T) {
	t.Parallel()
	if out, err := gitShell(context.Background(), "echo $MARK $GIT_TERMINAL_PROMPT; cat; echo note >&2"); err != nil || out != "given 0\n" {
		t.Errorf("%q %v", out, err)
	}
	for body, want := range map[string]string{
		"echo one >&2; echo two >&2; exit 3": "two",
		"exit 3":                             "exit status 3",
		"kill -9 $$":                         "signal: killed",
		"echo terminal prompts disabled >&2; exit 1": "the repository does not exist, or reading it needs a login git does not have",
	} {
		if out, err := gitShell(context.Background(), body); err == nil || err.Error() != "git "+body+" failed: "+want || out != "" {
			t.Errorf("%s: %q %v", body, out, err)
		}
	}
}

func TestAFetchThatIsStoppedEndsGitWithWhatItStarted(t *testing.T) {
	t.Parallel()
	path, line := fifo(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan error, 1)
	go func() {
		_, err := gitShell(ctx, "trap '' INT TERM; sleep 300 & echo $! > '"+path+"'; echo $$ > '"+path+"'; wait")
		got <- err
	}()
	left, pid := child(t, line()), child(t, line())
	if sid, err := unix.Getsid(pid); err != nil || sid != pid {
		t.Errorf("git runs in session %d, %v; want one of its own, %d", sid, err, pid)
	}
	cancel()
	if err := <-got; err == nil || err.Error() != "the fetch was stopped" {
		t.Errorf("%v", err)
	}
	gone(t, "what git started", left)
	if _, err := gitShell(ctx, "echo x"); err == nil || err.Error() != "the fetch was stopped" {
		t.Errorf("stopped before it began: %v", err)
	}
}

func TestWhatGitLeavesRunningGoesOn(t *testing.T) {
	during(t, &gitStopWait, short)
	out, err := gitShell(context.Background(), "sleep 300 >/dev/null 2>&1 & echo $!")
	if err != nil {
		t.Fatal(err)
	}
	if left := child(t, out); !runs(left) {
		t.Error("what git left running was ended")
	}
	// Its output held open, it is not known to be whole.
	pid := filepath.Join(t.TempDir(), "pid")
	_, err = gitShell(context.Background(), "sleep 300 & echo $! > '"+pid+"'")
	if err == nil || !strings.HasSuffix(err.Error(), " failed: exec: WaitDelay expired before I/O complete") {
		t.Errorf("its output held open: %v", err)
	}
	b, _ := os.ReadFile(pid)
	if left := child(t, string(b)); !runs(left) {
		t.Error("what holds git's output was ended")
	}
}

func setupShell(ctx context.Context, body string, out io.Writer) string {
	return setup(ctx, []string{"/bin/sh", "-c", body}, "", []string{"PATH=/usr/bin:/bin"}, out)
}

// A set-up is asked nothing: when nestbox is interrupted it is killed, alone, as
// what it started is in nestbox's own group.
func TestASetupIsKilledAloneWhenInterrupted(t *testing.T) {
	t.Parallel()
	interruptible(t)
	w, next := said(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	got := make(chan string, 1)
	go func() {
		got <- setupShell(ctx, `trap 'echo asked' INT TERM; sleep 300 >/dev/null 2>&1 & echo $!; echo $$; ps -o pgid= -p $$
i=0; while [ $i -lt 1000 ]; do i=$((i+1)); sleep 0.01; done`, w)
	}()
	left, pid, last := child(t, next()), child(t, next()), next()
	if group := strings.TrimSpace(last); group != strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("group %s, want this process's, %d", group, syscall.Getpgrp())
	}
	cancel()
	if why, want := <-got, fmt.Sprintf("setup was ended by a signal\n    %d\n    %d\n    %s", left, pid, last); why != want {
		t.Errorf("%q", why)
	}
	gone(t, "the set-up", pid)
	if !runs(left) {
		t.Error("what it started was ended with it")
	}
}

func TestWhatASetupLeavesRunningGoesOn(t *testing.T) {
	during(t, &setupStopWait, short)
	together(t, func(t *testing.T, code int, body string) {
		var out strings.Builder
		why := setupShell(context.Background(), body, &out)
		if (why == "") != (code == 0) || code != 0 && !strings.HasPrefix(why, "setup failed (exit 3)\n") {
			t.Errorf("%q", why)
		}
		if left := child(t, out.String()); !runs(left) {
			t.Error("what it left running was ended")
		}
	})
}

func TestASetupRunsInTheFolderItIsGiven(t *testing.T) {
	t.Parallel()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	if why := setup(context.Background(), []string{"/bin/sh", "-c", "pwd -P"}, dir, nil, &out); why != "" || out.String() != dir+"\n" {
		t.Errorf("%q in %q, want %q", why, out.String(), dir)
	}
}

func TestWhyASetupFailed(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	// Its last line alone is longer than what is kept.
	why := setupShell(context.Background(), fmt.Sprintf("echo first; head -c %d /dev/zero | tr '\\0' x; echo y; exit 2", tailMax), &out)
	if want := "setup failed (exit 2)\n    " + strings.Repeat("x", tailMax-2) + "y"; why != want || out.Len() != len("first\n")+tailMax+len("y\n") {
		t.Errorf("a long line: %d bytes of %d, %.60q", len(why), out.Len(), why)
	}
	if why := setupShell(context.Background(), "echo bad; kill -9 $$", &out); why != "setup was ended by a signal\n    bad" {
		t.Errorf("a signal: %q", why)
	}
	if why := setup(context.Background(), []string{"/no/such/program"}, "", nil, &out); why != "setup could not be started: /no/such/program: no such file or directory" {
		t.Errorf("a file that is not there: %q", why)
	}
	if why := setup(context.Background(), []string{"no-such-program-here"}, "", nil, &out); why !=
		`setup could not be started: no-such-program-here: exec: "no-such-program-here": executable file not found in $PATH` {
		t.Errorf("a name that is not in PATH: %q", why)
	}
	for body, want := range map[string]string{
		"echo x":             "setup ran, and its output could not be shown: full",
		"echo x; exit 2":     "setup failed (exit 2)\n    x",
		"echo x; kill -9 $$": "setup was ended by a signal\n    x",
	} {
		if why := setupShell(context.Background(), body, refusing{}); why != want {
			t.Errorf("output that is not taken, %s: %q, want %q", body, why, want)
		}
	}
	// A file that takes nothing: its reason alone, without the file's name.
	closed, _ := said(t)
	closed.Close()
	if why := setupShell(context.Background(), "echo x", closed); why != "setup ran, and its output could not be shown: file already closed" {
		t.Errorf("a file that is closed: %q", why)
	}
}
