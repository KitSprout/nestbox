package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/stageclock"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/switchlog"
)

// settleWait is how long a keeper that runs has to take up a switch that was
// cut off, and how long uninstall --purge waits for the end of one.
//
//nestbox:fixed switch_settle_wait
const settleWait = 2 * time.Minute

// unreadForNow refuses a command while the journal cannot be read.
func unreadForNow(err error) error {
	return fmt.Errorf("nothing was changed: %w; make the file readable, then run the command again", err)
}

// ErrNotSettled is every error of a switch of versions that keeps uninstall
// from removing anything.
var ErrNotSettled = errors.New("the switch was not settled")

// notSettled says why the switch j was given up on, with the reason its last
// attempt failed for and, but for a purge, which deletes it, the log of whoever
// drives it.
func (st *state) notSettled(j *switchlog.Journal, why string) error {
	if j.Trial != nil && len(j.Trial.Failures) > 0 {
		last := j.Trial.Failures[len(j.Trial.Failures)-1]
		if last.Detail == "" {
			last.Detail = last.Code
		}
		why += " (" + strings.TrimRight(last.Detail, ". \n") + ")"
	}
	if !st.removal.Purge {
		log := st.cfg.Layout.KeeperLog()
		if keeper, err := stopping.KeeperRuns(st.cfg.Layout); err == nil && !keeper && j.Caller == switchlog.CallerInstall && st.driven(j) {
			log = st.cfg.Layout.InstallLog()
		}
		why += "; see " + st.tilde(log)
	}
	return logx.Code(fmt.Errorf("%w (to %s, %s): %s", ErrNotSettled, j.To, j.Stage, why), "not_settled")
}

// sayWait says once that the end of the switch j is waited for.
func (st *state) sayWait(j *switchlog.Journal) {
	if !st.saidWait {
		fmt.Fprintf(st.warn, "Waiting for the switch to nestbox %s to end (%s).\n", j.To, j.Stage)
	}
	st.saidWait = true
}

func (st *state) procs() proc.Proc {
	if st.cfg.Procs != nil {
		return st.cfg.Procs
	}
	return proc.System()
}

// ending is this install as its end is waited for.
func (st *state) ending() stopping.Install {
	return stopping.Install{Layout: st.cfg.Layout, Service: st.cfg.Platform.Running, Procs: st.procs(), Limit: st.cfg.StopWait, Warn: st.warn,
		Removed: st.removal != nil, EndDriver: st.removal != nil && st.removal.Purge}
}

// keeperProcs reads which processes the keeper's state names; without a state
// that can be read there are none: the keeper's lock and the service manager are
// still waited for.
func (st *state) keeperProcs() stopping.KeeperProcs {
	if st.cfg.KeeperProcs == nil {
		return stopping.KeeperProcs{}
	}
	return st.cfg.KeeperProcs()
}

// switchRuns is a switch of versions that another process drives.
type switchRuns struct{ j *switchlog.Journal }

func (e *switchRuns) Error() string {
	return fmt.Sprintf("a switch to nestbox %s is under way (%s)", e.j.To, e.j.Stage)
}

