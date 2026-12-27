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
	"nestbox/internal/switchlog"
)

// sweep deletes the version folders nothing needs. Kept: bin/nestbox's
// target and the previous one, the running warden's and the keeper's, the
// known-good warden, a keeper on trial, a version placed and newer than the
// running one (its trial is under way), those whose plugin a service runs,
// those that a switch under way or a kept backup set names, and those that an
// update being prepared goes to or by way of. Nothing is deleted while a check,
// a download or a repair runs. Executables of versions outside this set are not
// started by anything, so removing them cannot kill a start.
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
	// Read under the lock too: install holds it until the journal names the
	// version it has written.
	named, err := switchlog.KeptVersions(m.c.Layout())
	if err != nil {
		m.c.Log().WarnErr("selfupdate.sweep", err, "the versions that a switch or a backup set needs could not be read; nothing is deleted")
		return
	}
	if named.Unread != nil {
		m.c.Log().WarnErr("selfupdate.sweep", named.Unread, "a kept backup set could not be read; the version in its name stays")
	}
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
	for v := range named.Nestbox {
		keep[v] = true
	}
	keep[m.st.Forced] = true
	if m.going() {
		for _, c := range m.run.w.ByWay {
			keep[c.Version] = true
		}
	}
	// Every service runs the plugin, and so the hook program, of the version
	// its spec names until it restarts, however many updates went by.
	// While one ends for a new spec, the spec held is not the one it runs;
	// with the version it runs not known, nothing is deleted now.
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if sp, ok := f.Spec(ipc.Folder(folder)); ok {
			keep[pluginVersion(m.c.Layout().NestboxVersions(), sp.Env)] = true
		}
		if m.beingReplaced(folder) {
			v, known := m.endingVersion(folder)
			if !known {
				return
			}
			keep[v] = true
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
