package selfupdate

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
)

// newWarden notes, at the warden's start, that a new version runs: the
// services already running keep the previous version's plugin until their
// idle restart (advance).
func (m *Module) newWarden() {
	v := m.c.Version()
	if m.st.WardenVersion == v {
		return
	}
	if m.st.WardenVersion != "" {
		m.st.PrevWarden = m.st.WardenVersion
		m.st.UpdatedAt = m.c.Now()
		m.c.Log().Info("selfupdate.warden", "a new nestbox version runs as the warden", "from", m.st.WardenVersion, "to", v)
	}
	m.st.WardenVersion = v
	m.saveState()
}

// keeperMessage reads what the keeper reports about the trials.
func (m *Module) keeperMessage(msg ipc.Message) {
	switch msg.Type {
	case ipc.TypePendingRecords:
		for _, r := range msg.Records {
			m.record(r)
		}
	case ipc.TypeHello, ipc.TypeHealthReply:
		m.keeperAsked = false
		if t := msg.KeeperTrial; t != nil && t.Stable {
			m.moveBin(t.Version)
		}
	}
}

// record turns one of the keeper's pending records into an event.
func (m *Module) record(r ipc.Record) {
	switch r.Kind {
	case ipc.RecordRolledBack:
		if releases.ValidVersion(r.Version) {
			m.setVersion(r.Version, stateBad, r.Detail, "")
		}
		m.c.Log().Info("selfupdate.rollback", "a new nestbox version failed its trial and was rolled back",
			"version", r.Version, "detail", r.Detail)
		m.c.Emit(codeRolledBack, events.Occurrence{Key: r.Version + "@" + stamp(r.At),
			Fields: map[string]string{"version": r.Version, "detail": r.Detail}})
	case ipc.RecordWardenFileRefused:
		check, _, _ := strings.Cut(r.Detail, ":")
		m.c.Emit(codeFileRefused, events.Occurrence{Key: r.Version,
			Fields: map[string]string{"version": r.Version, "check": check, "detail": r.Detail}})
	}
}

// moveBin points bin/nestbox, which the system service manager starts, at the new
// keeper once its trial is stable. The link is replaced by renaming a new
// link over it, never removed first.
func (m *Module) moveBin(v string) {
	lay := m.c.Layout()
	want := lay.NestboxExe(v)
	old, _ := os.Readlink(lay.Bin())
	if old == want {
		return
	}
	tmp := lay.Bin() + ".new"
	_ = os.Remove(tmp)
	err := os.Symlink(want, tmp)
	if err == nil {
		err = os.Rename(tmp, lay.Bin())
	}
	if err != nil {
		m.c.Log().WarnErr("selfupdate.bin", err, "bin/nestbox could not be moved to the new keeper", "version", v)
		return
	}
	m.st.PreviousBin = versionOf(old)
	m.st.KeeperWaitSince = time.Time{}
	m.saveState()
	m.c.Resolve(codeKeeperDelayed, "", "")
	m.c.Log().Info("selfupdate.bin", "bin/nestbox points at the new keeper", "version", v, "previous", m.st.PreviousBin)
	m.c.Notify(core.NotifySweep, nil)
}

// versionOf is the version of a path versions/nestbox/<version>/nestbox.
func versionOf(exe string) string {
	if exe == "" {
		return ""
	}
	return filepath.Base(filepath.Dir(exe))
}

// mayProceed says whether the rest of an update goes on by itself: in auto
// mode, or in off mode for the version update now asked for.
func (m *Module) mayProceed() bool { return !m.off() || m.forced() }

// advance orders the idle plugin restarts, resolves a refused warden file
// once the new warden is known-good, and asks for the keeper's trial once
// every folder is idle.
func (m *Module) advance() {
	f := m.c.Facts()
	k := f.Keeper()
	v := m.c.Version()
	if k.State != facts.KeeperRunning {
		return
	}
	if k.KnownGoodWarden == v {
		m.c.Resolve(codeFileRefused, "", v)
	}
	if !m.mayProceed() {
		return
	}
	if !m.st.UpdatedAt.IsZero() {
		if m.immediate() {
			m.restartInTurn()
		} else {
			for _, folder := range f.Folders() {
				if pid := m.staleService(folder); pid != 0 && m.ordered[folder] != pid {
					// Once per service process: the restart gives a new one.
					m.ordered[folder] = pid
					m.c.Services().WhenIdle(folder, whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate})
				}
			}
		}
	}
	m.keeperUpgrade(k)
}

