package online

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/textfmt"
)

// policy orders the restarts the keeper does not do by itself.
func (m *Module) policy(folder string, v facts.Verdict, p *ipc.ServiceProc) {
	s := m.state(folder)
	now := m.c.Now()
	if m.probeState == probeFailed || v.State == StateNeedsAction || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
		s.offline, s.ordered = time.Time{}, false
		return
	}
	running := s.pid != 0
	if s.recovering && !now.Before(s.graceUntil) {
		s.recovering = false
		if running {
			m.order(folder, restartNetworkRecovered, false, nil)
		} else if p != nil && p.State != ipc.StateStopped {
			m.order(folder, restartNetworkRecovered, true, nil)
		}
		return
	}
	if !running || v.State != StateDown {
		s.offline, s.ordered = time.Time{}, false
		return
	}
	if s.offline.IsZero() {
		s.offline = now
	}
	// Cut off long by its own clock (the probe came back only now, say): the
	// restart comes before Claude Code gives up by itself.
	long := !s.cutFrom.IsZero() && now.Sub(s.cutFrom) >= m.scaled(unreachableStopAfter)
	if !s.ordered && (now.Sub(s.offline) >= keyRestartAfter.Get(m.c.Settings()) || long) {
		s.ordered = true
		// This restart is the one after the network's return: the grace
		// does not restart the new run again.
		s.recovering = false
		m.order(folder, restartOffline, false, nil)
	}
}

// waitingRestart is the reason of the module's restart that waits for the
// folder to be idle; "" when none waits.
func (m *Module) waitingRestart(folder string) string {
	for _, w := range m.c.Services().Waits(ipc.Folder(folder)) {
		if w.Module == Name && w.Kind == whenidle.Restart {
			return w.Reason
		}
	}
	return ""
}

// dropRestart drops the restart that waits because the folder's service was
// unreachable: it is back online by itself. One somebody asked for stays.
func (m *Module) dropRestart(folder string) {
	reason := m.waitingRestart(folder)
	if reason != restartOffline && reason != restartNetworkRecovered {
		return
	}
	m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
	m.state(folder).pending = ""
	m.save(folder)
	m.c.Log().Info("online.restart", "the waiting restart is dropped: the service is back online", "folder", folder,
		"reason", reason)
}

// onRestarting takes the reason of a restart another module ordered, as the
// core carries it out, so the restart is recorded with it and not as an exit
// nobody arranged.
func (m *Module) onRestarting(data any) {
	r, ok := data.(whenidle.Restarting)
	if !ok {
		return
	}
	if len(r.Also) > 0 {
		reasons := []string{r.Module + ":" + r.Reason}
		for _, x := range r.Also {
			reasons = append(reasons, x.Module+":"+x.Reason)
		}
		m.c.Log().Info("online.restart", "one restart carries out several", "folder", r.Service.Name,
			"reasons", strings.Join(reasons, ","))
	}
	// Among restarts carried out together, this module's own keeps the
	// reason and who asked that it recorded when it ordered it.
	for _, x := range append([]whenidle.Restarting{r}, r.Also...) {
		if x.Module == Name {
			return
		}
	}
	s := m.state(r.Service.Name)
	s.pending, s.pendingBy = r.Reason, r.Module
	m.save(r.Service.Name)
}

// order restarts the folder's service once it is idle, or at once. A restart
// somebody asked for that already waits stands for one of the module's own:
// it keeps its reason and who asked.
func (m *Module) order(folder, reason string, now bool, data json.RawMessage) {
	s := m.state(folder)
	if reason != restartRequested && !now && m.waitingRestart(folder) == restartRequested {
		if s.pending == "" {
			// A run that started by itself since then took the reason.
			s.pending = restartRequested
			if s.lastRestart.Reason == restartRequested {
				s.pendingBy = s.lastRestart.By
			}
			m.save(folder)
		}
		return
	}
	s.pending = reason
	if reason != restartRequested {
		s.pendingBy = ""
	}
	m.save(folder)
	m.c.Log().Info("online.restart", "a restart is ordered", "folder", folder, "reason", reason, "now", now)
	m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reason, Now: now, Data: data,
		OnPurpose: reason == restartRequested})
}

// registeredAs compares the environment id a run registered as with the one
// recorded.
func (m *Module) registeredAs(folder, id string) {
	s := m.state(folder)
	if s.envID == id {
		return
	}
	if s.envID != "" {
		s.newComputer = true
		m.c.Emit(codeFolderNewComputer, events.Occurrence{Folder: folder, Key: id,
			Fields: map[string]string{"environment_id": id, "previous": s.envID}})
	}
	s.envID = id
	m.save(folder)
}

// firstEnable raises first_enable_done once, when setup is complete and the
// entry is online.
func (m *Module) firstEnable(folder string) {
	if folder != core.EntryFolder || m.firstDone {
		return
	}
	if !m.setupDone {
		m.loadInstall()
		if !m.setupDone {
			return
		}
	}
	m.firstDone = true
	m.c.Emit(codeFirstEnableDone, events.Occurrence{})
	m.save(folder)
}

// newComputerAfter is how long a service may be away before it may come
// back as a new computer in the app.
//
//nestbox:fixed new_computer_after
const newComputerAfter = 30 * 24 * time.Hour

// impact warns, before a folder is enabled, that its service last online long
// enough ago may come back as a new computer. A folder never seen online has
// no earlier computer to lose.
func (m *Module) impact(folder string, kind core.ImpactKind) []string {
	if kind != core.ImpactEnable {
		return nil
	}
	s := m.state(folder)
	if s.seen.IsZero() {
		return nil
	}
	away := clock.Calendar(m.c.Now()).Sub(s.seen) // the days the host slept too
	if away < newComputerAfter {
		return nil
	}
	return []string{fmt.Sprintf("Folder %s was last online %s ago; its service may come back as a new computer in "+
		"the app, without its earlier sessions. nestbox records that if it happens.", folder,
		textfmt.Measured(away.Round(time.Hour)))}
}
