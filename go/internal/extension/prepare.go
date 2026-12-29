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
	"syscall"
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

// ErrCancelled says a preparation was ended by whoever asked for it; no other entry is
// tried.
var ErrCancelled = errors.New("the preparation was ended")

// setupGrace is how long a setup that is ended may take to end by itself.
const setupGrace = 5 * time.Second

// Prepare tries the entries of m's environment in order in dir, the
// extension's folder, and gives the name of the first that is prepared:
// its programs are in PATH, its setup succeeds, and every command's program
// is found with its path. A setup runs with environ and the shared cache
// and data folders, without a terminal, its output going to out; once ctx ends, it is
// ended with all that it started. "" and nil when m has no environment.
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
			if why := setup(ctx, e.Setup, dir, env, h, out); ctx.Err() != nil {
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
func setup(ctx context.Context, words []string, dir string, env []string, h manifest.Host, out io.Writer) string {
	path := words[0]
	if !strings.Contains(path, "/") {
		found, err := h.LookPath(path)
		if err != nil {
			return fmt.Sprintf("needs the program %q, which is not in PATH", path)
		}
		path = found
	}
	e, err := proc.Run(ctx, proc.Command{Path: path, Args: words[1:], Dir: dir, Env: env, Group: proc.OwnSession,
		CancelSignal: syscall.SIGTERM, Grace: setupGrace, Stdout: proc.Output{Keep: tailMax, Tail: true, To: out}, Joined: true,
		OutputWait: setupStopWait, Clock: clock.Real()}) // no limit: the clock only tells how long it took
	switch {
	case err != nil:
		return fmt.Sprintf("setup could not be started: %s: %v", words[0], Bare(err))
	case e.Code < 0:
		return "setup was ended by a signal" + lastLines(e.Stdout)
	case e.Code > 0:
		return fmt.Sprintf("setup failed (exit %d)", e.Code) + lastLines(e.Stdout)
	}
	return "" // that its output could not be kept is no failure of it
}

// Bare is err without the operation and the path it names.
func Bare(err error) error {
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
