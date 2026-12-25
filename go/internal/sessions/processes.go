package sessions

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/sessions/files"
)

// child is one session process under a held service.
type child struct {
	folder string
	id     string // its backend id, or "pid:<n>"
	start  time.Time
	// transcript is its transcript copy, "" when none can be told.
	transcript string
	// noTurn and noTurnKnown: whether a turn is under way, by Claude Code or
	// else by the copy, read only for a process that never sent a signal.
	noTurn, noTurnKnown bool
	// copyEnded and copyKnown: whether the newest turn has ended, by Claude
	// Code or else by the copy, read for a registered session in doubt; readAt
	// is when the read began.
	copyEnded, copyKnown bool
	readAt               time.Time
	// asked tells that Claude Code gave its list for this scan, and said what
	// it said of this process, "" for nothing that is known here.
	asked bool
	said  string
	// ctx is the transcript's latest context, read when the copy shows the
	// turn that began at ctxFor has ended; ctxRead tells a read was made
	// (ctx.Model is empty when the transcript had no reply).
	ctx     files.Figure
	ctxFor  time.Time
	ctxRead bool
}

// asking is what Claude Code last said of a session, "" for nothing known, and
// when it is asked again: after a longer and longer time while that stays the
// same, as each question is a process of its own.
type asking struct {
	said string
	next time.Time
	gap  time.Duration
}

func (a *asking) note(said string, now time.Time) {
	if said != a.said {
		*a = asking{said: said}
	}
	most := askMost
	if said == "" {
		most = askSeldom
	}
	a.next = now.Add(a.gap)
	a.gap = min(max(2*a.gap, processScanInterval), most)
}

// stands tells whether the answer still holds, so that nothing is asked.
func (a asking) stands(now time.Time) bool { return now.Before(a.next) }

// ctxJob is a registered session whose turn has not been read for its
// context yet.
type ctxJob struct {
	transcript, localID, id string
	turn                    time.Time
}

// known is a registered session as the module last saw its process.
type known struct {
	folder, transcript string
	start              time.Time
}

// scanIn is what a process scan needs.
type scanIn struct {
	p          proc.Proc
	lay        layout.Layout
	services   map[int]string // the running services by pid
	registered map[string]bool
	doubt      map[string]bool   // the registered sessions whose turn may have ended
	ctxJobs    map[string]ctxJob // by session id
	statuses   func(context.Context) (map[int]string, error)
	pause      bool              // nothing is asked of Claude Code
	said       map[string]asking // by session or process, the answers that still stand
	configDir  string
	seen       map[string]known             // the registered sessions' processes as last seen
	ending     map[string]known             // sessions a SessionEnd ended, start being when
	logs       map[string]*files.ServiceLog // by folder; used by this worker only
	copies     files.Copies                 // used by this worker only
	now        func() time.Time
	clk        clock.Clock
}

// scanOut is what a process scan found.
type scanOut struct {
	kids     []child
	archived map[string]bool // registered sessions whose process is gone: archived or not
	// endArchived: sessions a SessionEnd ended whose process is gone,
	// archived or not by the archive line of that end.
	endArchived map[string]bool
	opens       map[string][]files.OpenLine // by folder, the lines saying a session could not open
	// asked tells whether Claude Code was asked what its sessions do, and
	// askErr why it gave no answer.
	asked  bool
	askErr error
	odd    []string // the statuses not known here
}

// places are where a session's transcript copy may lie when the
// service's debug log names none: beside the service's debug log (up to
// 2.1.328) and under the home's .claude/child-logs (from 2.1.332).
func places(lay layout.Layout, folder, id string) []string {
	return []string{filepath.Join(lay.NestLogs(folder), files.TranscriptName(id)),
		filepath.Join(lay.ClaudeChildLogs(), files.TranscriptName(id))}
}

// sessionDebugLog is a session's own debug log, beside the service's.
func sessionDebugLog(lay layout.Layout, folder, id string) string {
	return filepath.Join(lay.NestLogs(folder), "debug-"+id+".log")
}