// staleService is the process id of the folder's running service when it
// started before the update, so it still runs the previous plugin; 0 when it
// does not.
func (m *Module) staleService(folder string) int {
	s, ok := m.c.Facts().Service(folder)
	if ok && s.State == ipc.StateRunning && !s.Start.IsZero() && s.Start.Before(m.st.UpdatedAt) {
		return s.PID
	}
	return 0
}

// immediate says services restart without waiting for idle: update.restart is
// now and no job that a restart would cut short is under way.
func (m *Module) immediate() bool {
	return coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow && !m.c.Facts().RestartBlocked()
}

// restartWait is how long a restarted service has to come online before the
// next one restarts anyway.
const restartWait = 3 * time.Minute

// restartInTurn restarts the services still on the previous plugin at once,
// one at a time: the entry last, a held folder not at all (a restart would
// stop its service and the hold keep it from starting). The next one waits
// until the one before is online on its new process, or restartWait passed.
func (m *Module) restartInTurn() {
	f := m.c.Facts()
	if m.moving != "" {
		s, ok := f.Service(m.moving)
		en, _ := f.Enabled(m.moving)
		back := ok && s.State == ipc.StateRunning && s.PID != m.movingPID && f.Online(m.moving).State == "online"
		due := m.movingAt.Add(restartWait)
		if en && !back && m.c.Now().Before(due) {
			if m.moveTimer == nil {
				m.moveTimer = m.c.At(due, core.Act, "selfupdate.restartwait", func() { m.moveTimer = nil; m.advance() })
			}
			return
		}
		if m.moveTimer != nil {
			m.moveTimer.Stop()
			m.moveTimer = nil
		}
		m.moving = ""
	}
	for _, entryPass := range []bool{false, true} {
		for _, folder := range f.Folders() {
			pid := m.staleService(folder)
			if pid == 0 || m.orderedNow[folder] == pid || (folder == core.EntryFolder) != entryPass ||
				len(m.c.Services().Holds(folder)) > 0 {
				continue
			}
			m.ordered[folder], m.orderedNow[folder] = pid, pid
			m.moving, m.movingPID, m.movingAt = folder, pid, m.c.Now()
			m.c.Services().WhenIdle(folder, whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate, Now: true})
			return
		}
	}
}

// keeperUpgrade asks the keeper to replace itself with this version once
// this warden is known-good, the keeper older and every folder idle.
func (m *Module) keeperUpgrade(k facts.KeeperInfo) {
	v := m.c.Version()
	if !releases.ValidVersion(v) || !releases.ValidVersion(k.Version) || releases.Compare(v, k.Version) <= 0 ||
		k.KnownGoodWarden != v || m.keeperAsked {
		return
	}
	if t := k.Trial; t != nil && t.Version == v && t.Stable {
		return // waiting for bin/nestbox to move
	}
	if x := m.vers[v]; x != nil && x.State == stateBad {
		return
	}
	if m.c.Facts().RestartBlocked() || !m.immediate() && !m.c.Facts().AllIdle() {
		if m.st.KeeperWaitSince.IsZero() {
			m.st.KeeperWaitSince = m.c.Now()
			m.saveState()
		}
		due := m.st.KeeperWaitSince.Add(keeperUpdateDelayedAfter)
		if !m.c.Now().Before(due) {
			m.c.Emit(codeKeeperDelayed, events.Occurrence{
				Fields: map[string]string{"version": v, "since": stamp(m.st.KeeperWaitSince)}})
		} else {
			// One timer for the wait, however many fact changes come.
			if m.waitTimer != nil {
				m.waitTimer.Stop()
			}
			m.waitTimer = m.c.At(due, core.Act, "selfupdate.keeperwait", m.advance)
		}
		return
	}
	m.keeperAsked = true
	retry := m.keeperRetry
	m.keeperRetry = false
	m.c.Log().Info("selfupdate.upgrade", "every folder is idle: asking the keeper to trial the new keeper", "version", v,
		"keeper", k.Version)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeUpgradeKeeper, Exe: m.c.Layout().NestboxExe(v), Version: v, Retry: retry},
		func(r ipc.Message) {
			if r.Error != "" {
				m.c.Log().Warn("selfupdate.upgrade", "keeper_refused", "the keeper refused the keeper trial",
					"version", v, "error", r.Error)
				if strings.Contains(r.Error, "bad list") {
					m.setVersion(v, stateBad, r.Error, "")
				}
			}
		})
}
