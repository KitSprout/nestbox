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
	switch fsx.ShortcutState(sc, bin) {
	case fsx.ShortcutNone:
		return nil
	case fsx.ShortcutTaken:
		fmt.Fprintf(st.warn, "warning: %s is another file (or cannot be read), so it was left as it is; run nestbox as %s, or remove that file and run nestbox install again\n", sc, bin)
		return nil
	case fsx.ShortcutMissing:
		if err := os.MkdirAll(filepath.Dir(sc), 0o755); err != nil {
			fmt.Fprintf(st.warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, bin)
			return nil
		}
		if err := os.Symlink(bin, sc); err != nil {
			fmt.Fprintf(st.warn, "warning: could not create the link %s (%v); run nestbox as %s\n", sc, err, bin)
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
	if onPath(dir, path, st.cfg.Layout.Home) {
		return nil
	}
	if shell == "" {
		shell = "/bin/sh"
	}
	st.runAs = st.tilde(sc)
	goos := st.cfg.GOOS
	if goos == "" {
		goos = runtime.GOOS
	}
	sh := shellOf(shell, goos)
	entry := dir
	if home := st.cfg.Layout.Home; home != "" && filepath.Clean(dir) == filepath.Join(home, ".local", "bin") {
		entry = "$HOME/.local/bin"
	}
	line := sh.pathLine(entry)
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
		st.tilde(dir), sh.startupFile, line, st.runAs)
	return nil
}

// terminalLookTimeout bounds the run of the user's shell that tells whether
// a new login shell finds the link.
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

// shellKind is what the hints say for one kind of shell: the file its
// interactive startup reads, and the line that puts a folder on PATH.
type shellKind struct {
	startupFile string
	fish        bool
}

// shellOf tells the kind of the shell at path on the system goos. A shell
// not known by name is given a generic file name and the POSIX line.
func shellOf(path, goos string) shellKind {
	switch strings.TrimPrefix(filepath.Base(path), "-") {
	case "zsh":
		return shellKind{startupFile: "~/.zshrc"}
	case "bash":
		if goos == "darwin" {
			// a macOS terminal starts bash as a login shell, which reads
			// ~/.bash_profile and not ~/.bashrc
			return shellKind{startupFile: "~/.bash_profile"}
		}
		return shellKind{startupFile: "~/.bashrc"}
	case "fish":
		return shellKind{startupFile: "~/.config/fish/config.fish", fish: true}
	case "sh", "dash", "ash", "ksh", "mksh", "yash":
		return shellKind{startupFile: "~/.profile"}
	}
	return shellKind{startupFile: "your shell's startup file"}
}

// pathLine is the shell's line that puts dir first on PATH.
func (k shellKind) pathLine(dir string) string {
	if k.fish {
		return "set -gx PATH " + dir + " $PATH"
	}
	return fmt.Sprintf("export PATH=\"%s:$PATH\"", dir)
}

// onPath reports whether dir is one of path's entries; an entry starting
// with "~/" is read from home, as shells do.
func onPath(dir, path, home string) bool {
	for _, p := range strings.Split(path, ":") {
		if home != "" && strings.HasPrefix(p, "~/") {
			p = filepath.Join(home, p[2:])
		}
		if p != "" && filepath.Clean(p) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}
