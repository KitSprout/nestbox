package claudecli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
)

var (
	// ErrNoURL: auth login printed no login URL before it ended or the caller
	// stopped waiting; it was ended.
	ErrNoURL = errors.New("auth login printed no login URL")
	// ErrLoginFailed: auth login ended with an exit code other than 0 (a
	// wrong or expired code among others), or could not be given the code.
	ErrLoginFailed = errors.New("auth login failed")
	// ErrNoEnd: auth login did not end within loginEndWait of the code; it
	// was ended. Whether the login changed is then not known.
	ErrNoEnd = errors.New("auth login did not end in time")
)

// The waits of a renewal, for the command's own work. The wait for the
// person's code is the caller's.
const (
	// loginEndWait bounds the wait for auth login's end once the code is
	// given, the writes included.
	loginEndWait = 90 * time.Second
	// enterDelay separates the code from the Enter that sends it: a terminal
	// program reading its input in raw mode may take a code and its Enter in
	// one read for pasted text.
	enterDelay = 300 * time.Millisecond
	// drainWait bounds the wait for the end of what the terminal holds once
	// auth login has ended: a process it left could keep the terminal open.
	drainWait = 2 * time.Second
)

// The terminal auth login gets: wide enough that a login URL (a few hundred
// characters) is never wrapped onto several lines.
const (
	loginRows = 50
	loginCols = 2000
)

// loginKept bounds the output kept while the URL is looked for.
const loginKept = 64 << 10

// LoginSession is one renewal under way: auth login waiting for the code.
type LoginSession interface {
	// Code gives auth login the code and waits for its end.
	Code(ctx context.Context, code logx.Secret) (LoginResult, error)
	// Close ends auth login if it still runs.
	Close()
}

// LoginResult is what a renewal leaves for its log line: never the output.
type LoginResult struct {
	ExitCode int           // -1 when it did not end by itself
	Took     time.Duration // from the code to its end
	Lines    int           // lines it printed after the code
}

// Login is `claude auth login` running on a pseudo-terminal of its own.
type Login struct {
	c      *CLI
	cmd    *exec.Cmd
	master *os.File
	done   chan struct{} // closed once the process ended
	err    error         // Wait's result, read after done

	mu    sync.Mutex
	out   []byte // its output until the code is given; nothing after
	url   string
	found chan struct{} // closed when url is set
	coded bool          // Code was called: the output is only counted from then on
	lines int           // newlines printed after the code

	readDone  chan struct{}
	closeOnce sync.Once
}

var _ LoginSession = (*Login)(nil)

// StartLogin runs `claude auth login` on a new pseudo-terminal (its input,
// output and controlling terminal) in a session of its own, and returns once
// it has printed a login URL. ctx bounds only that wait; the command keeps
// running for Code. When it ends first, or ctx ends first, it is ended and
// the error is ErrNoURL with the end of what it printed.
func (c *CLI) StartLogin(ctx context.Context) (LoginSession, string, error) {
	master, slave, err := proc.OpenPTY()
	if err != nil {
		return nil, "", fmt.Errorf("opening a terminal for auth login: %w", err)
	}
	if err := unix.IoctlSetWinsize(int(slave.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: loginRows, Col: loginCols}); err != nil {
		closeAll(master, slave)
		return nil, "", fmt.Errorf("sizing the terminal for auth login: %w", err)
	}
	cmd := exec.Command(c.exe, "auth", "login")
	cmd.Env = c.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		closeAll(master, slave)
		return nil, "", fmt.Errorf("auth login: %w: %w", ErrStart, err)
	}
	l := &Login{c: c, cmd: cmd, master: master, done: make(chan struct{}), found: make(chan struct{}), readDone: make(chan struct{})}
	go l.read()
	go func() {
		l.err = cmd.Wait()
		// Held until the command ended: macOS drops what is still unread
		// soon after the terminal's last holder closes it.
		slave.Close()
		close(l.done)
	}()
	select {
	case <-l.found:
		l.mu.Lock()
		url := l.url
		l.mu.Unlock()
		c.log.Info("login.start", "auth login is waiting for the code")
		return l, url, nil
	case <-l.done:
		l.waitRead()
		l.Close()
		return nil, "", fmt.Errorf("%w: it ended (%v) first; it printed %s", ErrNoURL, l.err, l.tail())
	case <-ctx.Done():
		l.Close()
		return nil, "", fmt.Errorf("%w in time (%v); it printed %s", ErrNoURL, ctx.Err(), l.tail())
	}
}

// read takes the command's output until its terminal closes: before the code
// it is kept (bounded) and searched for the URL; after it, only its lines are
// counted.
func (l *Login) read() {
	defer close(l.readDone)
	buf := make([]byte, 4096)
	defer clear(buf)
	for {
		n, err := l.master.Read(buf)
		if n > 0 {
			l.mu.Lock()
			if !l.coded {
				l.out = append(l.out, buf[:n]...)
				if len(l.out) > loginKept {
					l.out = append([]byte(nil), l.out[len(l.out)-loginKept:]...)
				}
				if l.url == "" {
					if u := findURL(l.out); u != "" {
						l.url = u
						close(l.found)
					}
				}
			} else {
				l.lines += bytes.Count(buf[:n], []byte{'\n'})
			}
			clear(buf[:n])
			l.mu.Unlock()
		}
		if err != nil {
			return // the command's side closed (EOF, or EIO on Linux), or Close
		}
	}
}

// waitRead waits, at most drainWait, for the reader to reach the terminal's
// end once the command ended.
func (l *Login) waitRead() {
	t := l.c.clk.NewTimer(drainWait)
	defer t.Stop()
	select {
	case <-l.readDone:
	case <-t.C():
	}
}

