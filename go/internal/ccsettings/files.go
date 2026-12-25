package ccsettings

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"nestbox/internal/layout"
	"nestbox/internal/logx"
)

// Scope is the level a settings file belongs to. The constants are in Claude
// Code's order of precedence, highest first.
type Scope int

const (
	Managed Scope = iota + 1 // managed settings, set by the host's administrator
	Service                  // the service settings file nestbox passes with --settings (the command line level)
	Local                    // a folder's .claude/settings.local.json
	Shared                   // a folder's .claude/settings.json
	User                     // settings.json in the config folder
)

func (s Scope) String() string {
	switch s {
	case Managed:
		return "managed"
	case Service:
		return "service"
	case Local:
		return "local"
	case Shared:
		return "shared"
	case User:
		return "user"
	}
	return fmt.Sprintf("Scope(%d)", int(s))
}

// File is one settings file and its level.
type File struct {
	Scope Scope
	Path  string
}

var (
	// ErrManaged: managed settings are never written.
	ErrManaged = errors.New("managed settings are never written by nestbox")
	// ErrNotTarget: the file is not one a Claude Code setting is written to.
	ErrNotTarget = errors.New("this file is not a target for a Claude Code setting")
)

// Set is the settings files that apply to one folder (or the entry), by
// level. The files need not exist.
type Set struct {
	Folder string
	Entry  bool // Folder is the host entry's working folder
	// Managed: managed-settings.json, then the drop-ins of
	// managed-settings.d/ in the order Claude Code merges them (name order,
	// a later one over an earlier one).
	Managed []File
	// ManagedErr says why managed-settings.d/ could not be listed; its
	// drop-ins are then missing from Managed.
	ManagedErr error
	// Service is the service settings file; Files leaves it empty, and the
	// caller that knows the folder's service fills it in.
	Service File
	Local   File
	// OwnLocal is the folder's own local file when the folder lies below the
	// repository root that holds Local: Claude Code reads both as one level,
	// Local winning on the same key. It is empty otherwise, and never a write
	// target, since a value written there is hidden by the same key in Local.
	OwnLocal File
	Shared   File
	User     File
}

// Ordered lists the files by precedence, highest first; of the managed files
// the last merged is the highest, and an empty Service is left out.
func (s Set) Ordered() []File {
	out := slices.Clone(s.Managed)
	slices.Reverse(out)
	if s.Service.Path != "" {
		out = append(out, s.Service)
	}
	// Claude Code merges the root's local file and the folder's own as one
	// level, reading the root's last, so the root's value wins on a key.
	out = append(out, s.Local)
	if s.OwnLocal.Path != "" {
		out = append(out, s.OwnLocal)
	}
	return append(out, s.Shared, s.User)
}

// Target is the file a Claude Code setting is written to for a scope; scope
// 0 means the default: the entry's shared file for the entry, the local file
// for a folder. Managed settings and the service settings file are refused.
func (s Set) Target(scope Scope) (File, error) {
	switch scope {
	case 0:
		if s.Entry {
			return s.Shared, nil
		}
		return s.Local, nil
	case Local:
		return s.Local, nil
	case Shared:
		return s.Shared, nil
	case User:
		return s.User, nil
	case Managed:
		return File{}, logx.Code(ErrManaged, codeManaged)
	}
	return File{}, logx.Code(fmt.Errorf("%v: %w", scope, ErrNotTarget), codeNotTarget)
}

// Locator finds the settings files of folders on one host.
type Locator struct {
	UserSettings string // the config folder's settings.json
	ManagedDir   string // the folder of the managed settings files; "" for none
	Entry        string // the host entry's working folder
}

// NewLocator is the locator of a layout on a platform (runtime.GOOS).
func NewLocator(l layout.Layout, goos string) Locator {
	return Locator{UserSettings: l.UserSettings(), ManagedDir: managedDir(goos), Entry: l.Entry}
}

// managedDir is the system folder of Claude Code's managed settings files,
// "" on a platform with none.
func managedDir(goos string) string {
	switch goos {
	case "darwin":
		return "/Library/Application Support/ClaudeCode"
	case "linux":
		return "/etc/claude-code"
	}
	return ""
}

