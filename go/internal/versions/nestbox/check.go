package nestbox

import (
	"context"
	"errors"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/core/installed"
	"nestbox/internal/events"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/placing"
	"nestbox/internal/releases"
	"nestbox/internal/releases/choice"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysinfo"
	"nestbox/internal/versions/items"
	"nestbox/internal/versions/nestbox/waiting"
)

// scheduleCheck arms the periodic check: one update.check_interval after
// the last one (at once when none ran), coredecl.ReleaseCheckRetry after a
// failed one, and no sooner than checkWait while one runs. In off mode nothing
// is armed.
func (m *Part) scheduleCheck() {
	if m.checkTimer != nil {
		m.checkTimer.Stop()
		m.checkTimer = nil
	}
	m.judgeChecks()
	if m.off() || m.src == nil || m.platform() {
		return
	}
	at := m.c.Now()
	if !m.st.LastCheck.IsZero() {
		at = m.st.LastCheck.Add(coredecl.KeyCheckInterval.Get(m.c.Settings()))
		if m.st.Outcome == api.OutcomeCheckFailed || m.trialRefused {
			if retry := m.st.LastCheck.Add(coredecl.ReleaseCheckRetry); retry.Before(at) {
				at = retry
			}
		}
	}
	if soon := m.c.Now().Add(checkWait); (m.checking || m.going()) && at.Before(soon) {
		at = soon
	}
	m.checkTimer = m.c.At(at, core.Act, "nestbox.periodic", func() {
		m.checkTimer = nil
		m.check(false)
	})
}

// checkIn is what a check's worker needs; checkOut what it found.
type checkIn struct {
	choice.In
	exts installed.Files
	host placing.Host
}

type checkOut struct {
	choice.Out
	SHA string
	// Rests are the installed extensions that hold it up.
	Rests []placing.Resting
	// Claude is the lowest Claude Code that it starts services with.
	Claude string
	// Asked is the release to go to with the services running, where the user asked
	// for the update: it is prepared as one that converts is (convert).
	Asked *choice.Conversion
}

// runCheck is the check's worker.
func runCheck(ctx context.Context, in checkIn) (checkOut, error) {
	out, err := choice.Find(ctx, in.In)
	return checkOut{Out: out}, err
}

// check asks the site for the highest release and places it when it is
// newer. requested is update now, which runs in either mode. Before the
// keeper has said what runs, the check waits for it: which release can be
// taken depends on the oldest part. None runs while a conversion is prepared.
func (m *Part) check(requested bool) bool {
	if m.src == nil || m.checking || m.platform() || m.going() {
		if !requested {
			m.scheduleCheck()
		}
		return false
	}
	if m.c.Facts().Keeper().State == facts.KeeperUnknown {
		m.checkHeld = true
		return true
	}
	m.checking = true
	in := m.checkIn(requested)
	core.Go(m.c, "nestbox.check", 0, in, runCheck, func(out checkOut, err error) {
		if m.abandoned { // the user ended the update it was for
			m.checkEnded()
			m.afterAbandoned()
			return
		}
		m.found(in, out, err, requested)
	})
	return true
}

// afterAbandoned goes on once a check has ended that counts for nothing: with
// one for the update asked for since, or with the periodic ones.
func (m *Part) afterAbandoned() {
	m.abandoned = false
	if r := m.checkingRun(); r != nil {
		r.own = m.check(true)
	} else {
		m.scheduleCheck()
	}
}

// found goes on once a check knows which releases there are. Update now takes
// the highest one by the update it needs, and no lower one beside it.
func (m *Part) found(in checkIn, out checkOut, err error, requested bool) {
	if out.Waiting != nil && (requested || m.asked) {
		if out.Take != nil {
			out.Take, out.Version = nil, ""
		}
		if err != nil {
			m.c.Log().WarnErr("nestbox.check", err, "a release below the one that nestbox update takes could not be read", "taken", out.Waiting.Target.Version)
			out.Version, err = "", nil
		}
	}
	if out.Take != nil && (requested || m.asked) {
		out.Asked, out.Take, out.Outcome = &choice.Conversion{Target: *out.Take}, nil, api.OutcomeNewVersion
	}
	if out.Take == nil {
		m.checkEnded()
		m.checkDone(out, err, requested)
		return
	}
	out.Claude = out.Take.Info.ClaudeMinimum
	if short, _, _ := m.claudeShort(out.Claude); short { // nothing of it is fetched then
		out.Take, out.Outcome, out.Reason = nil, api.OutcomeWaiting, api.ReasonClaudeMinimum
		m.checkEnded()
		m.checkDone(out, nil, requested)
		return
	}
	if _, known := m.c.Facts().Environ(); !known && m.starting() && len(core.Extensions(m.c).Versions()) > 0 {
		// Which extensions run is judged with the login shell's environment, which is read soon.
		m.checkEnded()
		m.c.At(m.c.Now().Add(specWait), core.Act, "nestbox.check", func() { m.check(false) })
		return
	}
	if err := m.fetches(out.Take.Version); err != nil {
		m.checkEnded()
		m.checkDone(checkOut{Out: choice.Out{Version: out.Version, Waiting: out.Waiting}}, err, requested)
		return
	}
	m.taking = &out
	core.Go(m.c, "nestbox.take", 0, out, func(ctx context.Context, found checkOut) (checkOut, error) {
		out, err := take(ctx, in, m.sys, *found.Take)
		out.Waiting, out.Claude = found.Waiting, found.Claude
		return out, err
	}, func(got checkOut, err error) {
		if take := m.taking.Take; err == nil && m.asked && got.Waiting == nil && got.Refused == nil { // asked for meanwhile
			got.Asked = &choice.Conversion{Target: *take}
		}
		out, m.taking = got, nil
		m.checkEnded()
		m.checkDone(out, err, requested)
	})
}

