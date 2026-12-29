package nestbox

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

// placing begins the name of the folder in which a version is fetched.
const placing = ".placing-"

// Shelf is where the versions of nestbox stand; false while none is swept: during a check,
// a download or a repair. Its lock is held by install from writing a new version until
// bin/nestbox names it, so the link is read under it.
func (m *Part) Shelf() (kept.Shelf, bool) {
	l := m.c.Layout()
	return kept.Shelf{Kind: items.OfNestbox, Folder: l.NestboxVersions(),
		IsVersion: func(name string) bool { return strings.HasPrefix(name, placing) || releases.ValidVersion(name) },
		Lock: func() (func(), error) {
			release, err := fsx.TryLock(l.NestboxVersionsLock())
			if errors.Is(err, fsx.ErrLocked) {
				err = kept.ErrBusy
			}
			return release, err
		},
		Grounds: func() (kept.Grounds, error) { return m.grounds(), nil },
		Gone:    m.swept,
	}, !m.checking && !m.repairing && (!m.going() || m.run.ready)
}

// SweepLater has do run once nothing keeps the versions from being swept, for a sweep that
// passed them over during a check or a repair: the next one would come an hour later, and
// may meet the next repair again.
func (m *Part) SweepLater(do func()) { m.passedOver = do }

// checkEnded says that a check, or what it fetched, is over.
func (m *Part) checkEnded() {
	m.checking = false
	m.makeUpSweep()
}

// makeUpSweep has the sweep that was passed over run, after what ended has been noted, and
// not before the keeper has said what runs: until then nothing is deleted.
func (m *Part) makeUpSweep() {
	if m.passedOver == nil {
		return
	}
	m.c.At(m.c.Now(), core.Act, "nestbox.sweep", func() {
		if _, now := m.Shelf(); now && m.passedOver != nil && m.c.Facts().Keeper().State != facts.KeeperUnknown {
			do := m.passedOver
			m.passedOver = nil
			do()
		}
	})
}

// grounds are why versions stay. In use are the running warden's, the keeper's, the
// known-good warden and bin/nestbox's target.
func (m *Part) grounds() kept.Grounds {
	f := m.c.Facts()
	k := f.Keeper()
	g := kept.Grounds{InUse: m.c.Version(), Previous: m.st.PreviousBin, Running: []string{k.Version, k.KnownGoodWarden}, Placing: []string{m.st.Forced}}
	if t, err := os.Readlink(m.c.Layout().Bin()); err == nil {
		g.Running = append(g.Running, versionOf(t))
	}
	if k.State == facts.KeeperUnknown {
		g.Unknown = "the keeper"
	}
	if k.Trial != nil {
		g.Trial = append(g.Trial, k.Trial.Version)
	}
	for name, v := range m.vers {
		if v.State == items.Verified && releases.Compare(name, m.c.Version()) > 0 {
			g.Trial = append(g.Trial, name)
		}
	}
	if m.going() {
		for _, c := range m.run.w.ByWay {
			g.Placing = append(g.Placing, c.Version)
		}
	}
	// Every service runs the plugin, and so the hook program, of the version its spec
	// names until it restarts, however many updates went by. While one ends for a new
	// spec, the spec held is not the one it runs.
	for _, folder := range f.Folders() {
		sp, ok := m.c.Servers().Spec(folder)
		if ok {
			g.Running = append(g.Running, pluginVersion(m.c.Layout().NestboxVersions(), sp.Env))
		} else if s, _ := m.c.Servers().State(folder); s.State == ipc.StateRunning {
			g.Unknown = "the service of " + folder
		}
		if m.beingReplaced(folder) {
			v, known := m.endingVersion(folder)
			if !known {
				g.Unknown = "the service of " + folder
			}
			g.Running = append(g.Running, v)
		}
	}
	for _, s := range core.Opened(m.c).All() {
		g.Running = append(g.Running, s.Nestbox)
	}
	return g
}

// there says whether a version's files are on the disk.
func (m *Part) there(version string) bool {
	_, err := os.Stat(m.c.Layout().NestboxExe(version))
	return err == nil
}

// swept takes away the rows of deleted versions; that of one set aside stays.
func (m *Part) swept(gone []string) {
	err := m.c.Tx(func(tx *store.Tx) error {
		for _, name := range gone {
			if v := m.vers[name]; v != nil && v.State == items.Verified && !m.there(name) { // a check may have placed it again
				if err := m.rows.Put(tx, name, nil); err != nil {
					return err
				}
				delete(m.vers, name)
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("nestbox.sweep", err, "the records of deleted versions could not be removed")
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
