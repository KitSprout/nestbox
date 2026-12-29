package sessions

import (
	"encoding/json"
	"errors"
	"nestbox/internal/sessions/activity"
	"strconv"
	"strings"

	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// kindHand is a session the user opened by hand in a listed folder,
// under no service nestbox started. It is listed with its id, has no
// address, and never makes its folder busy.
const kindHand = "by_hand"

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
	hand, active, placed := handProcess{}, false, false
	err := m.c.Tx(func(tx *store.Tx) error {
		cv, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if cv == nil {
			cv = &session{id: id, folder: folder, kind: kindHand, state: stateActive, created: now,
				tr: activity.Track{Activity: activity.Idle}}
			m.c.Log().Info("sessions.register", "a session opened by hand registered", "session", id,
				"folder", folder)
		}
		if cv.kind != kindHand {
			return nil
		}
		before, process := cv.state, cv.tr.HandPID
		reason := str(in.Reason)
		sig := activity.ReadSignal(s.Event, s.At, s.Payload)
		at := activity.SignalTime(sig, now)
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
		if titleEvents[s.Event] {
			followOwner(cv)
		}
		if s.Event == "UserPromptSubmit" && fromUser(sig, cv.transcript) {
			cv.tr.CountTurn(at)
			cv.tr.SaidAt = at
		}
		cv.localID = str(in.SessionID)
		if pid, err := strconv.Atoi(strings.TrimPrefix(s.Session, "pid:")); err == nil && strings.HasPrefix(s.Session, "pid:") {
			if cv.tr.HandPID != pid {
				cv.tr.HandPID, cv.tr.HandRun, cv.tr.HandClaude = pid, "", ""
			}
		}
		hand, active = handProcess{cv.tr.HandPID, cv.tr.HandRun}, cv.state == stateActive
		placed = cv.state != before || cv.tr.HandPID != process || cv.created.Equal(now)
		return saveSession(tx, cv, now)
	})
	if err == nil {
		if active && hand.pid != 0 {
			m.handPIDs[id] = hand
		} else {
			delete(m.handPIDs, id)
		}
		if placed {
			m.c.Notify(core.NotifyHandPlaced, nil)
		}
	}
	if err != nil {
		m.c.Log().WarnErr("sessions.hand_signal", logx.Code(err, "session_save_failed"),
			"a hook signal of a session opened by hand could not be recorded", "event", s.Event)
	}
}

// handProcess is the process of a session opened by hand: its id, and the
// name of its start when it is known.
type handProcess struct {
	pid int
	run string
}

// gone says whether the process is no more: none has its id, or another one
// was given it since.
func (h handProcess) gone(p proc.Proc) bool {
	info, err := p.Get(h.pid)
	if err != nil {
		return errors.Is(err, proc.ErrNotFound)
	}
	return h.run != "" && info.Run != "" && info.Run != h.run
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

// placeHand is the listed folder of a session opened by hand that is still
// running, and its id in the records, from the session a tool process names:
// its process ("pid:<n>") or the id on Claude Code's command line. "" when
// the session is not recorded, which it is only in a listed folder; service
// when the record is a service's session (one left without its service).
func (m *Module) placeHand(named string) (folder, id string, service bool) {
	id = named
	if pid, err := strconv.Atoi(strings.TrimPrefix(named, "pid:")); err == nil && strings.HasPrefix(named, "pid:") {
		for hid, h := range m.handPIDs {
			if h.pid == pid {
				id = hid
			}
		}
	}
	var cv *session
	if err := m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, id); return }); err != nil || cv == nil {
		return "", "", false
	}
	if cv.kind != kindHand {
		return "", "", true
	}
	if cv.state != stateActive {
		return "", "", false
	}
	return cv.folder, cv.id, false
}
