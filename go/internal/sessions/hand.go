package sessions

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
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
	folder := core.FolderAt(m.c, str(in.Cwd))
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
	hand, active := handProcess{}, false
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
			if cv.tr.HandPID != pid {
				cv.tr.HandPID, cv.tr.HandStart = pid, time.Time{}
			}
		}
		hand, active = handProcess{cv.tr.HandPID, cv.tr.HandStart}, cv.state == stateActive
		return saveSession(tx, cv, now)
	})
	if err == nil {
		if active && hand.pid != 0 {
			m.handPIDs[id] = hand
		} else {
			delete(m.handPIDs, id)
		}
	}
	if err != nil {
		m.c.Log().WarnErr("sessions.hand_signal", logx.Code(err, "session_save_failed"),
			"a hook signal of a session opened by hand could not be recorded", "event", s.Event)
	}
}

// handProcess is the process of a session opened by hand: its id, and its
// start when it is known.
type handProcess struct {
	pid   int
	start time.Time
}

// gone says whether the process is no more: none has its id, or another one
// was given it since. A start that differs does not tell alone: on Linux it
// is worked out from the boot time, which moves when the clock is set, so a
// Claude Code with that id still counts as the session.
func (h handProcess) gone(p proc.Proc) bool {
	info, err := p.Get(h.pid)
	if err != nil {
		return errors.Is(err, proc.ErrNotFound)
	}
	return !h.start.IsZero() && !proc.SameStart(info.Start, h.start) && !proc.IsClaude(info)
}

// endDeadHand ends the sessions opened by hand whose process is gone
// without a SessionEnd having come. Only the processes of such sessions
// are looked at, and the record is read only when one of them is gone.
func (m *Module) endDeadHand() {
	var dead []string
	for id, hand := range m.handPIDs {
		if hand.gone(m.proc) {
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