// workIn is what a worker of a conversion needs of the host.
func (m *Part) workIn() checkIn {
	exts := core.Extensions(m.c)
	environ, _ := m.c.Facts().Environ()
	return checkIn{In: choice.In{Src: m.src, Extensions: func() bool { return len(exts.Found()) > 0 }, Running: m.c.Version()}, exts: exts,
		host: placing.Host{Src: m.src, Layout: m.c.Layout(), Clock: m.c.Clock(), ReadExe: m.readExe, Check: m.checked, Environ: environ, NameTaken: manifest.NameTaken}}
}

// checkIn is what a check's worker needs. Update now, requested, tries a
// version that failed its trial once more and reads a refused release anew.
func (m *Part) checkIn(requested bool) checkIn {
	in := m.workIn()
	in.Oldest, in.Skip = m.oldestPart(), map[string]choice.Aside{}
	for name, v := range m.vers {
		if v.SetAside() && !requested {
			in.Skip[name] = choice.Aside{State: v.State, Reason: v.Reason, Mark: v.SHA}
		}
	}
	return in
}

// fetches writes that the update to v begins with its download. While another switch
// is under way it is fetched all the same, and waits for its turn.
func (m *Part) fetches(v string) error {
	if m.c.Facts().Switching() != nil {
		return nil
	}
	if err := m.begin(v, switchlog.StageFetch, switchlog.KindRolling, nil); err != nil && !errors.Is(err, errOther) {
		return err
	}
	return nil
}

// take places the release c for its trial, unless an installed extension is
// named as one of its commands. The free disk is looked at before the download.
func take(ctx context.Context, in checkIn, sys sysinfo.Sysinfo, c releases.Contents) (checkOut, error) {
	if err := (placing.Disk{Layout: in.host.Layout, Sys: sys}).Space([]releases.Contents{c}); err != nil {
		return checkOut{Out: choice.Out{Version: c.Version}}, logx.Code(err, switchlog.CodeNoSpace)
	}
	sha, words, err := in.host.Place(ctx, c)
	if err != nil {
		out, err := choice.RefusedOr(c.Release, err)
		return checkOut{Out: out}, err
	}
	if rests := in.holdUp(ctx, c.Version, words); len(rests) > 0 {
		return checkOut{Out: choice.Out{Version: c.Version, Outcome: api.OutcomeWaiting, Reason: api.ReasonExtension}, SHA: sha, Rests: rests}, nil
	}
	return checkOut{Out: choice.Out{Version: c.Version, Outcome: api.OutcomeNewVersion}, SHA: sha}, nil
}

// holdUp are the installed extensions that hold an update by itself to version up: those that
// the version in use runs and that one would not, by its own word and by its first words.
func (in checkIn) holdUp(ctx context.Context, version string, words []string) []placing.Resting {
	var all []placing.Installed
	for _, x := range in.exts.Found() {
		all = append(all, placing.Installed(x))
	}
	rests := in.host.Resting(ctx, in.host.Layout.NestboxExe(version), all, words)
	return in.host.RunBy(ctx, in.host.Layout.NestboxExe(in.Running), all, rests)
}

