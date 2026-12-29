// Package shortcut links the command nestbox and says how to run it by name.
package shortcut

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/setup/shellpath"
	"nestbox/internal/textfmt"
)

// Question is the host whose link is made.
type Question struct {
	Layout  layout.Layout
	Environ []string // of this process, in os.Environ form
	// GOOS is the system the hint is for, as runtime.GOOS names it; "":
	// runtime.GOOS.
	GOOS  string
	Clock clock.Clock
	Log   *logx.Logger
	Warn  io.Writer
	// Tilde writes a path as a person types it.
	Tilde func(string) string
	// TerminalLookPath runs shell as a login of this account starts it, with
	// env, and returns the path `command -v name` gives there, "" when none;
	// nil: no shell is run.
	TerminalLookPath func(ctx context.Context, shell string, env []string, name string) (string, error)
}

// Say is what is left to say where the folder of the link is not on PATH.
type Say struct {
	Hint  string // printed after the last step
	RunAs string // how the command is typed in this terminal; "": by its name
}

// Link links ~/.local/bin/nestbox to bin/nestbox when nothing is
// there, creating the folder. Another file of that name is left as it is and
// said so (status shows the state); neither that nor a link that cannot be
// made stops install, since the command still runs by its full path. When the
// link is in place and its folder is not on PATH, a hint printed at the end
// says how to run it by name, after asking the user's shell whether a new
// login shell finds it; no shell file is edited.
func (q Question) Link(ctx context.Context) (say Say) {
	sc, bin := q.Layout.Shortcut(), q.Layout.Bin()
	typed := textfmt.ShellPath(bin)
	switch fsx.ShortcutState(sc, bin) {
	case fsx.ShortcutNone:
		return say
	case fsx.ShortcutTaken:
		fmt.Fprintf(q.Warn, "warning: %s is another file (or cannot be read), so it was left as it is; run nestbox as %s, or remove that file and run nestbox install again\n", sc, typed)
		return say
	case fsx.ShortcutMissing:
		if err := os.MkdirAll(filepath.Dir(sc), 0o755); err != nil {
			fmt.Fprintf(q.Warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, typed)
			return say
		}
		if err := os.Symlink(bin, sc); err != nil {
			fmt.Fprintf(q.Warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, typed)
			return say
		}
	}
	dir := filepath.Dir(sc)
	path, shell := "", ""
	for _, kv := range q.Environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
		if v, ok := strings.CutPrefix(kv, "SHELL="); ok {
			shell = v
		}
	}
	if shellpath.Holds(dir, path, q.Layout.Home) {
		return say
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	say.RunAs = q.Tilde(sc)
	goos := q.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	sh := shellpath.Of(shell, goos)
	entry := dir
	if home := q.Layout.Home; home != "" && filepath.Clean(dir) == filepath.Join(home, ".local", "bin") {
		entry = "$HOME/.local/bin"
	}
	line := sh.Line(entry)
	if q.newTerminalFinds(ctx, shell, sc) {
		// A macOS terminal starts a login shell, so a new one finds the
		// link. A Linux desktop's terminal inherits the PATH read at the
		// desktop's log-in, before the folder existed; a new log-in (or
		// SSH session) finds it.
		next := "Open a new terminal"
		if goos != "darwin" {
			next = "Log in again"
		}
		say.Hint = fmt.Sprintf("\n%s to run nestbox by name, or in this terminal run:\n  %s\n", next, line)
		return say
	}
	say.Hint = fmt.Sprintf("\n%s is not on PATH. To run nestbox by name, add this line to %s:\n  %s\nOr run it as %s.\n",
		q.Tilde(dir), sh.StartupFile, line, say.RunAs)
	return say
}

// LookTimeout bounds the run of the user's shell that tells whether
// a new login shell finds the link.
//
//nestbox:fixed install_shell_timeout
const LookTimeout = 2 * time.Second

// newTerminalFinds reports whether a new login shell of shell would run
// the link sc for the name nestbox: the shell's startup files may put the
// folder on PATH (as Ubuntu's ~/.profile does for ~/.local/bin once it
// exists) though it is not on the PATH of this process. No way to ask, a
// failure or the time limit counts as not found.
func (q Question) newTerminalFinds(ctx context.Context, shell, sc string) bool {
	if q.TerminalLookPath == nil {
		return false
	}
	lctx, cancel := clock.WithTimeout(ctx, q.Clock, LookTimeout)
	defer cancel()
	found, err := q.TerminalLookPath(lctx, shell, q.Environ, "nestbox")
	if err != nil || found == "" {
		q.Log.Info("install.path", "a new login shell would not find the nestbox link", "shell", shell, "error", fmt.Sprint(err))
		return false
	}
	a, err1 := os.Stat(found)
	b, err2 := os.Stat(sc)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}
