package nestbox

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/whenidle"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// newWarden notes, at the warden's start, that a new version runs: the
// services already running keep the previous version's plugin until their
// idle restart (advance).
func (m *Part) newWarden() {
	v := m.c.Version()
	if m.st.WardenVersion == v {
		return
	}
	was := m.st.WardenVersion
	onTrial := m.c.Facts().Switching() != nil
	if was != "" {
		m.st.UpdatedAt = m.c.Now()
		m.c.Log().Info("nestbox.warden", "a new nestbox version runs as the warden", "from", was, "to", v)
	}
	m.st.WardenVersion = v
	if m.st.Outcome == api.OutcomeWaiting && m.lastFound().Outcome == api.OutcomeUpToDate {
		m.st.Outcome, m.st.Reason = api.OutcomeUpToDate, "" // it waited for what runs now
	}
	// The releases refused before are forgotten: another version of nestbox
	// refused them, which may not read them as this one does. Both are stored
	// together, since only the first start of a version comes here.
	err := m.c.Tx(func(tx *store.Tx) error {
		for name, v := range m.vers {
			if v.State == items.Refused {
				if err := m.rows.Put(tx, name, nil); err != nil {
					return err
				}
			}
		}
		if !onTrial { // else it is once the switch has succeeded
			if err := m.noteInUse(tx, was); err != nil {
				return err
			}
		}
		return m.writeState(tx)
	})
	if err != nil {
		m.c.Log().WarnErr("nestbox.warden", err, "the start of a new nestbox version could not be stored")
	}
	maps.DeleteFunc(m.vers, func(_ string, v *items.Item) bool { return v.State == items.Refused })
}

// keeperMessage reads what the keeper reports about the trials.
func (m *Part) keeperMessage(msg ipc.Message) {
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
		m.tellJobs()
	}
}

// record turns one of the keeper's pending records into an event.
func (m *Part) record(r ipc.Record) {
	switch r.Kind {
	case ipc.RecordRolledBack:
		if releases.ValidVersion(r.Version) {
			m.setVersion(r.Version, items.Bad, r.Detail, "")
		}
		m.rolledBack(r)
		if r.Version == m.st.Forced {
			m.endOpts()
		}
		m.c.Log().Info("nestbox.rollback", "a new nestbox version failed its trial and was rolled back",
			"version", r.Version, "detail", r.Detail)
		m.c.Emit(codeRolledBack, events.Occurrence{Key: r.Version + "@" + stamp(r.At),
			Fields: map[string]string{"version": r.Version, "detail": r.Detail}})
	case ipc.RecordWardenFileRefused:
		check, _, _ := strings.Cut(r.Detail, ":")
		m.c.Emit(codeFileRefused, events.Occurrence{Key: r.Version,
			Fields: map[string]string{"version": r.Version, "check": check, "detail": r.Detail}})
	}
}

// rolledBack notes the end of an update whose version failed its trial: as the warden, so
// that the one before runs again, or as the keeper, beside which the new warden stays.
func (m *Part) rolledBack(r ipc.Record) {
	s := &items.Switch{To: r.Version, Outcome: switchlog.OutcomeReturned, Stage: switchlog.StageWarden, Detail: r.Detail, At: r.At}
	if from, _ := os.Readlink(m.c.Layout().Bin()); from != "" {
		s.From = versionOf(from)
	}
	if r.Version == m.c.Version() {
		s.Outcome, s.Stage = switchlog.OutcomeFailed, switchlog.StageKeeper
	} else {
		s.From = m.c.Version()
	}
	m.updateEnded(s)
	m.saveState()
}

// updateEnded keeps s, an update that no journal has, as the last switch, with who asked for
// it.
func (m *Part) updateEnded(s *items.Switch) {
	if m.st.LastSwitch != nil {
		s.ID = m.st.LastSwitch.ID
	}
	if m.st.Forced == s.To {
		s.By = m.st.By
	}
	m.st.LastSwitch = s
}

// moveBin points bin/nestbox, which the system service manager starts, at the new
// keeper once its trial is stable. The link is replaced by renaming a new
// link over it, never removed first.
func (m *Part) moveBin(v string) {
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
		m.c.Log().WarnErr("nestbox.bin", err, "bin/nestbox could not be moved to the new keeper", "version", v)
		return
	}
	m.st.PreviousBin = versionOf(old)
	m.st.KeeperWaitSince = time.Time{}
	m.updateEnded(&items.Switch{From: m.st.PreviousBin, To: v, Outcome: switchlog.OutcomeDone, At: clock.Calendar(m.c.Now())})
	m.saveState()
	m.c.Resolve(codeKeeperDelayed, "", "")
	m.c.Log().Info("nestbox.bin", "bin/nestbox points at the new keeper", "version", v, "previous", m.st.PreviousBin)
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
func (m *Part) mayProceed() bool { return !m.off() || m.forced() }

