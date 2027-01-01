package online

import (
	"encoding/json"
	"fmt"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/jobs"
	"nestbox/internal/core/records"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/decl"
	"nestbox/internal/ipc"
)

// restartAllData is what a waiting restart of every folder carries, so the
// next warden knows to carry it out at once, the asking session's
// folder last.
type restartAllData struct {
	All  bool   `json:"all"`
	Now  bool   `json:"now"`
	Last string `json:"last,omitempty"`
}

// restart answers the restart operation: once the folder is idle, or at
// once; recorded with the time and who asked. A restart asked for on a held
// folder looks at the cause again first.
func (m *Module) restart(call *core.Call) {
	var a RestartArgs
	if err := call.Args(&a); err != nil {
		call.FailErr(err)
		return
	}
	if a.Folder == "" && !a.All && call.Caller.Class == decl.ToolProcess {
		a.Folder = call.Caller.Folder
	}
	if a.Folder == restartAllName {
		a.All, a.Folder = true, ""
	}
	if a.All {
		if call.Unattended {
			call.Fail(&api.Error{Code: api.CodeNotAllowed, Message: "Restarting everything needs a terminal of your own.", Exit: api.ExitNotAllowed})
			return
		}
		records.WithLogin(m.c, call, func() { m.restartAll(call, a) }) // what it says goes by the account in use
		return
	}
	en, known := m.c.Facts().Enabled(a.Folder)
	switch {
	case a.Folder == "":
		call.Fail(&api.Error{Code: api.CodeBadArgs, Message: "name the folder to restart", Exit: api.ExitUsage})
		return
	case !known:
		call.Fail(&api.Error{Code: api.CodeNotFound, Message: api.NoFolder(a.Folder), Exit: api.ExitError})
		return
	case !en:
		call.Fail(&api.Error{Code: "folder_disabled", Message: fmt.Sprintf("folder %s is disabled; enable it to start its service", a.Folder), Exit: api.ExitError})
		return
	case m.exe == "" && m.c.Servers().SpecID(a.Folder) == "", heldFor(m.c.Services().Holds(ipc.Folder(a.Folder)), reasonClaudeUnavailable):
		// Held for no usable Claude Code: nothing a restart re-reads ends it.
		call.Fail(&api.Error{Code: reasonClaudeUnavailable, Message: "no usable Claude Code; the restart cannot be carried out", Exit: api.ExitNoClaude})
		return
	}
	by := askedBy(call)
	s := m.state(a.Folder)
	s.pendingBy = by
	m.c.Log().Info("online.restart", "a restart was asked for", "folder", a.Folder, "by", by, "now", a.Now,
		"at", m.c.Now().Format(time.RFC3339))
	if len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0 {
		m.recheckHeld(a.Folder)
		if len(m.c.Services().Holds(ipc.Folder(a.Folder))) == 0 && s.trial {
			// The hold ended for one trial start, which is the restart.
			s.pending = restartRequested
			m.save(a.Folder)
			m.c.Services().OnPurpose(ipc.Folder(a.Folder))
			m.reply(call, RestartReply{Short: a.Folder, Now: a.Now})
			return
		}
	}
	if len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0 {
		// A cause still there keeps the hold; the restart waits for it, not
		// for the folder to be idle.
		a.Now = false
	}
	m.order(a.Folder, restartRequested, a.Now, nil)
	r := RestartReply{Short: a.Folder, Now: a.Now}
	// A folder that is idle and not held restarts right after this reply;
	// only a busy or held one waits. One at once does not: where what the
	// service starts with is read again first, it is on record as waiting for that alone.
	stays := !a.Now && (m.c.Facts().Busy(ipc.Folder(a.Folder)) || len(m.c.Services().Holds(ipc.Folder(a.Folder))) > 0)
	for _, w := range m.c.Services().Waits(ipc.Folder(a.Folder)) {
		if w.Kind == whenidle.Restart && stays {
			r.Waiting = true
		}
	}
	if !r.Waiting {
		m.reply(call, r)
		return
	}
	// Which sessions are listed goes by the account in use.
	records.WithLogin(m.c, call, func() {
		if m.c.Facts().BusyUnshown(a.Folder) && len(m.c.Services().Holds(ipc.Folder(a.Folder))) == 0 {
			r.Unshown = []string{a.Folder}
		}
		m.reply(call, r)
	})
}

