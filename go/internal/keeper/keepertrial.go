package keeper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/logx"
)

// The keeper's trial of a new keeper. On upgrade_keeper the keeper records the
// trial, stops every service and the warden as at a stop, and replaces itself
// with the new version's executable (syscall.Exec: the same pid for the
// system service manager, which keeps starting bin/nestbox, the known-good keeper).
// The new keeper is healthy once it has answered the warden's health for
// knownGoodAfter; it says so in health_reply, and the warden then points
// bin/nestbox at it, which ends the trial. A new keeper that ends before it is
// healthy leaves its trial unfinished: the keeper bin/nestbox starts next
// counts the attempt, and after trialFailLimit failed ones puts the version on
// the bad list and leaves a nestbox_rolled_back record. The keeper never tries
// again by itself; the warden asks again.
//
// The loop's interface: settleKeeperTrial at the keeper's start (before the
// warden is chosen), startTrialWatchdog after it and stopTrialWatchdog at the
// stop, onUpgradeKeeper for the request, replaceSelf once one was accepted,
// keeperTrialHealth at each health request (and healthAnswered after its
// reply), keeperTrialInfo for hello and health_reply, and onKeeperTrial for
// the refusals meanwhile.

// keeperTrialHealthWithin is how long after its start a new keeper on trial may go
// without answering a health request before it ends itself, so the keeper
// bin/nestbox starts counts the attempt; on the keeper's clock, scaled by
// TimerScale. Folders are offline while a new keeper cannot run them, so it
// stays within the five minutes in which an offline folder is brought back.
//
//nestbox:fixed keeper_trial_health_within
const keeperTrialHealthWithin = 5 * time.Minute

// failKeeperEnded is why an attempt failed when nothing better is known: the
// new keeper ended (exit, crash, the warden's stuck-keeper rule, a reboot)
// before it was stable.
const failKeeperEnded = "ended before stable"

// keeperReplace is an accepted upgrade_keeper waiting for the loop to stop
// everything and exec (replaceSelf): prev is the trial record as it was
// before the request, put back if the keeper is asked to stop meanwhile.
type keeperReplace struct {
	prev *statefile.KeeperTrial
}

// onKeeperTrial says whether this keeper is the new keeper of the trial in
// the state, unfinished or stable: its trial is over only when bin/nestbox
// points at it and the record is cleared, and until then it refuses
// upgrade_keeper and upgrade_warden, so trials never chain or mix.
func (k *keeper) onKeeperTrial() bool {
	t := k.st.KeeperTrial
	return t != nil && t.Version == k.cfg.Version
}

// errOnTrial is the refusal of an upgrade while this keeper is on trial.
func errOnTrial(t *statefile.KeeperTrial) error {
	state := "not yet stable"
	if t.Stable {
		state = "stable"
	}
	return logx.Code(fmt.Errorf("this keeper is itself on trial (%s, attempt %d, %s) until bin/nestbox points at it", t.Version, t.Attempts, state), ipc.CodeKeeperOnTrial)
}

// keeperTrialInfo is the keeper trial for the warden (hello and
// health_reply), nil while the state holds none.
func (k *keeper) keeperTrialInfo() *ipc.KeeperTrial {
	t := k.st.KeeperTrial
	if t == nil {
		return nil
	}
	info := &ipc.KeeperTrial{Version: t.Version, Attempts: t.Attempts, Failures: len(t.Failures), Stable: t.Stable}
	if t.Version == k.cfg.Version && !t.Stable {
		from := k.healthFrom
		if from.IsZero() {
			from = k.clk.Now()
		}
		info.Ends = from.Add(scaled(trialTime(t.TrialTime), k.cfg.TimerScale))
	}
	return info
}

// binIsOwn says whether bin/nestbox, which the system service manager starts,
// resolves to this keeper's own executable.
func (k *keeper) binIsOwn() bool {
	r, err := filepath.EvalSymlinks(k.cfg.Layout.Bin())
	return err == nil && r == k.ownWarden().Exe
}

// isTrialExe says whether the trial's executable resolves to this keeper's
// own executable.
func (k *keeper) isTrialExe(t *statefile.KeeperTrial) bool {
	r, err := filepath.EvalSymlinks(t.Exe)
	return err == nil && r == k.ownWarden().Exe
}

