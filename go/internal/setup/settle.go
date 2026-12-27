package setup

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/switchlog"
)

func (st *state) procs() proc.Proc {
	if st.cfg.Procs != nil {
		return st.cfg.Procs
	}
	return proc.System()
}

// ending is this install as its end is waited for.
func (st *state) ending() stopping.Install {
	return stopping.Install{Layout: st.cfg.Layout, Service: st.cfg.Platform.Running, Procs: st.procs(), Limit: st.cfg.StopWait, Warn: st.warn}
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
// *switchRuns. rerun says that this program is the version in place, whose
// install has nothing else to do: a switch that nobody took, or that converts
// nothing, is then given back to be gone on with. Otherwise it is ended, since
// the caller's own takes its place.
func (st *state) settle(ctx context.Context, rerun bool) (goOn *switchlog.Journal, err error) {
	lay := st.cfg.Layout
	j, err := switchlog.Read(lay.SwitchJournal())
	if switchlog.ForNow(err) {
		return nil, fmt.Errorf("nothing was changed: %w; make the file readable, then run the command again", err)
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
	if !j.UnderWay() {
		return nil, nil
	}
	keeper, err := stopping.KeeperRuns(lay)
	if err != nil {
		return nil, err
	}
	if keeper {
		// A keeper that has just started takes it.
		if j, err = st.untilTaken(ctx, j); err != nil {
			return nil, err
		}
		if !j.UnderWay() {
			return nil, nil
		}
	}
	// A journal that names this process is one of an earlier process with this
	// pid.
	if j.DrivenBy(st.procs(), switchlog.Self(st.procs())) == switchlog.Running {
		runs := &switchRuns{j}
		return nil, &SwitchError{From: j.From, To: st.cfg.Version, Stage: switchlog.StageCheck, Code: switchlog.CodeRunning,
			Reason: runs.Error(), Runs: st.runs(), err: runs}
	}
	if !j.Changed() {
		st.cancel(j)
		return nil, nil
	}
	if j.Caller == switchlog.CallerInstall && !st.cfg.Platform.Supervised() {
		// Its install stopped the system service before its first stage.
		on, err := st.up(ctx)
		if err != nil {
			return nil, err
		}
		st.leftDown = !on
	}
	st.cfg.Log.Info("switch.settle", "a switch that was cut off is settled", "to", j.To, "stage", j.Stage)
	// Nobody took it, or its driver ended before it had copied anything: the
	// stored data was not touched.
	untouched := j.Stage == switchlog.StageBackup && (j.Driver == nil || !fileExists(lay.BackupSet(j.Set)))
	switch {
	case j.Stage == switchlog.StageDone:
		// It had succeeded; only the links and the result were missing.
		if err := st.moveLinks(j.To); err != nil {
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
		if err := st.moveLinks(j.To); err != nil {
			return nil, err
		}
		j.Begin(switchlog.StageKeeper, st.cfg.Clock.Now())
		return nil, st.leaveToKeeper(j)
	case j.Converts() && !untouched:
		return nil, st.takeSwitchBack(ctx, j)
	case rerun && j.Kind != switchlog.KindRestore && (j.Driver == nil || !j.Converts()) && fileExists(switchlog.Exe(lay, j.To)):
		return j, nil
	}
	j.End(switchlog.OutcomeReturned, switchlog.CodeCutOff, "", st.cfg.Clock.Now())
	st.putBefore(j.To)
	return nil, st.record(j)
}

func (st *state) leaveToKeeper(j *switchlog.Journal) error {
	j.Driver = nil
	st.pending = j.ID
	return st.record(j)
}

// settleData stops what of this install runs and puts the copy of the switch j
// back. It says whether the system service was stopped.
func (st *state) settleData(ctx context.Context, j *switchlog.Journal) (stopped bool, err error) {
	if st.cfg.insideService() {
		return false, fmt.Errorf("a switch to nestbox %s was cut off and the stored data has to be put back, which stops this session; "+
			"run nestbox install in a terminal", j.To)
	}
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
	st.report.Outcome = OutcomeInstalled
	st.report.Message = "nestbox " + j.To + " is installed."
	fmt.Fprintln(st.out, st.report.Message)
	return nil
}

// settleBeforeRemoval waits for a switch that runs, but not for one that only
// waits for idle folders, which ends with the services, and settles one that
// was cut off: the data that stays is of one version.
func (st *state) settleBeforeRemoval(ctx context.Context) error {
	told := false
	for {
		_, err := st.settle(ctx, false)
		var runs *switchRuns
		if !errors.As(err, &runs) {
			return err
		}
		if w := runs.j.WaitingFor; w != nil && w.What == "idle" {
			return nil
		}
		if !told {
			fmt.Fprintf(st.warn, "Waiting for the switch to nestbox %s to end (%s).\n", runs.j.To, runs.j.Stage)
			told = true
		}
		if err := clock.Sleep(ctx, st.cfg.Clock, followPoll); err != nil {
			return err
		}
	}
}
