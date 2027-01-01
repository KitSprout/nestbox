package claude

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/download"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/kept"
)

// grounds are why versions stay: beside the one in use and the previous usable one those
// of the rollout, any that waits for its turn or is being fetched, and any that a launch
// spec or a running service names, since a restart ordered meanwhile starts from it (on
// macOS a start whose file loses the link it was opened by is killed by the system).
func (m *Part) grounds() kept.Grounds {
	g := kept.Grounds{InUse: m.active, Previous: m.previous}
	if !m.ro.Over() {
		g.Trial = append(g.Trial, m.ro.Version, m.ro.Previous)
	}
	f, l := m.c.Facts(), m.c.Layout()
	if f.Keeper().State == facts.KeeperUnknown {
		g.Unknown = "the keeper"
	}
	for _, name := range f.Folders() {
		of := ipc.Folder(name)
		runs, given := f.ClaudeVersion(of), ""
		sp, ok := m.c.Servers().Spec(name)
		if ok {
			given = l.ClaudeVersionOf(sp.Exe)
		}
		g.Running = append(g.Running, m.versionFor(name), runs, given)
		p, _ := m.c.Servers().State(name)
		replaced := p.SpecID != "" && p.SpecID != m.c.Servers().SpecID(name) // it still ends, for a spec that is there already
		if p.State == ipc.StateRunning && (runs == "" && (!ok || given != "") || replaced && m.startedWith[name] != p.PID) {
			g.Unknown = "the service of " + name
		}
	}
	if m.chk.outcome == api.OutcomeCheckFailed && m.chk.reason == api.ReasonCheckFailed && lower(m.active, m.chk.found) {
		// It may be here whole, and have failed to start: it is not fetched anew at
		// each check. Files of it that are not the ones published now fail with
		// another code, and go.
		g.Placing = append(g.Placing, m.chk.found)
	}
	for name, v := range m.vers {
		switch {
		case v.State == items.Downloading:
			g.Placing = append(g.Placing, name)
		case v.State == items.Trial, v.State == items.Verified && v.Reason == "" && lower(m.active, name):
			// A verified one newer than the one in use waits for its turn, as after a
			// switch of nestbox that came into its rollout.
			g.Trial = append(g.Trial, name)
		}
	}
	return g
}

// byHand lists the versions that sessions nestbox claude opened run.
func (m *Part) byHand() ([]string, error) {
	var out []string
	err := m.c.Tx(func(tx *store.Tx) error {
		recs, err := records.Sessions(m.c, tx)
		for _, r := range recs {
			if r.Claude != "" {
				out = append(out, r.Claude)
			}
		}
		return err
	})
	if errors.Is(err, records.ErrNoReader) {
		err = nil
	}
	return out, err
}

// installKept is how long the version install recorded is kept though the
// warden does not run it: a rerun of install that downloaded a version newer
// than the one in use goes on using it (its login and entry steps) after it
// recorded it.
const installKept = time.Hour