// settleKeeperTrial reads the keeper trial in the state at the keeper's start,
// before the warden is chosen (the trial is part of the lineage):
//   - its executable is this keeper's but its version is not (the binary's
//     own version is not the one it was asked to try): the trial must not
//     fail open, so the mismatch is noted and an error returned, and the
//     keeper role exits non-zero; the keeper bin/nestbox starts next counts
//     the attempt;
//   - its version is this keeper's: this is the new keeper; the
//     trial is over if bin/nestbox already resolves to it;
//   - this keeper began it (its from): the new keeper ended. An unfinished
//     attempt not yet counted is counted, why as the ended keeper noted it or
//     "ended before stable"; the third failed one rolls back. A
//     stable attempt is not counted;
//   - neither: a trial of a third version, dropped and logged.
//
// A count whose save fails is still held in memory; the file keeps the
// attempt uncounted, so the next start counts it again, once per state
// written.
func (k *keeper) settleKeeperTrial() error {
	t := k.st.KeeperTrial
	if t == nil {
		return nil
	}
	own := k.cfg.Version
	if t.Version != own && k.isTrialExe(t) {
		t.Ended = fmt.Sprintf("version mismatch (%s is version %s)", t.Exe, own)
		k.save()
		err := fmt.Errorf("this keeper's executable is the keeper trial's %s, but its version is %s, not %s: version mismatch", t.Exe, own, t.Version)
		err = logx.Code(err, "version_mismatch")
		k.log.Error("keeper.trial", err, "Exiting, so that the system service manager starts bin/nestbox.")
		return err
	}
	switch {
	case t.Version == own:
		if k.binIsOwn() {
			k.keeperTrialOver()
			return nil
		}
		if t.Stable {
			k.log.Info("keeper.trial", "This keeper is the new keeper, healthy in its trial; bin/nestbox does not point at it yet.", "version", own, "attempt", t.Attempts)
			return nil
		}
		k.log.Info("keeper.trial", "This keeper is the new keeper on trial; healthy once it has answered the warden's health long enough.",
			"version", own, "attempt", t.Attempts, "failed_before", len(t.Failures), "healthy_after", scaled(trialTime(t.TrialTime), k.cfg.TimerScale))
	case t.From == own:
		if t.Stable {
			k.log.Info("keeper.trial", "The new keeper was healthy in its trial and ended before bin/nestbox pointed at it: not counted.", "version", t.Version, "attempt", t.Attempts)
			return nil
		}
		if len(t.Failures) >= t.Attempts {
			return nil // counted at an earlier start
		}
		why := t.Ended
		if why == "" {
			why = failKeeperEnded
		}
		t.Failures = append(t.Failures, why)
		t.Ended = ""
		k.log.Warn("keeper.trial.fail", "keeper_trial_ended", "The new keeper on trial ended before it was healthy; this keeper runs.",
			"version", t.Version, "attempt", t.Attempts, "failed", len(t.Failures), "of", trialFailLimit, "why", why, "running", own)
		if len(t.Failures) >= trialFailLimit {
			k.keeperRollBack()
			return nil
		}
		k.save()
	default:
		k.log.Info("keeper.trial", "A keeper trial of a third version is dropped.", "version", t.Version, "from", t.From, "attempts", t.Attempts,
			"failed", len(t.Failures), "running", own)
		k.st.KeeperTrial = nil
		k.save()
	}
	return nil
}

// keeperRollBack ends a new keeper's trial after its third failed attempt: the
// version goes on the one bad list, the trial is cleared, and one pending
// record is added (delivered at the next warden hello, then cleared: once).
// This keeper, the known-good one, simply runs on. If the save fails, this
// keeper still holds the bad list, the record and no trial in memory and
// writes them with its next save that succeeds; a keeper started before that
// finds the third attempt uncounted in the file and makes the rollback again.
func (k *keeper) keeperRollBack() {
	t := k.st.KeeperTrial
	if t == nil {
		return
	}
	v := k.versions()
	if !slices.Contains(v.Bad, t.Version) {
		v.Bad = append(v.Bad, t.Version)
	}
	k.st.KeeperTrial = nil
	detail := rollbackDetail("keeper", t.Version, k.cfg.Version, t.Failures, "attempts")
	k.st.PendingRecords = append(k.st.PendingRecords, ipc.Record{At: k.clk.Now(), Kind: ipc.RecordRolledBack, Version: t.Version, Detail: detail})
	k.save()
	k.log.Info("keeper.rollback", "The new keeper failed its trial; its version is on the bad list.", "version", t.Version, "detail", detail)
}

// keeperTrialOver ends this keeper's own trial: bin/nestbox resolves to it.
// The known-good warden it started through the trial's lineage stays the
// known-good one, now recorded under this keeper's version: so a later warden
// start does not switch to this keeper's own executable without a warden trial
// (the reason a trial keeper starts the known-good warden, past the trial), and
// a keeper of the version before does not take it for its own (claimKnownGood).
func (k *keeper) keeperTrialOver() {
	t := k.st.KeeperTrial
	if t == nil {
		return
	}
	kg := k.versions().KnownGood
	held := kg != nil && k.ofLineage(*kg)
	k.st.KeeperTrial = nil
	if held {
		kg.Keeper = k.cfg.Version
	}
	k.save()
	k.log.Info("keeper.trial.over", "bin/nestbox points at this keeper: its trial is over.", "version", k.cfg.Version, "attempt", t.Attempts)
}

