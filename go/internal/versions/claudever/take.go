package claudever

import (
	"context"
	"errors"
	"fmt"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/store"
	"nestbox/internal/versions/claudever/rollout"
)

// update answers the update request: the state, or with r.Now a check of
// the channel now, whose new version is downloaded, verified and rolled out;
// update now runs in either mode.
func (m *Module) update(r *core.UpdateRequest) {
	if !r.Now {
		state := m.updateState()
		state["in_use"] = m.active
		r.AnswerRow(Name, "claude", m.summary(), state, coredecl.UpdateRow{Program: "Claude Code", Version: m.active,
			Channel: m.channelShown(), Mode: keyMode.Get(m.c.Settings()), LastCheck: m.chk.lastAt, State: m.stateWords()})
		return
	}
	for name, v := range m.vers {
		if v.State == stateDownloading {
			v.Asked, v.Now = true, v.Now || r.Args.Now
			m.saveVersion(name)
		}
	}
	if r.Args.Now {
		if m.ro.Over() {
			m.takeNow = true
		} else {
			m.ro.Now = true
			m.saveState()
			defer m.advance()
		}
	}
	if !m.check(true) {
		r.AnswerState(Name, "claude", "Claude Code is already being checked.",
			map[string]any{"checking": true, "started": false, "channel": m.channelShown()})
		return
	}
	r.AnswerState(Name, "claude", "Claude Code is being checked on the "+m.channelShown()+" channel.",
		map[string]any{"checking": true, "started": true, "channel": m.channelShown()})
}

// channelShown is the channel followed, "latest" before the first check.
func (m *Module) channelShown() string {
	if m.channel == "" {
		return download.ChannelLatest
	}
	return m.channel
}

// summary is the version state in one line: the version in use, the
// channel followed, the update mode, the last check and a switch under way.
func (m *Module) summary() string {
	s := fmt.Sprintf("Claude Code %s in use; channel %s, update mode %s, ", m.active, m.channelShown(), keyMode.Get(m.c.Settings()))
	if m.chk.lastAt.IsZero() {
		s += "not checked yet"
	} else {
		s += "last check " + m.chk.lastAt.Local().Format(textTime)
		if m.chk.outcome != "" {
			s += " (" + m.wordsFor(m.chk.outcome) + ")"
		}
	}
	if !m.ro.Over() {
		stage, ok := stageWords[string(m.ro.Stage)]
		if !ok {
			stage = string(m.ro.Stage)
		}
		s += fmt.Sprintf("; switching to %s (%s)", m.ro.Version, stage)
	}
	return s + "."
}

// stateWords is how Claude Code's updates stand in a few words: a switch
// under way, else the last check's outcome.
func (m *Module) stateWords() string {
	if !m.ro.Over() {
		stage, ok := stageShort[string(m.ro.Stage)]
		if !ok {
			stage = string(m.ro.Stage)
		}
		return "switching to " + m.ro.Version + ", " + stage
	}
	if m.chk.lastAt.IsZero() {
		return "not checked yet"
	}
	return m.outcomeText()
}

// outcomeText is the last check's outcome in words as it stands by now: the
// version it found may since have become the one in use, or not have made it.
func (m *Module) outcomeText() string {
	words := m.wordsFor(m.chk.outcome)
	found, err := claudecli.ParseVersion(m.chk.found)
	if err != nil || m.chk.outcome != outcomeNew && m.chk.outcome != outcomeWaits && m.chk.outcome != outcomeUpToDate {
		return words
	}
	if cur, err := claudecli.ParseVersion(m.active); err == nil && !cur.Less(found) {
		return m.wordsFor(outcomeUpToDate)
	}
	switch v := m.vers[m.chk.found]; {
	case v == nil && m.chk.outcome == outcomeWaits:
		return words
	case v == nil:
		return "download failed"
	case v.State == rollout.StateHeld:
		return "newest version rolled back"
	case v.State == rollout.StateBad && v.Reason == reasonUnverified:
		return "newest version refused"
	case v.State == rollout.StateBad:
		return "newest version failed its trial"
	}
	return outcomeWords[outcomeNew]
}

// stageShort writes a rollout's stage after the version switched to.
var stageShort = map[string]string{"canary": "one folder first", "rollout": "every folder", "rollback": "rolling back"}

// outcomeWords and stageWords write a check's outcome and a rollout's stage
// in words; the JSON keeps the codes.
var (
	outcomeWords = map[string]string{"up_to_date": "up to date", "new_version": "a new version found",
		"new_version_waits": "a new version found",
		"below_minimum":     "below the minimum", "failed": "failed"}
	stageWords = map[string]string{"canary": "tried on one folder first", "rollout": "on every folder", "rollback": "rolling back"}
)

// wordsFor is an outcome in words. A version that nestbox does not run is not
// up to date, also where the channel has no newer one.
func (m *Module) wordsFor(outcome string) string {
	if outcome == outcomeUpToDate && belowMinimum(m.active) {
		outcome = outcomeBelowMin
	}
	if w, ok := outcomeWords[outcome]; ok {
		return w
	}
	return outcome
}

// textTime is how a text writes a time: the host's zone, to the minute,
// with its offset, as every other view.
const textTime = "2006-01-02 15:04"

// reasonUnverified marks a release refused at verification; update now does
// not try it again.
const reasonUnverified = "unverified"

