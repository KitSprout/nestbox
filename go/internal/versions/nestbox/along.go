package nestbox

import (
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// A new Claude Code that comes with an update. The update waits for one that is still being
// fetched where the user asked for both; its journal names the version. One service tries
// both: in the stage `services` (chooseBrought), or, in an update that has none, in the
// stage `start`, where the others start on both once it is online, or, where nothing can go
// back to the Claude Code before, once its sessions' hooks were seen too. Where it does
// not come online it is started once more with the Claude Code before: online then, the
// new one is set aside and the update goes on without it; else the fault is nestbox's.
// What says nothing against a version of nestbox ends the trial of both, and the new
// Claude Code is tried by itself after the update.

// coming says whether an update of nestbox is on its way that a new Claude Code can come
// with, so that no service is switched to that by itself.
func (m *Part) coming() bool {
	r := m.run
	return r != nil && (r.p.State == runChecking || r.p.State == runGoing) || m.checking || m.up != nil || m.bringsFirst() != nil || m.hurried()
}

// holdUnavailable is the hold of the part of Claude Code on a folder whose Claude Code is
// below the lowest version that this nestbox runs.
const holdUnavailable = "claude_unavailable"

// heldFirst says whether a hold keeps the folder from being the first one: not that of a
// Claude Code that is too old while a new one waits for a folder to try it.
func (m *Part) heldFirst(folder string) bool {
	return slices.ContainsFunc(m.c.Services().Holds(ipc.Folder(folder)), func(h core.Hold) bool {
		return h.Module != items.Module || h.Reason != holdUnavailable || !m.claude.Tries()
	})
}

// claudeThere says whether nothing stands against the update on the part of Claude Code: a
// newer version than the one that comes is fetched first, and without one that is new enough
// the update ends.
func (m *Part) claudeThere() bool {
	r := m.run
	if m.claude.Fetching() || !r.newest && m.claude.TakeNewer(&r.by) {
		r.newest = true
		return false // it says when it is there or cannot come
	}
	low, used := r.w.Target.Info.ClaudeMinimum, m.c.Facts().ClaudeInUse()
	if c := m.claude.Comes(); !below(used, low) || c != nil && !below(c.To, low) {
		return true
	}
	m.fail(codeClaudeMinimum, "nestbox %s needs Claude Code %s or newer: %s.", r.p.To, low, m.claude.WhyNot(low))
	return false
}

// hurried says whether the update that this warden brings the services over for is one by
// itself that the user has asked to finish at once: every service restarts with the keepers
// then, and none before but the first.
func (m *Part) hurried() bool { return m.brings() != nil && m.optsFor(m.c.Version()).Now && !m.going() }

// atOnce says whether the first service is restarted whatever its sessions do.
func (m *Part) atOnce() bool {
	return m.wasAsked() || coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow
}

// wasAsked says whether the user asked for the update under way, or to finish it at once.
func (m *Part) wasAsked() bool {
	j := m.c.Facts().Switching()
	return j != nil && j.Caller == switchlog.CallerUpdate || m.hurried()
}

// askerOf is the folder that asked for the update j, or to finish it, "" for none.
func (m *Part) askerOf(j *switchlog.Journal) string {
	if by := m.st.By; m.hurried() && by != nil {
		return by.Folder
	}
	return askedFrom(j)
}

// isFirst says whether the folder's service is being judged.
func (m *Part) isFirst(folder string) bool {
	return m.first != nil && slices.ContainsFunc(m.first.of, func(s *judged) bool { return s.folder == folder })
}

// triedBefore is the folder that tries a new Claude Code, or that is started once more
// without it, as the rows have it; "" for none.
func (m *Part) triedBefore() string {
	if folder := m.claude.Lent(); folder != "" {
		return folder
	}
	folder, _ := m.claude.Tried()
	return folder
}

// takeUp is that folder's service, to be judged by this warden. Where the keeper was not
// given what it is to run any more, its restart is ordered again.
func (m *Part) takeUp() *judged {
	folder := m.triedBefore()
	_, failed := m.claude.Tried()
	s := &judged{folder: folder, claude: failed == "", failed: failed, by: m.c.Now().Add(m.scaled(api.OnlineWait))}
	p, _ := m.c.Servers().State(folder)
	sp, held := m.c.Servers().Spec(folder)
	if p.State != ipc.StateRunning || !held {
		return s
	}
	comes := m.claude.Comes()
	runs := comes != nil && (m.c.Layout().ClaudeVersionOf(sp.Exe) == comes.To) == s.claude && m.otherVersion(folder) == ""
	if !runs || m.beingReplaced(folder) {
		s.pid = p.PID
	}
	if !runs {
		m.restartFirst(folder, p.PID, m.atOnce())
	}
	return s
}

// restartFirst has the first service of the process pid restarted, at once or once idle.
func (m *Part) restartFirst(folder string, pid int, now bool) {
	m.order(folder, pid)
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate, Now: now})
}

