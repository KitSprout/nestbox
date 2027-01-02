package nestbox

import (
	"maps"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
)

// The services by which a new version is judged: those that were online before its first
// warden ran, and those that came online since while still on the version before, as after
// a wake of the computer. They are kept until the switch has ended, so that one which goes
// down on the new version stays among them whichever warden asks.

// noteOnline takes up which services those are.
func (m *Part) noteOnline() {
	j := m.c.Facts().Switching()
	if j == nil || j.To != m.c.Version() {
		return
	}
	first := false
	if m.onlineOf != j.ID {
		m.onlineOf, m.online, m.gaveWay = j.ID, map[string]bool{}, nil
		known, err := m.loadOnline(j.ID)
		if err != nil {
			m.c.Log().WarnErr("nestbox.online", err, "which services were online when the switch began could not be read")
		}
		if first = !known; first {
			for _, folder := range records.WereOnline(m.c) {
				m.online[folder] = true
			}
		}
	}
	before := len(m.online)
	if j.Stage == switchlog.StageWarden || j.Stage == switchlog.StageServices {
		for _, folder := range m.c.Facts().Folders() {
			if m.otherVersion(folder) != "" && !m.beingReplaced(folder) && m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
				m.online[folder] = true
			}
		}
	}
	if !first && len(m.online) == before {
		return
	}
	if err := m.c.Tx(func(tx *store.Tx) error { return m.saveOnline(tx, j.ID) }); err != nil {
		m.c.Log().WarnErr("nestbox.online", err, "which services were online when the switch began could not be stored")
	}
}

// loadOnline reads the services of the switch of that id; known is false where no warden
// has written them.
func (m *Part) loadOnline(id string) (known bool, err error) {
	err = m.c.Tx(func(tx *store.Tx) error {
		rows, err := tx.Query(`SELECT folder FROM versions_online WHERE switch = ?`, id)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var folder string
			if err := rows.Scan(&folder); err != nil {
				return err
			}
			if known = true; folder != "" {
				m.online[folder] = true
			}
		}
		return rows.Err()
	})
	return known, err
}

// saveOnline writes them in the place of those of an earlier switch. A row without a
// folder says that they were written, also where there is none.
func (m *Part) saveOnline(tx *store.Tx, id string) error {
	if _, err := tx.Exec(`DELETE FROM versions_online`); err != nil {
		return err
	}
	for _, folder := range append([]string{""}, slices.Sorted(maps.Keys(m.online))...) {
		if _, err := tx.Exec(`INSERT INTO versions_online (switch, folder) VALUES (?, ?)`, id, folder); err != nil {
			return err
		}
	}
	return nil
}

// wentDown says whether the folder's service, still on the version before, is not online
// any more, by another cause than the host's network.
func (m *Part) wentDown(folder string) bool {
	v := m.c.Facts().Online(ipc.Folder(folder))
	return m.brought() && v.State != "" && v.State != "online" && !m.away()
}

// onlineSince says whether the folder's service is online by another process than pid, which
// was replaced: what is known can still be the verdict on that one.
func (m *Part) onlineSince(folder string, pid int) bool {
	v := m.c.Facts().Online(ipc.Folder(folder))
	return v.State == "online" && v.Run.PID != pid
}

// brought says whether the services come over to this version in the switch under way.
func (m *Part) brought() bool {
	j := m.c.Facts().Switching()
	return j != nil && j.Stage == switchlog.StageServices
}

// away says whether the host is known to reach nothing.
func (m *Part) away() bool {
	reachable, known := m.c.Facts().Network()
	return known && !reachable
}

// untried says whether changed start options wait for the folder's next restart, which
// would then try both them and the version.
func (m *Part) untried(folder string) bool {
	return slices.ContainsFunc(m.c.Services().Waits(ipc.Folder(folder)), func(w whenidle.Wait) bool { return w.Kind == whenidle.Apply })
}

// preferred are those of from that were online until now and try nothing but the version,
// while there is one; else those that were online until now, else all.
func preferred(from []candidate) []candidate {
	for _, passes := range []func(candidate) bool{
		func(c candidate) bool { return !c.down && !c.untried },
		func(c candidate) bool { return !c.down },
	} {
		if some := slices.DeleteFunc(slices.Clone(from), func(c candidate) bool { return !passes(c) }); len(some) > 0 {
			return some
		}
	}
	return from
}

// hasTime says whether the services come over in an update by itself, which nobody waits
// for: there nothing passes the first service but being online.
func (m *Part) hasTime() bool { return m.brings() != nil && !m.wasAsked() }

// startOnceMore has the first service started once more on the new version: a start now
// and then does not come online in time through no fault of the version.
func (m *Part) startOnceMore(s *judged, p ipc.ServiceProc) {
	m.c.Log().Info("nestbox.first", "the first service is started once more on the new version", "folder", s.folder)
	s.again, s.pid, s.ran, s.by = true, p.PID, false, m.c.Now().Add(m.scaled(api.OnlineWait))
	m.restartFirst(s.folder, p.PID, m.atOnce() || p.State != ipc.StateRunning)
}

// cannotStart leaves out of from the services whose launch spec for this version cannot be
// built, which a restart would start as before.
func (m *Part) cannotStart(from []candidate) []candidate {
	return slices.DeleteFunc(slices.Clone(from), func(c candidate) bool { return m.staleService(c.name) != 0 && !m.newSpecReady(c.name) })
}

// cannotTell says whether the first service of an update by itself is kept from running by
// what is no fault of a version and can last: a hold, a path that is gone, or a cause that a
// person has to clear.
func (m *Part) cannotTell(folder string, v facts.Verdict) bool {
	return m.heldFirst(folder) || !m.c.Facts().PathPresent(folder) || v.State == "needs_action"
}

// servedElsewhere says whether Claude Code refuses the service for now, whatever it runs.
func servedElsewhere(v facts.Verdict) bool { return v.Reason == facts.ReasonAlreadyServed }
