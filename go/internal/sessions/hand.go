package sessions

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// kindHand is a session the user opened by hand in a listed folder,
// under no service nestbox started. It is listed with its id, has no
// address, and never makes its folder busy.
const kindHand = "manual"

// onHandSignal records a session opened by hand from its hook signals:
// the folder is the listed folder its working directory is in; a
// session outside every listed folder is not recorded. Its id is the
// local session id when the signal carries one, else the process's.
func (m *Module) onHandSignal(s core.Signal) {
	var in struct {
		Cwd       any `json:"cwd"`
		SessionID any `json:"session_id"`
		Reason    any `json:"reason"`
	}
	if len(s.Payload) > 0 {
		_ = json.Unmarshal(s.Payload, &in)
	}
	str := func(v any) string { t, _ := v.(string); return t }
	folder := m.folderOf(str(in.Cwd))
	if folder == "" {
		return
	}
	id := str(in.SessionID)
	if id == "" {
		id = s.Session
	}
	if id == "" {
		return
	}
	now := m.c.Now()
	handPID, active := 0, false
	err := m.c.Tx(func(tx *store.Tx) error {
		cv, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if cv == nil {
			cv = &session{id: id, folder: folder, kind: kindHand, state: stateActive, created: now,
				tr: track{Activity: Idle}}
			m.c.Log().Info("sessions.register", "a session opened by hand registered", "session", id,
				"folder", folder)
		}
		if cv.kind != kindHand {
			return nil
		}
		reason := str(in.Reason)
		sig := readSignal(s.Event, s.At, s.Payload)
		at := signalTime(sig, now)
		switch {
		case s.Event == "SessionEnd" && reason != "clear" && reason != "resume":
			cv.state = stateEnded
			cv.endedAt = at
		case cv.state != stateFolderRemoved:
			cv.state = stateActive
		}
		// Only the record is kept: a session opened by hand never
		// has an activity of its own, but its signals date its last one.
		if !at.Before(cv.tr.LastSignalAt) {
			cv.tr.LastSignal, cv.tr.LastSignalAt = s.Event, at
		}
		if sig.Transcript != "" {
			cv.transcript = sig.Transcript
		}
		if s.Event == "UserPromptSubmit" && fromUser(sig, cv.transcript) {
			cv.tr.countTurn(at)
		}
		cv.localID = str(in.SessionID)
		if pid, err := strconv.Atoi(strings.TrimPrefix(s.Session, "pid:")); err == nil && strings.HasPrefix(s.Session, "pid:") {
			cv.tr.HandPID = pid
		}
		handPID, active = cv.tr.HandPID, cv.state == stateActive
		return saveSession(tx, cv, now)
	})
	if err == nil {
		if active && handPID != 0 {
			m.handPIDs[id] = handPID
		} else {
			delete(m.handPIDs, id)
		}
	}
	if err != nil {
		m.c.Log().WarnErr("sessions.hand_signal", logx.Code(err, "session_save_failed"),
			"a hook signal of a session opened by hand could not be recorded", "event", s.Event)
	}
}

// folderOf is the listed folder whose path holds dir (the deepest one), from
// the launch specifications the keeper holds; "" when none does.
func (m *Module) folderOf(dir string) string {
	if dir == "" {
		return ""
	}
	dirs := []string{filepath.Clean(dir)}
	if r, err := fsx.RealPath(dir); err == nil && r != dirs[0] {
		dirs = append(dirs, r)
	}
	best, bestLen := "", -1
	for _, f := range m.c.Facts().Folders() {
		sp, ok := m.c.Facts().Spec(f)
		if !ok || sp.Cwd == "" {
			continue
		}
		root := filepath.Clean(sp.Cwd)
		for _, d := range dirs {
			if (d == root || strings.HasPrefix(d, root+string(filepath.Separator))) && len(root) > bestLen {
				best, bestLen = f, len(root)
			}
		}
	}
	return best
}

// endDeadHand ends the sessions opened by hand whose process is gone
// without a SessionEnd having come. Only the processes of such sessions
// are looked at, and the record is read only when one of them is gone.
func (m *Module) endDeadHand() {
	var dead []string
	for id, pid := range m.handPIDs {
		if _, gone := m.proc.Get(pid); errors.Is(gone, proc.ErrNotFound) {
			dead = append(dead, id)
		}
	}
	if len(dead) == 0 {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		for _, id := range dead {
			cv, err := loadSession(tx, id)
			if err != nil {
				return err
			}
			if cv == nil || cv.kind != kindHand || cv.state != stateActive {
				continue
			}
			cv.state, cv.endedAt = stateEnded, m.c.Now()
			if err := saveSession(tx, cv, m.c.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("sessions.hand_signal", logx.Code(err, "session_save_failed"),
			"a session opened by hand whose process ended could not be recorded")
		return
	}
	for _, id := range dead {
		delete(m.handPIDs, id)
	}
}
