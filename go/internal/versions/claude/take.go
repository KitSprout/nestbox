package claude

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/records"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/asked"
	"nestbox/internal/versions/claude/rollout"
	"nestbox/internal/versions/items"
)

// update answers the update request: the state, or with r.Now a check of
// the channel now, whose new version is downloaded, verified and rolled out;
// update now runs in either mode.
func (m *Part) update(r *core.UpdateRequest) {
	if !r.Now {
		state := m.updateState()
		state["in_use"] = m.active
		r.AnswerRow(items.Module, "claude", m.summary(), state, coredecl.UpdateRow{Program: items.OfClaude.Program, Version: m.active,
			Channel: m.channelShown(), Mode: keyMode.Get(m.c.Settings()), LastCheck: m.chk.lastAt, State: m.stateWords()})
		return
	}
	defer m.tellJudged()
	by := asked.By(m.c, r)
	for name, v := range m.vers {
		if v.State == items.Downloading || v.Asked != nil || name == m.fetching {
			v.Asked = join(v.Asked, true, &by)
			m.saveVersion(name)
		}
	}
	m.takeNow = true
	if m.takeBy == nil {
		m.takeBy = &by
	}
	if !m.ro.Over() { // it is what is asked for, unless the check finds a newer one
		m.ro.Now = m.ro.Now || m.ro.Stage != rollout.Back // one by itself goes back as it began
		if m.ro.By == nil && m.ro.Stage != rollout.Back {
			m.ro.By = &by
		}
		m.record()
		m.saveState()
		m.Wake() // once the part of nestbox has the request too
	}
	if !m.check(true) {
		r.AnswerState(items.Module, "claude", "Claude Code is already being checked.",
			map[string]any{"checking": true, "started": false})
		return
	}
	text := "Claude Code is being checked for a new version." // the check reads the channel first, so it is not named here
	if v := m.vers[m.chk.found]; v.SetAside() && lower(m.active, m.chk.found) {
		// While another switch is under way none is tried.
		if s := m.setAside(m.chk.found, v); m.leftOut(m.chk.found, v, true) || !m.ro.Over() {
			text += " " + s.Text() + "."
		} else {
			text += " " + s.Again()
		}
	}
	r.AnswerState(items.Module, "claude", text,
		map[string]any{"checking": true, "started": true})
}

// join adds an update that asks for a version to those that asked for it before:
// it does not wait where one of them does not, and the first one asked.
func join(before *items.Asked, now bool, by *switchlog.Asker) *items.Asked {
	a := items.Asked{}
	if before != nil {
		a = *before
	}
	a.Now = a.Now || now
	if a.By == nil {
		a.By = by
	}
	return &a
}

// channelShown is the channel followed, "latest" before the first check.
func (m *Part) channelShown() string {
	if m.channel == "" {
		return download.ChannelLatest
	}
	return m.channel
}

// summary is the version state in one line: the version in use, the
// channel followed, the update mode, the last check and how the updates stand.
func (m *Part) summary() string {
	s := fmt.Sprintf("Claude Code %s in use; channel %s, update mode %s, ", m.active, m.channelShown(), keyMode.Get(m.c.Settings()))
	if m.chk.lastAt.IsZero() {
		return s + m.stateWords() + "."
	}
	return s + "last check " + m.chk.lastAt.Local().Format(textTime) + " (" + m.stateWords() + ")."
}

// stateWords is how Claude Code's updates stand in a few words.
func (m *Part) stateWords() string { return m.standing().Text() }

// standing is how Claude Code's updates stand by now: a switch under way, else what
// the last check found, and what has become of the version it found since.
func (m *Part) standing() api.Standing {
	if !m.ro.Over() {
		s := api.Standing{Outcome: api.OutcomeSwitching, Version: m.ro.Version, Stage: string(m.ro.Stage)}
		if m.ro.Stage == rollout.Canary {
			s.Stage = items.OfClaude.Trial
		}
		return s
	}
	found := m.chk.found
	v, s := m.vers[found], api.Standing{Outcome: m.chk.outcome, Reason: m.chk.reason, Version: found}
	switch s.Outcome {
	case "", api.OutcomeNotChecked:
		return api.Standing{Outcome: api.OutcomeNotChecked}
	case api.OutcomeCheckFailed:
		return api.Standing{Outcome: s.Outcome, Reason: s.Reason}
	}
	switch {
	case !lower(m.active, found):
		if belowMinimum(m.active) { // also where the channel has no newer one
			return m.belowTheMinimum(m.active)
		}
		return api.Standing{Outcome: api.OutcomeUpToDate}
	case v.SetAside() && v.Asked == nil && found != m.fetching: // else it is being fetched once more
		return m.setAside(found, v)
	case s.Outcome == api.OutcomeRefused && s.Reason == api.ReasonBelowMinimum:
		return m.belowTheMinimum(found)
	}
	return api.Standing{Outcome: api.OutcomeNewVersion, Version: found}
}

