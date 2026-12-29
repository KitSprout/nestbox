package claude

import (
	"context"
	"encoding/json"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/versions/items"
)

// The update modes of Claude Code.
const (
	modeAuto = "auto"
	modeOff  = "off"
)

var (
	keyMode = settings.String("update.claude", modeAuto, decl.Host, settings.OneOf(modeAuto, modeOff),
		settings.Confirm(decl.AtOnce),
		settings.Doc("Claude Code update mode: auto checks, verifies and switches to new versions; off changes nothing until asked."),
		settings.Details("A new version is verified before it is used, and the services go back to the earlier one when they "+
			"fail on it. Which versions are offered is set in your Claude Code user settings: "+
			"`autoUpdatesChannel` (latest or stable) and `minimumVersion`."),
		settings.Example("off", "Update Claude Code only when you run nestbox update run."))
)

// The keys Claude Code's user settings hold for its updates.
var (
	pathChannel    = ccsettings.Path{"autoUpdatesChannel"}
	pathMinVersion = ccsettings.Path{"minimumVersion"}
)

// checks is what the module keeps of its checks.
type checks struct {
	lastAt, lastSuccess, failingSince time.Time
	outcome, reason                   string // a word of coredecl's, and the code that goes with it
	found                             string // the version the last check that reached the site read
	notFetched                        bool   // that version could not be fetched or tried, as this warden saw
	begun                             bool   // and its executable was asked for: it is not tried again before the interval is over
	timer                             *core.Timer
	warned                            bool
	warnTimer                         *core.Timer
	looked                            bool // this warden has checked
}

func (m *Part) off() bool { return keyMode.Get(m.c.Settings()) == modeOff }

// The periodic check's own waits.
const (
	// checkWait is how long a check that falls due during another one or a
	// download waits before it looks again.
	checkWait = time.Minute
)

// scheduleCheck arms the periodic check: one interval after the last one,
// coredecl.ReleaseCheckRetry after a failed one, at once when none ran yet.
// While the version in use is below the minimum no service runs, so the warden
// checks at its start and then every ReleaseCheckRetry until one is taken. In
// off mode nothing is armed; a change of the mode or the interval arms it again.
func (m *Part) scheduleCheck() {
	if m.chk.timer != nil {
		m.chk.timer.Stop()
		m.chk.timer = nil
	}
	m.judgeChecks()
	if m.off() || m.dist == nil || m.active == "" {
		return
	}
	at := m.c.Now()
	noneRuns := belowMinimum(m.active)
	if !m.chk.lastAt.IsZero() && (m.chk.looked || !noneRuns) {
		at = m.chk.lastAt.Add(coredecl.KeyCheckInterval.Get(m.c.Settings()))
		if retry := m.chk.lastAt.Add(coredecl.ReleaseCheckRetry); (m.chk.outcome == api.OutcomeCheckFailed && !m.chk.begun || noneRuns) && retry.Before(at) {
			at = retry
		}
	}
	if soon := m.c.Now().Add(checkWait); m.taking.Load() && at.Before(soon) {
		at = soon
	}
	m.chk.timer = m.c.At(at, core.Act, "claude.periodic", func() {
		m.chk.timer = nil
		m.check(false)
	})
}

// release is what a check read: the channel and floor in the user settings
// and the version the channel names.
type release struct {
	Channel, Minimum, Version string
	// Unreadable is why the user settings file could not be read; the
	// check then follows latest with no floor.
	Unreadable error
}

// readUpdateSettings reads autoUpdatesChannel ("latest" when absent or not
// a channel Claude Code knows) and minimumVersion from the user settings.
func readUpdateSettings(path string) (channel, minimum string, err error) {
	channel = download.ChannelLatest
	c, err := ccsettings.Read(ccsettings.File{Scope: ccsettings.User, Path: path})
	if err != nil || !c.Exists {
		return channel, "", err
	}
	if v, err := c.Get(pathChannel); err == nil {
		var s string
		if v.Present && json.Unmarshal(v.Raw, &s) == nil && (s == download.ChannelLatest || s == download.ChannelStable) {
			channel = s
		}
	} else {
		return channel, "", err
	}
	if v, err := c.Get(pathMinVersion); err == nil {
		var s string
		if v.Present && json.Unmarshal(v.Raw, &s) == nil {
			minimum = s
		}
	}
	return channel, minimum, nil
}

