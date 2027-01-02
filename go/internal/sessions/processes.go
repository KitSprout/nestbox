package sessions

import (
	"context"
	"nestbox/internal/sessions/activity"
	"nestbox/internal/sessions/files"
	"nestbox/internal/sessions/scan"
	"slices"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
)

// scanProcesses looks at the session processes under the running
// services and at their files: a registered session whose process is
// gone is idle (and archived when its files say so), a turn whose end the
// transcript copy shows has ended, and a process old enough that never
// sent a signal keeps its folder busy unless its copy shows no turn.
func (m *Module) scanProcesses() {
	m.endDeadHand()
	if m.procBusy {
		m.rescan = true
		return
	}
	in := scan.In{Proc: m.proc, Lay: m.c.Layout(), Services: map[int]string{}, Began: map[int]time.Time{}, Registered: map[string]bool{},
		CtxJobs: map[string]scan.CtxJob{}, ConfigDir: m.c.Layout().ConfigDir, Seen: map[string]scan.Known{}, Logs: map[string]*files.ServiceLog{}, Copies: m.copies, Now: m.c.Now,
		Ending: map[string]scan.Known{}, Quiet: map[string]scan.QuietJob{}, Read: m.quiet}
	for id, cv := range m.ending {
		in.Ending[id] = scan.Known{Folder: cv.folder, Start: cv.endedAt}
	}
	fs := m.c.Facts()
	for _, f := range fs.Folders() {
		if s, ok := m.c.Servers().State(f); ok && s.State == ipc.StateRunning && s.PID > 0 {
			in.Services[s.PID], in.Began[s.PID] = f, s.Start
			log := m.c.Services().DebugLog(f)
			if m.logs[f] == nil {
				since := m.started
				if s.Start.After(since) {
					since = s.Start
				}
				m.logs[f] = &files.ServiceLog{Path: log, Since: since}
			}
			in.Logs[f] = m.logs[f]
		}
	}
	for id, cv := range m.sessions {
		if cv.kind == kindBackground { // the module that opened it follows its process
			continue
		}
		in.Registered[id] = true
		in.Quiet[id] = scan.QuietJob{Transcript: cv.transcript, LocalID: cv.localID, Signal: cv.tr.LastSignalAt}
		// A turn under way whose copy still shows the one before is no end.
		if !inTurn(cv.tr, m.c.Now()) && !cv.tr.ContextFor.Equal(cv.tr.PromptAt) {
			in.CtxJobs[id] = scan.CtxJob{Transcript: cv.transcript, LocalID: cv.localID, ID: cv.id, Turn: cv.tr.PromptAt, Stopped: stopped(cv.tr)}
		}
		if s, ok := m.seen[id]; ok {
			in.Seen[id] = s
		} else if m.unchecked(cv) {
			// A session whose process this module never saw: one that
			// lived less than a scan, or ended while the warden was away.
			// Its files are read once for each new signal.
			in.Seen[id] = scan.Known{Folder: cv.folder, Start: cv.tr.LastSignalAt.Add(-scan.ExitNear)}
		}
	}
	if len(in.Services) == 0 {
		m.unregistered, m.running = map[string]bool{}, map[string]bool{}
		m.noticeProcesses(nil)
		m.checkedNow()
		return
	}
	in.Look = m.unseen(in.Services)
	m.procBusy = true
	began := m.c.Now()
	core.Go(m.c, "sessions_processes", idleDetectBound, in, func(_ context.Context, in scan.In) (scan.Out, error) {
		return scan.Run(in)
	}, func(out scan.Out, err error) {
		m.procBusy = false
		if err != nil {
			m.c.Log().WarnErr("sessions.processes", logx.Code(err, "process_list_failed"),
				"the session processes could not be listed")
			m.checkedNow()
		} else {
			m.noteDead(in.Services, out, began) // first: the scan is judged by it
			m.takeScan(in.Services, out)
			m.tellSeen(in.Services, out)
		}
		if m.rescan {
			m.rescan = false
			m.scanProcesses()
		}
	})
}

