package backup

// The backup set: the transcripts of each folder's sessions and the
// memory folders Claude Code keeps for it. Never the whole home directory or
// config folder, the data location, secrets/ or login data.

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/layout"
)

// worktreeMark follows a folder's encoded name in the project folder of a
// session in worktree mode (Claude Code's worktrees are in
// <folder>/.claude/worktrees/<name>, which encodes to "--claude-worktrees-").
const worktreeMark = "--claude-worktrees-"

// credentialsName is Claude Code's login file's name.
const credentialsName = ".credentials.json"

// folder is a folder whose sessions the backup and the index cover: a
// listed folder, the host entry, or a removed one, for which Exclude is what was
// set when it was removed.
type folder struct {
	Short   string
	Path    string
	Exclude bool
	Removed bool
}

// sessionRef is what the sessions' records know of one transcript.
type sessionRef struct {
	Folder     string
	Transcript string
}

// projectName is the name of a working folder's project folder under the
// config folder's projects/.
func projectName(l layout.Layout, path string) string {
	return filepath.Base(l.ClaudeProjectDir(path))
}

// transcriptMatch tells whether a project folder's name is one of the
// working folder's: named after its path or its real path, or a worktree's
// beside it. Whether or not it exists: a restore looks for what a backup holds.
func transcriptMatch(l layout.Layout, path string) func(name string) bool {
	names := []string{projectName(l, path)}
	if real, err := filepath.EvalSymlinks(path); err == nil && real != path {
		names = append(names, projectName(l, real))
	}
	return func(name string) bool {
		for _, n := range names {
			if rest, ok := strings.CutPrefix(name, n); ok && (rest == "" || strings.HasPrefix(rest, worktreeMark)) {
				return true
			}
		}
		return false
	}
}

// transcriptDirs lists the existing project folders of a working folder.
func transcriptDirs(l layout.Layout, path string) []string {
	projects := filepath.Join(l.ConfigDir, "projects")
	ents, err := os.ReadDir(projects)
	if err != nil {
		return nil
	}
	match := transcriptMatch(l, path)
	var out []string
	for _, e := range ents {
		if e.IsDir() && match(e.Name()) {
			out = append(out, filepath.Join(projects, e.Name()))
		}
	}
	return out
}

// memoryCandidates are the memory folders a working folder may have, whether
// or not they exist, each once: the default <config>/projects/<project of
// the repository's root>/memory, then autoMemoryDirectory of the folder's
// local settings file and of the user settings, and of its shared settings
// file only when it points inside the folder. None
// is ever the home folder, the config folder or the data location, or above
// one of them.
func memoryCandidates(l layout.Layout, path string) []string {
	key, err := fsx.TrustKey(path)
	if err != nil {
		key = path
	}
	var dirs []string
	add := func(dir string) {
		if dir != "" && !capped(l, dir) && !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
	}
	add(filepath.Join(l.ConfigDir, "projects", projectName(l, key), "memory"))
	claude := filepath.Join(path, ".claude")
	add(autoMemoryDirectory(filepath.Join(claude, "settings.local.json"), l.Home))
	add(autoMemoryDirectory(l.UserSettings(), l.Home))
	// A shared file may come with a repository; its value counts only inside
	// the folder itself.
	if shared := autoMemoryDirectory(filepath.Join(claude, "settings.json"), l.Home); shared != "" &&
		within(resolved(shared), resolved(path)) {
		add(shared)
	}
	return dirs
}

// capped: dir may never be a memory folder: the home folder itself, or the
// config folder or the data location or one of their ancestors.
func capped(l layout.Layout, dir string) bool {
	for _, d := range []string{filepath.Clean(dir), resolved(dir)} {
		if l.Home != "" && (d == filepath.Clean(l.Home) || d == resolved(l.Home)) {
			return true
		}
		for _, b := range []string{l.ConfigDir, l.Data} {
			if b == "" {
				continue
			}
			for _, bb := range []string{filepath.Clean(b), resolved(b)} {
				if d == bb || within(bb, d) {
					return true
				}
			}
		}
	}
	return false
}

