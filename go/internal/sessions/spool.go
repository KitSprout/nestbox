package sessions

import (
	"context"
	"maps"
	"nestbox/internal/sessions/scan"
	"os"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/socket"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// readSpool reads the spool in a worker and takes its signals in the loop.
func (m *Module) readSpool() {
	if m.spoolBusy {
		return
	}
	m.spoolBusy = true
	dir, began := m.c.Layout().Spool(), m.c.Now()
	core.Go(m.c, "sessions_spool", 0, dir, func(_ context.Context, dir string) ([]scan.SpoolFile, error) {
		return scan.ReadSpoolDir(dir)
	}, func(files []scan.SpoolFile, err error) {
		m.spoolBusy = false
		if err != nil {
			m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_unreadable"), "the spool could not be read")
			m.spoolFailed()
			return
		}
		if m.takeSpool(files) {
			m.spoolAt = began
		} else {
			m.lookAtSpool(files, began)
		}
	})
}

// spoolFailed counts a failed read. The first one leaves every folder busy
// (the spool may be read a moment later); a second in a row means the spool is
// not readable now, so the folders are judged by the sessions alone and
// the spool is read again every spoolScanInterval, its signals taken then.
func (m *Module) spoolFailed() {
	m.spoolFails++
	if m.spoolFails >= 2 && !m.spoolRead {
		m.spoolRead = true
		m.judge()
	}
}

// takeSpool hands each spooled signal to the core and deletes what was
// taken, dropped or too old. Until the keeper has said which services it
// holds, or while a new version has not passed, nothing is placed and the spool is read
// again later: false then.
func (m *Module) takeSpool(files []scan.SpoolFile) (taken bool) {
	now := m.c.Now()
	var done []string
	counts := map[string]int{}
	for _, f := range files {
		if f.Bad {
			counts["unreadable"]++
			done = append(done, f.Path)
			continue
		}
		if now.Sub(f.Signal.T) > spoolMaxAge {
			counts["old"]++
			done = append(done, f.Path)
			continue
		}
		seen := false
		if f.Signal.ID != "" {
			if err := m.c.Tx(func(tx *store.Tx) (err error) { seen, err = signalSeen(tx, f.Signal.ID); return }); err != nil {
				m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_ids_unreadable"), "the taken ids could not be read")
				m.spoolFailed()
				return true
			}
		}
		if seen {
			counts["repeated"]++
			done = append(done, f.Path)
			continue
		}
		switch m.c.ReplaySignal(spooledToCore(f.Signal)) {
		case core.ReplayNotReady:
			m.deleteFiles(done)
			return false
		case core.ReplayLater:
			continue
		case core.ReplayPlaced:
			counts["placed"]++
		case core.ReplayRepeated:
			counts["repeated"]++
		case core.ReplayUnplaced:
			if m.placeGone(f.Signal) {
				counts["placed"]++
			} else {
				counts["unplaced"]++
			}
		}
		done = append(done, f.Path)
	}
	if len(files) > 0 {
		m.c.Log().Info("sessions.spool", "the spool was read", "placed", counts["placed"], "repeated",
			counts["repeated"], "unplaced", counts["unplaced"], "old", counts["old"], "unreadable", counts["unreadable"])
	}
	m.spoolFails = 0
	if err := m.c.Tx(pruneSignals); err != nil {
		m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_ids_unwritable"), "the taken ids could not be pruned")
	}
	m.deleteFiles(done)
	if !m.spoolRead {
		m.spoolRead = true
		m.judge()
	}
	return true
}

// lookAtSpool notes whose signals lie in the spool that cannot be taken yet, and tells the
// folders whose hooks run by that. It is read again soon.
func (m *Module) lookAtSpool(files []scan.SpoolFile, began time.Time) {
	m.lookedAt, m.spooled = began, map[string]bool{}
	folders := map[string]bool{}
	for _, f := range files {
		if f.Bad {
			continue
		}
		if folder, session := m.c.SpooledIn(spooledToCore(f.Signal)); folder != "" {
			folders[folder], m.spooled[session] = true, true
		}
	}
	for _, folder := range slices.Sorted(maps.Keys(folders)) {
		m.c.Notify(core.NotifyHooksRan, core.HooksRan{Folder: folder})
	}
	if m.lookAgain == nil {
		m.lookAgain = m.c.At(m.c.Now().Add(processScanInterval), core.Observe, "sessions_spool", func() {
			m.lookAgain = nil
			m.readSpool()
		})
	}
}

// placeGone places a SessionEnd spooled under a service that no longer runs,
// so the core could not place it: at a full stop the keeper ends the warden
// before the services, and every session's SessionEnd is spooled then.
// It goes to the session nestbox knows by the backend id among its
// ancestors, that of the nearest Claude Code, when that session is still active and sent nothing newer
// (a later service may have taken it up again). It reports whether it was
// placed; a session nestbox does not know is never registered by it.
func (m *Module) placeGone(s scan.Spooled) bool {
	if s.Event != "SessionEnd" {
		return false
	}
	id := ""
	anc := spooledToCore(s).Ancestors
	for i := 0; i+1 < len(anc); i++ {
		if a := anc[i]; a.BackendID != "" && a.PPID == anc[i+1].PID && socket.MayBeSession(anc, i) {
			id = a.BackendID
			break
		}
	}
	if id == "" {
		return false
	}
	cv := m.sessions[id]
	if cv == nil {
		if err := m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, id); return }); err != nil {
			return false
		}
	}
	if cv == nil || cv.kind != kindService || cv.state != stateActive || cv.tr.LastSignalAt.After(s.T) {
		return false
	}
	m.onSignal(core.Signal{Event: s.Event, ID: s.ID, Folder: cv.folder, Session: id, At: s.T, Payload: s.Payload})
	return true
}

func spooledToCore(s scan.Spooled) socket.Spooled {
	out := socket.Spooled{Event: s.Event, ID: s.ID, At: s.T, Payload: s.Payload}
	for _, a := range s.Ancestors {
		out.Ancestors = append(out.Ancestors, socket.SpooledAncestor{PID: a.PID, PPID: a.PPID, Start: a.Start,
			Run: a.Run, BackendID: a.BackendID, Claude: a.Claude})
	}
	return out
}

// deleteFiles removes spool files in a worker.
func (m *Module) deleteFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	core.Go(m.c, "sessions_spool_delete", 0, paths, func(_ context.Context, paths []string) (int, error) {
		var first error
		for _, p := range paths {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) && first == nil {
				first = err
			}
		}
		return len(paths), first
	}, func(_ int, err error) {
		if err != nil {
			m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_delete_failed"), "a spool file could not be deleted")
		}
	})
}