// unchecked tells whether a registered session never seen running has
// signalled since its files were last read.
func (m *Module) unchecked(cv *session) bool {
	at, ok := m.arcChecked[cv.id]
	return !ok || !at.Equal(cv.tr.LastSignalAt)
}

func (m *Module) takeScan(services map[int]string, out scan.Out) {
	now := m.c.Now()
	running := map[string]bool{}
	m.unregistered, m.running = map[string]bool{}, map[string]bool{}
	procs := map[string]*ProcessesNotice{}
	served := map[string]bool{}
	for _, f := range services {
		procs[f] = &ProcessesNotice{Folder: f}
		served[f] = true
	}
	for _, k := range out.Kids {
		running[k.ID] = true
		m.running[k.Folder] = true
		n := procs[k.Folder]
		n.Running = append(n.Running, k.ID)
		cv, registered := m.sessions[k.ID]
		if !registered {
			if now.Sub(k.Start) >= unregisteredProcessAge {
				if m.noSignalOf(k.ID, k.Start.Add(unregisteredProcessAge)) {
					n.Unsignalled = append(n.Unsignalled, k.ID)
				}
				if !(k.NoTurnKnown && k.NoTurn) {
					m.unregistered[k.Folder] = true
				}
			}
			continue
		}
		if k.Worked && now.Sub(k.Start) >= unregisteredProcessAge && scan.QuietSince(k.Start, cv.tr.LastSignalAt) {
			// No signal says when its turn ends either.
			if !(k.CopyKnown && k.CopyEnded) {
				m.unregistered[k.Folder] = true
			}
			if m.noSignalOf(k.ID, k.Start.Add(unregisteredProcessAge)) {
				n.Unsignalled = append(n.Unsignalled, k.ID)
			}
		}
		m.seen[k.ID] = scan.Known{Folder: k.Folder, Transcript: k.Transcript, Start: k.Start}
		cv.copyAt, cv.copyKnown, cv.copyOver = k.ReadAt, k.CopyKnown, k.CopyOver
		changed := false
		if k.CtxRead {
			// The turn's end is judged: its latest context is kept as read.
			cv.tr.ContextFor, cv.ctxRead = k.CtxFor, true
			if k.Ctx.Model != "" {
				cv.tr.Context = recordOf(k.Ctx, cv.tr.Context)
			}
			changed = true
		}
		if k.CopyKnown && k.CopyEnded && interrupted(cv.tr, now) && !cv.tr.BoxStands() {
			// An interrupted turn fires no Stop: its end shows only in the
			// copy.
			cv.tr = activity.EndTurn(cv.tr, now)
			changed = true
			m.c.Notify(core.NotifyTurnEnded, cv.id)
		}
		if changed {
			m.save(cv)
		}
	}
	again := map[string]bool{} // whose files are read once more
	for _, cv := range m.sessions {
		if cv.kind == kindService && served[cv.folder] && !running[cv.id] {
			said, isGone := out.Gone[cv.id]
			if cv.tr.Activity != activity.Idle {
				cv.tr = activity.Gone(cv.tr, now)
				m.save(cv)
			}
			_, was := m.seen[cv.id]
			if !was && m.unchecked(cv) {
				m.arcChecked[cv.id] = cv.tr.LastSignalAt
				// Never seen running: its process ended since its newest
				// signal, so an exit line near that is its own.
				was = now.Sub(cv.tr.LastSignalAt) <= goneKeep
			}
			if was {
				m.noteGone(cv.folder, cv.id, now, out.Archived[cv.id] || isGone)
			}
			switch {
			case out.Archived[cv.id]:
				m.archive(cv)
			case isGone && !m.judgeGone(cv, said):
				again[cv.id] = true
			}
		}
	}
	for id, cv := range m.ending {
		switch {
		case !served[cv.folder] || running[id]:
			if now.Sub(cv.endedAt) > goneKeep {
				delete(m.ending, id)
			}
			continue
		case out.EndArchived[id] && cv.state == stateEnded:
			m.archive(cv)
		}
		delete(m.ending, id)
	}
	for id, s := range m.seen {
		if served[s.Folder] && !running[id] && !again[id] {
			delete(m.seen, id)
		}
	}
	m.scanRuns(services, running)
	m.takeOpens(out.Opens)
	m.noticeProcesses(procs)
	m.checkedNow()
}