// startTrialWatchdog runs at the start of a new keeper whose trial is not
// stable: if it has answered no health request within 5 minutes of its start
// (scaled), it logs why and exits non-zero (Config.Exit), so the system
// service manager starts bin/nestbox and that keeper counts the attempt. It runs in its
// own goroutine with its own timer and reads only the healthAnswered mark, so a
// loop that hangs is covered too; it never writes the state file. A new keeper
// that has answered health is left to the stable rule and the warden's
// stuck-keeper rule.
func (k *keeper) startTrialWatchdog() {
	t := k.st.KeeperTrial
	if t == nil || t.Version != k.cfg.Version || t.Stable {
		return
	}
	k.watchHealth(t.Version, t.Attempts)
}

// watchHealth ends a new keeper of version ver that has answered no health in
// time: startTrialWatchdog's, and that of the start check of a switch
// (switchstart.go).
func (k *keeper) watchHealth(ver string, attempt int) {
	k.stopTrialWatchdog()
	d := scaled(keeperTrialHealthWithin, k.cfg.TimerScale)
	timer := k.clk.NewTimer(d)
	stop := make(chan struct{})
	k.watchdogStop = stop
	exit := k.cfg.Exit
	if exit == nil {
		exit = os.Exit
	}
	go func() {
		select {
		case <-stop:
			timer.Stop()
			return
		case <-timer.C():
		}
		select {
		case <-stop: // stopping already
			return
		default:
		}
		if k.healthAnswered.Load() {
			k.log.Info("keeper.trial.watchdog", "The new keeper on trial answered health in time.", "version", ver, "within", d)
			return
		}
		k.log.Warn("keeper.trial.watchdog", "no_health", "The new keeper on trial answered no health in time: exiting, so that the system service manager starts bin/nestbox.",
			"version", ver, "within", d, "attempt", attempt)
		// Its services do not stay behind: not every system service manager ends
		// them, and the keeper that starts next may be of a version that does not
		// know them.
		for _, pgid := range k.groups.end(func(pgid int) { _ = k.procs.KillGroup(pgid, syscall.SIGKILL) }) {
			waitGroupGone(k.os, pgid, groupGoneWait)
		}
		exit(1)
	}()
}

// stopTrialWatchdog ends the watchdog, if one runs (the keeper is stopping).
func (k *keeper) stopTrialWatchdog() {
	if k.watchdogStop != nil {
		close(k.watchdogStop)
		k.watchdogStop = nil
	}
}

// keeperTrialHealth is the keeper trial's part of each health request, before
// the reply. On the new keeper: bin/nestbox resolving to it ends the trial;
// otherwise the first health it answers starts its trial time, and the first
// one it answers at least that time later (the keeper's clock and
// TimerScale) makes the trial stable, saved and reported in that reply.
func (k *keeper) keeperTrialHealth() {
	t := k.st.KeeperTrial
	if t == nil || t.Version != k.cfg.Version {
		return
	}
	if k.binIsOwn() {
		k.keeperTrialOver()
		return
	}
	if t.Stable {
		return
	}
	now, stable := k.clk.Now(), scaled(trialTime(t.TrialTime), k.cfg.TimerScale)
	if k.healthFrom.IsZero() {
		k.healthFrom = now
		k.log.Info("keeper.trial.health", "The new keeper on trial answered its first health.", "version", t.Version, "healthy_after", stable)
		if stable > 0 {
			return
		}
	}
	if now.Sub(k.healthFrom) < stable {
		return
	}
	t.Stable = true
	k.save()
	k.log.Info("keeper.trial.healthy", "The new keeper on trial has answered health long enough: healthy; bin/nestbox may point at it now.",
		"version", t.Version, "after", stable, "attempt", t.Attempts)
}

