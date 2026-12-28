package claudever

import (
	"context"
	"encoding/json"
	"time"

	"nestbox/internal/ccsettings"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/decl"
	"nestbox/internal/download"
	"nestbox/internal/events"
	"nestbox/internal/settings"
	"nestbox/internal/store"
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

// The outcomes of a check, as status shows them.
const (
	outcomeUpToDate = "up_to_date"
	outcomeNew      = "new_version"
	// outcomeWaits: a newer version, not fetched while another one is being
	// switched to; the next check takes it.
	outcomeWaits    = "new_version_waits"
	outcomeBelowMin = "below_minimum"
	outcomeFailed   = "failed"
)

// The keys Claude Code's user settings hold for its updates.
var (
	pathChannel    = ccsettings.Path{"autoUpdatesChannel"}
	pathMinVersion = ccsettings.Path{"minimumVersion"}
)

// checks is what the module keeps of its checks.
type checks struct {
	lastAt, lastSuccess, failingSince time.Time
	outcome                           string
	found                             string // the version the last check that reached the site read
	timer                             *core.Timer
	warned                            bool
	warnTimer                         *core.Timer
	looked                            bool // this warden has checked
}

func (m *Module) off() bool { return keyMode.Get(m.c.Settings()) == modeOff }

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
func (m *Module) scheduleCheck() {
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
		if retry := m.chk.lastAt.Add(coredecl.ReleaseCheckRetry); (m.chk.outcome == outcomeFailed || noneRuns) && retry.Before(at) {
			at = retry
		}
	}
	if soon := m.c.Now().Add(checkWait); m.taking.Load() && at.Before(soon) {
		at = soon
	}
	m.chk.timer = m.c.At(at, core.Act, "claudever.periodic", func() {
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
func (m *Module) check(requested bool) bool {
	if m.dist == nil || m.taking.Load() || m.active == "" {
		if !requested {
			m.scheduleCheck()
		}
		return false
	}
	m.taking.Store(true)
	dist, path := m.dist, m.c.Layout().UserSettings()
	core.Go(m.c, "claudever.channel", 0, path, func(ctx context.Context, path string) (release, error) {
		ch, min, err := readUpdateSettings(path)
		r := release{Channel: ch, Minimum: min}
		if err != nil {
			// A file Claude Code itself cannot read either says nothing of
			// the channel: the check goes on as without one.
			r = release{Channel: download.ChannelLatest, Unreadable: err}
		}
		r.Version, err = dist.Channel(ctx, r.Channel)
		return r, err
	}, func(r release, err error) {
		m.taking.Store(false)
		m.checkDone(r, err, requested)
	})
	return true
}

// checkDone records a check's outcome and takes the version it found.
func (m *Module) checkDone(r release, err error, requested bool) {
	now := clock.Calendar(m.c.Now()) // the intervals of the checks are days
	m.chk.lastAt, m.chk.looked = now, true
	if r.Unreadable != nil {
		m.c.Log().WarnErr("claudever.check", r.Unreadable, "the user settings file could not be read; following latest with no minimum")
	}
	if r.Channel != "" && r.Channel != m.channel {
		m.c.Log().Info("claudever.check", "the channel followed changed", "from", m.channel, "to", r.Channel)
		m.channel = r.Channel
	}
	if err != nil {
		m.chk.outcome = outcomeFailed
		if m.chk.failingSince.IsZero() {
			m.chk.failingSince = now
		}
		m.c.Log().WarnErr("claudever.check", err, "the release channel could not be read; tried at the next check",
			"channel", r.Channel)
	} else {
		m.chk.lastSuccess, m.chk.failingSince = now, time.Time{}
		m.chk.found = r.Version
		m.chk.outcome = m.take(r.Version, r.Minimum, requested)
		// A check that reached the site says the network is back: a repair
		// waiting for its next try runs now.
		m.networkBack()
	}
	if !m.taking.Load() {
		m.takeNow = false // nothing new is being taken
	}
	m.saveState()
	m.scheduleCheck()
	m.wantedLook()
}

// judgeChecks opens one claude_check_failed for the host when no check
// succeeded for update.check_failed_after, and closes it after a success.
func (m *Module) judgeChecks() {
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
		m.chk.warnTimer = m.c.At(since.Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())), core.Act, "claudever.checkwarn", m.judgeChecks)
	}
}

// checkWarning reports whether checks have failed for check_failed_after.
// In off mode no check runs, so none has failed.
func (m *Module) checkWarning() bool {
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
// interval re-arm the check.
func (m *Module) settingsChanged(any) { m.scheduleCheck() }

func (m *Module) checkSummary() map[string]any {
	at := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.UTC().Format(time.RFC3339)
	}
	return map[string]any{"mode": keyMode.Get(m.c.Settings()), "channel": m.channel,
		"last_check_at": at(m.chk.lastAt), "last_outcome": m.chk.outcome,
		"last_success_at": at(m.chk.lastSuccess), "check_warning": m.checkWarning()}
}

// loadChecks reads what the state row keeps of the checks.
func (m *Module) loadChecks(tx *store.Tx) error {
	var last, success, failing int64
	err := tx.QueryRow(`SELECT last_check_at, last_outcome, last_success_at, failing_since, last_found FROM claudever_state
		WHERE id = 1`).Scan(&last, &m.chk.outcome, &success, &failing, &m.chk.found)
	if err != nil {
		return nil // no row yet
	}
	m.chk.lastAt, m.chk.lastSuccess, m.chk.failingSince = fromMillis(last), fromMillis(success), fromMillis(failing)
	return nil
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