// setAside is the standing of a version set aside; its state is the word for it.
func (m *Part) setAside(name string, v *items.Item) api.Standing {
	s := api.Standing{Outcome: v.State, Version: name, Reason: v.Reason}
	if v.State == items.Held && v.Reason == reasonCapability {
		s.Detail = m.lacks(name)
	}
	return s
}

// belowTheMinimum is the standing of a version below the lowest one allowed: that of
// nestbox, or the one that the user's own settings give.
func (m *Part) belowTheMinimum(version string) api.Standing {
	s := api.Standing{Outcome: api.OutcomeRefused, Version: version, Reason: api.ReasonBelowMinimum}
	if belowMinimum(version) {
		s.Detail = "below " + claudecli.MinVersion.String() + ", the lowest version that nestbox runs"
	}
	return s
}

// textTime is how a text writes a time: the host's zone, to the minute,
// with its offset, as every other view.
const textTime = "2006-01-02 15:04"

// reasonCapability marks a version held since it lacks something that the services
// cannot do without. What that is stands with what the version can do.
const reasonCapability = "capability"

// take downloads, verifies and rolls out a version newer than the one in
// use and not below the floor, and returns the check's outcome with its reason. A bad
// version is not tried again by itself, a held or refused one not while the same
// nestbox set it aside; update now (requested) tries each once more. One held for
// what it lacks is tried again once the settings no longer need that, and by update
// now no sooner; a refused one by itself too once the site has something else for it.
func (m *Part) take(name, minimum string, requested bool) (outcome, reason string) {
	want, err := claudecli.ParseVersion(name)
	if err != nil {
		m.c.Log().Warn("claude.check", "unreadable_version", "the channel names an unreadable version",
			"version", name)
		return api.OutcomeCheckFailed, api.ReasonCheckFailed
	}
	if cur, err := claudecli.ParseVersion(m.active); err == nil && !cur.Less(want) {
		return api.OutcomeUpToDate, "" // nestbox never downgrades
	}
	if below(name, minimum) {
		m.c.Log().Info("claude.check", "a version below the minimum is left out", "version", name,
			"minimum", floor(minimum).String())
		return api.OutcomeRefused, api.ReasonBelowMinimum
	}
	v := m.vers[name]
	requested = requested || m.takeBy != nil || v != nil && v.Asked != nil // or asked for while the check ran
	if v != nil && m.leftOut(name, v, requested) {
		m.c.Log().Info("claude.check", "a version not to be tried again is left out", "version", name,
			"state", v.State, "reason", v.Reason, "lacks", m.lacks(name))
		if v.State == items.Refused && m.ro.Over() && !m.taking.Load() {
			m.lookAgain(name, minimum)
		}
		return v.State, v.Reason
	}
	replaces := requested && !m.taking.Load() && m.replaceable(name)
	if !m.ro.Over() && !replaces || m.taking.Load() {
		if v == nil {
			m.dropUnfetched(items.Available)
			m.setVersion(name, items.Available, "")
		}
		return api.OutcomeNewVersion, ""
	}
	m.taking.Store(true)
	if v == nil {
		v = &items.Item{}
		m.vers[name] = v
	}
	ask := v.Asked
	for _, x := range m.vers { // a fetch that ended with the warden before, of a version passed over since
		if x != v && x.Asked != nil {
			ask = join(ask, x.Asked.Now, x.Asked.By)
		}
	}
	if requested {
		ask = join(ask, m.takeNow, m.takeBy)
	}
	m.write(func(*store.Tx) error {
		m.dropRequests()
		m.dropUnfetched(items.Available)
		m.dropUnfetched(items.Downloading)
		m.vers[name], v.Asked = v, ask
		if v.SetAside() { // it stays so until it has been tried once more
			m.saveVersion(name)
		} else {
			m.setVersion(name, items.Downloading, "")
		}
		return nil
	})
	m.fetching = name
	core.Go(m.c, "claude.take", 0, want, m.fetch, func(r fetched, err error) {
		m.taking.Store(false)
		m.fetching = ""
		m.fetched(name, r, err)
	})
	return api.OutcomeNewVersion, ""
}

// replaceable says whether the version may take the place of the one that is being taken
// into use: a newer one, while no service is judged or on its way back.
func (m *Part) replaceable(name string) bool {
	ofNestbox := m.ro.Lent || m.ro.All || m.ro.Failed != "" // its update goes by this one
	return !m.ro.Over() && m.ro.Stage != rollout.Back && !ofNestbox && !m.ro.AnyJudged() && lower(m.ro.Version, name)
}

