package nestbox

import (
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/api"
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

// keeperMessage reads what the keeper noted while no warden listened, and goes on with
// what waits for its word.
func (m *Part) keeperMessage(msg ipc.Message) {
	switch msg.Type {
	case ipc.TypePendingRecords:
		for _, r := range msg.Records {
			m.record(r)
		}
	case ipc.TypeHello, ipc.TypeHealthReply:
		m.sendUnsent()
		m.heldCheck()
		m.goOn()
		m.tellJobs()
	}
}

// record turns one of the keeper's pending records into an event.
func (m *Part) record(r ipc.Record) {
	switch r.Kind {
	case ipc.RecordRolledBack: // noted by the keeper of a version before the data was converted
		if releases.ValidVersion(r.Version) {
			m.setVersion(r.Version, items.Bad, r.Detail, "")
		}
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
// switch it does so only in the stage in which the services come over, and restarts one
// first (first.go).
func (m *Part) advance() {
	f := m.c.Facts()
	m.noteOnline()
	m.lookAtFirst()
	m.lookAtServices()
	j := m.brings()
	m.lookOnceOver(j)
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
	if j != nil && m.askedFor(v) && !m.converting() {
		m.proceed(j) // at once: the keepers' change restarts every service together
		return
	}
	now, others := m.immediate(), j == nil || firstPassed(j) // no other before the first one has
	if now && others {
		m.restartInTurn()
	}
	for _, folder := range f.Folders() {
		if !others {
			break
		}
		// An update cuts no turn in a server that the keeper does not hold.
		if (!now || !m.c.Servers().OfKeeper(folder)) && !m.together(j, folder) {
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
		if !m.converting() { // that one takes its place
			m.proceed(j)
		}
		return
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
	if m.st.Forced != "" {
		m.st.Forced, m.st.AtOnce, m.st.By = "", false, nil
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
		if v == m.c.Version() && !m.isFirst(folder) { // that one is restarted for another Claude Code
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
// now, or update now asked for the running version and none to a newer one is being
// prepared, and no job that a restart would cut short is under way.
func (m *Part) immediate() bool {
	return (m.cutsTurns() || m.askedFor(m.c.Version()) && !m.going()) &&
		m.jobBefore() == ""
}

// cutsTurns says whether an update by itself waits for no idle folder, or no longer.
func (m *Part) cutsTurns() bool {
	if coredecl.KeyRestart.Get(m.c.Settings()) == coredecl.RestartNow {
		return true
	}
	j := m.brings()
	if j == nil {
		return false
	}
	over, _ := coredecl.WaitedOut(m.c.Settings(), j.Since[j.Stage].Time, m.c.Now(), m.scaled)
	return over && m.mayProceed()
}

// lookOnceOver has the update j looked at again once it has waited for as long as it may.
func (m *Part) lookOnceOver(j *switchlog.Journal) {
	if m.idleTimer != nil {
		m.idleTimer.Stop()
		m.idleTimer = nil
	}
	if j == nil {
		return
	}
	if over, at := coredecl.WaitedOut(m.c.Settings(), j.Since[j.Stage].Time, m.c.Now(), m.scaled); !over && !at.IsZero() {
		m.idleTimer = m.c.At(at, core.Act, "nestbox.idle_limit", m.advance)
	}
}

// hurryWaiting has the update that the running version is still in made at once, in off
// mode too: the user asked for one and there is nothing newer to go to.
func (m *Part) hurryWaiting() {
	v := m.c.Version()
	if m.brings() == nil && len(m.behind()) == 0 {
		return
	}
	if x := m.vers[v]; x != nil && x.State == items.Bad {
		return // tried again only by a check that says so
	}
	m.askAtOnce(v, m.askedRun())
	m.saveState()
	m.advance()
}

// askAtOnce records that the update to version v was asked for, and so is made at once; by
// is who asked, the first one where it was asked for more than once.
func (m *Part) askAtOnce(v string, by *switchlog.Asker) {
	if m.st.Forced != v {
		m.st.By = nil
	}
	if m.st.By == nil {
		m.st.By = by
	}
	m.st.Forced, m.st.AtOnce = v, true
}

// askedRun is who asked for the update that is followed; nil when none is.
func (m *Part) askedRun() *switchlog.Asker {
	if m.run == nil {
		return nil
	}
	by := m.run.by
	return &by
}

// askedFor says whether the update to version v was asked for, which waits for no idle folder.
func (m *Part) askedFor(v string) bool { return m.st.Forced == v && m.st.AtOnce }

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
			if pid == 0 || !m.c.Servers().OfKeeper(folder) || m.together(m.brings(), folder) || m.orderedNow[folder] == pid || (folder == core.EntryFolder) != entryPass {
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
