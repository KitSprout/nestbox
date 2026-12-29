package nestbox

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/core/facts"
	"nestbox/internal/events"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
	"nestbox/internal/versions/choice"
	"nestbox/internal/versions/items"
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
		if m.st.Outcome == coredecl.OutcomeCheckFailed || m.trialRefused {
			if retry := m.st.LastCheck.Add(coredecl.ReleaseCheckRetry); retry.Before(at) {
				at = retry
			}
		}
	}
	if soon := m.c.Now().Add(checkWait); (m.checking || m.going() || m.resuming()) && at.Before(soon) {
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
	lay     layout.Layout
	clk     clock.Clock
	readExe func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error)
	checked func(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error)
}

type checkOut struct {
	choice.Out
	SHA     string
	Clashes []string // installed extensions named as one of its commands
}

// runCheck is the check's worker.
func runCheck(ctx context.Context, in checkIn) (checkOut, error) {
	out, err := choice.Find(ctx, in.In)
	return checkOut{Out: out}, err
}

// check asks the site for the highest release and places it when it is
// newer. requested is update now, which runs in either mode. Before the
// keeper has said what runs, the check waits for it: which release can be
// taken depends on the oldest part. None runs while a conversion is prepared,
// or while one that had begun is taken up again.
func (m *Part) check(requested bool) bool {
	if m.src == nil || m.checking || m.platform() || m.going() || m.resuming() {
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
			m.checking = false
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
	if out.Waiting != nil && (requested || m.asked != nil) {
		if out.Take != nil {
			out.Take, out.Version = nil, ""
		}
		if err != nil {
			m.c.Log().WarnErr("nestbox.check", err, "a release below the one that update run takes could not be read", "taken", out.Waiting.Target.Version)
			out.Version, err = "", nil
		}
	}
	m.kindKnown(out, err)
	if out.Take == nil {
		m.checking = false
		m.checkDone(out, err, requested)
		return
	}
	m.taking = &out
	core.Go(m.c, "nestbox.take", 0, out, func(ctx context.Context, found checkOut) (checkOut, error) {
		out, err := take(ctx, in, *found.Take)
		out.Waiting = found.Waiting
		return out, err
	}, func(out checkOut, err error) {
		m.checking, m.taking = false, nil
		m.checkDone(out, err, requested)
	})
}

// workIn is what a worker of a conversion needs of the host.
func (m *Part) workIn() checkIn {
	return checkIn{In: choice.In{Src: m.src, Exts: core.Extensions(m.c), Running: m.c.Version()}, lay: m.c.Layout(), clk: m.c.Clock(), readExe: m.readExe, checked: m.checked}
}

// checkIn is what a check's worker needs. Update now, requested, tries a
// version that failed its trial once more and reads a refused release anew.
func (m *Part) checkIn(requested bool) checkIn {
	in := m.workIn()
	in.Oldest, in.Skip = m.oldestPart(), map[string]choice.Aside{}
	for name, v := range m.vers {
		if (v.State == items.Bad || v.State == items.Refused) && !requested {
			in.Skip[name] = choice.Aside{State: v.State, Reason: v.Reason, Mark: v.SHA}
		}
	}
	return in
}

// take places the release c for its trial, unless an installed extension is
// named as one of its commands.
func take(ctx context.Context, in checkIn, c releases.Contents) (checkOut, error) {
	sha, words, err := place(ctx, in, c)
	if err != nil {
		out, err := choice.RefusedOr(c.Release, err)
		return checkOut{Out: out}, err
	}
	if names := in.Exts.Clashes(words); len(names) > 0 {
		return checkOut{Out: choice.Out{Version: c.Version, Outcome: coredecl.OutcomeWaiting, Reason: coredecl.ReasonExtension}, SHA: sha, Clashes: names}, nil
	}
	return checkOut{Out: choice.Out{Version: c.Version, Outcome: coredecl.OutcomeNewVersion}, SHA: sha}, nil
}

// exeSays is what an executable says of itself: its version and the first
// words of its commands, none for one that does not say them.
type exeSays struct {
	Version string   `json:"version"`
	Words   []string `json:"words"`
}

// readExe runs exe version --json, whose two fields every version of nestbox
// gives in the same place.
func readExe(ctx context.Context, clk clock.Clock, exe string) (exeSays, error) {
	// Ended.KillErr is left: the command starts nothing, and there is no log here.
	e, err := proc.Run(ctx, proc.Command{Path: exe, Args: []string{"version", "--json"},
		Stdout: proc.Output{Keep: proc.All}, Limit: versionRunTimeout, Clock: clk})
	if err == nil {
		err = e.Err()
	}
	if err != nil {
		return exeSays{}, fmt.Errorf("%s version --json: %w", exe, err)
	}
	var says exeSays
	if err := json.Unmarshal(e.Stdout, &says); err != nil {
		return exeSays{}, fmt.Errorf("%w: %s version --json: %w", errOtherVersion, exe, err)
	}
	return says, nil
}

// judgeClash opens the notice that version waits when names, installed extensions, are
// named as its commands, and closes one for another version, or every one when none are.
func (m *Part) judgeClash(version string, names []string) {
	key := version + " " + coredecl.ReasonExtension
	m.closeClash(func(e events.Event) bool { return len(names) == 0 || e.Key != key })
	if len(names) == 0 {
		return
	}
	of := strings.Join(names, ", ")
	m.c.Log().Warn("nestbox.check", codeWaiting.Name(), "a new nestbox has a command named as an installed extension", "version", version, "extension", of)
	m.c.Emit(codeWaiting, events.Occurrence{Key: key, Form: formName,
		Fields: map[string]string{"version": version, "extension": of, "reason": coredecl.ReasonExtension, "waits": "waits for " + of}})
}

// clashGone closes such a notice once none of the extensions that it names is installed;
// the next check then takes the version.
func (m *Part) clashGone() {
	installed := core.Extensions(m.c)
	m.closeClash(func(e events.Event) bool {
		return len(installed.Clashes(strings.Split(e.Fields["extension"], ", "))) == 0
	})
}

// closeClash closes the open notices of that sort that over names.
func (m *Part) closeClash(over func(events.Event) bool) {
	open, err := m.c.Events().Open(context.Background())
	if err != nil {
		m.c.Log().WarnErr("nestbox.check", logx.Code(err, "db_read"), "the open events could not be read")
		return
	}
	for _, e := range open {
		if e.Code == codeWaiting.Name() && e.Fields["reason"] == coredecl.ReasonExtension && over(e) {
			m.c.Resolve(codeWaiting, "", e.Key)
		}
	}
}

// place puts the executable of c at versions/nestbox/<version>/nestbox:
// fetched and verified into a fresh folder beside it, run once to read what
// it says of itself, then the folder renamed into place. It returns its
// SHA-256 and the first words of its commands. A version already placed is
// kept when it is the signed file and runs as that version.
func place(ctx context.Context, in checkIn, c releases.Contents) (sha string, words []string, err error) {
	defer func() {
		if errors.Is(err, syscall.ENOSPC) {
			err = logx.Code(err, switchlog.CodeNoSpace)
		}
	}()
	if err := in.afterSweep(ctx); err != nil {
		return "", nil, err
	}
	final, placed := in.lay.NestboxDir(c.Version), in.lay.NestboxExe(c.Version)
	if sum, err := fileSHA(placed); err == nil && sum == c.SHA {
		if says, err := runsAs(ctx, in, placed, c.Version); err == nil {
			return sum, says.Words, nil
		}
	}
	if err := os.MkdirAll(in.lay.NestboxVersions(), 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp(in.lay.NestboxVersions(), placing+c.Version+"-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", nil, err
	}
	exe := filepath.Join(tmp, "nestbox")
	sum, err := in.Src.Fetch(ctx, c, exe)
	if err != nil {
		return "", nil, err
	}
	says, err := runsAs(ctx, in, exe, c.Version)
	if err != nil {
		// Only a program that ran and named another version fails
		// verification; a slow or failed start is this host's and is
		// tried again.
		if errors.Is(err, errOtherVersion) {
			return "", nil, c.Unreadable()
		}
		return "", nil, err
	}
	// A folder left by an earlier try holds nothing that runs: nothing was
	// started from a version before it was recorded as placed.
	_ = os.RemoveAll(final)
	if err := os.Rename(tmp, final); err != nil {
		return "", nil, err
	}
	return sum, says.Words, nil
}

// afterSweep waits until a sweep that had begun before the check has ended, which may be
// deleting the version that is looked for here; none begins during the check. An install
// that keeps the lock for longer places a version itself: the check is made again later.
func (in checkIn) afterSweep(ctx context.Context) error {
	if err := fsx.EnsureDir(in.lay.NestboxVersions()); err != nil {
		return err
	}
	release, err := fsx.LockWithin(ctx, clock.Real(), in.lay.NestboxVersionsLock(), sweepWait)
	if err != nil {
		return fmt.Errorf("the versions of nestbox are being changed: %w", err)
	}
	release()
	return nil
}

// errOtherVersion is a new executable that ran and did not name the version
// it was published as.
var errOtherVersion = errors.New("the executable names another version")

// runsAs runs exe once and checks that it names the version want.
func runsAs(ctx context.Context, in checkIn, exe, want string) (exeSays, error) {
	says, err := in.readExe(ctx, in.clk, exe)
	if err == nil && says.Version != want {
		err = fmt.Errorf("%w: %s says %q, not %s", errOtherVersion, exe, says.Version, want)
	}
	return says, err
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkDone records a check's outcome and acts on it.
func (m *Part) checkDone(out checkOut, err error, requested bool) {
	if out.Outcome == coredecl.OutcomeNewVersion && out.Waiting != nil && (requested || m.asked != nil) {
		// Asked for while the lower release was fetched: update now takes
		// the highest one instead.
		m.placed(out.Version, out.SHA)
		out.Version, out.Outcome = "", ""
	}
	now := clock.Calendar(m.c.Now()) // the intervals of the checks are days
	m.st.LastCheck = now
	m.trialRefused = false
	if err != nil {
		m.st.Outcome, m.st.Reason = coredecl.OutcomeCheckFailed, coredecl.CheckFailure(err)
		if m.st.FailingSince.IsZero() {
			m.st.FailingSince = now
		}
		m.c.Log().WarnErr("nestbox.check", err, "the nestbox release check did not finish; tried again later",
			"kind", string(releases.KindOf(err)))
	} else {
		m.st.Outcome, m.st.Reason, m.st.Found = out.Outcome, out.Reason, out.Version
		m.st.LastSuccess, m.st.FailingSince = now, time.Time{}
		if out.Waiting != nil && out.Outcome != coredecl.OutcomeNewVersion {
			m.st.Outcome, m.st.Reason, m.st.Found = coredecl.OutcomeWaiting, coredecl.ReasonConversion, out.Waiting.Target.Version
		}
		m.c.Log().Info("nestbox.check", "nestbox release check", "outcome", m.st.Outcome, "reason", m.st.Reason, "version", m.st.Found)
	}
	switch {
	case out.Waiting != nil && m.off() && !requested && m.asked == nil: // turned off while it ran
	case out.Waiting != nil:
		m.conversionFound(out.Waiting)
	case err == nil && !(out.Outcome == coredecl.OutcomeRefused && releases.Compare(out.Version, m.st.Waiting) > 0):
		// A newer release that is refused does not take the place of the one
		// that waits.
		m.endWaiting()
	}
	asked := coredecl.UpdateArgs{}
	if m.asked != nil {
		asked, requested, m.asked = *m.asked, true, nil
	}
	if older := out.Outcome == coredecl.OutcomeUpToDate && out.Version != m.c.Version(); requested && out.Version != "" && out.Waiting == nil && !older &&
		out.Outcome != coredecl.OutcomeRefused && out.Outcome != coredecl.OutcomeBad && out.Outcome != coredecl.OutcomeWaiting {
		if err != nil {
			asked = coredecl.UpdateArgs{} // no update started for them
		}
		m.giveOpts(out.Version, asked, m.askedRun())
	}
	if err == nil && !m.platform() && !(requested && out.Waiting != nil) && (requested || !m.off()) { // no lower release was looked at then
		m.judgeClash(out.Version, out.Clashes)
	}
	if err == nil && out.Outcome != coredecl.OutcomeNewVersion {
		m.wardenWaits = "" // the version that waited is no longer the one to try
	}
	switch {
	case out.Refused != nil:
		m.refused(out.Refused)
	case out.Outcome == coredecl.OutcomeWaiting:
		// Kept placed, so that it is not fetched again, but not tried.
		m.placed(out.Version, out.SHA)
	case out.Outcome == coredecl.OutcomeNewVersion:
		retry := requested && m.vers[out.Version] != nil && m.vers[out.Version].State == items.Bad
		m.placed(out.Version, out.SHA)
		m.upgradeWarden(out.Version, retry)
	case requested && out.Outcome == coredecl.OutcomeUpToDate && out.Version == m.c.Version() &&
		m.vers[out.Version] != nil && m.vers[out.Version].State == items.Bad:
		// The running warden's own version failed as the keeper: update now
		// tries the keeper once more.
		m.placed(out.Version, "")
		m.keeperAsked, m.keeperRetry = false, true
		defer m.advance()
	}
	if requested && out.Waiting != nil {
		m.convert(out.Waiting)
	}
	if m.checkingRun() != nil && !m.checking {
		m.settleNone()
	}
	m.saveState()
	m.scheduleCheck()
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

// upgradeWarden asks the keeper to trial version as the warden. The exchange
// would end a login renewal or a backup under way with the warden that runs
// it: the version waits for their end then, and advance asks. So it does
// while a switch of versions is under way.
func (m *Part) upgradeWarden(v string, retry bool) {
	if m.c.Facts().RestartBlocked() || m.c.Facts().Switching() != nil {
		if m.wardenWaits != v {
			m.c.Log().Info("nestbox.upgrade", "a new warden waits for the end of a login renewal, a backup or a switch of versions", "version", v)
		}
		// A retry stays one: the version counts as placed since it was asked for.
		m.wardenRetry = retry || m.wardenRetry && m.wardenWaits == v
		m.wardenWaits = v
		return
	}
	m.wardenWaits = ""
	exe := m.c.Layout().NestboxExe(v)
	m.c.Log().Info("nestbox.upgrade", "asking the keeper to trial a new warden", "version", v)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeUpgradeWarden, Exe: exe, Version: v, Retry: retry,
		TrialTime: m.trialTime(v)}, func(r ipc.Message) {
		if r.Refused() {
			m.c.Log().Warn("nestbox.upgrade", "warden_refused", "the keeper refused the warden trial",
				"version", v, "code", r.Code, "error", r.Error)
			// The placed version is offered again by the next check, which
			// then comes sooner than the periodic one.
			m.trialRefused = true
			if r.Code == ipc.CodeBadVersion {
				m.setVersion(v, items.Bad, r.Error, "") // update now tries it once more
			}
			m.scheduleCheck()
		}
	})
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