// replaced drops the rollout under way for a newer version that the user asked for. A
// service that runs its version stays on it until it is restarted.
func (m *Part) replaced() {
	old := m.ro
	s, effs := rollout.Pause(old)
	m.write(func(*store.Tx) error {
		for _, e := range effs {
			m.effect(e)
		}
		m.setVersion(s.Version, items.Verified, "")
		return nil
	})
	m.ro = rollout.State{}
	for _, f := range old.Delayed {
		m.tellDelay(f)
	}
	m.c.Log().Info("claude.rollout", "a newer version takes the place of the one that was being taken into use", "version", old.Version)
}

// leftOut says that a version set aside is not to be tried again now.
func (m *Part) leftOut(name string, v *items.Item, requested bool) bool {
	switch {
	case v.State == items.Bad:
		return !requested
	case v.State != items.Held && v.State != items.Refused || v.HeldBy != m.c.Version():
		return false
	case v.State == items.Held && v.Reason == reasonCapability:
		return m.lacks(name) != ""
	}
	return !requested
}

// lookAgain reads whether the site still has for a refused version what it was refused
// with; where it has something else, the version is taken as one just found. The
// executable is not fetched for it.
func (m *Part) lookAgain(name, minimum string) {
	m.taking.Store(true)
	core.Go(m.c, "claude.refused", 0, name, m.dist.Mark, func(mark string, err error) {
		m.taking.Store(false)
		v := m.vers[name]
		switch {
		case err != nil:
			m.c.Log().WarnErr("claude.refused", err, "whether a refused version was put right could not be read; tried at the next check",
				"version", name)
		case v != nil && mark != v.SHA:
			m.c.Log().Info("claude.refused", "a refused version was published anew", "version", name)
			m.setVersion(name, items.Available, "")
		}
		if v == nil || v.State != items.Refused || m.takeBy != nil { // or update now came meanwhile
			m.chk.outcome, m.chk.reason = m.take(name, minimum, false)
		}
		m.checkEnds(true)
	})
}

// lacks says what a version lacks that the services need by the settings in
// force, as claudecheck.Lacks does; "" when it lacks nothing.
func (m *Part) lacks(name string) string {
	return claudecheck.Lacks(claudecheck.Lacking(m.needs(m.c.Settings()), func(capability string) claudecheck.Finding {
		f, _ := records.Capability(m.c, name, capability)
		return f
	}))
}

// takeNeeded looks at the channel again when the newest version was held for
// something that the settings, just changed, no longer need. In off mode that
// waits for the user, as every update does.
func (m *Part) takeNeeded() {
	m.advance() // a rollout may have to end
	v := m.vers[m.chk.found]
	if m.off() || v == nil || v.State != items.Held || v.Reason != reasonCapability || !lower(m.active, m.chk.found) ||
		m.leftOut(m.chk.found, v, false) {
		return
	}
	m.check(false)
}

// holdLacking ends a rollout that no service was switched for yet, where the
// settings have come to need something that the version lacks: it is held, as a
// check would hold it now.
func (m *Part) holdLacking() {
	name := m.ro.Version
	if m.ro.Stage == rollout.Back || len(m.ro.Switched) > 0 || m.lacks(name) == "" {
		return
	}
	moving, delayed := m.ro.Moving, m.ro.Delayed
	m.write(func(*store.Tx) error {
		if moving != "" {
			m.effect(rollout.Effect{Kind: rollout.Cancel, Folder: moving})
		}
		m.ro = rollout.State{}
		m.recordLacks(name)
		m.saveState()
		m.setVersion(name, items.Held, reasonCapability)
		return nil
	})
	for _, f := range delayed {
		m.tellDelay(f)
	}
	m.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: name}) // so that the user is told
}

type fetched struct {
	inst download.Installed
	mark string // tells what the site had for the version
	// found is what the version can do of what a service needs, for the module
	// that keeps it.
	found []claudecheck.Finding
}

// fetch downloads the version through its signed manifest and verifies it
// in the background, opening no service; it runs in a worker.
func (m *Part) fetch(ctx context.Context, want claudecli.Version) (fetched, error) {
	man, err := m.dist.Manifest(ctx, want.String())
	r := fetched{mark: man.Mark}
	if err != nil {
		return r, err
	}
	if r.inst, err = m.dist.Install(ctx, man); err != nil {
		return r, err
	}
	cl, err := m.newClaude(m.c, r.inst.Exe)
	if err != nil {
		return r, err
	}
	r.found, err = claudecheck.Examine(ctx, cl, r.inst.Exe, want, m.c.Log())
	return r, err
}

// refusedAs is the code that a version is refused with after err: the site gave it
// whole, and it is wrong. "" for anything else, which says nothing of the version: the
// network, this host, or a program that did not start or gave an error.
func refusedAs(err error) string {
	if errors.Is(err, claudecheck.ErrOtherVersion) {
		return download.RefusedUnreadable
	}
	if errors.Is(err, claudecheck.ErrUnverified) {
		return ""
	}
	return download.RefusedAs(err)
}

