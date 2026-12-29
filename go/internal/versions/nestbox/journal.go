package nestbox

import (
	"errors"
	"os"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/core"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/items"
)

// An update that converts nothing is a switch by its journal from the start.
// This warden drives it while its release is fetched (`fetch`) and judged
// (`check`), where it also waits for the end of a job that may not be cut short,
// and then hands it to the keeper (hand). The warden of the new version, which
// the keeper starts, brings the services over in the stage `services` (trial.go)
// and tells the keeper when that is over (proceed).
//
// Until the hand-over nothing of the host has changed. An update that ends before
// it leaves the journal as it was, so that a check never takes the place of how
// the last switch went.

// update is the update that this warden drives.
type update struct {
	j *switchlog.Journal
	// before is the journal in whose place it stands: of the last switch, nil
	// where there was none.
	before *switchlog.Journal
	sent   bool // the keeper was given it and has not answered yet
}

// errOther: another switch stands in the journal, which is not written over.
var errOther = errors.New("another switch is under way")

// errNotPutBack: the journal of an update that ended still stands in the place of the
// last switch's.
var errNotPutBack = errors.New("the journal of the last switch could not be put back yet")

// begin writes that the update to v begins at stage, unless it is under way; by is who
// asked for it, nil for one that comes by itself.
func (m *Part) begin(v, stage string, by *switchlog.Asker) error {
	switch {
	case m.up != nil && m.up.sent:
		return errOther // the keeper has it, and only its answer is awaited
	case m.up != nil && m.up.j.To == v:
		return m.stage(stage)
	}
	m.leave()
	if m.toPutBack != nil {
		return logx.Code(errNotPutBack, switchlog.CodeNotRecorded)
	}
	path := m.c.Layout().SwitchJournal()
	before, err := switchlog.Read(path)
	switch {
	case switchlog.ForNow(err):
		return err
	case err != nil:
		if err := m.setAsideUnread(); err != nil {
			return err
		}
	case before.Stands():
		return errOther
	case before != nil && before.Result == nil && before.Kind != switchlog.KindClaude:
		before = nil // cut off before it had changed anything: nothing to come back to
	}
	now := m.c.Now()
	j := &switchlog.Journal{ID: switchlog.NewID(now, v), Caller: switchlog.CallerAutomatic, Kind: switchlog.KindRolling,
		From: m.c.Version(), To: v, OnFailure: switchlog.OnFailureReturn, AskedBy: by}
	self := switchlog.Self(proc.System())
	j.Driver = &self
	j.Begin(stage, now)
	if err := switchlog.Write(path, j); err != nil {
		return logx.Code(err, switchlog.CodeNotRecorded)
	}
	m.up = &update{j: j, before: before}
	m.noteSwitch(switchlog.NoteStage(m.c.Layout(), m.c.Clock(), j))
	m.c.Services().ReadSwitch()
	return nil
}

// noteSwitch adds a line to the log of the switches, whose writer the driver is.
// Nothing depends on it.
func (m *Part) noteSwitch(err error) {
	if err != nil {
		m.c.Log().WarnErr("nestbox.upgrade", logx.Code(err, "log_write_failed"), "a line could not be added to the log of the switches")
	}
}

// askerOf is who asked for the update to v, nil for one that comes by itself.
func (m *Part) askerOf(v string) *switchlog.Asker {
	if m.st.Forced == v && !m.st.Standing {
		return m.st.By
	}
	return nil
}

// stage writes that the update goes on to stage.
func (m *Part) stage(stage string) error {
	if m.up.j.Stage == stage {
		return nil
	}
	if err := m.rewrite(func(j *switchlog.Journal) { j.Begin(stage, m.c.Now()) }); err != nil {
		return err
	}
	m.noteSwitch(switchlog.NoteStage(m.c.Layout(), m.c.Clock(), m.up.j))
	return nil
}

// rewrite writes the update's journal with change made to it; errOther where
// another switch has taken its place.
func (m *Part) rewrite(change func(*switchlog.Journal)) error {
	switch now, err := switchlog.Read(m.c.Layout().SwitchJournal()); {
	case switchlog.ForNow(err):
		return logx.Code(err, switchlog.CodeNotRecorded)
	case err != nil || now == nil || now.ID != m.up.j.ID:
		m.up = nil
		return errOther
	}
	j := m.up.j.Clone()
	change(j)
	if err := switchlog.Write(m.c.Layout().SwitchJournal(), j); err != nil {
		return logx.Code(err, switchlog.CodeNotRecorded)
	}
	m.up.j = j
	m.c.Services().ReadSwitch()
	return nil
}

