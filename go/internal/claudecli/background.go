package claudecli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/claudetext"
	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/proc"
)

// Sessions in Claude Code's background: claude --bg opens one, which a supervisor of
// Claude Code's own holds from then on, one for all such sessions of the user. The
// supervisor is never signalled here, nor is anything that a command leaves running.

// BackgroundOptions are the options by which nestbox opens such a session.
var BackgroundOptions = []string{"--bg", "--remote-control", "--name", "--settings", "--debug-file", "--permission-mode"}

// StopCommand ends such a session and archives it.
const StopCommand = "stop"

// Background is one session to open.
type Background struct {
	Exe, Dir string
	Env      []string
	// Title is its name, Line its first prompt, "" for none, Mode its permission mode. Without
	// one it begins in auto, whatever a session of a service would.
	Title, Line, Mode   string
	Settings, DebugFile string
	// Output is the file that what the command prints goes to. The command itself
	// writes it, so it is whole also where this process ends meanwhile.
	Output string
	// Outside, where given, is a command that runs the rest of its line outside the
	// system service of this process, which would else end the supervisor with it.
	Outside []string
	Clock   clock.Clock
}

func (b Background) args() []string {
	// --name stands between --remote-control and the prompt: --remote-control takes
	// the word after it for a name.
	a := []string{"--bg", "--remote-control", "--name", b.Title, "--settings", b.Settings, "--debug-file", b.DebugFile}
	if b.Mode != "" {
		a = append(a, "--permission-mode", b.Mode)
	}
	if b.Line != "" {
		a = append(a, b.Line)
	}
	return a
}

// OpenBackground runs claude --bg. Its error names neither the title nor the prompt.
func OpenBackground(ctx context.Context, b Background) error {
	if err := fsx.EnsureDir(filepath.Dir(b.Output)); err != nil {
		return err
	}
	out, err := os.OpenFile(b.Output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer out.Close()
	line := append(append(append([]string{}, b.Outside...), b.Exe), b.args()...)
	// In the caller's group only the command itself is ended at the limit: the
	// supervisor that it may have started holds other sessions too.
	ended, err := proc.Run(ctx, proc.Command{Path: line[0], Args: line[1:], Dir: b.Dir, Env: b.Env, Group: proc.CallersGroup,
		Stdout: proc.Output{To: out}, Joined: true, Limit: commandTimeout, Clock: b.Clock})
	switch {
	case err != nil:
		return fmt.Errorf("claude --bg: %w: %w", ErrStart, err)
	case ended.Why != proc.ByItself:
		return fmt.Errorf("claude --bg: %w within %s", ErrNoAnswer, commandTimeout)
	case ended.Err() != nil:
		said, _ := os.ReadFile(b.Output)
		why := claudetext.FirstLine(said)
		switch refused := claudetext.RefusedOption(said); {
		case refused != "":
			why = refused
		case len(b.Outside) > 0 && scopeFailed(why):
			why = "systemd-run: " + why
		default: // any other line can hold words of the title
			why = "it said why in no form that is known"
		}
		return fmt.Errorf("claude --bg: %w: %s", ended.Err(), why)
	}
	return nil
}

// scopeFailed tells whether a line is systemd-run's own, which it prints where it
// cannot start the scope, and so before Claude Code runs. It holds no words of the
// command that it was to run.
func scopeFailed(line string) bool {
	return systemdFailed.MatchString(line)
}

var systemdFailed = regexp.MustCompile(`^Failed to (connect to( \S+ scope)? bus\b.*|create bus connection|start transient scope unit): `)

// outputRead bounds what is read of the output of claude --bg.
const outputRead = 64 << 10

// OpenedJob is the short id in what OpenBackground had written; "" while there is none.
func OpenedJob(output, title string) string {
	f, err := os.Open(output)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, _ := io.ReadAll(io.LimitReader(f, outputRead))
	return claudetext.OpenedJob(string(b), title)
}

// BackgroundSession is a session in the background that runs, by its record and its
// process.
type BackgroundSession struct {
	claudetext.OpenSession
	PID   int
	Start time.Time
	Run   string
}

// BackgroundSessions are the sessions that run and whose short id is job: Claude Code's
// record of each says so, and its process is a Claude Code of the user uid that the
// record was written for. A record that a killed process left is of no process that has
// the id since.
func BackgroundSessions(configDir string, p proc.Proc, uid int, job string) []BackgroundSession {
	files, _ := fsx.Match(configDir, "sessions/*.json")
	var out []BackgroundSession
	for _, f := range files {
		pid, err := strconv.Atoi(strings.TrimSuffix(filepath.Base(f), ".json"))
		if err != nil {
			continue
		}
		r, written, ok := readOpenSession(f)
		if !ok || !r.IsJob(job) {
			continue
		}
		i, err := p.Get(pid)
		if err != nil || i.Ended || i.UID != uid || !proc.IsClaude(i) {
			continue
		}
		// The file's time counts only where the record does not name the start: the clock can
		// have been set since it was written.
		if its, sure := i.StartedAs(r.Started); !its && (sure || written.Before(i.Start.Add(-time.Second))) {
			continue
		}
		out = append(out, BackgroundSession{OpenSession: r, PID: pid, Start: i.Start, Run: i.Run})
	}
	return out
}

func readOpenSession(file string) (r claudetext.OpenSession, written time.Time, ok bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return r, written, false
	}
	if st, err := os.Stat(file); err == nil {
		written = st.ModTime()
	}
	r, ok = claudetext.ParseOpenSession(b)
	return r, written, ok
}