// noteDead keeps which active sessions of the running services had no process as the look began,
// and since when that is known. One that showed itself since is not judged by it.
func (m *Module) noteDead(services map[int]string, out scan.Out, began time.Time) {
	served, running, dead := map[string]bool{}, map[string]bool{}, map[string]time.Time{}
	for _, f := range services {
		served[f] = true
	}
	for _, k := range out.Kids {
		running[k.ID] = true
	}
	for id, cv := range m.sessions {
		since, was := m.dead[id]
		switch {
		case cv.kind != kindService || running[id]:
		case was:
			dead[id] = since
		case served[cv.folder] && lastActive(cv).Before(began):
			dead[id] = began
		}
	}
	m.dead = dead
}

// noProcess is since when the session, which counts as active, is known to have no process: the
// run of its service that it was in ended, or a look at the processes did not find it. Zero for
// one that runs, or of which nothing tells.
func (m *Module) noProcess(id string) time.Time {
	cv := m.sessions[id]
	if cv == nil || cv.kind != kindService {
		return time.Time{}
	}
	if !cv.tr.RunEndedAt.IsZero() {
		return cv.tr.RunEndedAt
	}
	return m.dead[id]
}

// noSignalOf says whether the spool was read at that time or later, so that no signal of the
// session of before lies in it unseen; else it is read now, and the next look at the
// processes finds it so. A signal that is there and cannot be taken yet is one.
func (m *Module) noSignalOf(session string, at time.Time) bool {
	switch {
	case !m.spoolAt.Before(at):
		return true
	case !m.lookedAt.Before(at):
		return !m.spooled[session]
	}
	m.readSpool()
	return false
}

// interrupted reports whether a session is in a turn or a wait with no
// hook signal for idleDetectBound: a turn whose transcript copy then shows
// its end ended without a Stop. A turn still sending signals, or one just
// started whose start the copy may not show yet, is left to its hooks.
func interrupted(t activity.Track, now time.Time) bool {
	return (t.Activity == activity.Working || t.Activity == activity.Waiting) && now.Sub(t.LastSignalAt) >= idleDetectBound
}

// inTurn reports a turn under way: one whose end is not judged yet.
func inTurn(t activity.Track, now time.Time) bool {
	return (t.Activity == activity.Working || t.Activity == activity.Waiting) && !interrupted(t, now)
}

// NotifyProcesses and ProcessesNotice are the core's notification of the
// session processes, which this module sends.
const NotifyProcesses = core.NotifySessionProcesses

// ProcessesNotice is the notification's data.
type ProcessesNotice = core.SessionProcesses

// noticeProcesses sends the notification for each folder whose processes
// changed since the last look.
func (m *Module) noticeProcesses(procs map[string]*ProcessesNotice) {
	for f, n := range procs {
		slices.Sort(n.Running)
		slices.Sort(n.Unsignalled)
		if old, ok := m.notices[f]; ok && slices.Equal(old.Running, n.Running) &&
			slices.Equal(old.Unsignalled, n.Unsignalled) {
			continue
		}
		m.notices[f] = *n
		m.c.Notify(NotifyProcesses, *n)
	}
	for f := range m.notices {
		if procs[f] == nil {
			m.processesGone(f)
		}
	}
}

// processesGone sends a last notice with no processes for a folder whose
// service no longer runs, so a listener need not also watch the service.
func (m *Module) processesGone(folder string) {
	if _, ok := m.notices[folder]; !ok {
		return
	}
	delete(m.notices, folder)
	m.c.Notify(NotifyProcesses, ProcessesNotice{Folder: folder})
}

func (m *Module) checkedNow() {
	m.checked = true
	m.judge()
}
