package online

import (
	"context"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudetext"
	"nestbox/internal/core"
	"nestbox/internal/core/serverholder"
	"nestbox/internal/core/services"
	"nestbox/internal/ipc"
)

// tick judges every folder, every signalInterval.
func (m *Module) tick() {
	defer m.c.At(m.c.Now().Add(m.scaled(signalInterval)), core.Judge, "online.judge", m.tick)
	m.resumeAll()
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		s := m.state(folder)
		if s.needs != "" {
			m.recheck(folder)
		}
		m.trialUnreachable(folder)
		p, ok := m.c.Servers().State(folder)
		switch {
		case ok && p.State == ipc.StateRunning:
			m.readOutput(folder, 0, time.Time{}, p)
		case ok || f.WaitsFor(ipc.Folder(folder)) != "":
			m.judgeWaiting(folder)
		}
	}
}

// judgeWaiting judges a folder whose service does not run, also one that the
// keeper has not had yet, since its launch spec cannot be built.
func (m *Module) judgeWaiting(folder string) {
	switch p, ok := m.c.Servers().State(folder); {
	case !ok:
		m.verdict(folder, judgement{State: StateStarting}, nil)
	case p.State != ipc.StateRunning:
		m.judgeStopped(folder, p)
	}
}

// readOutput asks for the service's output, reads the debug logs in
// a worker and judges. ended, when not 0, is a run that just ended, which
// started at since: its own output, and its debug log when the output
// names none, are read for a cause only a person can fix.
func (m *Module) readOutput(folder string, ended int, since time.Time, p ipc.ServiceProc) {
	s := m.state(folder)
	if ended == 0 && s.reading {
		return
	}
	s.reading = ended == 0
	m.c.Servers().Output(folder, func(out serverholder.Output) {
		if ended == 0 {
			s.reading = false
		}
		if ended != 0 {
			text := out.Run(ended)
			if s.logEnded[ended] {
				// A run that ended by itself: what a down event quotes.
				delete(s.logEnded, ended)
				s.lastOutput, s.outputLogged, s.lastEnd = firstNonEmpty(claudetext.ServedLine(text), claudetext.LastLine(text)), true, exitReason(p, m.probeState)
			}
			m.ended(folder, ended, since, p, text)
			return
		}
		cur, okp := m.c.Servers().State(folder)
		if !okp || cur.State != ipc.StateRunning || cur.PID != s.pid {
			return
		}
		text := out.Run(s.pid)
		in := debugInput{Logs: m.debugLogs(folder), Since: s.started, Now: m.c.Now()}
		in.Texts, in.Running = m.textsFor(folder), s.running()
		pid := s.pid
		core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
			return readDebug(in.Logs, in.Since, in.Now, in.Running, in.Texts), nil
		}, func(dbg debugSignals, _ error) {
			if s.pid != pid {
				return
			}
			m.judgeRunning(folder, text, wholeRun(out, pid), dbg, in.Texts)
		})
	})
}

// debugLogs are the places of a folder's debug logs: a service that an earlier
// version gave its start options writes to the older one, and so did the runs of before.
func (m *Module) debugLogs(folder string) []string {
	l := m.c.Layout()
	return []string{l.ServiceDebugLog(ipc.Folder(folder).Parts()), l.OlderServiceDebugLog(folder)}
}

type debugInput struct {
	Logs       []string
	Since, Now time.Time
	Running    map[string]bool // the logs of the sessions whose processes run; nil when not known
	Texts      *texts          // takes the texts of a run that goes on
}

// running names the logs of the sessions whose processes run; nil while nobody has
// looked at them, or one of them does not tell its session.
func (s *folderState) running() map[string]bool {
	if s.sessions == nil || s.unnamed {
		return nil
	}
	out := make(map[string]bool, len(s.sessions))
	for name := range s.sessions {
		out[name] = true
	}
	return out
}

// noteRunLog tells once per run whether its debug log has a line of the run:
// an empty one after the time to register counts as a silent run for the
// module that watches the Claude Code executable.
func (m *Module) noteRunLog(folder string, s *folderState, dbg debugSignals) {
	switch {
	case dbg.Readable && s.logRead != s.pid:
		s.logRead = s.pid
		m.c.Notify(services.NotifyRunLog, services.RunLog{Folder: folder, PID: s.pid})
	case !dbg.Readable && s.logTold != s.pid && m.c.Now().Sub(s.started) >= m.scaled(api.OnlineWait):
		s.logTold = s.pid
		m.c.Notify(services.NotifyRunLog, services.RunLog{Folder: folder, PID: s.pid, Silent: true})
	}
}

// noteEndedRunLog reports a run that ended before its debug log was reported:
// the log is read once for the run's own stretch and the run counts as silent
// when it holds no line. A run that crashes at once is counted this way.
func (m *Module) noteEndedRunLog(folder string, s *folderState, pid int, since time.Time) {
	if pid == 0 || s.logRead == pid || s.logTold == pid {
		return
	}
	in := debugInput{Logs: m.debugLogs(folder), Since: since, Now: m.c.Now()}
	core.Go(m.c, "online.debug_log", 0, in, func(_ context.Context, in debugInput) (debugSignals, error) {
		return readDebug(in.Logs, in.Since, in.Now, nil, nil), nil
	}, func(dbg debugSignals, _ error) {
		if s.logRead == pid || s.logTold == pid {
			return
		}
		if dbg.Readable {
			s.logRead = pid
		} else {
			s.logTold = pid
		}
		m.c.Notify(services.NotifyRunLog, services.RunLog{Folder: folder, PID: pid, Silent: !dbg.Readable})
	})
}

// noteHeartbeat logs the stretches of stale session heartbeats of the
// folder's run, those past staleLogAfter: one line when a stretch begins and
// one when the heartbeat is back, not one per look. A stale heartbeat has no part in the verdict. A
// stretch ends with no line once no session owes a heartbeat any more or
// with its run; a log that cannot be read leaves it as it was.
func (m *Module) noteHeartbeat(folder string, s *folderState, dbg debugSignals) {
	if s.staleRun != s.pid {
		s.staleRun, s.staleSince = s.pid, time.Time{}
	}
	if !dbg.Readable {
		return
	}
	now := m.c.Now()
	stale := dbg.Owing && (dbg.LastHeartbeat.IsZero() || now.Sub(dbg.LastHeartbeat) > staleLogAfter)
	switch {
	case stale && s.staleSince.IsZero():
		s.staleSince = now
		beat := "none since its start"
		if !dbg.LastHeartbeat.IsZero() {
			beat = now.Sub(dbg.LastHeartbeat).Round(time.Second).String() + " ago"
		}
		m.c.Log().Info("online.heartbeat", "the session heartbeats are stale; this does not count as unreachable",
			"folder", folder, "newest", beat)
	case !stale && !s.staleSince.IsZero():
		since := s.staleSince
		s.staleSince = time.Time{}
		if dbg.Owing {
			m.c.Log().Info("online.heartbeat", "the session heartbeats are back", "folder", folder,
				"stale_for", now.Sub(since).Round(time.Second).String())
		}
	}
}