// checkDone records a check's outcome and acts on it.
func (m *Part) checkDone(out checkOut, err error, requested bool) {
	if out.Outcome == api.OutcomeNewVersion && out.Waiting != nil && (requested || m.asked) {
		// Asked for while the lower release was fetched: update now takes
		// the highest one instead.
		m.placed(out.Version, out.SHA)
		out.Version, out.Outcome = "", ""
	}
	if out.Outcome != api.OutcomeNewVersion || out.Asked != nil {
		m.leave() // nothing is switched to by itself
	}
	now := clock.Calendar(m.c.Now()) // the intervals of the checks are days
	m.st.LastCheck = now
	m.trialRefused = false
	if err != nil {
		m.st.Outcome, m.st.Reason = api.OutcomeCheckFailed, coredecl.CheckFailure(err)
		if m.st.FailingSince.IsZero() {
			m.st.FailingSince = now
		}
		m.c.Log().WarnErr("nestbox.check", err, "the nestbox release check did not finish; tried again later",
			"kind", string(releases.KindOf(err)))
	} else {
		m.st.Outcome, m.st.Reason, m.st.Found = out.Outcome, out.Reason, out.Version
		m.st.LastSuccess, m.st.FailingSince = now, time.Time{}
		if out.Waiting != nil && out.Outcome != api.OutcomeNewVersion {
			m.st.Outcome, m.st.Reason, m.st.Found = api.OutcomeWaiting, api.ReasonConversion, out.Waiting.Target.Version
		}
		m.c.Log().Info("nestbox.check", "nestbox release check", "outcome", m.st.Outcome, "reason", m.st.Reason, "version", m.st.Found)
	}
	switch {
	case m.off() && !requested && !m.asked && (out.Waiting != nil || out.Outcome == api.OutcomeWaiting): // turned off while it ran
	case out.Waiting != nil:
		m.conversionFound(out.Waiting, false)
	case err != nil || m.platform():
	case out.Rests != nil:
		m.wait(waiting.Of{Waiting: waiting.ByExtensions(out.Version, out.Rests)}, false)
	case out.Outcome == api.OutcomeWaiting && out.Reason == api.ReasonClaudeMinimum:
		m.waitForClaude(out.Version, out.Claude)
	case !m.stillWaits(out):
		m.endWaiting()
	}
	if m.asked {
		requested, m.asked = true, false
	}
	if err == nil && (out.Outcome != api.OutcomeNewVersion || out.Asked != nil) {
		m.next = "" // the version that waited is no longer the one to try
	}
	switch {
	case out.Refused != nil:
		m.refused(out.Refused)
	case out.Outcome == api.OutcomeWaiting && out.SHA == "": // nothing of it was fetched
	case out.Outcome == api.OutcomeWaiting:
		// Kept placed, so that it is not fetched again, but not tried.
		m.placed(out.Version, out.SHA)
	case out.Outcome == api.OutcomeNewVersion:
		if out.SHA != "" { // else it is only found
			m.placed(out.Version, out.SHA)
		}
		if out.Asked == nil {
			m.next, m.nextClaude = out.Version, out.Claude
			defer m.takeNext() // once all that the check found is noted
		}
	}
	switch {
	case !requested || m.checkingRun() == nil:
	case out.Waiting != nil:
		m.convert(out.Waiting, switchlog.KindConversion)
	case out.Asked != nil:
		m.convert(out.Asked, switchlog.KindRolling)
	case err != nil:
		m.fail(codeCheckFailure, "The check for a new nestbox failed: %s.", oneLine(err.Error()))
	case out.Outcome == api.OutcomeRefused:
		m.fail(out.Reason, "nestbox %s was refused (%s).", out.Version, out.Reason)
	default:
		m.nothingNew()
	}
	m.saveState()
	m.scheduleCheck()
}

// stillWaits says whether the version that waits does so after a check that found out: a newer
// release that is refused does not take its place, and what an extension or a Claude Code
// holds up is only judged again by a check that takes a version by itself.
func (m *Part) stillWaits(out checkOut) bool {
	w := m.st.Waits
	if w == nil {
		return false
	}
	newer := releases.Compare(out.Version, w.Version)
	return out.Outcome == api.OutcomeRefused && newer > 0 || w.Reason != api.ReasonConversion && newer == 0 && (out.Asked != nil || out.Take != nil)
}

// refused records a release that failed verification, and tells it once for each
// reason.
func (m *Part) refused(ref *releases.RefusedError) {
	v := m.vers[ref.Version]
	told := v != nil && v.State == items.Refused && v.Reason == ref.Reason
	m.setRefused(ref)
	if told {
		return
	}
	m.c.Emit(codeRefused, events.Occurrence{Key: ref.Version,
		Fields: map[string]string{"version": ref.Version, "reason": ref.Reason}})
}

// judgeChecks opens one nestbox_check_failed for the host when no check
// succeeded for update.check_failed_after, and closes it after a success.
func (m *Part) judgeChecks() {
	warn := m.checkWarning()
	switch {
	case warn && !m.warned:
		since := m.failSince()
		m.c.Emit(codeCheckFailed, events.Occurrence{Key: m.c.Host(),
			Fields: map[string]string{"since": stamp(since)}})
	case !warn:
		// Also an event left open by an earlier warden.
		m.c.Resolve(codeCheckFailed, "", m.c.Host())
	}
	m.warned = warn
	if m.warnTimer != nil {
		m.warnTimer.Stop()
		m.warnTimer = nil
	}
	if !warn && !m.st.FailingSince.IsZero() && !m.off() {
		m.warnTimer = m.c.At(m.failSince().Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())), core.Act, "nestbox.checkwarn", m.judgeChecks)
	}
}

func (m *Part) failSince() time.Time {
	if !m.st.LastSuccess.IsZero() {
		return m.st.LastSuccess
	}
	return m.st.FailingSince
}

// checkWarning says whether checks have failed for check_failed_after; in
// off mode no check runs, so none has failed.
func (m *Part) checkWarning() bool {
	if m.off() || m.st.FailingSince.IsZero() {
		return false
	}
	return !m.c.Now().Before(m.failSince().Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())))
}