// cannotWait says whether a first service that has not been restarted yet is given up for
// another one: its folder is held, or at work in an update that cuts no turn. One that is
// started once more waits, since only it tells whose fault it is.
func (m *Part) cannotWait(s *judged) bool {
	of := ipc.Folder(s.folder)
	return s.failed == "" && (len(m.c.Services().Holds(of)) > 0 || !m.atOnce() && m.c.Facts().Busy(of))
}

// judgeClaude goes on with a first service that is judged for a new Claude Code too, by
// what it is judged for nestbox: it says whether that is all, and what of it holds for
// nestbox.
func (m *Part) judgeClaude(s *judged, p ipc.ServiceProc, done, ok bool, reason string) (all, passes bool, why string) {
	yes, no := true, false
	online := done && ok && reason == ""
	switch {
	case !done:
		return false, false, ""
	case !s.claude: // without one, or by the one before
		if s.failed != "" && online {
			m.claude.SetAside(s.folder, items.Bad, s.failed, false)
			s.claudeOK = &no
		} else if s.failed != "" {
			m.claude.TakeBack() // nothing is said against it
		}
	case online && m.inStart() != nil:
		m.claude.Online(s.folder, false)
	case online:
		shows, known := m.claude.Shown(s.folder)
		if !known && m.c.Now().Before(s.by) {
			return false, false, ""
		}
		if s.claudeOK = &yes; shows != "" {
			s.claudeOK = &no
			// In an update asked for the keepers restart it next.
			m.claude.SetAside(s.folder, items.Held, shows, !m.wasAsked())
			break
		}
		m.claude.Passed(s.folder)
	case ok:
		m.claude.TakeBack()
	default:
		s.claude, s.failed = false, items.NotOnline
		if p.State != ipc.StateRunning {
			s.failed = items.DidNotRun
		}
		if !m.claude.Again(s.folder, s.failed) {
			m.claude.TakeBack()
			break // the one before is not started: there is no second try
		}
		m.c.Log().Info("nestbox.first", "the first service is started once more with the Claude Code before", "folder", s.folder, "why", s.failed)
		s.pid, s.ran, s.by = p.PID, false, m.c.Now().Add(m.scaled(api.OnlineWait))
		m.restartFirst(s.folder, p.PID, m.atOnce() || p.State != ipc.StateRunning)
		return false, false, ""
	}
	return done, ok, reason
}

// judgeForGood judges the online first service where no service can go back to the Claude
// Code before: its sessions' hooks are seen, or the time for that is over, before nestbox
// passes. What is wrong takes the update back, since no service could start again later.
func (m *Part) judgeForGood(s *judged) (done, ok bool, reason string) {
	if !s.came {
		s.came, s.by = true, m.c.Now().Add(m.scaled(api.OnlineWait))
	}
	shows, known := m.claude.Shown(s.folder)
	if !known && m.c.Now().Before(s.by) {
		return false, false, ""
	}
	good := shows == ""
	if s.claudeOK = &good; !good {
		m.claude.SetAside(s.folder, items.Held, shows, !s.claude)
	}
	return true, good, shows
}

// forGood says whether the first service is to be judged so: once, in whichever stage of
// the switch it is tried.
func (m *Part) forGood() bool {
	j := m.c.Facts().Switching()
	return !m.claude.WayBack() && j != nil && (j.Canary == nil || !j.Canary.OK)
}

// together says whether the folder's restart onto the version of the update j that brings
// the services over is left to the rollout of a new Claude Code, which restarts it for both.
func (m *Part) together(j *switchlog.Journal, folder string) bool {
	return j != nil && m.claude.Takes(folder)
}

// waitsIdle says whether the first service is still the one before, since its folder has
// come to be at work: its time to come online has not begun.
func (m *Part) waitsIdle(s *judged, p ipc.ServiceProc) bool {
	if s.pid == 0 || p.PID != s.pid || p.State != ipc.StateRunning {
		return false
	}
	for _, w := range m.c.Services().Waits(ipc.Folder(s.folder)) {
		if w.Kind == whenidle.Restart && w.Reason == reasonUpdate {
			return true
		}
	}
	return false
}

// tryWithClaude lends the folder's service the Claude Code that waits for a first one, and
// gives the process that is to end for it; false where none does.
func (m *Part) tryWithClaude(folder string) (pid int, lent bool) {
	if !m.claude.Lend(folder) {
		return 0, false
	}
	if p, _ := m.c.Servers().State(folder); p.State == ipc.StateRunning {
		return p.PID, true
	}
	return 0, true
}

// idleOnes are the services of from that no turn runs in.
func (m *Part) idleOnes(from []candidate) (out []candidate) {
	for _, c := range from {
		if !m.c.Facts().Busy(ipc.Folder(c.name)) {
			out = append(out, c)
		}
	}
	return out
}