// check reads the channel the user settings name and takes a newer version
// it names. requested is update now, which runs in either mode.
func (m *Part) check(requested bool) bool {
	if m.dist == nil || m.taking.Load() || m.active == "" {
		if !requested {
			m.scheduleCheck()
		}
		return false
	}
	m.taking.Store(true)
	m.readChannel(func(r release, err error) {
		m.taking.Store(false)
		m.checkDone(r, err, requested)
	})
	return true
}

// readChannel reads, in a worker, the channel that the user settings name and the version
// that it names.
func (m *Part) readChannel(done func(release, error)) {
	dist, path := m.dist, m.c.Layout().UserSettings()
	core.Go(m.c, "claude.channel", 0, path, func(ctx context.Context, path string) (release, error) {
		ch, min, err := readUpdateSettings(path)
		r := release{Channel: ch, Minimum: min}
		if err != nil {
			// A file Claude Code itself cannot read either says nothing of
			// the channel: the check goes on as without one.
			r = release{Channel: download.ChannelLatest, Unreadable: err}
		}
		r.Version, err = dist.Channel(ctx, r.Channel)
		return r, err
	}, done)
}

// noteChannel takes note of the channel that a check followed, and when it was.
func (m *Part) noteChannel(r release) {
	m.chk.lastAt = clock.Calendar(m.c.Now()) // the intervals of the checks are days
	if r.Unreadable != nil {
		m.c.Log().WarnErr("claude.check", r.Unreadable, "the user settings file could not be read; following latest with no minimum")
	}
	if r.Channel != "" && r.Channel != m.channel {
		m.c.Log().Info("claude.check", "the channel followed changed", "from", m.channel, "to", r.Channel)
		m.channel = r.Channel
	}
}

// checkDone records a check's outcome and takes the version it found.
func (m *Part) checkDone(r release, err error, requested bool) {
	m.noteChannel(r)
	m.chk.looked, m.chk.begun = true, false
	if err != nil {
		m.checkFailed(err)
		m.c.Log().WarnErr("claude.check", err, "the release channel could not be read; tried at the next check",
			"channel", r.Channel)
	} else {
		m.chk.found, m.chk.notFetched = r.Version, false
		m.chk.outcome, m.chk.reason = m.take(r.Version, r.Minimum, requested)
		// A check that reached the site says the network is back: a repair
		// waiting for its next try runs now.
		m.networkBack()
	}
	m.checkEnds(err == nil)
}

// checkEnds goes on after a check. One that began to fetch a version, or to look
// whether a refused one is still as it was, has not ended yet (fetched, lookedAgain).
func (m *Part) checkEnds(reached bool) {
	if !m.taking.Load() {
		m.takeNow, m.takeBy = false, nil
		if reached {
			if m.chk.outcome != api.OutcomeCheckFailed {
				m.checkSucceeded()
			}
			m.dropRequests()
			m.dropUnfetched(items.Downloading)
		}
	}
	m.saveState()
	m.scheduleCheck()
	m.wantedLook()
	m.tellJudged()
}

// checkSucceeded notes that the site was reached, and that a version found there was
// fetched, or is not to be.
func (m *Part) checkSucceeded() {
	m.chk.lastSuccess, m.chk.failingSince = clock.Calendar(m.c.Now()), time.Time{}
}

// checkFailed notes a check that err ended: the site was not reached, or the version
// that it names could not be fetched or tried, which says nothing against that.
func (m *Part) checkFailed(err error) {
	m.chk.lastAt = clock.Calendar(m.c.Now())
	m.chk.outcome, m.chk.reason = api.OutcomeCheckFailed, coredecl.CheckFailure(err)
	if m.chk.failingSince.IsZero() {
		m.chk.failingSince = m.chk.lastAt
	}
}

