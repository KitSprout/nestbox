package extension

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/manifest"
	"nestbox/internal/proc"
)

const (
	// tailLines is how many of a setup's last lines its failure's reason
	// holds: the last one alone often only says where the full log is.
	tailLines = 5
	// tailMax bounds what is kept of a setup's output for them.
	tailMax = 64 << 10
	// lockRetry is how often a preparation waiting for another one looks.
	lockRetry = 200 * time.Millisecond
)

// setupStopWait is how long after a setup's end its output may stay open; a
// variable for the tests.
var setupStopWait = 5 * time.Second

// PrepareError says why no entry of an extension's environment could be
// prepared: each entry's reason, in order.
type PrepareError struct{ Reasons []string }

func (e *PrepareError) Error() string {
	return "no environment could be prepared:\n  " + strings.Join(e.Reasons, "\n  ")
}

// ErrCancelled says a preparation was interrupted; no other entry is tried.
var ErrCancelled = errors.New("it was interrupted")

// Prepare tries the entries of m's environment in order in dir, the
// extension's folder, and gives the name of the first that is prepared:
// its programs are in PATH, its setup succeeds, and every command's program
// is found with its path. A setup runs with environ and the shared cache
// and data folders, its output going to out. "" and nil when m has no
// environment.
func Prepare(ctx context.Context, lay layout.Layout, m *manifest.Manifest, dir string, h manifest.Host, environ []string, out io.Writer) (string, error) {
	if len(m.Environment) == 0 {
		return "", nil
	}
	env, err := setupEnv(lay, environ)
	if err != nil {
		return "", err
	}
	var reasons []string
	for i := range m.Environment {
		e := &m.Environment[i]
		if miss := e.Unmet(h); miss != "" {
			reasons = append(reasons, e.Name+": "+miss)
			continue
		}
		if len(e.Setup) > 0 {
			if why := setup(ctx, e.Setup, dir, env, out); ctx.Err() != nil {
				return "", ErrCancelled
			} else if why != "" {
				reasons = append(reasons, e.Name+": "+why)
				continue
			}
		}
		if t := m.Targets(dir, h, e.Dirs(dir)); len(t) > 0 {
			reasons = append(reasons, e.Name+": "+t[0])
			continue
		}
		return e.Name, nil
	}
	return "", &PrepareError{reasons}
}

// setupEnv is environ with the shared folders for what the tools download,
// as the XDG locations most of them follow.
func setupEnv(lay layout.Layout, environ []string) ([]string, error) {
	cache, data := filepath.Join(lay.ExtensionsShared(), "cache"), filepath.Join(lay.ExtensionsShared(), "data")
	if err := errors.Join(fsx.EnsureDir(cache), fsx.EnsureDir(data)); err != nil {
		return nil, err
	}
	var out []string
	for _, kv := range environ {
		if !strings.HasPrefix(kv, "XDG_CACHE_HOME=") && !strings.HasPrefix(kv, "XDG_DATA_HOME=") {
			out = append(out, kv)
		}
	}
	return append(out, "XDG_CACHE_HOME="+cache, "XDG_DATA_HOME="+data), nil
}

// setup runs one entry's setup and says why it failed; "" when it did not.
func setup(ctx context.Context, words []string, dir string, env []string, out io.Writer) string {
	e, err := proc.Run(ctx, proc.Command{Path: words[0], Args: words[1:], Dir: dir, Env: env, Group: proc.CallersGroup,
		Stdout: proc.Output{Keep: tailMax, Tail: true, To: out}, Joined: true,
		OutputWait: setupStopWait, Clock: clock.Real()}) // no limit: the clock only tells how long it took
	// Ended.KillErr is of a group of its own, which a setup has not.
	switch {
	case err != nil:
		return fmt.Sprintf("setup could not be started: %s: %v", words[0], bare(err))
	case e.Code < 0:
		return "setup was ended by a signal" + lastLines(e.Stdout)
	case e.Code > 0:
		return fmt.Sprintf("setup failed (exit %d)", e.Code) + lastLines(e.Stdout)
	case e.OutputErr != nil && !errors.Is(e.OutputErr, proc.ErrOutputHeld): // held, it is by a program the setup left running
		return fmt.Sprintf("setup ran, and its output could not be shown: %v", bare(e.OutputErr))
	}
	return ""
}

// bare is err without the operation and the path it names.
func bare(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// lastLines are the last lines of b, each on a line of its own, indented.
func lastLines(b []byte) string {
	all := strings.Split(strings.TrimRight(string(bytes.ToValidUTF8(b, []byte("?"))), "\n"), "\n")
	if len(all) == 1 && all[0] == "" {
		return ""
	}
	all = all[max(len(all)-tailLines, 0):]
	return "\n    " + strings.Join(all, "\n    ")
}

// LockExtension keeps other changes of the extension name that prepare it
// out until release, waiting for one that runs, as long as it takes; waiting
// is called once when it starts to wait. The error is ctx's when it ends
// first.
func LockExtension(ctx context.Context, lay layout.Layout, clk clock.Clock, name string, waiting func()) (release func(), err error) {
	for {
		release, err = fsx.TryLock(lay.ExtensionLock(name))
		if !errors.Is(err, fsx.ErrLocked) {
			return release, err
		}
		if waiting != nil {
			waiting()
			waiting = nil
		}
		if err := clock.Sleep(ctx, clk, lockRetry); err != nil {
			return nil, err
		}
	}
}

// Moving says whether a command changes the files of the extension name now, beyond
// preparing a new version beside the one in use: it holds the extension's own lock, and
// that of them all as well or, with soon, is about to take it. One that was cut off holds
// neither. What cannot be told counts as a change.
func Moving(lay layout.Layout, name string, soon bool) bool {
	own, err := fsx.Locked(lay.ExtensionLock(name))
	if err != nil || !own || soon {
		return err != nil || own
	}
	all, err := fsx.Locked(lay.ExtensionsLock())
	return err != nil || all
}

// TryLockExtension is LockExtension without waiting: the error says the
// extension is being prepared.
func TryLockExtension(lay layout.Layout, name string) (release func(), err error) {
	release, err = fsx.TryLock(lay.ExtensionLock(name))
	if errors.Is(err, fsx.ErrLocked) {
		return nil, fmt.Errorf("%s is being prepared; try again when it is done", name)
	}
	return release, err
}
