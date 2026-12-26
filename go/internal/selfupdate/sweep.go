package selfupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switching"
)

// sweep deletes the version folders nothing needs. Kept: bin/nestbox's
// target and the previous one, the running warden's and the keeper's, the
// known-good warden, a keeper on trial, a version placed and newer than the
// running one (its trial is under way), and the previous warden's while a
// service started before the update still runs on its plugin, and those that a
// conversion being prepared or a switch without a result goes to or by way
// of. Nothing is deleted while a check, a download or a repair runs. Executables of versions outside
// this set are not started by anything, so removing them cannot kill a start.
//
// It works under the lock of the versions folder, which install holds from
// writing a new version until bin/nestbox names it; while install holds it,
// nothing is deleted, and the link is read under it.
func (m *Module) sweep() {
	if m.checking || m.repairing || m.going() && !m.run.ready {
		return
	}
	release, err := fsx.TryLock(m.c.Layout().NestboxVersionsLock())
	if errors.Is(err, fsx.ErrLocked) {
		m.c.Log().Info("selfupdate.sweep", "an install is placing a version; the versions are swept next time")
		return
	}
	if err != nil {
		m.c.Log().WarnErr("selfupdate.sweep", err, "the lock of the versions folder could not be taken")
		return
	}
	defer release()
	keep := map[string]bool{m.c.Version(): true, m.st.PreviousBin: true}
	if t, err := os.Readlink(m.c.Layout().Bin()); err == nil {
		keep[versionOf(t)] = true
	}
	k := m.c.Facts().Keeper()
	keep[k.Version], keep[k.KnownGoodWarden] = true, true
	if k.Trial != nil {
		keep[k.Trial.Version] = true
	}
	for name, v := range m.vers {
		if v.State == statePlaced && releases.Compare(name, m.c.Version()) > 0 {
			keep[name] = true
		}
	}
	for _, v := range m.switchVersions() {
		keep[v] = true
	}
	if m.oldPluginInUse() {
		keep[m.st.PrevWarden] = true
	}
	// Every service runs the plugin, and so the hook program, of the version
	// its spec names until it restarts, however many updates went by.
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if sp, ok := f.Spec(folder); ok {
			keep[pluginVersion(m.c.Layout().NestboxVersions(), sp.Env)] = true
		}
	}
	dir := m.c.Layout().NestboxVersions()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var removed []string
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || keep[name] {
			continue
		}
		if !strings.HasPrefix(name, ".placing-") && !releases.ValidVersion(name) {
			continue // not a version folder of nestbox's
		}
		if err := os.RemoveAll(filepath.Join(dir, name)); err != nil {
			m.c.Log().WarnErr("selfupdate.sweep", err, "an unneeded version could not be deleted", "version", name)
			continue
		}
		removed = append(removed, name)
	}
	if len(removed) == 0 {
		return
	}
	m.c.Log().Info("selfupdate.sweep", "unneeded nestbox versions deleted", "versions", strings.Join(removed, ","))
	err = m.c.Tx(func(tx *store.Tx) error {
		for _, name := range removed {
			if v := m.vers[name]; v != nil && v.State == statePlaced {
				if _, err := tx.Exec(`DELETE FROM selfupdate_versions WHERE version = ?`, name); err != nil {
					return err
				}
				delete(m.vers, name)
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("selfupdate.sweep", err, "the records of deleted versions could not be removed")
	}
}

// switchVersions are the versions that a conversion being prepared, or the
// journal of a switch that has no result yet, names.
func (m *Module) switchVersions() []string {
	out := []string{m.st.Forced}
	if m.going() {
		for _, c := range m.run.w.ByWay {
			out = append(out, c.Version)
		}
	}
	if j, err := switching.Read(m.c.Layout().SwitchJournal()); err == nil && j.Under() {
		out = append(append(out, j.To), j.ByWay...)
	}
	return out
}

// oldPluginInUse says whether a service started before the update still runs.
func (m *Module) oldPluginInUse() bool {
	if m.st.UpdatedAt.IsZero() || m.st.PrevWarden == "" {
		return false
	}
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if s, ok := f.Service(folder); ok && s.State != ipc.StateStopped && !s.Start.IsZero() && s.Start.Before(m.st.UpdatedAt) {
			return true
		}
	}
	return false
}

// pluginEnv is the variable of a service's environment that names its
// plugin folder, versions/nestbox/<version>/plugin.
const pluginEnv = "CLAUDE_CODE_PLUGIN_DIRS="

// pluginVersion is the nestbox version whose plugin a spec's environment
// names, or "" when it names none under versions.
func pluginVersion(versions string, env []string) string {
	for _, kv := range env {
		dir, ok := strings.CutPrefix(kv, pluginEnv)
		if !ok {
			continue
		}
		rel, err := filepath.Rel(versions, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			return ""
		}
		v, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
		return v
	}
	return ""
}

// servicePlugin is the nestbox version whose plugin the folder's service has,
// also between two of its starts: the one the launch spec names that it was
// started with. "" when it is stopped, when it was not started with the spec
// held for its folder, or when that names no version's plugin.
func (m *Module) servicePlugin(folder string) string {
	f := m.c.Facts()
	s, known := f.Service(folder)
	spec, held := f.Spec(folder)
	if !known || s.State == ipc.StateStopped || !held || s.SpecID == "" || s.SpecID != spec.SpecID {
		return ""
	}
	return pluginVersion(m.c.Layout().NestboxVersions(), spec.Env)
}
