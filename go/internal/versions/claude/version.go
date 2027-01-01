package claude

import (
	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// Versions is how the versions of Claude Code stand, as the answers have it.
func (m *Part) Versions() *api.ClaudeVersions {
	s, state := m.standing(), m.usable()
	v := &api.ClaudeVersions{Version: m.active, State: state, Channel: m.channelShown()}
	v.KindVersions = api.KindVersions{Outcome: s.Outcome, Reason: s.Reason, Detail: s.Detail, Mode: keyMode.Get(m.c.Settings()), NotRead: []string{},
		LastCheckAt: items.Stamp(m.chk.lastAt), CheckFailedSince: items.Stamp(m.chk.failingSince), LastSwitch: m.last.Form()}
	if lower(m.active, s.Version) {
		v.Available = s.Version
	}
	if !m.ro.Over() {
		v.Switch = m.switchForm()
	}
	return v
}

// switchForm is the rollout under way: since when its stage is, by what is kept of it, and
// the folders that must be idle first.
func (m *Part) switchForm() *api.SwitchUnderWay {
	u := &api.SwitchUnderWay{To: m.ro.Version, Stage: string(m.ro.Stage), Folders: []string{}}
	if m.ro.Stage == rollout.Canary {
		u.Since = items.Stamp(m.ro.StartedAt)
	}
	o := m.observe()
	if m.ro.Stage == rollout.Canary && !m.ro.At.IsZero() { // the end of a later folder's wait is not that of the switch
		u.EndsAt = items.Stamp(m.ro.At.Add(o.OnlineWait))
		return u
	}
	if o.Immediate || m.ro.Stage == rollout.Back && m.ro.Now {
		return u
	}
	if others := core.Jobs(m.c); len(others) > 0 && m.ro.Stage != rollout.Back && !m.ro.AnyJudged() {
		u.WaitingFor = others[0].Name
		return u
	}
	for _, f := range o.Folders {
		if m.ro.VersionFor(f.Name, "") == "" && !f.Held && !f.Idle && m.ro.Stage != rollout.Back || m.ro.Stage == rollout.Back && f.Version == m.ro.Version && !f.Idle {
			u.Folders = append(u.Folders, f.Name)
		}
	}
	if len(u.Folders) > 0 {
		u.WaitingFor = "idle"
	}
	return u
}

// usable is the state of the version in use.
func (m *Part) usable() string {
	switch {
	case m.active == "" || belowMinimum(m.active), len(m.rep.retryAt) > 0:
		return "unavailable"
	case len(m.rep.how) > 0:
		return "repairing"
	}
	return "ok"
}

// Checking says whether a check runs, or a version is being fetched.
func (m *Part) Checking() bool { return m.taking.Load() }

// Look reads which version the channel names, in either mode, and records it as a check
// does; nothing is fetched, and then is called once it is known. While a check, a fetch or a
// switch is under way that one says how things stand.
func (m *Part) Look(then func()) {
	if m.dist == nil || m.taking.Load() || m.active == "" || !m.ro.Over() {
		then()
		return
	}
	m.taking.Store(true)
	m.readChannel(func(r release, err error) {
		m.taking.Store(false)
		m.lookDone(r, err)
		then()
	})
}

// lookDone records what a look found. The next periodic check keeps its time; one that
// update now asked for meanwhile is made at once.
func (m *Part) lookDone(r release, err error) {
	m.noteChannel(r)
	switch {
	case err != nil:
		m.checkFailed(err)
	default:
		m.checkSucceeded()
		m.chk.found, m.chk.notFetched = r.Version, false
		m.chk.outcome, m.chk.reason = m.foundOnly(r.Version, r.Minimum)
	}
	m.saveState()
	if m.takeBy != nil {
		m.check(true)
		return
	}
	if m.chk.timer == nil {
		m.scheduleCheck()
	} else {
		m.judgeChecks()
	}
}

// foundOnly is the outcome for the version that the channel names, of which nothing is
// fetched: one that is not known yet has a row as one found.
func (m *Part) foundOnly(name, minimum string) (outcome, reason string) {
	v := m.vers[name]
	switch _, err := claudecli.ParseVersion(name); {
	case err != nil:
		return api.OutcomeCheckFailed, api.ReasonCheckFailed
	case !lower(m.active, name):
		return api.OutcomeUpToDate, ""
	case below(name, minimum):
		return api.OutcomeRefused, api.ReasonBelowMinimum
	case v.SetAside():
		return v.State, v.Reason
	case v == nil:
		m.dropUnfetched(items.Available)
		m.setVersion(name, items.Available, "")
	}
	return api.OutcomeNewVersion, ""
}

// Ended is the last switch of Claude Code while the session that asked for it is to be told
// how it ended, and what notes that it was; nil for none.
func (m *Part) Ended() (*items.Switch, func()) {
	last := m.last
	if last == nil || last.Told {
		return nil, nil
	}
	return last, func() {
		if m.last.Same(last) {
			told := *m.last
			told.Told = true
			m.last = &told
			m.saveState()
		}
	}
}
