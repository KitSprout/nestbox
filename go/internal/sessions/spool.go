package sessions

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/socket"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// spooled is one spool file as the hook program writes it,
// run/spool/<id>.json.
type spooled struct {
	V         int             `json:"v"`
	ID        string          `json:"id"`
	Event     string          `json:"event"`
	T         time.Time       `json:"t"`
	Payload   json.RawMessage `json:"payload,omitempty"`
	Ancestors []struct {
		PID       int       `json:"pid"`
		PPID      int       `json:"ppid"`
		Start     time.Time `json:"start"`
		BackendID string    `json:"backend_id,omitempty"`
	} `json:"ancestors,omitempty"`
}

// spoolFile is one file read from the spool; bad when it cannot be read as
// a signal.
type spoolFile struct {
	path string
	s    spooled
	bad  bool
}

// readSpoolDir reads every signal file of the spool, oldest signal first.
// It runs in a worker: files only.
func readSpoolDir(dir string) ([]spoolFile, error) {
	ents, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []spoolFile
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || strings.HasPrefix(n, ".") || !strings.HasSuffix(n, ".json") {
			continue
		}
		f := spoolFile{path: filepath.Join(dir, n)}
		b, err := os.ReadFile(f.path)
		if err != nil || json.Unmarshal(b, &f.s) != nil || f.s.Event == "" {
			f.bad = true
		}
		out = append(out, f)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].s.T.Before(out[j].s.T) })
	return out, nil
}

// readSpool reads the spool in a worker and takes its signals in the loop.
func (m *Module) readSpool() {
	if m.spoolBusy {
		return
	}
	m.spoolBusy = true
	dir := m.c.Layout().Spool()
	core.Go(m.c, "sessions_spool", 0, dir, func(_ context.Context, dir string) ([]spoolFile, error) {
		return readSpoolDir(dir)
	}, func(files []spoolFile, err error) {
		m.spoolBusy = false
		if err != nil {
			m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_unreadable"), "the spool could not be read")
			m.spoolFailed()
			return
		}
		m.takeSpool(files)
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
// holds, nothing is placed and the spool is read again later.
func (m *Module) takeSpool(files []spoolFile) {
	now := m.c.Now()
	var done []string
	counts := map[string]int{}
	for _, f := range files {
		if f.bad {
			counts["unreadable"]++
			done = append(done, f.path)
			continue
		}
		if now.Sub(f.s.T) > spoolMaxAge {
			counts["old"]++
			done = append(done, f.path)
			continue
		}
		seen := false
		if f.s.ID != "" {
			if err := m.c.Tx(func(tx *store.Tx) (err error) { seen, err = signalSeen(tx, f.s.ID); return }); err != nil {
				m.c.Log().WarnErr("sessions.spool", logx.Code(err, "spool_ids_unreadable"), "the taken ids could not be read")
				m.spoolFailed()
				return
			}
		}
		if seen {
			counts["repeated"]++
			done = append(done, f.path)
			continue
		}
		switch m.c.ReplaySignal(f.s.toCore()) {
		case core.ReplayNotReady:
			m.deleteFiles(done)
			return
		case core.ReplayPlaced:
			counts["placed"]++
		case core.ReplayRepeated:
			counts["repeated"]++
		case core.ReplayUnplaced:
			if m.placeGone(f.s) {
				counts["placed"]++
			} else {
				counts["unplaced"]++
			}
		}
		done = append(done, f.path)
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
}

// placeGone places a SessionEnd spooled under a service that no longer runs,
// so the core could not place it: at a full stop the keeper ends the warden
// before the services, and every session's SessionEnd is spooled then.
// It goes to the session nestbox knows by the backend id among its
// ancestors, when that session is still active and sent nothing newer
// (a later service may have taken it up again). It reports whether it was
// placed; a session nestbox does not know is never registered by it.
func (m *Module) placeGone(s spooled) bool {
	if s.Event != "SessionEnd" {
		return false
	}
	id := ""
	for i := 0; i+1 < len(s.Ancestors); i++ {
		if a := s.Ancestors[i]; a.BackendID != "" && a.PPID == s.Ancestors[i+1].PID {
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

func (s spooled) toCore() socket.Spooled {
	out := socket.Spooled{Event: s.Event, ID: s.ID, At: s.T, Payload: s.Payload}
	for _, a := range s.Ancestors {
		out.Ancestors = append(out.Ancestors, socket.SpooledAncestor{PID: a.PID, PPID: a.PPID, Start: a.Start,
			BackendID: a.BackendID})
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