// RecordOf is the record of the session that the process pid is; false without one.
func RecordOf(configDir string, pid int) (claudetext.OpenSession, bool) {
	r, _, ok := readOpenSession(filepath.Join(configDir, "sessions", strconv.Itoa(pid)+".json"))
	return r, ok
}

// ErrOfAnother means that another process has the short id of the session to stop.
var ErrOfAnother = errors.New("another process has the id of the session")

// stopGone is how long an ended session's process may take to be gone, and stopPoll
// the time between two looks at it.
const (
	stopGone = 15 * time.Second
	stopPoll = 100 * time.Millisecond
)

// Stopping is one session in the background to end.
type Stopping struct {
	Exe       string
	Env       []string
	ConfigDir string
	Job       string
	// PID, Start and Run name the process that is to end, and UID whose it is.
	PID, UID int
	Start    time.Time
	Run      string
	Proc     proc.Proc
	Clock    clock.Clock
}

// runs reports whether the process is still there; one that cannot be read counts as
// there.
func (s Stopping) runs() bool {
	i, err := s.Proc.Get(s.PID)
	if errors.Is(err, proc.ErrNotFound) {
		return false
	}
	return err != nil || !i.Ended && i.Is(s.Start, s.Run)
}

// StopBackground ends the session with claude stop, which archives it too, and returns
// once its process is gone. claude stop goes by the short id alone, so nothing is done
// where a process that is not the session's has it.
func StopBackground(ctx context.Context, s Stopping) error {
	if !s.runs() {
		return nil
	}
	for _, o := range BackgroundSessions(s.ConfigDir, s.Proc, s.UID, s.Job) {
		if o.PID != s.PID {
			return ErrOfAnother
		}
	}
	ended, err := proc.Run(ctx, proc.Command{Path: s.Exe, Args: []string{StopCommand, s.Job}, Dir: filepath.Dir(s.Exe), Env: s.Env,
		Group: proc.CallersGroup, Stdout: proc.Output{Keep: outputCap}, Stderr: proc.Output{Keep: outputCap}, Limit: commandTimeout, Clock: s.Clock})
	switch {
	case err != nil:
		return fmt.Errorf("claude stop: %w: %w", ErrStart, err)
	case ended.Why != proc.ByItself:
		return fmt.Errorf("claude stop: %w within %s", ErrNoAnswer, commandTimeout)
	}
	// What it waits for is the system, whatever the time in nestbox is.
	rc := clock.Real()
	for by := rc.Now().Add(stopGone); s.runs(); {
		if ended.Err() != nil {
			return fmt.Errorf("claude stop: %w: %s", ended.Err(), claudetext.FirstLine(append(ended.Stderr, ended.Stdout...)))
		}
		if !rc.Now().Before(by) {
			return fmt.Errorf("claude stop: the session still runs after %s", stopGone)
		}
		if err := clock.Sleep(ctx, rc, stopPoll); err != nil {
			return err
		}
	}
	return nil
}