// advance orders the idle plugin restarts, in off mode too, resolves a refused
// warden file once the new warden is known-good, hands on an update that waited,
// and lets the keepers change once that can be without cutting a turn. During a
// switch it does so only in the stage in which the services come over.
func (m *Part) advance() {
	f := m.c.Facts()
	m.lookAtFirst()
	m.lookAtServices()
	j := m.brings()
	if j == nil && f.Switching() != nil {
		return // the keeper brings everything onto one version
	}
	v := m.c.Version()
	k := f.Keeper()
	if k.State != facts.KeeperRunning {
		return
	}
	if k.KnownGoodWarden == v || j != nil {
		m.c.Resolve(codeFileRefused, "", v)
	}
	m.judgeWaiting()
	m.goOn()
	now := m.immediate()
	if now {
		m.restartInTurn()
	}
	for _, folder := range f.Folders() {
		// An update cuts no turn in a server that the keeper does not hold.
		if !now || !m.c.Servers().OfKeeper(folder) {
			if pid := m.staleService(folder); pid != 0 && m.ordered[folder] != pid && m.newSpecReady(folder) {
				// Once per service process: the restart gives a new one.
				m.order(folder, pid)
				m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate})
			}
		}
	}
	m.takeNext()
	if !m.mayProceed() {
		return
	}
	if j != nil {
		if !m.converting() { // one that converts takes its place
			m.proceed(j)
		}
		return
	}
	// A conversion that stands, or that the keeper is asked for, brings its
	// own keeper.
	if !m.st.Standing && !m.unsentOut && (m.run == nil || !m.run.handing) {
		m.keeperUpgrade(k)
	}
	if bin, _ := os.Readlink(m.c.Layout().Bin()); m.st.Forced == v && k.Version == v && versionOf(bin) == v && len(m.behind()) == 0 {
		m.endOpts()
	}
}

// specWait is how long after its start the warden looks every specLook for a
// launch spec that cannot be built yet (the login shell and the Claude Code
// program are read first), and lets the restarts of the other folders wait for
// it too; after that it looks every specLookLater.
const (
	specWait      = time.Minute
	specLook      = time.Second
	specLookLater = time.Minute
)

// newSpecReady says whether a restart now would start the folder's service
// with this version's launch spec. While that cannot be built, a restart would
// start the service as the version before did: none is ordered, and it looks
// again soon.
func (m *Part) newSpecReady(folder string) bool {
	if m.c.Services().SpecWaits(ipc.Folder(folder)) {
		return true
	}
	if m.starting() {
		m.lookAgain(specLook)
	} else {
		m.lookAgain(specLookLater)
	}
	return false
}

// lookAgain has advance run once more in so long, or sooner.
func (m *Part) lookAgain(in time.Duration) {
	at := m.c.Now().Add(in)
	if m.specTimer != nil {
		if !at.Before(m.specAt) {
			return
		}
		m.specTimer.Stop()
	}
	m.specAt = at
	m.specTimer = m.c.At(at, core.Act, "nestbox.spec", func() { m.specTimer = nil; m.advance() })
}

// order notes that the folder's service of the process pid is to be restarted for this
// version.
func (m *Part) order(folder string, pid int) {
	m.ordered[folder] = pid
	delete(m.endedAt, folder)
}

// starting says whether this warden started less than specWait ago.
func (m *Part) starting() bool { return m.c.Now().Before(m.started.Add(specWait)) }

// behind lists the folders whose service runs another version's plugin, or is
// to start with it: the update is complete for none of them.
func (m *Part) behind() []string {
	out := []string{}
	for _, folder := range m.c.Facts().Folders() {
		if m.behindOn(folder) != "" {
			out = append(out, folder)
		}
	}
	return out
}

// behindOn is the other nestbox version the folder's service runs or is to
// start with, else "". One ending for this version still counts; a disabled,
// stopped or held one takes this version at its next start.
func (m *Part) behindOn(folder string) string {
	f := m.c.Facts()
	s, reported := m.c.Servers().State(folder)
	if en, _ := f.Enabled(folder); !en || reported && (s.State == ipc.StateStopped || s.State == ipc.StateHeld) {
		return ""
	}
	if m.beingReplaced(folder) {
		if v, known := m.endingVersion(folder); known && v != m.c.Version() {
			return v
		}
	}
	return m.otherVersion(folder)
}

// endOpts drops what update now asked for: that update is complete or rolled
// back.
func (m *Part) endOpts() {
	if m.st.Forced != "" && !m.st.Standing {
		m.st.Forced, m.st.Opts, m.st.By = "", coredecl.UpdateArgs{}, nil
		m.saveState()
	}
}

