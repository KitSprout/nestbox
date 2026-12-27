package sessions

import (
	"nestbox/internal/sessions/activity"
	"strconv"
	"strings"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/logx"
	"nestbox/internal/store"
)

// OpOpened is the operation nestbox claude sends before it becomes Claude
// Code.
const OpOpened = "session_opened"

// OpenedArgs says what nestbox claude is about to open: where, with which
// session id when it knows one, and which Claude Code version. The process is
// the caller's own, which stays the same when it becomes Claude Code.
type OpenedArgs struct {
	Dir       string `json:"dir"`
	SessionID string `json:"session_id,omitempty"`
	Version   string `json:"version,omitempty"`
}

// OpenedReply names the session as it is listed.
type OpenedReply struct {
	ID     string `json:"id"`
	Folder string `json:"folder"`
}

// listOpened lists the session the calling nestbox claude opens: one opened by
// hand, known by its process until that ends. No hook reports on it, so its
// id is the one it starts with, or its process's when that is not known.
func (m *Module) listOpened(call *core.Call) {
	var a OpenedArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	folder := core.FolderAt(m.c, a.Dir)
	if folder == "" {
		call.Fail(&api.Error{Code: api.CodeNotFound, Exit: api.ExitError, Message: "No listed folder holds " + a.Dir + "."})
		return
	}
	info, err := m.proc.Get(call.Caller.PID)
	if err != nil {
		call.FailErr(logx.Code(err, "process_unreadable"))
		return
	}
	byProcess := "pid:" + strconv.Itoa(info.PID)
	id, now := a.SessionID, m.c.Now()
	if id == "" || strings.HasPrefix(id, "pid:") {
		id = byProcess
	}
	err = m.c.Tx(func(tx *store.Tx) error {
		cv, err := loadSession(tx, id)
		if err != nil {
			return err
		}
		if cv != nil && cv.kind != kindHand {
			id, cv = byProcess, nil // a service's session has this id and keeps it
		}
		if id == byProcess {
			// Process ids come round again: an earlier process's row makes way.
			if _, err := tx.Exec(`DELETE FROM sessions WHERE id = ? AND kind = ?`, id, kindHand); err != nil {
				return err
			}
			cv = nil
		}
		if cv == nil {
			cv = &session{id: id, created: now}
		}
		cv.folder, cv.kind, cv.state, cv.tr.Activity = folder, kindHand, stateActive, activity.Idle
		if id != byProcess {
			cv.localID = id
		}
		cv.tr.HandPID, cv.tr.HandRun, cv.tr.HandClaude = info.PID, info.Run, a.Version
		return saveSession(tx, cv, now)
	})
	if err != nil {
		call.FailErr(logx.Code(err, "session_save_failed"))
		return
	}
	m.handPIDs[id] = handProcess{info.PID, info.Run}
	m.c.Log().Info("sessions.register", "a session nestbox claude opens registered", "session", id, "folder", folder)
	call.Reply(OpenedReply{ID: id, Folder: folder})
}