// onUpgradeKeeper handles upgrade_keeper: after the checks the trial is saved,
// the attempt counted before anything runs, and only then the ack (ok) goes; a
// record that cannot be saved gets an ack error, with nothing stopped and the
// record as it was. The loop then stops everything and executes the new keeper
// (replaceSelf). A trial of the same version that is not stable goes on with
// its count; any other record (a stable trial, another version) gives way to a
// fresh count.
func (k *keeper) onUpgradeKeeper(m ipc.Message, ack func(error)) {
	log := k.log.WithCID(m.CID).With("version", m.Version, "exe", m.Exe)
	if m.Retry && !k.shuttingDown && !k.onKeeperTrial() && k.trial() == nil {
		k.forgetBad(m.Version)
	}
	if err := k.checkKeeperUpgrade(m.Exe, m.Version); err != nil {
		log.WarnErr("keeper.upgrade", err, "The keeper upgrade is refused.")
		ack(err)
		return
	}
	prev := k.st.KeeperTrial
	t := &statefile.KeeperTrial{Version: m.Version, TrialTime: m.TrialTime}
	goesOn := prev != nil && prev.Version == m.Version && !prev.Stable
	if goesOn {
		t.Attempts, t.Failures = prev.Attempts, slices.Clone(prev.Failures)
	}
	t.Exe, t.From, t.Start = m.Exe, k.cfg.Version, k.clk.Now()
	t.Attempts++
	k.st.KeeperTrial = t
	if err := statefile.Save(k.cfg.Layout.KeeperFile(), k.st); err != nil {
		k.st.KeeperTrial = prev
		err = logx.Code(fmt.Errorf("the trial record could not be saved: %w", err), ipc.CodeStateNotSaved)
		log.WarnErr("keeper.upgrade", err, "The keeper upgrade is refused.")
		ack(err)
		return
	}
	ack(nil)
	if prev != nil && !goesOn {
		log.Info("keeper.trial", "A new keeper trial; the previous one is dropped.", "previous", prev.Version, "attempts", prev.Attempts,
			"failed", len(prev.Failures), "healthy", prev.Stable)
	}
	k.replace = &keeperReplace{prev: prev}
	log.Info("keeper.upgrade", "Upgrading the keeper: stopping every service and the warden, then starting the new keeper in this process.",
		"from", k.cfg.Version, "attempt", t.Attempts)
}

// checkKeeperUpgrade checks an upgrade_keeper request before anything stops:
// refused while shutting down, while this keeper is itself on trial
// (unfinished or stable), while a warden trial is open; then the upgrade
// checks of the version and its file, with this keeper's own version and the bad
// list refused between them.
func (k *keeper) checkKeeperUpgrade(exe, version string) error {
	if k.shuttingDown {
		return logx.Code(errors.New("the keeper is shutting down"), ipc.CodeShuttingDown)
	}
	if k.onKeeperTrial() {
		return errOnTrial(k.st.KeeperTrial)
	}
	if t := k.trial(); t != nil {
		return logx.Code(fmt.Errorf("a warden trial is running (%s, start %d of %d)", t.Version, t.Attempts, trialFailLimit), ipc.CodeTrialRunning)
	}
	if err := versionfile.CheckPath(k.cfg.Layout, exe, version); err != nil {
		return err
	}
	if version == k.cfg.Version {
		return logx.Code(fmt.Errorf("version %s is this keeper's own version", version), ipc.CodeSameVersion)
	}
	if slices.Contains(k.bad(), version) {
		return logx.Code(fmt.Errorf("version %s is on the keeper's bad list", version), ipc.CodeBadVersion)
	}
	_, err := versionfile.Check(k.cfg.Layout, exe, version)
	return err
}

// replaceSelf runs after an accepted upgrade_keeper: every service is stopped
// and the warden ended as at a stop (shutdown), the state saved, the file
// checked once more, and the keeper replaced by the new one in this process:
// [exe, "keeper"] with the keeper's environment. If that fails, the keeper
// notes why in the trial and returns an error, so the keeper role exits
// non-zero and the system service manager starts bin/nestbox, which counts the
// attempt like any other. A stop asked for meanwhile (SIGTERM, ctx) wins: the
// trial is put back as it was and nothing is executed.
func (k *keeper) replaceSelf(ctx context.Context) error {
	r := k.replace
	k.replace = nil
	k.shutdown()
	t := k.st.KeeperTrial
	if ctx.Err() != nil || t == nil {
		if r != nil {
			k.st.KeeperTrial = r.prev
		}
		k.save()
		k.log.Info("keeper.upgrade", "Asked to stop while upgrading the keeper: stopping, without starting the new keeper.")
		return nil
	}
	_, err := versionfile.Check(k.cfg.Layout, t.Exe, t.Version)
	if err == nil {
		k.log.Info("keeper.exec", "Replacing this keeper with the new keeper on trial.", "from", k.cfg.Version, "pid", os.Getpid(), "version", t.Version, "exe", t.Exe)
		if err = k.execKeeper(t.Exe); err == nil {
			return nil // only a test's Exec returns
		}
	}
	t.Ended = fmt.Sprintf("could not be started (%v)", err)
	k.save()
	err = logx.Code(fmt.Errorf("starting the new keeper %s: %w", t.Exe, err), "keeper_exec_failed")
	k.log.Error("keeper.exec", err, "Starting the new keeper on trial failed; exiting, so that the system service manager starts bin/nestbox.", "version", t.Version)
	return err
}