// lookAtServices notes which nestbox version each running service runs, and
// takes back the restart that waits for one that is on this version by now:
// the keeper was replaced, or the host started again, before it was idle.
func (m *Part) lookAtServices() {
	f := m.c.Facts()
	for _, folder := range f.Folders() {
		s, ok := m.c.Servers().State(folder)
		if !ok || s.State != ipc.StateRunning || m.beingReplaced(folder) {
			continue
		}
		sp, _ := m.c.Servers().Spec(folder)
		v := pluginVersion(m.c.Layout().NestboxVersions(), sp.Env)
		m.running[folder] = runningService{pid: s.PID, version: v}
		if v == m.c.Version() {
			m.c.Services().CancelWait(ipc.Folder(folder), whenidle.Restart, "")
		}
	}
}

// staleService is the process id of the folder's running service when it
// runs the plugin of another version than this one, whenever it started; 0
// when it does not, or is being replaced already.
func (m *Part) staleService(folder string) int {
	s, ok := m.c.Servers().State(folder)
	if ok && s.State == ipc.StateRunning && !m.beingReplaced(folder) && m.otherVersion(folder) != "" {
		return s.PID
	}
	return 0
}

// otherVersion is the nestbox version whose plugin the launch spec the keeper
// holds for the folder names, when it is not this one; else "".
func (m *Part) otherVersion(folder string) string {
	sp, ok := m.c.Servers().Spec(folder)
	if !ok {
		return ""
	}
	if v := pluginVersion(m.c.Layout().NestboxVersions(), sp.Env); v != m.c.Version() {
		return v
	}
	return ""
}

// beingReplaced says whether the folder's running service is about to end for
// a new launch spec: the keeper holds that one already.
func (m *Part) beingReplaced(folder string) bool {
	s, ok := m.c.Servers().State(folder)
	return ok && s.State == ipc.StateRunning && s.SpecID != "" && s.SpecID != m.c.Servers().SpecID(folder)
}

// endingVersion is the nestbox version of a service that is being replaced;
// known is false when it started to be before this warden looked.
func (m *Part) endingVersion(folder string) (v string, known bool) {
	s, _ := m.c.Servers().State(folder)
	r, ok := m.running[folder]
	return r.version, ok && r.pid == s.PID
}

// immediate says services restart without waiting for idle: update.restart is
// now, or update now said so for the running version, or for a later one that waits
// for this update's end, and no job that a restart would cut short is under way.
func (m *Part) immediate() bool {
	now := m.optsFor(m.c.Version()).Now || m.brings() != nil && m.forced() && m.st.Opts.Now && !m.st.Standing
	return (coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow || now) &&
		m.jobBefore() == ""
}

// askUpdate keeps update now's options for the check that answers it, one
// already under way included.
func (m *Part) askUpdate(a coredecl.UpdateArgs) {
	if m.asked == nil {
		m.asked = &coredecl.UpdateArgs{}
	}
	m.asked.Now, m.asked.NoTrial = m.asked.Now || a.Now, m.asked.NoTrial || a.NoTrial
}

// hurryWaiting gives update now's options to the update the running version
// is still in, whatever the check that follows finds. One whose services come over
// goes on by it in off mode too, without any option.
func (m *Part) hurryWaiting(a coredecl.UpdateArgs) {
	v := m.c.Version()
	if m.brings() == nil && (a == (coredecl.UpdateArgs{}) || !m.newerThanBin() && len(m.behind()) == 0) {
		return
	}
	if x := m.vers[v]; x != nil && x.State == items.Bad {
		return // tried again only by a check that says so
	}
	m.giveOpts(v, a, m.askedRun())
	m.saveState()
	m.advance()
}

// giveOpts records that update now asked for version v with options a, which
// add to those given for it before; by is who asked, the first one where it was
// asked for more than once.
func (m *Part) giveOpts(v string, a coredecl.UpdateArgs, by *switchlog.Asker) {
	if m.st.Forced != v || m.st.Standing {
		m.st.Opts, m.st.By = coredecl.UpdateArgs{}, nil
	}
	if m.st.By == nil {
		m.st.By = by
	}
	m.st.Forced, m.st.Standing, m.st.Before = v, false, nil
	m.st.Opts.Now, m.st.Opts.NoTrial = m.st.Opts.Now || a.Now, m.st.Opts.NoTrial || a.NoTrial
}

// askedRun is who asked for the update that is followed; nil when none is.
func (m *Part) askedRun() *switchlog.Asker {
	if m.run == nil {
		return nil
	}
	by := m.run.by
	return &by
}