// heldFor reports whether one of the holds has the reason.
func heldFor(holds []core.Hold, reason string) bool {
	for _, h := range holds {
		if h.Reason == reason {
			return true
		}
	}
	return false
}

// restartAllName is the short name that stands for every folder in a tool's
// arguments.
const restartAllName = "all"

func askedBy(call *core.Call) string {
	if call.Unattended {
		return "a program"
	}
	if call.Caller.Class == decl.ToolProcess {
		return fmt.Sprintf("session %s in %s", call.Caller.Session, call.Caller.Folder)
	}
	return "terminal"
}

func (m *Module) reply(call *core.Call, r RestartReply) {
	call.Reply(r)
}

// restartAll restarts the warden, which stops no service, then every enabled
// folder's service: each folder's restart is recorded as a waiting action,
// which survives the warden's restart, and the warden asks to end for the
// keeper to start it again. The new warden carries the waiting restarts out
// once each folder is idle, at once with now, the asking session's
// folder last.
func (m *Module) restartAll(call *core.Call, a RestartArgs) {
	if m.exe == "" {
		call.Fail(&api.Error{Code: reasonClaudeUnavailable, Message: "no usable Claude Code; the restart cannot be carried out", Exit: api.ExitNoClaude})
		return
	}
	by := askedBy(call)
	last := ""
	if call.Caller.Class == decl.ToolProcess {
		last = call.Caller.Folder
	}
	data, _ := json.Marshal(restartAllData{All: true, Now: a.Now, Last: last})
	n := 0
	var unshown []string
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if en, _ := f.Enabled(folder); !en {
			continue
		}
		m.state(folder).pendingBy = by
		m.order(folder, restartRequested, false, data)
		if n++; !a.Now && f.BusyUnshown(folder) && len(m.c.Services().Holds(ipc.Folder(folder))) == 0 {
			unshown = append(unshown, folder)
		}
	}
	m.c.Log().Info("online.restart", "a restart of every folder was asked for; the warden ends and its successor restarts them",
		"by", by, "now", a.Now, "folders", n, "at", m.c.Now().Format(time.RFC3339))
	m.exiting = true
	m.c.Exit()
	m.reply(call, RestartReply{Short: restartAllName, Now: a.Now, All: true, Folders: n, Unshown: unshown, EndsJob: core.JobRuns(m.c, jobs.LoginRenewal, jobs.Backup)})
}

// resumeAll carries out, at once, the restarts of every folder a warden
// before this one recorded for --now, each folder but the asking
// session's first.
func (m *Module) resumeAll() {
	if m.exiting || m.c.Facts().Keeper().State != facts.KeeperRunning {
		return
	}
	type item struct{ folder, reason string }
	var first, last []item
	for _, folder := range m.c.Facts().Folders() {
		if len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
			continue // a held folder's restart waits for its hold to end
		}
		for _, w := range m.c.Services().Waits(ipc.Folder(folder)) {
			var d restartAllData
			if w.Module != Name || w.Kind != whenidle.Restart || json.Unmarshal(w.Data, &d) != nil || !d.All || !d.Now {
				continue
			}
			if d.Last == folder {
				last = append(last, item{folder, w.Reason})
			} else {
				first = append(first, item{folder, w.Reason})
			}
		}
	}
	for _, it := range append(first, last...) {
		m.c.Services().WhenIdle(ipc.Folder(it.folder), whenidle.Action{Kind: whenidle.Restart, Reason: it.reason, Now: true})
	}
}

// recheckHeld looks at a held folder's cause again for a restart asked for
// on it: a cause that shows in a file or a variable is read now; one that
// shows only by starting gets one start now. A cause still there keeps the
// hold. A hold of the folder list for a refused trust is looked at by its
// module.
func (m *Module) recheckHeld(folder string) {
	s := m.state(folder)
	m.c.Notify(core.NotifyRestartHeld, folder)
	switch {
	case s.needs == "":
	case s.needs == reasonRCDisabled && s.needsDetail != "":
		if m.rcOffSetting(folder) == "" {
			m.release(folder)
			m.verdict(folder, judgement{State: StateDown, Reason: reasonStopped}, nil)
		}
	default:
		s.trialAt = time.Time{}
		m.recheck(folder)
	}
}
