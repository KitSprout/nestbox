package sessions

import (
	"encoding/json"
	"errors"
	"nestbox/internal/sessions/activity"
	"strconv"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/store"
)

// kindHand is a session that nestbox claude opened in a listed folder, or one
// opened by hand while the plugin of such sessions still had hooks; any other
// one is not recorded. It is listed with its id, has no address, and never
// makes its folder busy.
const kindHand = "by_hand"

// onHandSignal keeps the record of a session opened by hand up to date from its
// hook signals. Only one that was opened with the hooks of an earlier version
// sends any, until it is closed; no session is recorded for a signal. Its id is
// the local session id when the signal carries one, else the process's.
func (m *Module) onHandSignal(s core.Signal) {
	var in struct {
		SessionID any `json:"session_id"`
		Reason    any `json:"reason"`
	}
	if len(s.Payload) > 0 {
		_ = json.Unmarshal(s.Payload, &in)
	}
	str := func(v any) string { t, _ := v.(string); return t }
	id := str(in.SessionID)
	if id == "" {
		id = s.Session
	}
	if id == "" {
		return
	}
	now := m.c.Now()
	hand, active, kept := handProcess{}, false, false
	err := m.c.Tx(func(tx *store.Tx) error {
		cv, err := loadSession(tx, id)
		if err != nil || cv == nil || cv.kind != kindHand {
			return err
		}
		kept = true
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
		return saveSession(tx, cv, now)
	})
	if err == nil && kept {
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

// handSession is the id that a session opened by hand is recorded under, from
// the session its tool process names: its process ("pid:<n>") or the id on
// Claude Code's command line. It is the one given where there is no record;
// service when the record is a service's session (one left without its service).
func (m *Module) handSession(named string) (id string, service bool) {
	cv := m.handRecord(named)
	switch {
	case cv == nil:
		return named, false
	case cv.kind != kindHand:
		return "", true
	}
	return cv.id, false
}

// handRecord is the record of the session that handSession is asked for, nil
// where there is none: that of an earlier process with the same id is not its.
func (m *Module) handRecord(named string) (cv *session) {
	of, pid := named, 0
	if n, ok := strings.CutPrefix(named, "pid:"); ok {
		pid, _ = strconv.Atoi(n)
	}
	for id, h := range m.handPIDs {
		if h.pid == pid && !h.gone(m.proc) {
			of = id
		}
	}
	_ = m.c.Tx(func(tx *store.Tx) (err error) { cv, err = loadSession(tx, of); return })
	if cv == nil || cv.kind == kindHand && cv.state != stateActive {
		return nil
	}
	if i, err := m.proc.Get(pid); pid != 0 && err == nil {
		if run := cv.tr.HandRun; run != "" && i.Run != "" {
			if run != i.Run {
				return nil
			}
		} else if i.Start.After(cv.created.Add(time.Second)) {
			return nil
		}
	}
	return cv
}
