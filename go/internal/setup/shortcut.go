package setup

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/setup/shellpath"
	"nestbox/internal/textfmt"
)

// runShortcut links ~/.local/bin/nestbox to bin/nestbox when nothing is
// there, creating the folder. Another file of that name is left as it is and
// said so (status shows the state); neither that nor a link that cannot be
// made stops install, since the command still runs by its full path. When the
// link is in place and its folder is not on PATH, a hint printed at the end
// says how to run it by name, after asking the user's shell whether a new
// login shell finds it; no shell file is edited.
func runShortcut(ctx context.Context, st *state) error {
	sc, bin := st.cfg.Layout.Shortcut(), st.cfg.Layout.Bin()
	typed := textfmt.ShellPath(bin)
	switch fsx.ShortcutState(sc, bin) {
	case fsx.ShortcutNone:
		return nil
	case fsx.ShortcutTaken:
		fmt.Fprintf(st.warn, "warning: %s is another file (or cannot be read), so it was left as it is; run nestbox as %s, or remove that file and run nestbox install again\n", sc, typed)
		return nil
	case fsx.ShortcutMissing:
		if err := os.MkdirAll(filepath.Dir(sc), 0o755); err != nil {
			fmt.Fprintf(st.warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, typed)
			return nil
		}
		if err := os.Symlink(bin, sc); err != nil {
			fmt.Fprintf(st.warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, typed)
			return nil
		}
	}
	dir := filepath.Dir(sc)
	path, shell := "", ""
	for _, kv := range st.cfg.Environ {
		if v, ok := strings.CutPrefix(kv, "PATH="); ok {
			path = v
		}
		if v, ok := strings.CutPrefix(kv, "SHELL="); ok {
			shell = v
		}
	}
	if shellpath.Holds(dir, path, st.cfg.Layout.Home) {
		return nil
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	st.runAs = textfmt.ShellPath(st.tilde(sc))
	goos := st.cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	sh := shellpath.Of(shell, goos)
	entry := dir
	if home := st.cfg.Layout.Home; home != "" && filepath.Clean(dir) == filepath.Join(home, ".local", "bin") {
		entry = "$HOME/.local/bin"
	}
	line := sh.Line(entry)
	if st.newTerminalFinds(ctx, shell, sc) {
		// A macOS terminal starts a login shell, so a new one finds the
		// link. A Linux desktop's terminal inherits the PATH read at the
		// desktop's log-in, before the folder existed; a new log-in (or
		// SSH session) finds it.
		next := "Open a new terminal"
		if goos != "darwin" {
			next = "Log in again"
		}
		st.hint = fmt.Sprintf("\n%s to run nestbox by name, or in this terminal run:\n  %s\n", next, line)
		return nil
	}
	st.hint = fmt.Sprintf("\n%s is not on PATH. To run nestbox by name, add this line to %s:\n  %s\nOr run it as %s.\n",
		st.tilde(dir), sh.StartupFile, line, st.runAs)
	return nil
}

// terminalLookTimeout bounds the run of the user's shell that tells whether
// a new login shell finds the link.
//
//nestbox:fixed install_shell_timeout
const terminalLookTimeout = 2 * time.Second

// newTerminalFinds reports whether a new login shell of shell would run
// the link sc for the name nestbox: the shell's startup files may put the
// folder on PATH (as Ubuntu's ~/.profile does for ~/.local/bin once it
// exists) though it is not on the PATH of this process. No way to ask, a
// failure or the time limit counts as not found.
func (st *state) newTerminalFinds(ctx context.Context, shell, sc string) bool {
	if st.cfg.TerminalLookPath == nil {
		return false
	}
	lctx, cancel := clock.WithTimeout(ctx, st.cfg.Clock, terminalLookTimeout)
	defer cancel()
	found, err := st.cfg.TerminalLookPath(lctx, shell, st.cfg.Environ, "nestbox")
	if err != nil || found == "" {
		st.cfg.Log.Info("install.path", "a new login shell would not find the nestbox link", "shell", shell, "error", fmt.Sprint(err))
		return false
	}
	a, err1 := os.Stat(found)
	b, err2 := os.Stat(sc)
	return err1 == nil && err2 == nil && os.SameFile(a, b)
}