// settle ends a switch of versions that was cut off, by the rules that a keeper
// goes by when it starts, so that what follows finds the stored data whole and
// of one version. One that another process drives is refused with a
// *switchRuns, but for an install one that only waits for idle folders, whose place it
// takes (over), and one of the warden's that has changed nothing yet. One that nobody drives is left for settleWait to the keeper of a
// system service that runs; then that is stopped, and this process is the driver.
// rerun says that this program is the version in place, whose install has nothing
// else to do: a switch that nobody took, or that converts nothing, is then given
// back to be gone on with. Otherwise it is ended, since the caller's own takes
// its place.
func (st *state) settle(ctx context.Context, rerun bool) (goOn *switchlog.Journal, err error) {
	lay := st.cfg.Layout
	j, err := switchlog.Read(lay.SwitchJournal())
	if switchlog.ForNow(err) {
		return nil, unreadForNow(err)
	}
	if err != nil {
		// Damaged or of a later version: nothing can be settled by it. The
		// numbers of the stored forms keep this version from data it does not
		// read, and a copy that lies there stays.
		aside, sets, merr := switchlog.SetAside(lay)
		if merr != nil {
			return nil, errors.Join(err, merr)
		}
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, "journal_unreadable"), "the journal of the last switch cannot be read; it is moved aside, and the backup sets stay", "kept", aside,
			"sets", strings.Join(sets, " "))
		return nil, nil
	}
	if again, err := st.settleAside(ctx, j); err != nil {
		return nil, err
	} else if again {
		return st.settle(ctx, rerun)
	}
	if !j.UnderWay() {
		return nil, nil
	}
	if !st.driven(j) && j.Changed() {
		on, err := st.up(ctx)
		if err != nil {
			return nil, err
		}
		if on {
			if st.untaken.IsZero() {
				st.untaken = st.cfg.Clock.Now()
			}
			// A keeper that comes and goes has no more time than one that stays.
			_, taken, err := st.untilTaken(ctx, j, settleWait-st.cfg.Clock.Now().Sub(st.untaken))
			switch {
			case err != nil:
				return nil, err
			case taken:
				return st.settle(ctx, rerun)
			case !st.cfg.insideService():
				return st.settleStopped(ctx, rerun)
			}
		}
	}
	if st.driven(j) {
		if givesWay(j) {
			return nil, nil
		}
		if st.removal == nil && j.WaitsIdle() {
			st.over = &waiting{j: j}
			return nil, nil
		}
		runs := &switchRuns{j}
		return nil, &outcome.SwitchError{From: j.From, To: st.cfg.Version, Stage: switchlog.StageCheck, Code: switchlog.CodeRunning,
			Reason: runs.Error(), Runs: st.runs(), Err: runs}
	}
	if !j.Changed() {
		st.cancel(j)
		return nil, nil
	}
	if (j.Caller == switchlog.CallerInstall || j.WaitsIdle()) && !st.cfg.Platform.Supervised() {
		// Its install stopped the system service before its first stage, or an
		// install did that was to take the place of the update.
		on, err := st.up(ctx)
		if err != nil {
			return nil, err
		}
		st.leftDown = st.leftDown || !on
	}
	st.cfg.Log.Info("switch.settle", "a switch that was cut off is settled", "to", j.To, "stage", j.Stage)
	// Nobody took it, or its driver ended before it had copied anything: the
	// stored data was not touched.
	handedOn := j.Driver == nil
	untouched := j.Stage == switchlog.StageBackup && (handedOn || !fileExists(lay.BackupSet(j.Set)))
	// A keeper that starts meanwhile waits for this process.
	self := switchlog.Self(st.procs())
	j.Driver = &self
	if err := st.record(j); err != nil {
		st.cfg.Log.WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "the journal could not be written; the switch is settled all the same")
	}
	switch {
	case j.Stage == switchlog.StageDone:
		// It had succeeded; only the links and the result were missing.
		if err := st.program().MoveLinks(j.To); err != nil {
			return nil, err
		}
		j.End(switchlog.OutcomeDone, "", "", st.cfg.Clock.Now())
		if err := st.record(j); err != nil {
			return nil, err
		}
		if j.Kind == switchlog.KindConversion {
			if err := switchlog.DropSets(lay, j.Set); err != nil {
				st.cfg.Log.WarnErr("switch.sweep", logx.Code(err, "sweep_failed"), "not everything of earlier conversions could be deleted")
			}
		}
		return nil, nil
	case st.names(j):
		// The version is in place, and the keeper that starts goes on.
		return nil, st.leaveToKeeper(j)
	case j.Kind == switchlog.KindRestore && j.Stage != switchlog.StageBackup:
		// The copy may be put back in part: it is put back whole.
		if _, err := st.settleData(ctx, j); err != nil {
			return nil, err
		}
		if err := st.program().MoveLinks(j.To); err != nil {
			return nil, err
		}
		j.Begin(switchlog.StageKeeper, st.cfg.Clock.Now())
		return nil, st.leaveToKeeper(j)
	case j.Converts() && !untouched:
		return nil, st.takeSwitchBack(ctx, j)
	case rerun && j.Kind != switchlog.KindRestore && (handedOn || !j.Converts()) && fileExists(switchlog.Exe(lay, j.To)):
		return j, nil
	}
	j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", st.cfg.Clock.Now())
	st.putBefore(j.To)
	return nil, st.record(j)
}

