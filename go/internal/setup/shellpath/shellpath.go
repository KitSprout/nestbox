// Package shellpath knows how a folder gets on the PATH of a user's shell.
package shellpath

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Shell is what the hints say for one kind of shell: the file its
// interactive startup reads, and the line that puts a folder on PATH.
type Shell struct {
	StartupFile string
	fish        bool
}

// Of tells the kind of the shell at path on the system goos. A shell
// not known by name is given a generic file name and the POSIX line.
func Of(path, goos string) Shell {
	switch strings.TrimPrefix(filepath.Base(path), "-") {
	case "zsh":
		return Shell{StartupFile: "~/.zshrc"}
	case "bash":
		if goos == "darwin" {
			// a macOS terminal starts bash as a login shell, which reads
			// ~/.bash_profile and not ~/.bashrc
			return Shell{StartupFile: "~/.bash_profile"}
		}
		return Shell{StartupFile: "~/.bashrc"}
	case "fish":
		return Shell{StartupFile: "~/.config/fish/config.fish", fish: true}
	case "sh", "dash", "ash", "ksh", "mksh", "yash":
		return Shell{StartupFile: "~/.profile"}
	}
	return Shell{StartupFile: "your shell's startup file"}
}

// Line is the shell's line that puts dir first on PATH.
func (k Shell) Line(dir string) string {
	if k.fish {
		return "set -gx PATH " + dir + " $PATH"
	}
	return fmt.Sprintf("export PATH=\"%s:$PATH\"", dir)
}

// Holds reports whether dir is one of path's entries; an entry starting
// with "~/" is read from home, as shells do.
func Holds(dir, path, home string) bool {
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
