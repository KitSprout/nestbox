package selfupdate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switching"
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
	m.dropRefused()
}

// dropRefused forgets which releases were refused: another version of nestbox
// refused them, which may not read them as this one does.
func (m *Module) dropRefused() {
	err := m.c.Tx(func(tx *store.Tx) error {
		_, err := tx.Exec(`DELETE FROM selfupdate_versions WHERE state = ?`, stateRefused)
		return err
	})
	if err != nil {
		m.c.Log().WarnErr("selfupdate.warden", err, "the releases refused before could not be forgotten")
		return
	}
	for name, v := range m.vers {
		if v.State == stateRefused {
			delete(m.vers, name)
		}
	}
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
			if t.Version == m.c.Version() && !m.trialEndAsked {
				m.trialEndAsked = true
				m.askHealth() // it looks at bin/nestbox then, and its trial is over
			}
		}
		if m.run != nil {
			m.run.asksHealth = false
		}
		m.sendUnsent()
		m.resume()
		m.heldCheck()
		m.goOn()
	}
}

// record turns one of the keeper's pending records into an event.
func (m *Module) record(r ipc.Record) {
	switch r.Kind {
	case ipc.RecordRolledBack:
		if releases.ValidVersion(r.Version) {
			m.setVersion(r.Version, stateBad, r.Detail, "")
		}
		if r.Version == m.st.Forced {
			m.endOpts()
		}
		if r.Version == m.c.Version() {
			m.keeperFailed(switching.CodeStartFailed, "it failed its trial ("+r.Detail+")")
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
	m.judgeWaiting()
	m.goOn()
	if !m.mayProceed() {
		return
	}
	if !m.st.UpdatedAt.IsZero() {
		if m.immediate() {
			m.restartInTurn()
		} else {
			for _, folder := range f.Folders() {
				if pid := m.staleService(folder); pid != 0 && m.ordered[folder] != pid && !m.specPending(folder) {
					// Once per service process: the restart gives a new one.
					m.order(folder, pid)
					m.c.Services().WhenIdle(folder, whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate})
				}
			}
		}
	}
	m.awaitSpecs()
	if m.st.ForcedBy == "" { // else goOn asks for it in its turn
		m.keeperUpgrade(k, m.immediate())
	}
	if bin, _ := os.Readlink(m.c.Layout().Bin()); m.st.Forced == v && k.Version == v && versionOf(bin) == v && !m.anyStale() {
		m.endOpts()
	}
}

// specWait is how long after its start the warden waits for a launch spec that
// cannot be built yet (the login shell and the Claude Code program are read
// first) before it restarts the service all the same; specLook how often it
// looks.
const (
	specWait = time.Minute
	specLook = time.Second
)

// specPending says whether the folder's launch spec cannot be built yet: a
// restart now would start the service as the version before did, and none
// would follow. It then looks again soon.
func (m *Module) specPending(folder string) bool {
	if !m.c.Services().SpecPending(folder) || !m.c.Now().Before(m.started.Add(specWait)) {
		return false
	}
	m.lookAgain(specLook)
	return true
}

func (m *Module) lookAgain(after time.Duration) {
	if m.specTimer == nil {
		m.specTimer = m.c.At(m.c.Now().Add(after), core.Act, "selfupdate.spec", func() { m.specTimer = nil; m.advance() })
	}
}

// order notes that the folder's service pid is restarted for the update. One
// restarted before its launch spec could be built comes back with the plugin
// it had, and is owed one more restart.
func (m *Module) order(folder string, pid int) {
	first := m.ordered[folder] == 0 || m.ordered[folder] == pid
	m.owed[folder] = first && m.c.Services().SpecPending(folder)
	m.ordered[folder] = pid
}

// awaitSpecs looks now and then whether the launch spec can be built that a
// service is owed a restart for.
func (m *Module) awaitSpecs() {
	for folder, owed := range m.owed {
		if owed && m.c.Services().SpecPending(folder) {
			m.lookAgain(specWait)
		}
	}
}

// anyStale says whether some service still runs the previous plugin.
func (m *Module) anyStale() bool {
	return slices.ContainsFunc(m.c.Facts().Folders(), func(f string) bool { return m.staleService(f) != 0 })
}

// endOpts drops update now's options: the update they were given for is
// complete or rolled back.
func (m *Module) endOpts() {
	if m.st.Opts != (coredecl.UpdateArgs{}) {
		m.st.Opts = coredecl.UpdateArgs{}
		m.saveState()
	}
}

// staleService is the process id of the folder's running service while it
// still runs the plugin of the version before; 0 when it does not. One known
// to run this version's plugin does not, whatever its start says: the system
// may give a start too early (on Linux by up to a second, by more once the
// clock was set forward). One known to run another version's plugin does, also
// when it started after the update: the keeper starts services by the launch
// specs it holds until this version's can be built. That counts for one
// restart, and for one more where that came before the spec could be built
// (order): a spec that is never built would bring the same plugin back each
// time. Any other is one of the version before when it started before the
// update.
func (m *Module) staleService(folder string) int {
	s, ok := m.c.Facts().Service(folder)
	runs := m.servicePlugin(folder)
	if !ok || s.State != ipc.StateRunning || s.Start.IsZero() || runs == m.c.Version() {
		return 0
	}
	stale := s.Start.Before(m.st.UpdatedAt)
	if runs != "" {
		pid := m.ordered[folder]
		stale = pid == 0 || pid == s.PID || m.owed[folder] && !m.c.Services().SpecPending(folder)
	}
	if !stale {
		return 0
	}
	return s.PID
}

// immediate says services restart without waiting for idle: update.restart is
// now, or update now said so for the running version, and no job that a
// restart would cut short is under way.
func (m *Module) immediate() bool {
	return (coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow || m.optsFor(m.c.Version()).Now) &&
		!m.c.Facts().RestartBlocked()
}

// askUpdate keeps update now's options for the check that answers it, one
// already under way included.
func (m *Module) askUpdate(a coredecl.UpdateArgs) {
	if m.asked == nil {
		m.asked = &coredecl.UpdateArgs{}
	}
	m.asked.Now, m.asked.NoTrial = m.asked.Now || a.Now, m.asked.NoTrial || a.NoTrial
}

// hurryWaiting gives update now's options to the update the running version
// is still in, whatever the check that follows finds.
func (m *Module) hurryWaiting(a coredecl.UpdateArgs) {
	v := m.c.Version()
	if a == (coredecl.UpdateArgs{}) || !m.newerThanBin() && !m.anyStale() {
		return
	}
	if x := m.vers[v]; x != nil && x.State == stateBad {
		return // tried again only by a check that says so
	}
	m.giveOpts(v, a)
	m.saveState()
	m.advance()
}

// giveOpts records that update now asked for version v with options a, which
// add to those given for it before.
func (m *Module) giveOpts(v string, a coredecl.UpdateArgs) {
	if m.st.Forced != v {
		m.st.Opts = coredecl.UpdateArgs{}
	}
	m.st.Forced, m.st.ForcedBy = v, ""
	m.st.Opts.Now, m.st.Opts.NoTrial = m.st.Opts.Now || a.Now, m.st.Opts.NoTrial || a.NoTrial
}

// newerThanBin says whether bin/nestbox still names a version before the
// running one, as it does until the new keeper's trial is stable.
func (m *Module) newerThanBin() bool {
	v := m.c.Version()
	bin, _ := os.Readlink(m.c.Layout().Bin())
	old := versionOf(bin)
	return !m.platform() && releases.ValidVersion(v) && releases.ValidVersion(old) && releases.Compare(v, old) > 0
}

// optsFor are the options update now gave for version v; none for another
// version, so they end with the update they were given for.
func (m *Module) optsFor(v string) coredecl.UpdateArgs {
	if m.st.Forced != v {
		return coredecl.UpdateArgs{}
	}
	return m.st.Opts
}

// trialTime is how long version v runs on trial, as the keeper is told.
func (m *Module) trialTime(v string) *ipc.Duration {
	d := ipc.Duration(keyTrial.Get(m.c.Settings()))
	if m.optsFor(v).NoTrial || m.st.ForcedBy != "" {
		d = 0
	}
	return &d
}

// switching is the version nestbox is moving to and when that should be
// done: from the new warden's start until bin/nestbox points at its version.
// to is "" when nothing is under way, done is zero while the new keeper waits
// for every folder to be idle.
func (m *Module) switching() (to string, done time.Time) {
	v := m.c.Version()
	if !m.newerThanBin() || !m.mayProceed() {
		return "", time.Time{}
	}
	if x := m.vers[v]; x != nil && x.State == stateBad {
		return "", time.Time{}
	}
	k := m.c.Facts().Keeper()
	trial := time.Duration(*m.trialTime(v))
	switch t := k.Trial; {
	case k.KnownGoodWarden != v:
		if k.WardenTrialEnds.IsZero() {
			// A keeper that says no end knows no other time than trialUnknown,
			// for this trial and for the one it gives the new keeper.
			return v, m.st.UpdatedAt.Add(2 * trialUnknown)
		}
		return v, k.WardenTrialEnds.Add(trial)
	case t != nil && t.Version == v && k.Version == v:
		if t.Ends.IsZero() {
			return v, m.c.Now()
		}
		return v, t.Ends
	case m.keeperAsked:
		return v, m.c.Now().Add(trial)
	}
	return v, time.Time{}
}

// switchWords say a switch under way, for the update table.
func switchWords(done time.Time) string {
	if done.IsZero() {
		return "switching, waiting for idle folders"
	}
	return "switching, done about " + done.Local().Format("15:04")
}

// restartWait is how long a restarted service has to come online before the
// next one restarts anyway.
const restartWait = 3 * time.Minute

// restartInTurn restarts the services still on the previous plugin at once,
// one at a time: the entry last, a held folder not at all (a restart would
// stop its service and the hold keep it from starting). The next one waits
// until the one before is online on its new process, or restartWait passed;
// while Claude Code refuses the one before for now, it waits on (the online
// module ends that state in time).
func (m *Module) restartInTurn() {
	f := m.c.Facts()
	if m.moving != "" {
		s, ok := f.Service(m.moving)
		en, _ := f.Enabled(m.moving)
		back := ok && s.State == ipc.StateRunning && s.PID != m.movingPID && f.Online(m.moving).State == "online"
		due := m.movingAt.Add(restartWait)
		early := m.c.Now().Before(due)
		if en && !back && (early || f.Online(m.moving).Reason == facts.ReasonAlreadyServed) {
			if early && m.moveTimer == nil {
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
			if m.specPending(folder) {
				return
			}
			m.order(folder, pid)
			m.orderedNow[folder] = pid
			m.moving, m.movingPID, m.movingAt = folder, pid, m.c.Now()
			m.c.Services().WhenIdle(folder, whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate, Now: true})
			return
		}
	}
}

// keeperUpgrade asks the keeper to replace itself with this version once
// this warden is known-good, the keeper older and every folder idle; now does
// not wait for idle.
func (m *Module) keeperUpgrade(k facts.KeeperInfo, now bool) {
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
	if m.c.Facts().RestartBlocked() || !now && !m.c.Facts().AllIdle() {
		if m.st.KeeperWaitSince.IsZero() {
			m.st.KeeperWaitSince = clock.Calendar(m.c.Now()) // told after days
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
	m.c.Log().Info("selfupdate.upgrade", "asking the keeper to trial the new keeper", "version", v,
		"keeper", k.Version)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeUpgradeKeeper, Exe: m.c.Layout().NestboxExe(v), Version: v, Retry: retry,
		TrialTime: m.trialTime(v)},
		func(r ipc.Message) {
			if r.Error != "" {
				m.c.Log().Warn("selfupdate.upgrade", "keeper_refused", "the keeper refused the keeper trial",
					"version", v, "error", r.Error)
				if strings.Contains(r.Error, "bad list") {
					m.setVersion(v, stateBad, r.Error, "")
				}
				m.keeperFailed(codeKeeperFailure, r.Error)
			}
		})
}