// take downloads, verifies and rolls out a version newer than the one in
// use and not below the floor, and returns the check's outcome. A bad
// version is not tried again by itself and a held one not while the same
// nestbox holds it; update now (requested) tries either once more, except a
// release refused at verification.
func (m *Module) take(name, minimum string, requested bool) string {
	want, err := claudecli.ParseVersion(name)
	if err != nil {
		m.c.Log().Warn("claudever.check", "unreadable_version", "the channel names an unreadable version",
			"version", name)
		return outcomeFailed
	}
	if cur, err := claudecli.ParseVersion(m.active); err == nil && !cur.Less(want) {
		return outcomeUpToDate // nestbox never downgrades
	}
	if below(name, minimum) {
		m.c.Log().Info("claudever.check", "a version below the minimum is left out", "version", name,
			"minimum", floor(minimum).String())
		return outcomeBelowMin
	}
	if v := m.vers[name]; v != nil && (v.State == rollout.StateBad && !(requested && v.Reason != reasonUnverified) ||
		v.State == rollout.StateHeld && !requested && v.HeldBy == m.c.Version()) {
		m.c.Log().Info("claudever.check", "a version not to be tried again is left out", "version", name,
			"state", v.State)
		return outcomeUpToDate
	}
	if !m.ro.Over() || m.taking.Load() {
		return outcomeWaits
	}
	m.taking.Store(true)
	if m.vers[name] == nil {
		m.vers[name] = &version{}
	}
	v := m.vers[name]
	v.Asked, v.Now = v.Asked || requested, v.Now || m.takeNow
	m.setVersion(name, stateDownloading, "")
	core.Go(m.c, "claudever.download", 0, want, m.fetch, func(r fetched, err error) {
		m.taking.Store(false)
		m.fetched(name, r, err)
	})
	return outcomeNew
}

type fetched struct {
	inst download.Installed
	// found is what the version can do of what a service needs, for the module
	// that keeps it.
	found []claudecheck.Finding
}

// fetch downloads the version through its signed manifest and verifies it
// in the background, opening no service; it runs in a worker.
func (m *Module) fetch(ctx context.Context, want claudecli.Version) (fetched, error) {
	man, err := m.dist.Manifest(ctx, want.String())
	if err != nil {
		return fetched{}, err
	}
	inst, err := m.dist.Install(ctx, man)
	if err != nil {
		return fetched{}, err
	}
	cl, err := m.newClaude(m.c, inst.Exe)
	if err != nil {
		return fetched{inst: inst}, err
	}
	asked := claudecheck.Once(cl)
	if _, err := claudecheck.Verify(ctx, asked, want, m.c.Log()); err != nil {
		return fetched{inst: inst}, err
	}
	// This runs no command that the verification did not run. The rest is found
	// out beside the rollout, which does not wait for it.
	found, err := claudecheck.Find(ctx, asked, inst.Exe, want, claudecheck.Needed())
	if err != nil {
		return fetched{inst: inst}, err
	}
	for _, f := range found {
		if f.By == "" { // no verdict on the version, which is not to run on a guess
			return fetched{inst: inst}, fmt.Errorf("whether Claude Code %s has %s could not be found out", want, f.Capability)
		}
	}
	return fetched{inst: inst, found: found}, nil
}

// fetched records the download's outcome. What a verified version can do is
// told first and its rollout begins with the same notification (taken), since a
// service's launch spec asks for it: a switch whose spec had to wait would be
// lost.
func (m *Module) fetched(name string, r fetched, err error) {
	m.takeNow = false
	v := m.vers[name]
	if err == nil {
		m.taking.Store(true)
		m.took = &r
		m.c.Notify(core.NotifyClaudeChecked, core.ClaudeChecked{Version: name, Found: r.found})
		return
	}
	v.Asked, v.Now = false, false
	switch {
	case download.KindOf(err) == download.Content && !errors.Is(err, claudecheck.ErrUnverified):
		// Wrong release content: nothing is placed, the version in use stays.
		delete(m.vers, name)
		defer m.wantedLook()
		defer m.tellVersions()
		m.write(func(*store.Tx) error {
			m.saveVersion(name)
			m.c.Emit(codeCheckFailed, events.Occurrence{Key: name, Form: formBadRelease,
				Fields: map[string]string{"version": name, "error": err.Error()}})
			return nil
		})
		return
	case errors.Is(err, claudecheck.ErrUnverified):
		m.c.Log().WarnErr("claudever.verify", err, "a new Claude Code version failed its verification", "version", name)
		m.setVersion(name, rollout.StateBad, reasonUnverified)
		m.wantedLook()
		return
	default:
		m.c.Log().WarnErr("claudever.download", err, "a new Claude Code version could not be taken; tried at the next check",
			"version", name)
		delete(m.vers, name)
		m.saveVersion(name)
		m.tellVersions()
		m.wantedLook()
	}
}

// taken starts the rollout of a version just verified, once what it can do is
// known.
func (m *Module) taken(data any) {
	of, ok := data.(core.ClaudeChecked)
	if !ok || m.took == nil {
		return
	}
	name, r := of.Version, m.took
	m.took, m.takeNow = nil, false
	m.taking.Store(false)
	v := m.vers[name]
	now := v.Now
	v.Asked, v.Now = false, false
	v.SHA, v.VerifiedAt = r.inst.SHA256, m.c.Now()
	m.setVersion(name, rollout.StateVerified, "")
	m.tellVersions()
	m.ro, m.resumed = rollout.New(name, m.active, m.c.Now()), true
	m.ro.Now = now
	m.saveState()
	m.c.Log().Info("claudever.rollout", "rollout begins", "version", name, "from", m.active)
	m.advance()
}