// installRecorded is the version install recorded within installKept, ""
// when none.
func (m *Part) installRecorded() string {
	var raw string
	var at int64
	err := m.c.Tx(func(tx *store.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'setup_steps'`).
			Scan(&n); err != nil || n == 0 {
			return err
		}
		err := tx.QueryRow(`SELECT value, at FROM setup_steps WHERE name = ?`, sysservice.ClaudeRow).Scan(&raw, &at)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		return err
	})
	if err != nil || raw == "" || m.c.Now().Sub(time.Unix(at, 0)) > installKept {
		return ""
	}
	var r struct {
		Version string `json:"version"`
	}
	_ = json.Unmarshal([]byte(raw), &r)
	return r.Version
}

// Shelf is where the versions of Claude Code stand; false while none is swept: during a
// check, a fetch or a repair, and before the version that install verified is in use,
// since install puts it in its place before it records it.
func (m *Part) Shelf() (kept.Shelf, bool) {
	l := m.c.Layout()
	return kept.Shelf{Kind: items.OfClaude, Folder: l.ClaudeVersions(),
		IsVersion: download.IsVersionFolder, // a folder of any other name is not nestbox's
		Lock: func() (func(), error) {
			release, err := download.Lock(l)
			if errors.Is(err, download.ErrBusy) {
				err = kept.ErrBusy
			}
			return release, err
		},
		Grounds: func() (kept.Grounds, error) {
			g := m.grounds()
			byHand, err := m.byHand()
			if err != nil {
				return g, logx.Code(fmt.Errorf("the sessions opened by hand: %w", err), "db_read")
			}
			g.Running = append(g.Running, byHand...)
			g.Placing = append(g.Placing, m.installRecorded())
			return g, nil
		},
		Busy: func() bool {
			if m.sweepListed != nil {
				m.sweepListed()
			}
			return m.taking.Load()
		},
		// The hard link first: a repair never takes content from a version on its
		// way out.
		Before: func(v string) { _ = os.Remove(l.ClaudeLink(v)) },
		Gone:   m.swept,
	}, !m.taking.Load() && !m.rep.checking && m.active != ""
}

// known says whether it is known which versions run; until then a sweep deletes nothing.
func (m *Part) known() bool { return m.grounds().Unknown == "" }

// Sweep has one run, which sweeps the versions and says false where it passed them over.
// Then, and where it is not known yet which run, it runs once more after a check of the
// files, when neither is so any more: the next sweep would come an hour later.
func (m *Part) Sweep(one func() bool) {
	m.passedOver = nil
	if !one() || !m.known() {
		m.passedOver = func() { one() }
	}
}

// makeUpSweep has the sweep that was passed over run, after what the check found has been
// noted. One that cannot run yet is kept for the next check.
func (m *Part) makeUpSweep() {
	if m.passedOver == nil {
		return
	}
	m.c.At(m.c.Now(), core.Act, "claude.sweep", func() {
		if _, now := m.Shelf(); now && m.passedOver != nil && m.known() {
			do := m.passedOver
			m.passedOver = nil
			do()
		}
	})
}

// swept takes away the rows of deleted versions; that of one set aside stays, so that it
// is not fetched again.
func (m *Part) swept(gone []string) {
	m.write(func(*store.Tx) error {
		for _, name := range gone {
			if v := m.vers[name]; v != nil && !v.SetAside() && v.State != items.Downloading && !slices.Contains([]string{m.active, m.previous, m.ro.Version}, name) {
				delete(m.vers, name)
				m.saveVersion(name)
			}
		}
		return nil
	})
	m.tellVersions()
}

// tellVersions says which versions are there. The row of one set aside
// stays when its executable is deleted; it is not there then, but for one held for
// what it lacks: what was found out of it says when it is tried again. A version
// below the minimum runs no service.
func (m *Part) tellVersions() {
	var list []core.ClaudeVersion
	for name, v := range m.vers {
		put := v.SetAside()
		if v.State == items.Downloading || v.State == items.Available {
			continue
		}
		_, err := os.Lstat(m.c.Layout().ClaudeExe(name))
		gone := put && err != nil
		if gone && v.Reason != reasonCapability {
			continue
		}
		list = append(list, core.ClaudeVersion{Version: name, Usable: !gone && v.State != items.Bad && v.State != items.Refused && !belowMinimum(name)})
	}
	slices.SortFunc(list, func(a, b core.ClaudeVersion) int { return compareStrings(a.Version, b.Version) })
	m.c.Notify(core.NotifyClaudeVersions, list)
}

// processes follows the session processes of a folder's service: one
// that never sent a hook signal shows a version that no longer loads the
// plugin.
func (m *Part) processes(data any) {
	p, ok := data.(core.SessionProcesses)
	if !ok {
		return
	}
	if len(p.Unsignalled) == 0 {
		delete(m.silent, p.Folder)
	} else {
		m.silent[p.Folder] = m.c.Now()
		m.withoutHooks(p.Folder)
	}
	m.advance()
}

// hooksRan takes that the hooks of a folder's sessions run by signals that nobody may take
// yet.
func (m *Part) hooksRan(data any) {
	if h, ok := data.(core.HooksRan); ok {
		m.hookAt[h.Folder] = m.c.Now()
		m.advance()
	}
}

// withoutHooks notes that a version in use runs no hooks, where nothing but it can be used:
// it stays, and what it lacks is shown. Another one would have been held by its first folder.
func (m *Part) withoutHooks(folder string) {
	of := m.c.Facts().ClaudeVersion(ipc.Folder(folder))
	inUse := of == m.active && belowMinimum(m.previous) || !m.ro.Over() && of == m.ro.Version && m.ro.Stage == rollout.Rolling && belowMinimum(m.ro.Previous)
	if inUse {
		// That its hooks ran counts no more where it was seen before this warden, as with
		// another nestbox's plugin.
		core.SeeCapability(m.c, core.CapabilitySeen{Version: of, Capability: "service_plugin", Folder: folder, NoLonger: len(m.hookAt) == 0})
	}
}

// onlineChanged takes a folder coming online after the probe failed as the
// network having returned.
func (m *Part) onlineChanged(ch facts.Change) {
	old, _ := ch.Old.(facts.Verdict)
	now, _ := ch.New.(facts.Verdict)
	if old.Reason == "unreachable" && now.State == "online" {
		m.networkBack()
	}
}