// scan finds the Claude Code processes whose parent is a running service
// and reads what their files say. Whether a session in doubt is in a turn is
// asked of Claude Code itself, once for all of them; the transcript copy, whose
// form Claude Code may change at any time, is read for it only where that gives
// no answer. It runs in a worker.
func scan(ctx context.Context, in scanIn) (scanOut, error) {
	out := scanOut{archived: map[string]bool{}, endArchived: map[string]bool{}, opens: map[string][]files.OpenLine{}}
	all, err := in.p.List()
	if err != nil {
		return out, err
	}
	var said map[int]string
	var askedAt time.Time
	ask := func(k *child, pid int) bool {
		if a, ok := in.said[k.id]; ok {
			k.said = a.said
			return a.said != ""
		}
		if in.pause {
			return false
		}
		if !out.asked {
			out.asked, askedAt = true, in.now()
			actx, cancel := clock.WithTimeout(ctx, in.clk, askWait)
			said, out.askErr = in.statuses(actx)
			cancel()
		}
		if out.askErr != nil {
			return false
		}
		k.asked = true
		switch s, listed := said[pid]; {
		case s == claudecli.SessionBusy, s == claudecli.SessionWaiting, s == claudecli.SessionIdle:
			k.said = s
			return true
		case listed && s != "":
			out.odd = append(out.odd, s)
		default:
			out.odd = append(out.odd, "none")
		}
		return false
	}
	served := map[string]bool{}
	for _, f := range in.services {
		served[f] = true
		if lg := in.logs[f]; lg != nil {
			if lines, err := lg.Update(); err == nil {
				out.opens[f] = lines
			}
		}
	}
	running := map[string]bool{}
	for _, i := range all {
		folder, ok := in.services[i.PPID]
		if !ok {
			continue
		}
		full, err := in.p.Get(i.PID)
		if err != nil || !proc.IsClaude(full) {
			continue
		}
		id := proc.BackendID(full.Args)
		if id == "" {
			id = "pid:" + strconv.Itoa(i.PID)
		}
		k := child{folder: folder, id: id, start: full.Start}
		var named string
		if lg := in.logs[folder]; lg != nil {
			named = lg.Named(id)
		}
		k.transcript = files.FindTranscript(named, places(in.lay, folder, id), k.start)
		job, hasJob := in.ctxJobs[id]
		if in.registered[id] {
			if in.doubt[id] || hasJob {
				k.readAt = in.now()
				if ask(&k, i.PID) {
					k.readAt, k.copyEnded, k.copyKnown = askedAt, k.said == claudecli.SessionIdle, true
				} else if k.transcript != "" {
					if t, _, err := in.copies.Turns(k.transcript); err == nil {
						k.copyEnded, k.copyKnown = t.Ended(), t.Known()
					}
				}
			}
			if hasJob && k.copyKnown && k.copyEnded {
				path := files.TranscriptOf(job.transcript, job.localID, job.id, in.configDir)
				k.ctxFor, k.ctxRead = job.turn, true
				if path != "" {
					if fig, err := files.LastContext(path); err == nil {
						k.ctx = fig
					}
				}
			}
		} else if in.now().Sub(k.start) >= unregisteredProcessAge {
			if ask(&k, i.PID) {
				k.noTurn, k.noTurnKnown = k.said == claudecli.SessionIdle, true
			} else if k.transcript != "" {
				if t, size, err := in.copies.Turns(k.transcript); err == nil {
					k.noTurn, k.noTurnKnown = files.NoTurnUnderWay(t, size)
				}
			}
		}
		running[id] = true
		out.kids = append(out.kids, k)
	}
	in.copies.Prune()
	for id, s := range in.seen {
		if served[s.folder] && !running[id] {
			tr := s.transcript
			if tr == "" {
				var named string
				if lg := in.logs[s.folder]; lg != nil {
					named = lg.Named(id)
				}
				tr = files.FindTranscript(named, places(in.lay, s.folder, id), s.start)
			}
			out.archived[id] = files.Archived(sessionDebugLog(in.lay, s.folder, id), tr, s.start)
		}
	}
	for id, e := range in.ending {
		if served[e.folder] && !running[id] {
			out.endArchived[id] = files.ArchivedAt(sessionDebugLog(in.lay, e.folder, id), e.start.Add(-exitNear),
				e.start.Add(exitNear))
		}
	}
	return out, nil
}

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
	in := scanIn{p: m.proc, lay: m.c.Layout(), services: map[int]string{}, registered: map[string]bool{}, doubt: map[string]bool{},
		ctxJobs: map[string]ctxJob{}, configDir: m.c.Layout().ConfigDir, seen: map[string]known{}, logs: map[string]*files.ServiceLog{}, copies: m.copies, now: m.c.Now, clk: m.c.Clock(),
		ending: map[string]known{}}
	for id, cv := range m.ending {
		in.ending[id] = known{folder: cv.folder, start: cv.endedAt}
	}
	fs := m.c.Facts()
	for _, f := range fs.Folders() {
		if s, ok := fs.Service(f); ok && s.State == ipc.StateRunning && s.PID > 0 {
			in.services[s.PID] = f
			if m.logs[f] == nil {
				since := m.started
				if s.Start.After(since) {
					since = s.Start
				}
				m.logs[f] = &files.ServiceLog{Path: m.c.Layout().NestDebugLog(f), Since: since}
			}
			in.logs[f] = m.logs[f]
		}
	}
	now := m.c.Now()
	in.statuses, in.pause, in.said = m.asker(), m.askPause.stands(now), map[string]asking{}
	for id, a := range m.mute {
		if a.stands(now) {
			in.said[id] = a
		}
	}
	for id, cv := range m.sessions {
		in.registered[id] = true
		in.doubt[id] = inDoubt(cv, now)
		if cv.answered(now) {
			in.said[id] = cv.ask
		}
		// A turn under way whose copy still shows the one before is no end.
		if !cv.goesOn(now) && !inTurn(cv.tr, now) && !cv.tr.boxStands() && !cv.tr.ContextFor.Equal(cv.tr.PromptAt) {
			in.ctxJobs[id] = ctxJob{transcript: cv.transcript, localID: cv.localID, id: cv.id, turn: cv.tr.PromptAt}
		}
		if s, ok := m.seen[id]; ok {
			in.seen[id] = s
		} else if m.unchecked(cv) {
			// A session whose process this module never saw: one that
			// lived less than a scan, or ended while the warden was away.
			// Its files are read once for each new signal.
			in.seen[id] = known{folder: cv.folder, start: cv.tr.LastSignalAt.Add(-exitNear)}
		}
	}
	if len(in.services) == 0 {
		m.unregistered, m.running = map[string]bool{}, map[string]bool{}
		m.noticeProcesses(nil)
		m.checkedNow()
		return
	}
	m.procBusy = true
	core.Go(m.c, "sessions_processes", idleDetectBound, in, func(ctx context.Context, in scanIn) (scanOut, error) {
		return scan(ctx, in)
	}, func(out scanOut, err error) {
		m.procBusy = false
		if err != nil {
			m.c.Log().WarnErr("sessions.processes", logx.Code(err, "process_list_failed"),
				"the session processes could not be listed")
			m.checkedNow()
		} else {
			m.noteAsked(out)
			m.takeScan(in.services, out)
		}
		if m.rescan {
			m.rescan = false
			m.scanProcesses()
		}
	})
}