// Files lists the settings files of folder, an absolute path: the shared
// file in the folder itself; the local file at the repository root, at the
// main checkout for a worktree, else beside the shared file; the user
// settings; the managed files.
func (l Locator) Files(folder string) (Set, error) {
	if !filepath.IsAbs(folder) {
		return Set{}, fmt.Errorf("folder %q is not an absolute path", folder)
	}
	folder = filepath.Clean(folder)
	s := Set{
		Folder: folder,
		Entry:  l.Entry != "" && folder == filepath.Clean(l.Entry),
		Shared: File{Scope: Shared, Path: filepath.Join(folder, ".claude", "settings.json")},
		Local:  File{Scope: Local, Path: filepath.Join(localDir(folder), ".claude", "settings.local.json")},
		User:   File{Scope: User, Path: l.UserSettings},
	}
	if own := filepath.Join(folder, ".claude", "settings.local.json"); own != s.Local.Path {
		s.OwnLocal = File{Scope: Local, Path: own}
	}
	s.Managed, s.ManagedErr = managedFiles(l.ManagedDir)
	return s, nil
}

// SharingLocal returns the folders among folders whose local file is local,
// in the order given: those a write to that file also reaches.
func (l Locator) SharingLocal(local string, folders []string) ([]string, error) {
	var out []string
	for _, f := range folders {
		s, err := l.Files(f)
		if err != nil {
			return nil, err
		}
		if s.Local.Path == filepath.Clean(local) {
			out = append(out, f)
		}
	}
	return out, nil
}

// managedFiles lists managed-settings.json and the drop-ins of
// managed-settings.d/ (*.json, hidden ones aside) in name order. A drop-in
// folder that cannot be listed is reported and adds none.
func managedFiles(dir string) ([]File, error) {
	if dir == "" {
		return nil, nil
	}
	files := []File{{Scope: Managed, Path: filepath.Join(dir, "managed-settings.json")}}
	drops := filepath.Join(dir, "managed-settings.d")
	entries, err := os.ReadDir(drops)
	if errors.Is(err, fs.ErrNotExist) {
		return files, nil
	}
	if err != nil {
		return files, err
	}
	var names []string
	for _, e := range entries {
		if n := e.Name(); !strings.HasPrefix(n, ".") && strings.HasSuffix(n, ".json") {
			names = append(names, n)
		}
	}
	sort.Strings(names)
	for _, n := range names {
		files = append(files, File{Scope: Managed, Path: filepath.Join(drops, n)})
	}
	return files, nil
}

// localDir is the folder whose .claude/ holds folder's local file: the
// nearest enclosing repository root, or for a linked worktree the main
// checkout; folder itself outside a repository. Only files are read; git is
// not run.
func localDir(folder string) string {
	for d := folder; ; {
		g := filepath.Join(d, ".git")
		if fi, err := os.Lstat(g); err == nil {
			if !fi.IsDir() {
				if main, ok := mainCheckout(g); ok {
					return main
				}
			}
			return d
		}
		parent := filepath.Dir(d)
		if parent == d {
			return folder
		}
		d = parent
	}
}

// mainCheckout reads a .git file ("gitdir: <dir>"). A linked worktree's git
// folder holds a commondir file naming the main repository's .git folder,
// whose parent is the main checkout; a submodule's has none.
func mainCheckout(gitFile string) (string, bool) {
	data, err := os.ReadFile(gitFile)
	if err != nil {
		return "", false
	}
	var gitdir string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "gitdir:"); ok {
			gitdir = strings.TrimSpace(v)
			break
		}
	}
	if gitdir == "" {
		return "", false
	}
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(filepath.Dir(gitFile), gitdir)
	}
	common, err := os.ReadFile(filepath.Join(gitdir, "commondir"))
	if err != nil {
		return "", false
	}
	c := strings.TrimSpace(string(common))
	if !filepath.IsAbs(c) {
		c = filepath.Join(gitdir, c)
	}
	c = filepath.Clean(c)
	if filepath.Base(c) != ".git" {
		return "", false // a bare repository has no main checkout
	}
	return filepath.Dir(c), true
}
