package claude

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/download"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/versions/items"
)

// keep lists the versions whose files stay: the one in use, the previous
// usable one, the rollout's, any a launch spec or a running service names,
// and any being downloaded, tried or waiting for its turn; sweep adds those byHand lists and those
// that a switch of nestbox's version or a kept backup set names. A
// service restart, a crash restart or a start ordered meanwhile starts from
// one of these, so removing any other cannot kill a starting process (on
// macOS a start whose file loses the link it was opened by is killed by the
// system).
func (m *Part) keep() map[string]bool {
	keep := map[string]bool{}
	add := func(v string) {
		if v != "" {
			keep[v] = true
		}
	}
	add(m.active)
	add(m.previous)
	if !m.ro.Over() {
		add(m.ro.Version)
		add(m.ro.Previous)
	}
	f := m.c.Facts()
	for _, name := range f.Folders() {
		add(m.versionFor(name))
		add(f.ClaudeVersion(ipc.Folder(name)))
		if sp, ok := m.c.Servers().Spec(name); ok {
			add(m.c.Layout().ClaudeVersionOf(sp.Exe))
		}
	}
	if m.chk.outcome == coredecl.OutcomeCheckFailed && m.chk.reason == coredecl.ReasonCheckFailed && lower(m.active, m.chk.found) {
		// It may be here whole, and have failed to start: it is not fetched anew at
		// each check. Files of it that are not the ones published now fail with
		// another code, and go.
		add(m.chk.found)
	}
	for name, v := range m.vers {
		// One that is newer than the one in use and verified waits for its turn, as
		// after a switch of nestbox that came into its rollout.
		waits := v.State == items.Verified && v.Reason == "" && lower(m.active, name)
		if v.State == items.Downloading || v.State == items.Trial || waits {
			add(name)
		}
	}
	return keep
}

// byHand lists the versions that sessions nestbox claude opened run.
func (m *Part) byHand() ([]string, error) {
	var out []string
	err := m.c.Tx(func(tx *store.Tx) error {
		recs, err := core.Sessions(m.c, tx)
		for _, r := range recs {
			if r.Claude != "" {
				out = append(out, r.Claude)
			}
		}
		return err
	})
	if errors.Is(err, core.ErrNoReader) {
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

// sweep answers the sweep: the versions nothing runs or may start from are
// deleted, folder and hard link. A bad or held version keeps its row, so it
// is not fetched again; the row of another deleted version goes with it.
// The install lock is taken before the versions to keep are read, and held
// until the worker has deleted the others: an install, in this process or
// another, downloads and records its version under that lock, so the sweep
// either sees the record or finds the lock held and deletes nothing. Nor is
// anything deleted before the version install verified is in use: install
// puts its version in place before it records it.
func (m *Part) sweep(any) {
	if m.taking.Load() || m.rep.checking || m.active == "" {
		return
	}
	l := m.c.Layout()
	if _, err := os.Stat(l.ClaudeVersions()); err != nil {
		return
	}
	release, err := download.Lock(l)
	if errors.Is(err, download.ErrBusy) {
		m.c.Log().Info("claude.sweep", "a Claude Code install is under way; the versions are swept next time")
		return
	}
	if err != nil {
		m.c.Log().WarnErr("claude.sweep", err, "an unused Claude Code version could not be deleted")
		return
	}
	keep := m.keep()
	byHand, err := m.byHand()
	if err != nil {
		release()
		m.c.Log().WarnErr("claude.sweep", logx.Code(err, "db_read"), "the sessions opened by hand could not be read; nothing is deleted")
		return
	}
	for _, v := range byHand {
		keep[v] = true
	}
	if v := m.installRecorded(); v != "" {
		keep[v] = true
	}
	named, err := switchlog.KeptVersions(l)
	if err != nil {
		release()
		m.c.Log().WarnErr("claude.sweep", err, "the versions that a switch or a backup set needs could not be read; nothing is deleted")
		return
	}
	if named.Unread != nil {
		m.c.Log().WarnErr("claude.sweep", named.Unread, "a kept backup set could not be read; the version in its name stays")
	}
	maps.Copy(keep, named.ClaudeCode)
	core.Go(m.c, "claude.sweep", 0, keep, func(_ context.Context, keep map[string]bool) ([]string, error) {
		defer release()
		var removed []string
		err := func() error {
			entries, err := os.ReadDir(l.ClaudeVersions())
			if err != nil {
				return nil
			}
			if m.sweepListed != nil {
				m.sweepListed()
			}
			// A download that began after the keep list was taken writes a
			// folder this list does not name; the next sweep looks again.
			if m.taking.Load() {
				return nil
			}
			for _, e := range entries {
				// Only a version's folder is swept: the install lock file and
				// anything else whose name starts with a dot is not a version.
				if keep[e.Name()] || !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				// The hard link first: a repair never takes content from a
				// version on its way out.
				_ = os.Remove(l.ClaudeLink(e.Name()))
				if err := os.RemoveAll(filepath.Join(l.ClaudeVersions(), e.Name())); err != nil {
					return err
				}
				removed = append(removed, e.Name())
			}
			return nil
		}()
		return removed, err
	}, func(removed []string, err error) {
		if err != nil {
			m.c.Log().WarnErr("claude.sweep", err, "an unused Claude Code version could not be deleted")
		}
		if len(removed) == 0 {
			return
		}
		m.write(func(*store.Tx) error {
			for _, name := range removed {
				if v := m.vers[name]; v != nil && !v.SetAside() &&
					!m.keep()[name] {
					delete(m.vers, name)
					m.saveVersion(name)
				}
			}
			return nil
		})
		m.tellVersions()
		m.c.Log().Info("claude.sweep", "unused Claude Code versions deleted", "versions", slices.Sorted(slices.Values(removed)))
	})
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
	}
	m.advance()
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