// stillMine says whether the journal on the disk is that of the switch j.
func (m *Part) stillMine(j *switchlog.Journal) bool {
	now, err := switchlog.Read(m.c.Layout().SwitchJournal())
	return err == nil && now != nil && now.ID == j.ID
}

// leave ends the update before it was handed over: the journal says again what it
// said before.
func (m *Part) leave() {
	if m.up == nil || m.up.sent {
		return
	}
	m.toPutBack, m.up = m.up, nil
	m.putBack()
}

// putBack puts the journal back that stood before the update which has ended. Until
// that is done the journal names a switch that this warden drives, which would keep every
// other one out, so it is tried again until it is.
func (m *Part) putBack() {
	up := m.toPutBack
	if up == nil {
		return
	}
	path := m.c.Layout().SwitchJournal()
	now, err := switchlog.Read(path)
	switch {
	case switchlog.ForNow(err):
	case err != nil || now == nil || now.ID != up.j.ID: // another has taken its place
		m.toPutBack = nil
		return
	case up.before != nil:
		err = switchlog.Write(path, up.before)
	default:
		err = os.Remove(path)
	}
	if err != nil {
		m.c.Log().WarnErr("nestbox.upgrade", logx.Code(err, switchlog.CodeNotRecorded), "the journal of the last switch could not be put back; it is tried again")
		m.c.At(m.c.Now().Add(putBackAgain), core.Act, "nestbox.putback", func() {
			if m.toPutBack == up {
				m.putBack()
			}
		})
		return
	}
	m.toPutBack = nil
	m.c.Services().ReadSwitch()
}

// putBackAgain is how long after a journal could not be put back that is tried again.
const putBackAgain = time.Minute

// mayTake says whether the update to v goes on by itself: in auto mode, or where
// update now asked for it.
func (m *Part) mayTake(v string) bool { return !m.off() || m.st.Forced == v }

// takeNext hands the placed version that waits for its turn to the keeper, once nothing
// stands before it: another switch, a new version on trial, or a job that the
// end of this warden would cut short. Every change of these calls it again.
func (m *Part) takeNext() {
	v := m.next
	if v == "" || m.up != nil && m.up.sent || m.c.Facts().Keeper().State != facts.KeeperRunning {
		return
	}
	if !m.mayTake(v) {
		m.leave()
		return
	}
	if m.c.Facts().Switching() != nil || m.onTrial() || m.keeperOlder() || m.converting() {
		m.leave()
		return
	}
	switch err := m.begin(v, switchlog.StageCheck, m.askerOf(v)); {
	case errors.Is(err, errOther):
		return // the next change, or the next check, looks again
	case err != nil:
		m.notHanded(err)
		return
	}
	if job := m.jobBefore(); job != "" {
		if w := m.up.j.WaitingFor; w != nil && w.What == job {
			return
		}
		m.c.Log().Info("nestbox.upgrade", "a new version waits for the end of a job that may not be cut short", "version", v, "job", job)
		if err := m.rewrite(func(j *switchlog.Journal) { j.WaitingFor = &switchlog.Waiting{What: job} }); err != nil {
			m.c.Log().WarnErr("nestbox.upgrade", logx.Code(err, switchlog.CodeNotRecorded), "what the update waits for could not be written down")
		}
		return
	}
	m.hand()
}

// keeperOlder says whether the keeper is of an earlier version than this warden and is
// still to become this one: a next version waits for that. One whose own trial failed
// stays as it is, and nothing waits for it.
func (m *Part) keeperOlder() bool {
	v, k := m.c.Version(), m.c.Facts().Keeper().Version
	if x := m.vers[v]; x != nil && x.State == items.Bad {
		return false
	}
	return releases.ValidVersion(v) && releases.ValidVersion(k) && releases.Compare(k, v) < 0
}

// converting says whether an update that converts, which the user asked for, is on its way
// to its switch: no other one goes on beside it.
func (m *Part) converting() bool {
	return m.st.Standing || m.unsentOut || m.going() || m.run != nil && m.run.handing
}

