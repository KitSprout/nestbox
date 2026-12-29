package selfupdate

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
	"nestbox/internal/core/installed"
	"nestbox/internal/events"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/switchlog"
)

// scheduleCheck arms the periodic check: one update.check_interval after
// the last one (at once when none ran), coredecl.ReleaseCheckRetry after a
// failed one, and no sooner than checkWait while one runs. In off mode nothing
// is armed.
func (m *Module) scheduleCheck() {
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
		if m.st.Outcome == outcomeFailed || m.trialRefused {
			if retry := m.st.LastCheck.Add(coredecl.ReleaseCheckRetry); retry.Before(at) {
				at = retry
			}
		}
	}
	if soon := m.c.Now().Add(checkWait); (m.checking || m.going() || m.resuming()) && at.Before(soon) {
		at = soon
	}
	m.checkTimer = m.c.At(at, core.Act, "selfupdate.periodic", func() {
		m.checkTimer = nil
		m.check(false)
	})
}

// checkIn is what a check's worker needs; checkOut what it found.
type checkIn struct {
	src     *releases.Source
	lay     layout.Layout
	exts    installed.Files // the installed extensions
	running string
	oldest  string            // the lowest version of a running part; "" when none is known
	skip    map[string]string // version -> its state, for refused and bad versions
	want    string            // the one version looked for; "" for the highest
	clk     clock.Clock
	readExe func(ctx context.Context, clk clock.Clock, exe string) (exeSays, error)
	checked func(ctx context.Context, clk clock.Clock, exe, dir string) ([]string, error)
}

type checkOut struct {
	// Version is the release taken by itself, with the services running, and
	// Outcome what became of it; both "" when only Waiting was found.
	Version, SHA, Outcome string
	Refused               *releases.RefusedError
	Clashes               []string // installed extensions named as one of its commands
	// Take is the release to take by itself, whose outcome is not known yet.
	Take *releases.Contents
	// Waiting is the highest release when it needs a conversion.
	Waiting *conversion
	// Gone: the version wanted is not on the site.
	Gone bool
}