// givesWay says whether the switch j is one of the warden's that has changed nothing yet:
// it fetches an update, or waits with it for the end of a job. It ends once the journal is
// another's.
func givesWay(j *switchlog.Journal) bool {
	return j.Caller != switchlog.CallerInstall && !j.Changed()
}

// settleStopped stops the system service, whose keeper does not take the switch
// up, and settles that then. For an uninstall, and where it fails, the system
// service runs again afterwards; an install starts it in its own time.
func (st *state) settleStopped(ctx context.Context, rerun bool) (goOn *switchlog.Journal, err error) {
	stopped, err := st.stopService(ctx)
	st.leftDown = stopped
	if err != nil {
		err = fmt.Errorf("stopping nestbox to settle a switch that was cut off: %w", err)
	} else {
		goOn, err = st.settle(ctx, rerun)
	}
	if !stopped || st.runs() || err == nil && st.removal == nil || err != nil && !readsJournal(st.standing().version) {
		return goOn, err
	}
	if serr := st.startUp(ctx); serr != nil {
		err = errors.Join(err, fmt.Errorf("the system service could not be started again: %w", serr))
	}
	return goOn, err
}

// driven says whether another process that still runs drives j. A journal that
// names this process is one of an earlier process with this pid.
func (st *state) driven(j *switchlog.Journal) bool {
	return j.DrivenBy(st.procs(), switchlog.Self(st.procs())) == switchlog.Running
}

func (st *state) leaveToKeeper(j *switchlog.Journal) error {
	j.Driver = nil
	st.pending = j.ID
	return st.record(j)
}

// settleData stops what of this install runs and puts the copy of the switch j
// back. It says whether the system service was stopped. Where that fails for an
// uninstall, which then ends, what it stopped runs again: a keeper that reads
// the journal tries it too.
func (st *state) settleData(ctx context.Context, j *switchlog.Journal) (stopped bool, err error) {
	if st.cfg.insideService() {
		return false, fmt.Errorf("a switch to nestbox %s was cut off and the stored data has to be put back, which stops this session; "+
			"run nestbox install in a terminal", j.To)
	}
	defer func() {
		if err == nil || !stopped || st.removal == nil || !readsJournal(st.standing().version) {
			return
		}
		if serr := st.startUp(ctx); serr != nil {
			err = fmt.Errorf("%w; the system service could not be started again: %v", err, serr)
		}
	}()
	if stopped, err = st.stopService(ctx); err != nil {
		return stopped, fmt.Errorf("stopping nestbox to put the stored data back: %w", err)
	}
	if err := st.putBack(ctx, j); err != nil {
		return stopped, fmt.Errorf("putting the stored data back after a switch to nestbox %s that was cut off: %w", j.To, err)
	}
	return stopped, nil
}

// takeSwitchBack puts the stored data back as it was before the switch j.
func (st *state) takeSwitchBack(ctx context.Context, j *switchlog.Journal) error {
	stopped, err := st.settleData(ctx, j)
	if err != nil {
		return err
	}
	j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", st.cfg.Clock.Now())
	if err := st.record(j); err != nil {
		return err
	}
	st.putBefore(j.To)
	fmt.Fprintf(st.warn, "A switch to nestbox %s was cut off; the stored data is as it was before it.\n", j.To)
	if !stopped {
		return nil
	}
	return st.startUp(ctx)
}

// goOn takes a switch that was cut off to its end, though this program is of
// the version before it.
func (st *state) goOn(ctx context.Context, j *switchlog.Journal, loaded bool) error {
	fmt.Fprintf(st.warn, "A switch to nestbox %s was cut off; it goes on.\n", j.To)
	st.report.From, st.report.Version = j.From, j.To
	st.said = map[string]bool{switchlog.StageCheck: true, switchlog.StageFetch: true}
	inside := st.cfg.insideService()
	st.beginHandOver(j.To)
	st.goingOn.Store(true)
	if j.Caller == switchlog.CallerInstall && !inside {
		j.Driver = nil // the one before is gone
		if err := st.drive(ctx, j); err != nil {
			return err
		}
		loaded = false // it was stopped
	} else if err := st.leaveToKeeper(j); err != nil {
		return err
	}
	return st.finish(ctx, j, loaded)
}