// newerThanBin says whether bin/nestbox still names a version before the
// running one, as it does until the new keeper's trial is stable.
func (m *Part) newerThanBin() bool {
	v := m.c.Version()
	bin, _ := os.Readlink(m.c.Layout().Bin())
	old := versionOf(bin)
	return !m.platform() && releases.ValidVersion(v) && releases.ValidVersion(old) && releases.Compare(v, old) > 0
}

// optsFor are the options update now gave for version v; none for another
// version, so they end with the update they were given for.
func (m *Part) optsFor(v string) coredecl.UpdateArgs {
	if m.st.Forced != v {
		return coredecl.UpdateArgs{}
	}
	return m.st.Opts
}

// trialTime is how long version v runs on trial.
func (m *Part) trialTime(v string) time.Duration {
	if m.optsFor(v).NoTrial {
		return 0
	}
	return keyTrial.Get(m.c.Settings())
}

// restartInTurn restarts the services still on the previous plugin at once,
// one at a time: the entry last, a held folder once its hold has ended and it
// is idle (a restart would stop its service and the hold keep it from
// starting). The next one waits
// until the one before is online on its new process, or api.OnlineWait passed;
// while Claude Code refuses the one before for now, it waits on (the online
// module ends that state in time).
func (m *Part) restartInTurn() {
	f := m.c.Facts()
	if m.moving != "" {
		s, ok := m.c.Servers().State(m.moving)
		en, _ := f.Enabled(m.moving)
		back := ok && s.State == ipc.StateRunning && s.PID != m.movingPID && f.Online(ipc.Folder(m.moving)).State == "online"
		due := m.movingAt.Add(api.OnlineWait)
		early := m.c.Now().Before(due)
		if en && !back && (early || f.Online(ipc.Folder(m.moving)).Reason == facts.ReasonAlreadyServed) {
			if early && m.moveTimer == nil {
				m.moveTimer = m.c.At(due, core.Act, "nestbox.restartwait", func() { m.moveTimer = nil; m.advance() })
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
			if pid == 0 || !m.c.Servers().OfKeeper(folder) || m.orderedNow[folder] == pid || (folder == core.EntryFolder) != entryPass {
				continue
			}
			if len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
				if m.ordered[folder] != pid && m.newSpecReady(folder) { // waits for the hold's end
					m.order(folder, pid)
					m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate})
				}
				continue
			}
			if !m.newSpecReady(folder) {
				if m.starting() {
					return
				}
				continue
			}
			m.order(folder, pid)
			m.orderedNow[folder] = pid
			m.moving, m.movingPID, m.movingAt = folder, pid, m.c.Now()
			m.c.Services().WhenIdle(ipc.Folder(folder), whenidle.Action{Kind: whenidle.Restart, Reason: reasonUpdate, Now: true})
			return
		}
	}
}

// keeperUpgrade goes on with an update that has no journal, as an earlier build of
// nestbox began it: it asks the keeper to replace itself with this version once
// this warden is known-good, the keeper older and every folder idle whose service it
// holds.
func (m *Part) keeperUpgrade(k facts.KeeperInfo) {
	v := m.c.Version()
	if !releases.ValidVersion(v) || !releases.ValidVersion(k.Version) || releases.Compare(v, k.Version) <= 0 ||
		k.KnownGoodWarden != v || m.keeperAsked {
		return
	}
	if t := k.Trial; t != nil && t.Version == v && t.Stable {
		return // waiting for bin/nestbox to move
	}
	if x := m.vers[v]; x != nil && x.State == items.Bad {
		return
	}
	if m.jobBefore() != "" || !m.immediate() && !m.c.Servers().KeeperIdle() {
		if m.st.KeeperWaitSince.IsZero() {
			m.st.KeeperWaitSince = clock.Calendar(m.c.Now()) // told after days
			m.saveState()
		}
		m.keeperWaits(v, m.st.KeeperWaitSince)
		return
	}
	m.keeperAsked, m.keeperRefused = true, false
	retry := m.keeperRetry
	m.keeperRetry = false
	m.c.Log().Info("nestbox.upgrade", "the folders are idle: asking the keeper to trial the new keeper", "version", v,
		"keeper", k.Version)
	trial := ipc.Duration(m.trialTime(v))
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeUpgradeKeeper, Exe: m.c.Layout().NestboxExe(v), Version: v, Retry: retry,
		TrialTime: &trial},
		func(r ipc.Message) {
			if r.Refused() {
				m.keeperRefused = true
				m.tellJobs()
				m.c.Log().Warn("nestbox.upgrade", "keeper_refused", "the keeper refused the keeper trial",
					"version", v, "code", r.Code, "error", r.Error)
				if r.Code == ipc.CodeBadVersion {
					m.setVersion(v, items.Bad, r.Error, "")
				}
			}
		})
	m.tellJobs()
}
