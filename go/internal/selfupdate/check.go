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
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/coredecl"
	"nestbox/internal/events"
	"nestbox/internal/extension"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
)

// scheduleCheck arms the periodic check: one update.check_interval after
// the last one (at once when none ran), releaseCheckRetry after a failed
// one, and no sooner than checkWait while one runs. In off mode nothing is
// armed.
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
			if retry := m.st.LastCheck.Add(releaseCheckRetry); retry.Before(at) {
				at = retry
			}
		}
	}
	if soon := m.c.Now().Add(checkWait); m.checking && at.Before(soon) {
		at = soon
	}
	m.checkTimer = m.c.At(at, core.Act, "selfupdate.periodic", func() {
		m.checkTimer = nil
		m.check(false)
	})
}

// checkIn is what a check's worker needs; checkOut what it found.
type checkIn struct {
	src       *releases.Source
	lay       layout.Layout
	running   string
	skip      map[string]string // version -> its state, for refused and bad versions
	clk       clock.Clock
	readVer   func(ctx context.Context, clk clock.Clock, exe, want string) error
	readWords func(ctx context.Context, clk clock.Clock, exe string) ([]string, error)
}

type checkOut struct {
	Version, SHA, Outcome string
	Refused               *releases.RefusedError
	Clashes               []string // installed extensions named as one of its commands
	NamesErr              error    // its command names could not be read; it is tried all the same
}

// check asks the site for the highest release and places it when it is
// newer. requested is update now, which runs in either mode.
func (m *Module) check(requested bool) bool {
	if m.src == nil || m.checking || m.platform() {
		if !requested {
			m.scheduleCheck()
		}
		return false
	}
	m.checking = true
	in := checkIn{src: m.src, lay: m.c.Layout(), running: m.c.Version(), skip: map[string]string{}, clk: m.c.Clock(),
		readVer: m.readVer, readWords: m.readWords}
	for name, v := range m.vers {
		// Update now tries a version that failed its trial once more.
		if v.State != statePlaced && !(requested && v.State == stateBad) {
			in.skip[name] = v.State
		}
	}
	core.Go(m.c, "selfupdate.check", 0, in, runCheck, func(out checkOut, err error) {
		m.checking = false
		m.checkDone(out, err, requested)
	})
	return true
}

// runCheck is the check's worker.
func runCheck(ctx context.Context, in checkIn) (checkOut, error) {
	r, err := in.src.Latest(ctx)
	var ref *releases.RefusedError
	switch {
	case errors.Is(err, releases.ErrNoRelease):
		return checkOut{Outcome: outcomeCurrent}, nil
	case errors.As(err, &ref):
		if in.skip[ref.Version] != "" {
			return checkOut{Version: ref.Version, Outcome: outcomeRefused}, nil
		}
		return checkOut{Version: ref.Version, Outcome: outcomeRefused, Refused: ref}, nil
	case err != nil:
		return checkOut{}, err
	}
	if releases.ValidVersion(in.running) && releases.Compare(r.Version, in.running) <= 0 {
		return checkOut{Version: r.Version, Outcome: outcomeCurrent}, nil
	}
	switch in.skip[r.Version] {
	case stateBad:
		return checkOut{Version: r.Version, Outcome: outcomeBad}, nil
	case stateRefused:
		return checkOut{Version: r.Version, Outcome: outcomeRefused}, nil
	}
	sha, err := place(ctx, in, r)
	if errors.As(err, &ref) {
		return checkOut{Version: r.Version, Outcome: outcomeRefused, Refused: ref}, nil
	}
	if err != nil {
		return checkOut{Version: r.Version}, err
	}
	names, err := clashes(ctx, in, in.lay.NestboxExe(r.Version))
	if err != nil { // tried as before: a version that cannot answer is rolled back by its trial
		return checkOut{Version: r.Version, SHA: sha, Outcome: outcomeNew, NamesErr: err}, nil
	}
	if len(names) > 0 {
		return checkOut{Version: r.Version, SHA: sha, Outcome: outcomeClash, Clashes: names}, nil
	}
	return checkOut{Version: r.Version, SHA: sha, Outcome: outcomeNew}, nil
}

// clashes are the installed extensions named as one of the commands of the
// executable exe; an error when its words cannot be read.
func clashes(ctx context.Context, in checkIn, exe string) ([]string, error) {
	words, err := in.readWords(ctx, in.clk, exe)
	if err != nil {
		return nil, err
	}
	return extension.Clashes(in.lay, words), nil
}