// check asks the site for the highest release and places it when it is
// newer. requested is update now, which runs in either mode. Before the
// keeper has said what runs, the check waits for it: which release can be
// taken depends on the oldest part. None runs while a conversion is prepared,
// or while one that had begun is taken up again.
func (m *Module) check(requested bool) bool {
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
	core.Go(m.c, "selfupdate.check", 0, in, runCheck, func(out checkOut, err error) {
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
func (m *Module) afterAbandoned() {
	m.abandoned = false
	if r := m.checkingRun(); r != nil {
		r.own = m.check(true)
	} else {
		m.scheduleCheck()
	}
}

// found goes on once a check knows which releases there are. Update now takes
// the highest one by the update it needs, and no lower one beside it.
func (m *Module) found(in checkIn, out checkOut, err error, requested bool) {
	if out.Waiting != nil && (requested || m.asked != nil) {
		if out.Take != nil {
			out.Take, out.Version = nil, ""
		}
		if err != nil {
			m.c.Log().WarnErr("selfupdate.check", err, "a release below the one that update run takes could not be read", "taken", out.Waiting.Target.Version)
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
	core.Go(m.c, "selfupdate.take", 0, out, func(ctx context.Context, found checkOut) (checkOut, error) {
		out, err := take(ctx, in, *found.Take)
		out.Waiting = found.Waiting
		return out, err
	}, func(out checkOut, err error) {
		m.checking, m.taking = false, nil
		m.checkDone(out, err, requested)
	})
}

// workIn is what a worker of a conversion needs of the host.
func (m *Module) workIn() checkIn {
	return checkIn{src: m.src, lay: m.c.Layout(), exts: core.Extensions(m.c), running: m.c.Version(), clk: m.c.Clock(), readExe: m.readExe, checked: m.checked}
}

// checkIn is what a check's worker needs. Update now, requested, tries a
// version that failed its trial once more and reads a refused release anew.
func (m *Module) checkIn(requested bool) checkIn {
	in := m.workIn()
	in.oldest, in.skip = m.oldestPart(), map[string]string{}
	for name, v := range m.vers {
		if v.State != statePlaced && !requested {
			in.skip[name] = v.State
		}
	}
	return in
}

// refusedOr is the outcome of a release that failed verification; any other
// failure is the check's.
func refusedOr(r releases.Release, err error) (checkOut, error) {
	var ref *releases.RefusedError
	if errors.As(err, &ref) {
		return checkOut{Version: r.Version, Outcome: outcomeRefused, Refused: ref}, nil
	}
	return checkOut{Version: r.Version}, err
}

// take places the release c for its trial, unless an installed extension is
// named as one of its commands.
func take(ctx context.Context, in checkIn, c releases.Contents) (checkOut, error) {
	sha, words, err := place(ctx, in, c)
	if err != nil {
		return refusedOr(c.Release, err)
	}
	if names := in.exts.Clashes(words); len(names) > 0 {
		return checkOut{Version: c.Version, SHA: sha, Outcome: outcomeClash, Clashes: names}, nil
	}
	return checkOut{Version: c.Version, SHA: sha, Outcome: outcomeNew}, nil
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

// judgeClash opens extension_name_clash for version when names, installed
// extensions, are named as its commands, and closes it when none are.
func (m *Module) judgeClash(version string, names []string) {
	if len(names) == 0 {
		m.c.Resolve(codeNameClash, "", m.c.Host())
		return
	}
	m.c.Log().Warn("selfupdate.check", "extension_name_clash", "a new nestbox has a command named as an installed extension",
		"version", version, "extension", strings.Join(names, ", "))
	m.c.Emit(codeNameClash, events.Occurrence{Key: m.c.Host(),
		Fields: map[string]string{"version": version, "extension": strings.Join(names, ", ")}})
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
	final, placed := in.lay.NestboxDir(c.Version), in.lay.NestboxExe(c.Version)
	if sum, err := fileSHA(placed); err == nil && sum == c.SHA {
		if says, err := runsAs(ctx, in, placed, c.Version); err == nil {
			return sum, says.Words, nil
		}
	}
	if err := os.MkdirAll(in.lay.NestboxVersions(), 0o700); err != nil {
		return "", nil, err
	}
	tmp, err := os.MkdirTemp(in.lay.NestboxVersions(), ".placing-"+c.Version+"-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", nil, err
	}
	exe := filepath.Join(tmp, "nestbox")
	sum, err := in.src.Fetch(ctx, c, exe)
	if err != nil {
		return "", nil, err
	}
	says, err := runsAs(ctx, in, exe, c.Version)
	if err != nil {
		// Only a program that ran and named another version fails
		// verification; a slow or failed start is this host's and is
		// tried again.
		if errors.Is(err, errOtherVersion) {
			return "", nil, &releases.RefusedError{ID: c.ID, Version: c.Version, Reason: releases.RefusedUnreadable}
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
func (m *Module) checkDone(out checkOut, err error, requested bool) {
	if out.Outcome == outcomeNew && out.Waiting != nil && (requested || m.asked != nil) {
		// Asked for while the lower release was fetched: update now takes
		// the highest one instead.
		m.setVersion(out.Version, statePlaced, "", out.SHA)
		out.Version, out.Outcome = "", ""
	}
	now := clock.Calendar(m.c.Now()) // the intervals of the checks are days
	m.st.LastCheck = now
	m.trialRefused = false
	if err != nil {
		m.st.Outcome = outcomeFailed
		if m.st.FailingSince.IsZero() {
			m.st.FailingSince = now
		}
		m.c.Log().WarnErr("selfupdate.check", err, "the nestbox release check did not finish; tried again later",
			"kind", string(releases.KindOf(err)))
	} else {
		m.st.Outcome, m.st.LastSuccess, m.st.FailingSince = out.Outcome, now, time.Time{}
		m.st.Found = out.Version
		if out.Waiting != nil && out.Outcome != outcomeNew {
			m.st.Outcome, m.st.Found = outcomeWaiting, out.Waiting.Target.Version
		}
		m.c.Log().Info("selfupdate.check", "nestbox release check", "outcome", m.st.Outcome, "version", m.st.Found)
	}
	switch {
	case out.Waiting != nil && m.off() && !requested && m.asked == nil: // turned off while it ran
	case out.Waiting != nil:
		m.conversionFound(out.Waiting)
	case err == nil && !(out.Outcome == outcomeRefused && releases.Compare(out.Version, m.st.Waiting) > 0):
		// A newer release that is refused does not take the place of the one
		// that waits.
		m.endWaiting()
	}
	asked := coredecl.UpdateArgs{}
	if m.asked != nil {
		asked, requested, m.asked = *m.asked, true, nil
	}
	if older := out.Outcome == outcomeCurrent && out.Version != m.c.Version(); requested && out.Version != "" && out.Waiting == nil && !older &&
		out.Outcome != outcomeRefused && out.Outcome != outcomeBad && out.Outcome != outcomeClash {
		if err != nil {
			asked = coredecl.UpdateArgs{} // no update started for them
		}
		m.giveOpts(out.Version, asked)
	}
	if err == nil && !m.platform() && !(requested && out.Waiting != nil) { // no lower release was looked at then
		m.judgeClash(out.Version, out.Clashes)
	}
	if err == nil && out.Outcome != outcomeNew {
		m.wardenWaits = "" // the version that waited is no longer the one to try
	}
	switch {
	case out.Refused != nil:
		m.refused(out.Refused)
	case out.Outcome == outcomeClash:
		// Kept placed, so that it is not fetched again, but not tried.
		m.setVersion(out.Version, statePlaced, "", out.SHA)
	case out.Outcome == outcomeNew:
		retry := requested && m.vers[out.Version] != nil && m.vers[out.Version].State == stateBad
		m.setVersion(out.Version, statePlaced, "", out.SHA)
		m.upgradeWarden(out.Version, retry)
	case requested && out.Outcome == outcomeCurrent && out.Version == m.c.Version() &&
		m.vers[out.Version] != nil && m.vers[out.Version].State == stateBad:
		// The running warden's own version failed as the keeper: update now
		// tries the keeper once more.
		m.setVersion(out.Version, statePlaced, "", "")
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

// refused records a release that failed verification, once for each reason.
func (m *Module) refused(ref *releases.RefusedError) {
	if v := m.vers[ref.Version]; v != nil && v.State == stateRefused && v.Reason == ref.Reason {
		return
	}
	m.setVersion(ref.Version, stateRefused, ref.Reason, "")
	m.c.Emit(codeRefused, events.Occurrence{Key: ref.Version,
		Fields: map[string]string{"version": ref.Version, "reason": ref.Reason}})
}

// upgradeWarden asks the keeper to trial version as the warden. The exchange
// would end a login renewal or a backup under way with the warden that runs
// it: the version waits for their end then, and advance asks. So it does
// while a switch of versions is under way.
func (m *Module) upgradeWarden(v string, retry bool) {
	if m.c.Facts().RestartBlocked() || m.c.Facts().Switching() != nil {
		if m.wardenWaits != v {
			m.c.Log().Info("selfupdate.upgrade", "a new warden waits for the end of a login renewal, a backup or a switch of versions", "version", v)
		}
		// A retry stays one: the version counts as placed since it was asked for.
		m.wardenRetry = retry || m.wardenRetry && m.wardenWaits == v
		m.wardenWaits = v
		return
	}
	m.wardenWaits = ""
	exe := m.c.Layout().NestboxExe(v)
	m.c.Log().Info("selfupdate.upgrade", "asking the keeper to trial a new warden", "version", v)
	m.c.Services().Keeper(ipc.Message{Type: ipc.TypeUpgradeWarden, Exe: exe, Version: v, Retry: retry,
		TrialTime: m.trialTime(v)}, func(r ipc.Message) {
		if r.Refused() {
			m.c.Log().Warn("selfupdate.upgrade", "warden_refused", "the keeper refused the warden trial",
				"version", v, "code", r.Code, "error", r.Error)
			// The placed version is offered again by the next check, which
			// then comes sooner than the periodic one.
			m.trialRefused = true
			if r.Code == ipc.CodeBadVersion {
				m.setVersion(v, stateBad, r.Error, "") // update now tries it once more
			}
			m.scheduleCheck()
		}
	})
}

// judgeChecks opens one nestbox_check_failed for the host when no check
// succeeded for update.check_failed_after, and closes it after a success.
func (m *Module) judgeChecks() {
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
		m.warnTimer = m.c.At(m.failSince().Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())), core.Act, "selfupdate.checkwarn", m.judgeChecks)
	}
}

func (m *Module) failSince() time.Time {
	if !m.st.LastSuccess.IsZero() {
		return m.st.LastSuccess
	}
	return m.st.FailingSince
}

// checkWarning says whether checks have failed for check_failed_after; in
// off mode no check runs, so none has failed.
func (m *Module) checkWarning() bool {
	if m.off() || m.st.FailingSince.IsZero() {
		return false
	}
	return !m.c.Now().Before(m.failSince().Add(coredecl.KeyCheckFailedAfter.Get(m.c.Settings())))
}
