package nestbox

import (
	"nestbox/internal/api"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/ipc"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// A new Claude Code that comes with an update. The update waits for one that is still being
// fetched where the user asked for both; its journal names the version. One service tries
// both: in the stage `services` (chooseBrought), or, in an update that has none, in the
// stage `start`, where the others start on both once it is online. Where it does
// not come online it is started once more with the Claude Code before: online then, the
// new one is set aside and the update goes on without it; else the fault is nestbox's.
// What says nothing against a version of nestbox ends the trial of both, and the new
// Claude Code is tried by itself after the update.

// coming says whether an update of nestbox is on its way that a new Claude Code can come
// with, so that no service is switched to that by itself.
func (m *Part) coming() bool {
	r := m.run
	return r != nil && (r.p.State == runChecking || r.p.State == runGoing) || m.checking || m.up != nil || m.bringsFirst() != nil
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
			m.claude.SetAside(s.folder, items.Bad, s.failed)
			s.claudeOK = &no
		}
	case online && m.inStart() != nil:
		m.claude.Online(s.folder)
	case online:
		shows, known := m.claude.Shown(s.folder)
		if !known && m.c.Now().Before(s.by) {
			return false, false, ""
		}
		if s.claudeOK = &yes; shows != "" {
			s.claudeOK = &no
			m.claude.SetAside(s.folder, items.Held, shows)
			break
		}
		m.claude.Passed(s.folder)
	case ok:
		m.claude.TakeBack()
	default:
		s.claude, s.failed = false, rollout.ReasonNotOnline
		if p.State != ipc.StateRunning {
			s.failed = rollout.ReasonDidNotRun
		}
		if !m.claude.TakeBack() {
			break // the one before is not started: there is no second try
		}
		m.c.Log().Info("nestbox.first", "the first service is started once more with the Claude Code before", "folder", s.folder, "why", s.failed)
		s.pid, s.ran, s.by = p.PID, false, m.c.Now().Add(m.scaled(api.OnlineWait))
		m.order(s.folder, p.PID)
		m.c.Services().WhenIdle(ipc.Folder(s.folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate, Now: true})
		return false, false, ""
	}
	return done, ok, reason
}

// together says whether the folder's restart onto the version of the update j that brings
// the services over is left to the rollout of a new Claude Code, which restarts it for both.
func (m *Part) together(j *switchlog.Journal, folder string) bool {
	return j != nil && (m.first != nil || m.claude.Takes(folder))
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