// judgeChecks opens one claude_check_failed for the host when no check
// succeeded for update.check_failed_after, and closes it after a success.
func (m *Part) judgeChecks() {
	warn := m.checkWarning()
	switch {
	case warn && !m.chk.warned:
		since := m.chk.lastSuccess
		if since.IsZero() {
			since = m.chk.failingSince
		}
		m.c.Emit(codeCheckFailed, events.Occurrence{Key: m.c.Host(),
			Fields: map[string]string{"since": since.Format(time.RFC3339)}})
	case !warn:
		// Also an event left open by an earlier warden.
		m.c.Resolve(codeCheckFailed, "", m.c.Host())
	}
	m.chk.warned = warn
	if m.chk.warnTimer != nil {
		m.chk.warnTimer.Stop()
		m.chk.warnTimer = nil
	}
	if !warn && !m.chk.failingSince.IsZero() && !m.off() {
		since := m.chk.lastSuccess
		if since.IsZero() {
			since = m.chk.failingSince
		}
		m.chk.warnTimer = m.c.At(since.Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())), core.Act, "claude.checkwarn", m.judgeChecks)
	}
}

// checkWarning reports whether checks have failed for check_failed_after.
// In off mode no check runs, so none has failed.
func (m *Part) checkWarning() bool {
	if m.off() || m.chk.failingSince.IsZero() {
		return false
	}
	since := m.chk.lastSuccess
	if since.IsZero() {
		since = m.chk.failingSince
	}
	return !m.c.Now().Before(since.Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())))
}

// floor is the lowest version that may be adopted: nestbox's own minimum
// and minimumVersion of the user settings, whichever is higher.
func floor(minimum string) claudecli.Version {
	f := claudecli.MinVersion
	if v, err := claudecli.ParseVersion(minimum); err == nil && f.Less(v) {
		f = v
	}
	return f
}

// below reports whether version is under the floor.
func below(version, minimum string) bool {
	v, err := claudecli.ParseVersion(version)
	return err != nil || v.Less(floor(minimum))
}

// settingsChanged follows a new reading of the settings: the mode and the
// interval re-arm the check. Once the mode is turned off, what the last check found
// is no longer followed; one that update now asks for says anew how things stand.
func (m *Part) settingsChanged(any) {
	was := m.wasOff
	if m.wasOff = m.off(); m.wasOff && !was {
		m.chk.outcome, m.chk.reason = api.OutcomeNotChecked, ""
		m.saveState()
	}
	m.scheduleCheck()
}

func (m *Part) checkSummary() map[string]any {
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	s := m.standing()
	return map[string]any{"mode": keyMode.Get(m.c.Settings()), "channel": m.channel,
		"last_check_at": at(m.chk.lastAt), "last_outcome": s.Outcome, "last_reason": s.Reason, "last_found": s.Version, "last_text": s.Text(),
		"last_success_at": at(m.chk.lastSuccess), "check_warning": m.checkWarning()}
}

// loadChecks takes what is kept of the checks, checksKept gives it.
func (m *Part) loadChecks(c items.Checks) {
	m.chk.lastAt, m.chk.lastSuccess, m.chk.failingSince = c.LastCheck, c.LastSuccess, c.FailingSince
	m.chk.found, m.chk.outcome, m.chk.reason = c.Found, c.Outcome, c.Reason
}

func (m *Part) checksKept() items.Checks {
	return items.Checks{LastCheck: m.chk.lastAt, LastSuccess: m.chk.lastSuccess, FailingSince: m.chk.failingSince,
		Outcome: m.chk.outcome, Reason: m.chk.reason, Found: m.chk.found}
}

// dropRequests ends what was asked for of the versions that no check goes on with.
func (m *Part) dropRequests() {
	for name, v := range m.vers {
		if v.Asked != nil {
			v.Asked = nil
			m.saveVersion(name)
		}
	}
}

// dropUnfetched takes away the rows of the versions in that state, which have no
// files here: found or being fetched, and passed over since.
func (m *Part) dropUnfetched(state string) {
	for name, v := range m.vers {
		if v.State == state {
			delete(m.vers, name)
			m.saveVersion(name)
		}
	}
}