// autoMemoryDirectory reads the setting from a Claude Code settings file: ""
// when missing, or not an absolute path or "~/...".
func autoMemoryDirectory(settingsFile, home string) string {
	b, err := os.ReadFile(settingsFile)
	if err != nil {
		return ""
	}
	var doc struct {
		Dir string `json:"autoMemoryDirectory"`
	}
	if json.Unmarshal(b, &doc) != nil || doc.Dir == "" {
		return ""
	}
	if rest, ok := strings.CutPrefix(doc.Dir, "~/"); ok {
		return filepath.Join(home, rest)
	}
	if filepath.IsAbs(doc.Dir) {
		return filepath.Clean(doc.Dir)
	}
	return ""
}

// leftOut are the short names whose sessions are left out. A folder is its path, whatever
// name it had: the listed one at a path decides for those removed from there before, and
// where none is listed the one removed last. The folders come the oldest first.
func leftOut(folders []folder) map[string]bool {
	places := make([]string, len(folders))
	decides := map[string]folder{}
	for i, f := range folders {
		place, err := fsx.RealPath(f.Path)
		if err != nil {
			place = resolved(f.Path)
		}
		places[i] = place
		if of, ok := decides[place]; !ok || of.Removed {
			decides[place] = f
		}
	}
	out := map[string]bool{}
	for i, f := range folders {
		if !f.Removed && f.Exclude || f.Removed && decides[places[i]].Exclude {
			out[f.Short] = true
		}
	}
	return out
}

// backupSet lists the files of the backup set: every transcript under the
// project folders of each folder not excluded (subagents' included), its
// memory files, and each recorded transcript of a folder not excluded. No
// login data and nothing under secrets/, and no file twice.
func backupSet(l layout.Layout, folders []folder, refs []sessionRef) []file {
	excluded := leftOut(folders)
	seen := map[string]bool{}
	var out []file
	add := func(path string) {
		path = filepath.Clean(path)
		if seen[path] || denied(l, path) {
			return
		}
		seen[path] = true
		out = append(out, file{Rel: relName(l, path), Path: path})
	}
	for _, f := range folders {
		if excluded[f.Short] || f.Path == "" {
			continue
		}
		for _, dir := range transcriptDirs(l, f.Path) {
			walkFiles(dir, func(p string) bool { return strings.HasSuffix(p, ".jsonl") }, add)
		}
		for _, dir := range memoryCandidates(l, f.Path) {
			walkFiles(dir, func(string) bool { return true }, add)
		}
	}
	for _, r := range refs {
		if r.Transcript != "" && filepath.IsAbs(r.Transcript) && !excluded[r.Folder] {
			add(r.Transcript)
		}
	}
	slices.SortFunc(out, func(a, b file) int { return strings.Compare(a.Rel, b.Rel) })
	return out
}

func walkFiles(root string, want func(string) bool, add func(string)) {
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() && want(p) {
			add(p)
		}
		return nil
	})
}

// relName is a file's name under a run's folder.
func relName(l layout.Layout, path string) string {
	if rel, err := filepath.Rel(l.ConfigDir, path); err == nil && filepath.IsLocal(rel) {
		return filepath.ToSlash(rel)
	}
	return "external/" + strings.TrimPrefix(filepath.ToSlash(path), "/")
}

// denied: login data, Claude Code's global state file or anything under
// secrets/, however it got into the set.
func denied(l layout.Layout, path string) bool {
	for _, p := range []string{path, resolved(path)} {
		if filepath.Base(p) == credentialsName || p == l.GlobalConfig() {
			return true
		}
		for _, s := range []string{l.Secrets(), resolved(l.Secrets())} {
			if p == s || within(p, s) {
				return true
			}
		}
	}
	return false
}

// within: path lies strictly under dir.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && filepath.IsLocal(rel)
}

// resolved is p with the links of its longest existing part followed.
func resolved(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return filepath.Join(r, rest)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(p, rest)
		}
		rest = filepath.Join(filepath.Base(p), rest)
		p = parent
	}
}