// hand writes the stage that the keeper begins with, without a driver, and sends the
// keeper to it. From there on the journal is the keeper's.
func (m *Part) hand() {
	v := m.up.j.To
	err := m.rewrite(func(j *switchlog.Journal) {
		j.Begin(switchlog.StageWarden, m.c.Now())
		j.Driver, j.AskedBy = nil, m.askerOf(v)
		if d := m.trialTime(v); d > 0 {
			j.Trial = &switchlog.Trial{Seconds: int(d / time.Second)}
		}
	})
	if err != nil {
		m.notHanded(err)
		return
	}
	m.up.sent = true
	j := m.up.j
	m.tellJobs()
	m.c.Log().Info("nestbox.upgrade", "the update is handed to the keeper", "version", v, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitch, CID: j.ID, Journal: m.c.Layout().SwitchJournal()}, func(a ipc.Message) {
		m.answered(j, a)
	})
}

// answered is the keeper's answer to the update j.
func (m *Part) answered(j *switchlog.Journal, a ipc.Message) {
	up := m.up
	m.up, m.next = nil, ""
	defer m.tellJobs()
	if !a.Refused() {
		return
	}
	m.c.Log().Warn("nestbox.upgrade", "keeper_refused", "the keeper refused the update", "version", j.To, "code", a.Code, "error", a.Error)
	// The placed version is offered again by the next check, which then comes
	// sooner than the periodic one.
	m.trialRefused = true
	switch a.Code {
	case ipc.CodeNoKeeper, ipc.CodeNotSent:
		m.unsent = switchTries // handed on: the next hello sends it, or a keeper that starts finds it
	case switchlog.CodeRunning:
		up.sent, m.up = false, up // nothing speaks against the version, and nothing was tried
		m.leave()
	default:
		m.switchRefused(j, a)
	}
	m.scheduleCheck()
}

// notHanded ends an update that could not be written down; it is tried again as
// after a failed check.
func (m *Part) notHanded(err error) {
	m.leave()
	m.c.Log().WarnErr("nestbox.upgrade", logx.Code(err, switchlog.CodeNotRecorded), "the update could not be written down; it is tried again later", "version", m.next)
	m.next, m.trialRefused = "", true
	m.scheduleCheck()
}

// brings is the switch in whose stage `services` this warden, of the new version,
// brings the services over; nil when there is none.
func (m *Part) brings() *switchlog.Journal {
	j := m.c.Facts().Switching()
	if j == nil || j.Stage != switchlog.StageServices || j.To != m.c.Version() || j.Caller != switchlog.CallerAutomatic {
		return nil
	}
	return j
}

// proceed tells the keeper that the stage `services` of j is over: every folder is
// idle, no service is on its way to this version, no job runs that may not be cut
// short, and the update goes on by itself. With restarts at once none of them is
// waited for but the job.
func (m *Part) proceed(j *switchlog.Journal) {
	if m.proceeded == j.ID {
		return
	}
	if m.jobBefore() != "" || !m.immediate() && (!m.c.Servers().KeeperIdle() || m.comingOver()) {
		m.keeperWaits(j.To, j.Since[j.Stage].Time)
		return
	}
	m.proceeded = j.ID
	m.tellJobs() // from now on this warden can end at any moment
	m.c.Log().Info("nestbox.upgrade", "the folders are idle: the keeper goes on with the update", "version", j.To, "switch", j.ID)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeSwitchProceed, CID: j.ID, SwitchID: j.ID}, func(a ipc.Message) {
		if !a.Refused() {
			return
		}
		m.proceeded = ""
		m.tellJobs()
		m.c.Log().Warn("nestbox.upgrade", "keeper_refused", "the keeper did not go on with the update", "version", j.To, "code", a.Code, "error", a.Error)
	})
}

// comingOver says whether a service is being restarted onto this version and not online
// again, or is about to be, or the keeper has not said yet how it is: one outage for all
// follows, not two for it.
func (m *Part) comingOver() bool {
	for _, folder := range m.c.Facts().Folders() {
		if en, _ := m.c.Facts().Enabled(folder); !en || !m.c.Servers().OfKeeper(folder) || len(m.c.Services().Holds(ipc.Folder(folder))) > 0 {
			continue
		}
		if _, told := m.c.Servers().State(folder); !told && m.starting() {
			m.lookAgain(specLook)
			return true
		}
		if m.beingReplaced(folder) || m.staleService(folder) != 0 && (m.starting() || m.newSpecReady(folder)) || m.comesBack(folder) {
			return true
		}
	}
	return false
}