// inDoubt tells whether a session's turn may have ended with no signal that
// says so for certain: a Stop that another hook may have blocked, or a turn
// that has been silent for a while. One "idle" after a Stop is enough: Claude
// Code says "busy" while Stop hooks run and when one of them blocks the end
// (tried with 2.1.352).
func inDoubt(cv *session, now time.Time) bool {
	t := cv.tr
	stopped := !busyActivity(t.Activity) && (t.ActivityBy == "Stop" || t.ActivityBy == "StopFailure")
	if cv.goesOn(now) || t.boxStands() {
		return false
	}
	return interrupted(t, now) || stopped && !(cv.copyKnown && cv.copyEnded && !cv.copyAt.Before(t.ActivityAt))
}

// answered tells whether Claude Code was asked about the session a moment ago,
// with no signal since.
func (cv *session) answered(now time.Time) bool {
	return cv.tr.LastSignalAt.Equal(cv.askFor) && cv.ask.stands(now)
}

// goesOn tells whether it said then that the turn goes on. Where it said
// nothing the transcript copy is read at each scan, which costs little.
func (cv *session) goesOn(now time.Time) bool { return cv.answered(now) && cv.ask.said != "" }

// noteSaid keeps what Claude Code said of the session.
func (cv *session) noteSaid(said string, now time.Time) {
	if said == claudecli.SessionIdle || !cv.askFor.Equal(cv.tr.LastSignalAt) {
		cv.ask, cv.askFor = asking{}, cv.tr.LastSignalAt
	}
	if said != claudecli.SessionIdle {
		cv.ask.note(said, now)
	}
}

// asker is the question to Claude Code, by the program and the environment a
// service has.
func (m *Module) asker() func(context.Context) (map[int]string, error) {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		if sp, ok := f.Spec(folder); ok && sp.Exe != "" {
			return func(ctx context.Context) (map[int]string, error) { return m.statuses(ctx, sp.Exe, sp.Env) }
		}
	}
	return func(context.Context) (map[int]string, error) { return nil, errors.New("no usable Claude Code") }
}

