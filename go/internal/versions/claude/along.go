package claude

import (
	"context"
	"os"
	"slices"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// A new version that comes with an update of nestbox: each service is restarted once for
// both. While such an update is on its way no service is switched. The warden of the new
// nestbox then has one service try both and judges it: this part lends it the version
// (Lend), says what only a session shows of it (Shown), and is told what came of it
// (Passed, SetAside, TakeBack). In an update that the user asked for, every other service
// starts on both once the keepers have changed (State.All); in one that comes by itself
// the rollout goes on folder by folder, each on both (Takes). Either way each folder is
// judged by its own run afterwards, as in any rollout.

// Beside has coming say whether an update of nestbox is on its way that a version could
// come with.
func (m *Part) Beside(coming func() bool) { m.coming = coming }

// Wake has the rollout looked at after the current message.
func (m *Part) Wake() { m.c.At(m.c.Now(), core.Act, "claude.wake", m.advance) }

// Fetching says whether a version that the user asked for is still being looked for,
// fetched or verified.
func (m *Part) Fetching() bool {
	v := m.vers[m.fetching]
	return m.taking.Load() && (m.takeBy != nil || m.took != nil || v != nil && v.Asked != nil)
}

// Comes is the version that is being taken into use, and the one before; nil for none.
func (m *Part) Comes() *switchlog.Claude {
	if m.ro.Over() || m.ro.Stage == rollout.Back {
		return nil
	}
	return &switchlog.Claude{From: m.ro.Previous, To: m.ro.Version}
}

// Tries says whether a version waits for a first service to try it, also where the one that
// was switched to it gets no verdict for a cause that can last.
func (m *Part) Tries() bool {
	return !m.ro.Over() && m.ro.Stage == rollout.Canary && !m.ro.Lent && !m.ro.All && m.ro.Failed == "" &&
		(!m.ro.AnyJudged() || rollout.Suspended(m.ro, m.observedOnly()))
}

// Lend has the folder's service run the version at its next start, which the caller
// orders and judges; false where none waits for that.
func (m *Part) Lend(folder string) bool {
	if !m.Tries() || m.lacks(m.ro.Version) != "" {
		return false
	}
	m.write(func(*store.Tx) error {
		if m.ro.Moving != "" {
			m.effect(rollout.Effect{Kind: rollout.Cancel, Folder: m.ro.Moving})
		}
		if m.ro.AnyJudged() {
			m.ro = rollout.Anew(m.ro, m.c.Now())
		}
		m.ro = rollout.Lend(m.ro, folder, m.replacedRun(folder, false), m.c.Now())
		m.setVersion(m.ro.Version, items.Trial, "")
		m.saveState()
		return nil
	})
	m.resumed = true
	m.c.Services().InvalidateSpecs()
	m.holdBelowMinimum()
	return true
}

// Lent is the folder whose service has the version so, "" for none.
func (m *Part) Lent() string {
	if m.ro.Over() || !m.ro.Lent {
		return ""
	}
	return m.ro.Moving
}

// Shown is what the online service of the folder that was lent the version shows of it: ""
// where its sessions' hooks reach nestbox, else what is wrong; false while neither is known.
func (m *Part) Shown(folder string) (reason string, known bool) {
	o := m.observe()
	i := slices.IndexFunc(o.Folders, func(f rollout.Folder) bool { return f.Name == folder })
	switch {
	case i < 0:
	case o.Folders[i].Limited:
		return rollout.ReasonLimited, true
	case o.Folders[i].HookSilent, m.ro.At.IsZero() && !m.silent[folder].IsZero():
		return rollout.ReasonNoHookSignal, true
	case o.Folders[i].Hook, m.ro.At.IsZero() && !m.hookAt[folder].IsZero(): // of the run there is
		return "", true
	}
	return "", false
}

// Passed ends the trial in the folder: the version goes on to the others.
func (m *Part) Passed(folder string) {
	m.passed()
	m.saveState()
	m.c.Log().Info("claude.rollout", "the version passed in the first service of a new nestbox", "folder", folder, "version", m.ro.Version)
	m.Wake()
}

func (m *Part) passed() {
	if m.ro.Stage == rollout.Canary {
		m.ro = rollout.PassedLent(m.ro, clock.Calendar(m.c.Now()))
	}
}

// WayBack says whether the services can go back to the version before the one that is being
// taken into use: not where that is below the lowest one.
func (m *Part) WayBack() bool { return m.ro.Over() || !belowMinimum(m.ro.Previous) }

// Online says that the folder's service is online on both in the stage in which every
// service starts: the others start on the version too, and the rollout judges each of them,
// and the folder by its sessions' hooks, once the update has ended; with passed that was
// done before.
func (m *Part) Online(folder string, passed bool) {
	if passed {
		m.passed()
	}
	m.ro.Lent, m.ro.All = false, true
	m.saveState()
	m.c.Log().Info("claude.rollout", "every service starts on the version with a new nestbox", "first", folder, "version", m.ro.Version)
	m.c.Services().InvalidateSpecs()
	m.holdBelowMinimum()
}

// Again has the folder's service, which did not come online with both for the reason, have
// the version before at its next start, which the caller orders and judges. It says whether
// that one can run at all.
func (m *Part) Again(folder, reason string) bool {
	can := m.TakeBack()
	m.ro.Tried, m.ro.Failed = folder, reason
	m.saveState()
	return can
}

// Tried is the folder that is judged so, and why it did not come online with both; "" for
// none.
func (m *Part) Tried() (folder, reason string) { return m.ro.Tried, m.ro.Failed }

// SetAside ends the trial with the version set aside, as bad or held for the reason; no
// other service was switched to it. With back the folder's service still runs it, and goes
// back as in any rollout; else it is started anew in any case.
func (m *Part) SetAside(folder, state, reason string, back bool) {
	if m.ro.Over() {
		return
	}
	failed := m.ro
	failed.Stage, failed.Reason = rollout.Back, reason
	m.write(func(*store.Tx) error {
		m.effect(rollout.Effect{Kind: rollout.SetState, Version: failed.Version, State: state, Reason: reason})
		m.c.Emit(codeRolledBack, events.Occurrence{Folder: folder, Fields: map[string]string{"version": failed.Version, "reason": reason, "to": m.active}})
		m.setLast(failed)
		m.ro = rollout.State{}
		if back {
			m.ro = rollout.GoesBack(failed)
			m.resumed = false // which orders the way back
		}
		m.saveState()
		return nil
	})
	m.c.Services().InvalidateSpecs()
	m.Wake()
}

// TakeBack ends the trial without a verdict on the version: the folder's service has the
// one before at its next start, and the version is tried by itself later. It says whether
// the one before can run at all.
func (m *Part) TakeBack() bool {
	if m.ro.Over() {
		return true
	}
	before := m.ro.Previous
	m.write(func(*store.Tx) error {
		m.setVersion(m.ro.Version, items.Verified, "")
		m.ro = rollout.Anew(m.ro, m.c.Now())
		m.saveState()
		return nil
	})
	m.c.Services().InvalidateSpecs()
	return !belowMinimum(before)
}

// Takes says whether the rollout is to restart the folder's service: whoever else has it
// restarted leaves that to it. Not while a cause that can last keeps a folder from its
// verdict, and the rollout with it.
func (m *Part) Takes(folder string) bool {
	switch {
	case m.ro.Over() || m.ro.Stage == rollout.Back || len(m.heldForRollout(folder)) > 0:
		return false
	case slices.Contains(m.ro.Switched, folder) || slices.Contains(m.ro.Again, folder):
		return false
	}
	return !rollout.Suspended(m.ro, m.observe())
}

// resumeAlong looks, at the warden's start, at the rollout by the switch of nestbox that
// it goes with. Once that has the keepers changed every service starts on the version
// that has passed. Where it has gone back or was cut short the version is tried anew.
func (m *Part) resumeAlong() {
	if m.ro.Over() {
		return
	}
	j := m.c.Facts().Switch()
	mine := j != nil && j.Kind != switchlog.KindClaude && j.Caller != switchlog.CallerInstall && j.To == m.c.Version() &&
		(j.Result == nil || j.Result.Outcome == switchlog.OutcomeDone)
	switch {
	case mine && j.Result == nil && j.Stage == switchlog.StageStart && m.ro.Stage == rollout.Rolling:
		m.ro.All = true
	case mine && j.Result == nil && j.Stage == switchlog.StageStart && m.ro.Stage == rollout.Back:
		// Every service starts anew, on the version in use.
		m.setLast(m.ro)
		m.ro = rollout.State{}
	case m.ro.All && !mine, (m.ro.Lent || m.ro.Failed != "") && !(mine && j.Result == nil && (j.Stage == switchlog.StageServices || j.Stage == switchlog.StageStart)):
		m.ro = rollout.Anew(m.ro, m.c.Now())
	default:
		return
	}
	m.saveState()
}

// takeInstalled takes the version that an install brought along with this nestbox into use,
// at the warden's start, since the one in use is below the lowest that this nestbox runs.
// No service can run on that one: there is nothing to go back to, so none tries the
// version first, and every service starts on it.
func (m *Part) takeInstalled() {
	j := m.c.Facts().Switch()
	if j == nil || j.Caller != switchlog.CallerInstall || j.To != m.c.Version() || j.Claude == nil ||
		!belowMinimum(m.active) || belowMinimum(j.Claude.To) {
		return
	}
	version, exe := j.Claude.To, m.c.Layout().ClaudeExe(j.Claude.To)
	if fi, err := os.Stat(exe); err != nil || !fi.Mode().IsRegular() {
		m.c.Log().Warn("claude.install", "version_gone", "the version that install brought along is not there; the next check fetches one", "version", version)
		return
	}
	from := m.active
	m.write(func(*store.Tx) error {
		if !m.ro.Over() && m.ro.Version != version {
			m.setVersion(m.ro.Version, items.Verified, "")
		}
		m.ro, m.resumed = rollout.State{}, true
		m.last = &items.Switch{From: from, To: version, Outcome: switchlog.OutcomeDone, At: m.c.Now(), By: j.AskedBy}
		if v := m.vers[version]; v != nil {
			v.Asked, v.SHA = nil, "" // of one that was refused it is no sum
		}
		m.activate(version)
		m.vers[version].VerifiedAt = m.c.Now()
		m.saveVersion(version)
		return nil
	})
	m.c.Log().Info("claude.install", "the version that install brought along is in use", "version", version, "from", from)
	core.Go(m.c, "claude.install", 0, exe, func(_ context.Context, exe string) (string, error) {
		sum, _, err := download.FileSHA256(exe)
		return sum, err
	}, func(sum string, err error) {
		if v := m.vers[version]; err == nil && v != nil {
			v.SHA = sum // by which damage is known later
			m.saveVersion(version)
		}
	})
}

// TakeNewer has the channel looked at again where the last check found a newer version than
// the one that was being judged then, which it could not take: false where there is none, or
// where that has to wait still.
func (m *Part) TakeNewer(by *switchlog.Asker) bool {
	v := m.vers[m.chk.found]
	if v == nil || v.State != items.Available || !m.ro.Over() && !m.replaceable(m.chk.found) || !lower(m.active, m.chk.found) {
		return false
	}
	m.takeNow = true
	if m.takeBy == nil {
		m.takeBy = by
	}
	return m.check(true)
}

// Brings says whether a version of at least minimum is being taken into use. Where none is,
// soon says that one is being looked for, fetched or verified, or waits for its turn. why says
// why none is, "" where the updates are off.
func (m *Part) Brings(minimum string) (comes, soon bool, why string) {
	if c := m.Comes(); c != nil && !lower(c.To, minimum) {
		return true, false, ""
	}
	if keyMode.Get(m.c.Settings()) == modeOff {
		return false, false, ""
	}
	if m.taking.Load() || m.fetching != "" {
		return false, true, "a newer one is still being looked for or fetched"
	}
	// One that is only found waits beside a switch to another; without one nobody fetches it.
	if v := m.vers[m.chk.found]; v != nil && !lower(m.chk.found, minimum) && !m.chk.notFetched &&
		(v.State == items.Available && !m.ro.Over() || v.State == items.Downloading || v.State == items.Verified) {
		return false, true, m.chk.found + " waits for its turn"
	}
	return false, false, m.WhyNot(minimum)
}

// LookSooner makes the next check now.
func (m *Part) LookSooner() { m.check(false) }

// Interrupted are the folders in whose turn the version under way was switched to.
func (m *Part) Interrupted() []string {
	if m.ro.Over() {
		return nil
	}
	return m.cut
}

// WhyNot is why no version of at least minimum is being taken into use, once one was
// asked for.
func (m *Part) WhyNot(minimum string) string {
	found := m.chk.found
	v := m.vers[found]
	switch {
	case found == "":
		return "a newer version could not be looked up"
	case !m.ro.Over() && m.ro.Stage == rollout.Back:
		return m.ro.Version + " did not work here"
	case m.chk.outcome == api.OutcomeCheckFailed && !m.chk.notFetched:
		return "a newer version could not be looked up"
	case lower(found, minimum):
		return "the newest on the channel " + m.channelShown() + " is " + found
	case v != nil && v.State == items.Held && v.Reason == reasonCapability:
		return found + " is not used: " + m.lacks(found)
	case v != nil && v.State == items.Refused:
		return m.setAside(found, v).Text()
	case v != nil && (v.State == items.Bad || v.State == items.Held):
		return found + " did not work here"
	}
	return found + " could not be taken"
}