// tail is the end of what the command printed before any code, quoted, with
// e-mail addresses masked, for an error that says why no URL came.
func (l *Login) tail() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	t := emailLike.ReplaceAll(plain(l.out), []byte("<email>"))
	if len(t) > 300 {
		t = t[len(t)-300:]
	}
	return fmt.Sprintf("%q", strings.TrimSpace(string(t)))
}

// Code writes the code and, enterDelay later, an Enter to the command's
// terminal and waits for it to end, at most loginEndWait on the CLI's clock,
// the writes included. It returns nil when the command ended with exit code
// 0, ErrLoginFailed for another code (or when it had ended before the code),
// ErrNoEnd when it did not end in time; ctx ending first ends it as well. The
// code is written nowhere else and no error carries it or anything printed
// after it. The session is closed afterwards; a second code is refused.
func (l *Login) Code(ctx context.Context, code logx.Secret) (res LoginResult, err error) {
	l.mu.Lock()
	if l.coded {
		l.mu.Unlock()
		return LoginResult{ExitCode: -1}, errors.New("this renewal already had its code")
	}
	l.coded = true
	l.out = nil // what is printed from now on may echo the code: it is only counted
	l.mu.Unlock()
	start := l.c.clk.Now()
	res.ExitCode = -1
	defer func() {
		if !l.exited() {
			l.Close() // ends it; its terminal closes and the reader stops
		}
		l.waitRead()
		l.Close()
		l.mu.Lock()
		res.Lines = l.lines
		l.mu.Unlock()
		res.Took = l.c.clk.Now().Sub(start)
		l.c.log.Info("login.code", "auth login ended", "exit", res.ExitCode, "seconds", int(res.Took.Seconds()), "lines", res.Lines)
	}()
	if l.exited() {
		return res, fmt.Errorf("%w: it had ended (%v) before the code was given", ErrLoginFailed, l.err)
	}
	wctx, cancel := clock.WithTimeout(ctx, l.c.clk, loginEndWait)
	defer cancel()
	wrote := make(chan error, 1)
	go func() {
		// A write blocks while the command does not read its terminal; the
		// limit ends the command, which ends the write.
		if _, err := io.WriteString(l.master, string(code)); err != nil {
			wrote <- err
			return
		}
		if err := clock.Sleep(wctx, l.c.clk, enterDelay); err != nil {
			wrote <- err
			return
		}
		_, err := io.WriteString(l.master, "\r")
		wrote <- err
	}()
	select {
	case err := <-wrote:
		if err != nil && wctx.Err() == nil {
			return res, fmt.Errorf("%w: writing to its terminal: %v", ErrLoginFailed, err)
		}
		if err != nil {
			return res, l.endErr(ctx)
		}
	case <-wctx.Done():
		return res, l.endErr(ctx)
	}
	select {
	case <-l.done:
	case <-wctx.Done():
		return res, l.endErr(ctx)
	}
	if l.err != nil {
		var ee *exec.ExitError
		if errors.As(l.err, &ee) {
			res.ExitCode = ee.ExitCode()
		}
		return res, fmt.Errorf("%w (%v)", ErrLoginFailed, l.err)
	}
	res.ExitCode = 0
	return res, nil
}

// endErr is the error of a wait that ended before the command: the caller's
// cancel, or the limit.
func (l *Login) endErr(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return fmt.Errorf("%w (%s after the code)", ErrNoEnd, loginEndWait)
}

func (l *Login) exited() bool {
	select {
	case <-l.done:
		return true
	default:
		return false
	}
}

// Close ends the command if it still runs (its whole process group: it leads
// a session of its own), waits for it, then closes its terminal.
func (l *Login) Close() {
	l.closeOnce.Do(func() {
		if !l.exited() {
			if err := l.c.procs.KillGroup(l.cmd.Process.Pid, syscall.SIGKILL); err != nil {
				l.c.log.WarnErr("login.close", logx.Code(err, "kill_failed"), "ending auth login failed")
			}
			<-l.done
		}
		l.master.Close()
	})
}

func closeAll(files ...*os.File) {
	for _, f := range files {
		if f != nil {
			_ = f.Close()
		}
	}
}

// The terminal's escape sequences taken out of the output before the URL is
// looked for: CSI (colours, cursor moves), OSC ended by BEL or ST (a
// hyperlink's target is kept as text), and the two-character ones; an
// unfinished CSI or OSC is left, its ESC ending any URL before it.
var (
	csiSeq = regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]`)
	oscSeq = regexp.MustCompile(`\x1b\]([^\x07\x1b]*)(?:\x07|\x1b\\)`)
	escSeq = regexp.MustCompile(`\x1b[ -/]*[0-Z\\^-~]`)
	urlRe  = regexp.MustCompile(`https://[A-Za-z0-9\-._~:/?#\[\]@!$&'()*+,;=%]+`)
)

// plain is out without the terminal's escape sequences.
func plain(out []byte) []byte {
	t := oscSeq.ReplaceAll(out, []byte(" $1 "))
	t = csiSeq.ReplaceAll(t, nil)
	return escSeq.ReplaceAll(t, nil)
}

// findURL returns the login URL in out: the first https URL that names an
// OAuth authorization ("oauth" or "authorize" in it) and is complete (some
// other character follows it, so the next read cannot make it longer),
// without punctuation that only ends a sentence; "" when there is none yet.
func findURL(out []byte) string {
	t := plain(out)
	for _, loc := range urlRe.FindAllIndex(t, -1) {
		if loc[1] >= len(t) {
			continue // it may go on in the next read
		}
		u := strings.TrimRight(string(t[loc[0]:loc[1]]), ".,;:!?'\")]")
		if l := strings.ToLower(u); strings.Contains(l, "oauth") || strings.Contains(l, "authorize") {
			return u
		}
	}
	return ""
}