// noteAsked holds the next questions back when Claude Code gives no answer. It
// tells the log once of that, once when there is an answer again, and once of
// each status not known here: a later Claude Code may word it otherwise.
func (m *Module) noteAsked(out scanOut) {
	for _, s := range out.odd {
		if !m.oddStatus[s] {
			m.oddStatus[s] = true
			m.c.Log().Warn("sessions.statuses", "status_unknown",
				"Claude Code gives no known status for a session; its transcript is read instead", "status", s)
		}
	}
	if out.askErr != nil {
		m.askPause.note("", m.c.Now())
	} else if out.asked {
		m.askPause = asking{}
	}
	if !out.asked || m.statusFailed == (out.askErr != nil) {
		return
	}
	if m.statusFailed = out.askErr != nil; m.statusFailed {
		m.c.Log().WarnErr("sessions.statuses", logx.Code(out.askErr, "statuses_unreadable"),
			"Claude Code did not say what its sessions do; their transcripts are read instead")
		return
	}
	m.c.Log().Info("sessions.statuses", "Claude Code says again what its sessions do")
}

// unchecked tells whether a registered session never seen running has
// signalled since its files were last read.
func (m *Module) unchecked(cv *session) bool {
	at, ok := m.arcChecked[cv.id]
	return !ok || !at.Equal(cv.tr.LastSignalAt)
}

func (m *Module) takeScan(services map[int]string, out scanOut) {
	now := m.c.Now()
	running := map[string]bool{}
	m.unregistered, m.running = map[string]bool{}, map[string]bool{}
	procs := map[string]*ProcessesNotice{}
	served, mute := map[string]bool{}, m.mute
	m.mute = map[string]asking{}
	for _, f := range services {
		procs[f] = &ProcessesNotice{Folder: f}
		served[f] = true
	}
	for _, k := range out.kids {
		running[k.id] = true
		m.running[k.folder] = true
		n := procs[k.folder]
		n.Running = append(n.Running, k.id)
		cv, registered := m.sessions[k.id]
		if !registered {
			if a, was := mute[k.id]; was || k.asked {
				if k.asked {
					a.note(k.said, now)
				}
				m.mute[k.id] = a
			}
			if now.Sub(k.start) >= unregisteredProcessAge {
				n.Unsignalled = append(n.Unsignalled, k.id)
				if !(k.noTurnKnown && k.noTurn) {
					m.unregistered[k.folder] = true
				}
			}
			continue
		}
		m.seen[k.id] = known{folder: k.folder, transcript: k.transcript, start: k.start}
		if !k.readAt.IsZero() {
			cv.copyAt, cv.copyKnown, cv.copyEnded = k.readAt, k.copyKnown, k.copyEnded
			if k.asked {
				cv.noteSaid(k.said, now)
			}
		}
		changed := false
		if k.ctxRead {
			// The turn's end is judged: its latest context is kept as read.
			cv.tr.ContextFor, cv.ctxRead = k.ctxFor, true
			if k.ctx.Model != "" {
				cv.tr.Context = recordOf(k.ctx, cv.tr.Context)
			}
			changed = true
		}
		if k.copyKnown && k.copyEnded && interrupted(cv.tr, now) && !cv.tr.boxStands() {
			// An interrupted turn fires no Stop: its end shows only in the
			// copy.
			cv.tr = endTurn(cv.tr, now)
			changed = true
		}
		if changed {
			m.save(cv)
		}
	}
	for _, cv := range m.sessions {
		if served[cv.folder] && !running[cv.id] {
			if cv.tr.Activity != Idle {
				cv.tr = gone(cv.tr, now)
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
				m.noteGone(cv.folder, cv.id, now, out.archived[cv.id])
			}
			if out.archived[cv.id] {
				m.archive(cv)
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
		case out.endArchived[id] && cv.state == stateEnded:
			m.archive(cv)
		}
		delete(m.ending, id)
	}
	for id, s := range m.seen {
		if served[s.folder] && !running[id] {
			delete(m.seen, id)
		}
	}
	m.scanRuns(services, running)
	m.takeOpens(out.opens)
	m.noticeProcesses(procs)
	m.checkedNow()
}

// interrupted reports whether a session is in a turn or a wait with no
// hook signal for idleDetectBound: a turn whose transcript copy then shows
// its end ended without a Stop. A turn still sending signals, or one just
// started whose start the copy may not show yet, is left to its hooks.
func interrupted(t track, now time.Time) bool {
	return (t.Activity == Turn || t.Activity == Waiting) && now.Sub(t.LastSignalAt) >= idleDetectBound
}

// inTurn reports a turn under way: one whose end is not judged yet.
func inTurn(t track, now time.Time) bool {
	return (t.Activity == Turn || t.Activity == Waiting) && !interrupted(t, now)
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
