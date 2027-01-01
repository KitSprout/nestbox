package fsx

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// RealPath is the folder's resolved path (links followed) spelled with the
// letter case it has on disk: macOS ignores case, so a path typed in other
// letters names the same folder, and Claude Code's trust key and the check
// "already served" must use one spelling. It fails for a path that does not
// exist or is not a folder.
func RealPath(p string) (string, error) {
	if !filepath.IsAbs(p) {
		return "", fmt.Errorf("%q is not an absolute path", p)
	}
	r, err := filepath.EvalSymlinks(filepath.Clean(p))
	if err != nil {
		return "", err
	}
	st, err := os.Stat(r)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("%s is not a folder", p)
	}
	if runtime.GOOS == "darwin" {
		r = onDiskCase(r)
	}
	return r, nil
}

// onDiskCase replaces each component of an existing path by the spelling its
// folder lists it under: in another letter case, or with a letter's accent written
// in the other way, which the system alone knows for the same name.
func onDiskCase(p string) string {
	vol := filepath.VolumeName(p)
	rest := strings.TrimPrefix(p, vol)
	out := string(filepath.Separator)
	for _, part := range strings.Split(rest, string(filepath.Separator)) {
		if part == "" {
			continue
		}
		name, listed := part, false
		if entries, err := os.ReadDir(out); err == nil {
			for _, e := range entries {
				if e.Name() == part {
					name, listed = part, true
					break
				}
				if strings.EqualFold(e.Name(), part) {
					name, listed = e.Name(), true
				}
			}
			if at, err := os.Stat(filepath.Join(out, part)); err == nil && !listed {
				for _, e := range entries {
					if fi, err := e.Info(); err == nil && e.IsDir() && os.SameFile(at, fi) {
						name = e.Name()
						break
					}
				}
			}
		}
		out = filepath.Join(out, name)
	}
	return vol + out
}

// TrustKey is the folder under which Claude Code records the trust of
// folder: inside a git repository its root (for a linked worktree the main
// repository's), otherwise the folder itself, whose trust covers its
// subfolders. The repository is found by looking for .git upwards from the
// real path, as Claude Code does; no program is run.
func TrustKey(folder string) (string, error) {
	real, err := RealPath(folder)
	if err != nil {
		return "", err
	}
	return RepoRoot(real), nil
}

// RepoRoot is the nearest enclosing repository root of dir, or dir itself
// outside any repository. A .git folder marks a root; a .git file marks a
// linked worktree, which gives its main checkout, or a submodule, which is
// its own root.
func RepoRoot(dir string) string {
	for d := dir; ; {
		if st, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			if st.IsDir() {
				return d
			}
			if st.Mode().IsRegular() {
				return worktreeMain(d)
			}
		}
		parent := filepath.Dir(d)
		if parent == d {
			return dir
		}
		d = parent
	}
}

// gitFileTarget is the folder root's .git file points to, resolved; "" when the
// file says none.
func gitFileTarget(root string) string {
	b, err := os.ReadFile(filepath.Join(root, ".git"))
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(line), "gitdir:")
	if !ok {
		return ""
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(root, gitdir)
	}
	if r, err := filepath.EvalSymlinks(gitdir); err == nil {
		gitdir = r
	}
	return filepath.Clean(gitdir)
}

// Holds reports whether path is dir or lies below it.
func Holds(dir, path string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// worktreeMain is the main checkout when root's .git file points into
// <main>/.git/worktrees/<name>, otherwise root.
func worktreeMain(root string) string {
	gitdir := gitFileTarget(root)
	if gitdir == "" {
		return root
	}
	worktrees := filepath.Dir(filepath.Clean(gitdir))
	dotGit := filepath.Dir(worktrees)
	if filepath.Base(worktrees) == "worktrees" && filepath.Base(dotGit) == ".git" {
		return filepath.Dir(dotGit)
	}
	return root
}

// GitDir is where the .git file of the nearest repository above dir points: the
// git folder of a linked worktree or a submodule, which lies in another
// repository. "" when dir's repository has a .git folder, or there is none.
func GitDir(dir string) string {
	for d := dir; ; d = filepath.Dir(d) {
		st, err := os.Stat(filepath.Join(d, ".git"))
		if err == nil && st.IsDir() || err != nil && d == filepath.Dir(d) {
			return ""
		}
		if err == nil && st.Mode().IsRegular() {
			return gitFileTarget(d)
		}
	}
}