// readWords runs exe version --json and reads the first words of its
// commands.
func readWords(ctx context.Context, clk clock.Clock, exe string) ([]string, error) {
	ctx, cancel := clock.WithTimeout(ctx, clk, versionRunTimeout)
	defer cancel()
	var out []byte
	err := proc.RetryBusy(ctx, clk, func() error {
		var err error
		out, err = exec.CommandContext(ctx, exe, "version", "--json").Output()
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("%s version --json: %w", exe, err)
	}
	var v struct {
		Words []string `json:"words"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("%s version --json: %w", exe, err)
	}
	return v.Words, nil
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

// place puts r's executable at versions/nestbox/<version>/nestbox: fetched
// and verified into a fresh folder beside it, run once to read its version,
// then the folder renamed into place. A version already placed is kept.
func place(ctx context.Context, in checkIn, r releases.Release) (string, error) {
	final := in.lay.NestboxDir(r.Version)
	if sum, err := fileSHA(in.lay.NestboxExe(r.Version)); err == nil {
		// Kept only when it is the signed file and runs as that version.
		signed, err := in.src.Signed(ctx, r)
		if err != nil {
			return "", err
		}
		if sum == signed {
			if err := in.readVer(ctx, in.clk, in.lay.NestboxExe(r.Version), r.Version); err == nil {
				return sum, nil
			}
		}
	}
	if err := os.MkdirAll(in.lay.NestboxVersions(), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(in.lay.NestboxVersions(), ".placing-"+r.Version+"-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	if err := os.Chmod(tmp, 0o755); err != nil {
		return "", err
	}
	exe := filepath.Join(tmp, "nestbox")
	sum, err := in.src.Fetch(ctx, r, exe)
	if err != nil {
		return "", err
	}
	if err := in.readVer(ctx, in.clk, exe, r.Version); err != nil {
		// Only a program that ran and named another version fails
		// verification; a slow or failed start is this host's and is
		// tried again.
		if errors.Is(err, errOtherVersion) {
			return "", &releases.RefusedError{ID: r.ID, Version: r.Version, Reason: releases.RefusedUnreadable}
		}
		return "", err
	}
	// A folder left by an earlier try holds nothing that runs: nothing was
	// started from a version before it was recorded as placed.
	_ = os.RemoveAll(final)
	if err := os.Rename(tmp, final); err != nil {
		return "", err
	}
	return sum, nil
}

// errOtherVersion is a new executable that ran and did not name the version
// it was published as.
var errOtherVersion = errors.New("the executable names another version")

// readVersion runs exe version and checks that it names want.
func readVersion(ctx context.Context, clk clock.Clock, exe, want string) error {
	ctx, cancel := clock.WithTimeout(ctx, clk, versionRunTimeout)
	defer cancel()
	// The file was just written: a process another goroutine started at that
	// moment may still hold it open for writing.
	var out []byte
	err := proc.RetryBusy(ctx, clk, func() error {
		var err error
		out, err = exec.CommandContext(ctx, exe, "version").Output()
		return err
	})
	if err != nil {
		return fmt.Errorf("%s version: %w", exe, err)
	}
	// Only the program and its version count: what else the line says (a
	// switch under way) is for a person.
	got := strings.TrimSpace(string(out))
	if w := strings.Fields(got); len(w) < 2 || w[0] != "nestbox" || w[1] != want {
		return fmt.Errorf("%w: %s says %q, not nestbox %s", errOtherVersion, exe, got, want)
	}
	return nil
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
		m.c.Log().Info("selfupdate.check", "nestbox release check", "outcome", out.Outcome, "version", out.Version)
	}
	asked := coredecl.UpdateArgs{}
	if m.asked != nil {
		asked, requested, m.asked = *m.asked, true, nil
	}
	if older := out.Outcome == outcomeCurrent && out.Version != m.c.Version(); requested && out.Version != "" && !older &&
		out.Outcome != outcomeRefused && out.Outcome != outcomeBad && out.Outcome != outcomeClash {
		if err != nil {
			asked = coredecl.UpdateArgs{} // no update started for them
		}
		m.giveOpts(out.Version, asked)
	}
	if out.NamesErr != nil { // the event stays as it is
		m.c.Log().WarnErr("selfupdate.names", out.NamesErr, "the command names of a new nestbox could not be read; it is tried all the same",
			"version", out.Version)
	} else if err == nil && !m.platform() {
		m.judgeClash(out.Version, out.Clashes)
	}
	if err == nil && out.Outcome != outcomeNew {
		m.wardenWaits = "" // the version that waited is no longer the one to try
	}
	switch {
	case out.Refused != nil:
		m.setVersion(out.Version, stateRefused, out.Refused.Reason, "")
		m.c.Emit(codeRefused, events.Occurrence{Key: out.Version,
			Fields: map[string]string{"version": out.Version, "reason": out.Refused.Reason}})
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
	m.saveState()
	m.scheduleCheck()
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
		if r.Error != "" {
			m.c.Log().Warn("selfupdate.upgrade", "warden_refused", "the keeper refused the warden trial",
				"version", v, "error", r.Error)
			// The placed version is offered again by the next check, which
			// then comes sooner than the periodic one.
			m.trialRefused = true
			if strings.Contains(r.Error, "bad list") {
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