// comesBack says whether the folder's service was restarted for this version and is
// not online again yet; one that is not within api.OnlineWait is waited for no longer.
func (m *Part) comesBack(folder string) bool {
	was := m.ordered[folder]
	s, _ := m.c.Servers().State(folder)
	if was == 0 || s.PID == was {
		return false
	}
	if s.State == ipc.StateRunning && m.c.Facts().Online(ipc.Folder(folder)).State == "online" {
		return false
	}
	ended, ok := m.endedAt[folder]
	if !ok {
		ended = m.c.Now()
		m.endedAt[folder] = ended
	}
	left := ended.Add(m.scaled(api.OnlineWait)).Sub(m.c.Now())
	if left <= 0 {
		return false
	}
	m.lookAgain(left)
	return true
}

// keeperWaits tells of a new keeper that has waited for long, since then, for every
// folder to be idle.
func (m *Part) keeperWaits(v string, since time.Time) {
	due := since.Add(keeperUpdateDelayedAfter)
	if !m.c.Now().Before(due) {
		m.c.Emit(codeKeeperDelayed, events.Occurrence{Fields: map[string]string{"version": v, "since": stamp(since)}})
		return
	}
	// One timer for the wait, however many fact changes come.
	if m.waitTimer != nil {
		m.waitTimer.Stop()
	}
	m.waitTimer = m.c.At(due, core.Act, "nestbox.keeperwait", m.advance)
}

// noteTrial keeps the states of the versions with the switch under way: the one it
// goes to is on trial, and none is once it has ended.
func (m *Part) noteTrial() {
	to := ""
	if j := m.c.Facts().Switching(); j != nil {
		to = j.To
	}
	was := map[string]string{}
	for name, v := range m.vers {
		switch {
		case name == to && (v.State == items.Verified || v.State == items.Available || v.State == items.InUse):
			was[name], v.State = v.State, items.Trial
		case name != to && v.State == items.Trial:
			was[name], v.State = v.State, items.Verified
		}
	}
	ends := to == "" && m.vers[m.c.Version()] != nil && m.vers[m.c.Version()].State == items.Verified
	if len(was) == 0 && !ends {
		return
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		for name := range was {
			if err := m.rows.Put(tx, name, m.vers[name]); err != nil {
				return err
			}
		}
		if !ends {
			return nil
		}
		return m.noteInUse(tx, m.inUse())
	})
	if err != nil {
		m.c.Log().WarnErr("nestbox.save", err, "which version is on trial could not be stored")
	}
}

// ranThrough has the running version, to which a switch has succeeded, be the one in use
// and no other, whatever stood against it before.
func (m *Part) ranThrough() {
	own := m.c.Version()
	if m.vers[own] == nil {
		m.vers[own] = &items.Item{}
	}
	err := m.c.Tx(func(tx *store.Tx) error {
		for name, v := range m.vers {
			switch {
			case name == own:
				v.State, v.Reason = items.InUse, ""
			case v.State == items.InUse:
				v.State = items.Verified
			default:
				continue
			}
			if err := m.rows.Put(tx, name, v); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		m.c.Log().WarnErr("nestbox.save", err, "which version is in use could not be stored")
	}
}

// inUse is the version whose row says that it is in use, "" for none.
func (m *Part) inUse() string {
	for name, v := range m.vers {
		if v.State == items.InUse {
			return name
		}
	}
	return ""
}

// leftByInstall is the reason of a version that an install of an older one left:
// no update takes it by itself again.
const leftByInstall = "left_by_install"

// noteLeft holds the version that the install j has left for this older one.
func (m *Part) noteLeft(j *switchlog.Journal) {
	if j.Caller != switchlog.CallerInstall || j.To != m.c.Version() || !releases.ValidVersion(j.From) || releases.Compare(j.From, j.To) <= 0 {
		return
	}
	if v := m.vers[j.From]; v == nil || v.State != items.Bad && v.State != items.Refused {
		m.setVersion(j.From, items.Held, leftByInstall, "")
	}
}

// handing says whether the keeper was asked for what ends this warden.
func (m *Part) handing() bool {
	j := m.c.Facts().Switching()
	return m.up != nil && m.up.sent || j != nil && m.proceeded == j.ID
}