// finish starts the version of the switch j, or restarts the system service
// where it runs, follows the switch to its end and ends this install, whose
// program is that of the version before.
func (st *state) finish(ctx context.Context, j *switchlog.Journal, loaded bool) error {
	st.pending = ""
	if st.cfg.insideService() {
		if j.Result == nil {
			return st.leaveToRestart(ctx, j)
		}
		if err := st.restartApart(ctx); err != nil {
			return st.inPlace(j, switchlog.CodeStartFailed, err)
		}
		st.handedOn(j)
		return nil
	}
	begin := st.startUp
	if loaded {
		begin = func(ctx context.Context) error { return st.cfg.Platform.Restart(context.WithoutCancel(ctx)) }
	}
	if err := begin(ctx); err != nil {
		return st.inPlace(j, switchlog.CodeStartFailed, fmt.Errorf("the system service could not be started: %w", err))
	}
	st.byItself = false
	if err := st.follow(ctx, j.ID); err != nil {
		return err
	}
	st.report.Outcome = outcome.Installed
	st.report.Message = "nestbox " + j.To + " is installed."
	fmt.Fprintln(st.out, st.report.Message)
	return nil
}

// settleBeforeRemoval waits for a switch that runs, but not for one that only
// waits for idle folders, which ends with the services, and settles one that
// was cut off: the data that stays is of one version. changed says that one
// ended or was settled, after which the records can be others than before. The
// wait has an end: then, and where it cannot be settled, the error is an
// ErrNotSettled.
func (st *state) settleBeforeRemoval(ctx context.Context) (changed bool, err error) {
	clk := st.cfg.Clock
	var stage stageclock.Clock
	var install *switchlog.Journal // the switch as an install drove it
	var ended time.Time            // when that switch was seen to have ended
	for {
		j, _ := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if keeper, err := stopping.KeeperRuns(st.cfg.Layout); err == nil && !keeper && j.UnderWay() && st.driven(j) {
			install = j
		}
		_, err := st.settle(ctx, false)
		var runs *switchRuns
		switch {
		case errors.As(err, &runs):
		case err != nil && j.UnderWay() && ctx.Err() == nil && !switchlog.ForNow(err) && !errors.Is(err, ErrNotSettled):
			return changed, st.notSettled(j, err.Error())
		case err != nil:
			return changed, err
		default:
			now, _ := switchlog.Read(st.cfg.Layout.SwitchJournal())
			if install == nil || !st.driven(install) {
				return changed || !sameState(now, j), nil
			}
			// It goes on with its other steps, and writes what they did.
			if ended.IsZero() {
				ended = clk.Now()
			}
			if clk.Now().Sub(ended) >= stageclock.Limit {
				return changed, st.notSettled(install, fmt.Sprintf("the install that drove it (pid %d) has not ended within %s", install.Driver.PID,
					stopping.Seconds(stageclock.Limit)))
			}
			if err := clock.Sleep(ctx, clk, followPoll); err != nil {
				return changed, err
			}
			continue
		}
		if runs.j.WaitsIdle() {
			return changed, nil
		}
		st.sayWait(runs.j)
		changed = true
		if limit, over := stage.Over(runs.j, clk.Now()); over {
			return changed, st.notSettled(runs.j, "it did not get on within "+stopping.Seconds(limit))
		}
		if err := clock.Sleep(ctx, clk, followPoll); err != nil {
			return changed, err
		}
	}
}

// waitBeforePurge waits for the end of a switch that is at work on the stored
// data, at most settleWait from since on: that data goes too, and a switch that
// never ends, or a journal that cannot be read, must not keep nestbox on the
// host. The error then says so. A switch that was cut off is not settled where
// no system service runs whose keeper will do it.
func (st *state) waitBeforePurge(ctx context.Context, since time.Time) (changed bool, err error) {
	clk := st.cfg.Clock
	for {
		j, err := switchlog.Read(st.cfg.Layout.SwitchJournal())
		if switchlog.ForNow(err) {
			return changed, err
		}
		if err != nil || !j.Begun() || j.WaitsIdle() {
			return changed, nil
		}
		if !st.driven(j) {
			if on, err := st.up(ctx); err != nil || !on {
				return changed, nil // nobody will take it up
			}
		}
		st.sayWait(j)
		changed = true
		if clk.Now().Sub(since) >= settleWait {
			return changed, st.notSettled(j, "it did not end within "+stopping.Seconds(settleWait))
		}
		if err := clock.Sleep(ctx, clk, followPoll); err != nil {
			return changed, err
		}
	}
}