// fetched records the download's outcome. What a verified version can do is
// told first and its rollout begins with the same notification (taken), since a
// service's launch spec asks for it: a switch whose spec had to wait would be
// lost.
func (m *Part) fetched(name string, r fetched, err error) {
	m.takeNow, m.takeBy = false, nil
	if err == nil {
		m.taking.Store(true)
		m.took = &r
		m.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: name, Found: r.found})
		return
	}
	if code := refusedAs(err); code != "" {
		m.refuse(name, code, r.mark, err)
	} else {
		m.notTaken(name, r.mark != "", err)
	}
	m.tellVersions()
	m.saveState()
	m.scheduleCheck()
	m.tellJudged()
	m.Wake()
}

// refuse sets a version aside whose release is wrong, with the mark of what the site
// had for it. It is told once; also where update now has found it as it was.
func (m *Part) refuse(name, code, mark string, err error) {
	v := m.vers[name]
	told := v.State == items.Refused && v.Reason == code && v.SHA == mark && v.HeldBy == m.c.Version()
	m.c.Log().WarnErr("claude.refused", err, "a new Claude Code version was refused", "version", name, "reason", code)
	v.Asked, v.SHA = nil, mark
	m.chk.outcome, m.chk.reason = api.OutcomeRefused, code
	m.checkSucceeded()
	m.write(func(*store.Tx) error {
		m.setVersion(name, items.Refused, code)
		if !told {
			m.c.Emit(codeCheckFailed, events.Occurrence{Key: name, Form: formBadRelease,
				Fields: map[string]string{"version": name, "reason": code, "error": err.Error()}})
		}
		return nil
	})
}

// notTaken ends a try that says nothing of the version: it is tried again at the next
// check; that is a whole interval later where its executable was begun, so that a large
// file which does not get through is not fetched every hour. One set aside before stays
// so.
func (m *Part) notTaken(name string, begun bool, err error) {
	m.c.Log().WarnErr("claude.take", err, "a new Claude Code version could not be taken; tried at the next check", "version", name)
	m.checkFailed(err)
	m.chk.notFetched, m.chk.begun = m.chk.found == name, begun
	if v := m.vers[name]; v.SetAside() {
		v.Asked = nil
	} else {
		delete(m.vers, name)
	}
	m.saveVersion(name)
}

// taken starts the rollout of a version just verified, once what it can do is
// known.
func (m *Part) taken(data any) {
	of, ok := data.(core.ClaudeChecked)
	if !ok || m.took == nil {
		return
	}
	name, r := of.Version, m.took
	m.took, m.takeNow, m.takeBy = nil, false, nil
	m.taking.Store(false)
	v := m.vers[name]
	var want items.Asked
	if v.Asked != nil {
		want, v.Asked = *v.Asked, nil
	}
	v.SHA, v.VerifiedAt = r.inst.SHA256, m.c.Now()
	m.checkSucceeded()
	m.judgeChecks()
	m.c.Resolve(codeCheckFailed, "", name) // it was refused before, and is right now
	if lacking := claudecheck.Lacking(m.needs(m.c.Settings()), claudecheck.In(r.found)); len(lacking) > 0 {
		m.setVersion(name, items.Held, reasonCapability)
		m.c.Log().Warn("claude.verify", "capability", "a new Claude Code version lacks what the services need and is not used",
			"version", name, "lacks", claudecheck.Lacks(lacking))
		m.saveState()
		m.tellVersions()
		m.tellJudged()
		m.Wake()
		return
	}
	m.setVersion(name, items.Verified, "")
	m.tellVersions()
	if !m.ro.Over() {
		if !m.replaceable(name) { // it has gone on meanwhile, and ends first
			m.saveState()
			m.advance()
			return
		}
		m.replaced()
	}
	m.ro, m.resumed, m.cut = rollout.New(name, m.active, m.c.Now()), true, nil
	m.ro.Now, m.ro.By = want.Now, want.By
	m.rec, m.recTried = nil, false // once it is not to come with a new nestbox
	if m.judged != nil {           // whose switch may be waiting for a first folder to try both
		m.c.At(m.c.Now(), core.Act, "claude.comes", m.judged)
	}
	m.saveState()
	m.c.Log().Info("claude.rollout", "rollout begins", "version", name, "from", m.active)
	m.advance()
}

// lower says whether version is known to be below minimum.
func lower(version, minimum string) bool {
	v, err := claudecli.ParseVersion(version)
	low, lowErr := claudecli.ParseVersion(minimum)
	return err == nil && lowErr == nil && v.Less(low)
}

// publishInUse tells the other modules which version a service is started
// with now.
func (m *Part) publishInUse() { m.c.Publish(facts.SetClaudeInUse(m.active)) }
