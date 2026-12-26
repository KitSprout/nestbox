package keeper

import (
	"context"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/logx"
	"nestbox/internal/switching"
)

// A switch to another version (switch.go) that a keeper finds at its start:
// handed on without a driver, cut off when its driver ended, still driven by
// another process, or come to this version. The loop's interface:
// settleSwitch at the keeper's start, before a warden runs, and landSwitch at
// the warden's hello.

// switchLook is how often a keeper that starts looks again at a switch that
// another process still drives.
const switchLook = time.Second

// settleSwitch goes, at the keeper's start, by the journal it finds, before a
// warden runs and anything reads the database. It says whether the keeper
// starts as usual; if not, the keeper returns err: it was asked to stop, or
// its process was to be handed on.
//
// The order of the cases matters: a switch that had reached done has
// succeeded, whatever became of its driver; a keeper of the version switched
// to goes on with the start; only then does it count whether the data was
// being converted.
func (k *keeper) settleSwitch(ctx context.Context) (usual bool, err error) {
	j, err := k.waitForDriver(ctx)
	if err != nil {
		return false, nil // asked to stop
	}
	if j == nil {
		return true, nil
	}
	log := k.switchLog(j)
	handedOn := j.Driver == nil
	log.Info("keeper.switch.found", "A switch to another version has not ended.", "id", j.ID, "caller", j.Caller, "switch_kind", j.Kind,
		"handed_on", handedOn, "running", k.cfg.Version)
	if err := k.takeSwitch(j); err != nil {
		log.WarnErr("keeper.switch.found", logx.Code(err, switching.CodeNotRecorded), "This keeper cannot name itself as the driver of the switch.")
	}
	known := knownStage(j.Stage) && knownKind(j.Kind)
	switch {
	case j.Stage == switching.StageDone:
		k.finishSwitch(j)
		if j.To == k.cfg.Version {
			return true, nil
		}
		return false, k.handOver(ctx, j)
	case j.To == k.cfg.Version:
		if err := k.beginStage(j, switching.StageStart); err != nil {
			log.WarnErr("keeper.switch.found", err, "The start of this version cannot be written into the journal.")
		}
		k.landing = j // ended by the warden's hello (landSwitch)
		return true, nil
	case !known || j.Kind == switching.KindConversion && !handedOn:
		// The driver is written first, so that a command that reads the
		// journal sees the switch in hand while the data is put back.
		if err := switching.Write(k.cfg.Layout.SwitchJournal(), j); err != nil {
			log.WarnErr("keeper.switch.found", err, "This keeper cannot be written into the journal as the driver.")
		}
		return k.switchBack(ctx, j, &stageError{code: switching.CodeCutOff}) == switchReturned, nil
	}
	if !handedOn { // a command of the driver that is gone ends first
		if err := k.underSwitchLock(ctx, j, func() error { return nil }); err != nil {
			return false, nil
		}
	}
	var end switchEnd
	if err := k.goOnFrom(j); err != nil {
		end = k.switchBack(ctx, j, failedAs(switching.CodeNotRecorded, err))
	} else {
		end = k.prepareSwitch(ctx, j)
	}
	if end == switchReady {
		return false, k.handOver(ctx, j)
	}
	return end == switchReturned, nil
}

// goOnFrom writes the stage from which a keeper that starts carries a switch
// on. No service runs at a keeper's start, so what comes before the stage
// keeper in a rolling switch has nothing left to do. A start that did not end
// stays a start: at the stage keeper the target would read this version's
// state file, which does not name the services it started since.
func (k *keeper) goOnFrom(j *switching.Journal) error {
	switch j.Stage {
	case switching.StageWarden, switching.StageServices:
		return k.beginStage(j, switching.StageKeeper)
	case switching.StageStart:
		return switching.Write(k.cfg.Layout.SwitchJournal(), j)
	}
	return k.beginStage(j, j.Stage)
}

// waitForDriver reads the journal at the keeper's start, and again while
// another process that still runs drives the switch. It returns the switch to
// settle, nil when there is none: no journal, one that has ended, one of
// Claude Code alone, or one that was cut off before it had changed anything.
// An error means that ctx has ended. No warden runs meanwhile, so nobody asks
// this keeper for health.
func (k *keeper) waitForDriver(ctx context.Context) (*switching.Journal, error) {
	for waits := false; ; waits = true {
		j, err := switching.Read(k.cfg.Layout.SwitchJournal())
		if err != nil {
			k.log.WarnErr("keeper.switch.found", err, "The switch's journal is unreadable; starting as usual.")
			return nil, nil
		}
		if !j.Under() || j.Stage == switching.StageFetch || j.Stage == switching.StageCheck {
			return nil, nil
		}
		if switching.DriverOf(k.procs, j.Driver) != switching.DriverRuns {
			return j, nil
		}
		if !waits {
			k.switchLog(j).Info("keeper.switch.wait", "Another process drives a switch to another version; waiting for it to end.", "pid", j.Driver.PID)
		}
		if err := clock.Sleep(ctx, k.clk, switchLook); err != nil {
			return nil, err
		}
	}
}

// landSwitch ends a switch to this keeper's own version once its warden has
// said hello.
func (k *keeper) landSwitch() {
	j := k.landing
	if j == nil {
		return
	}
	k.landing = nil
	if err := k.beginStage(j, switching.StageDone); err != nil {
		k.switchLog(j).WarnErr("keeper.switch.done", err, "The end of the switch cannot be written into the journal.")
	}
	k.finishSwitch(j)
}

// finishSwitch is what is left of a switch that has succeeded: bin/nestbox
// moves if it has not, then the result is written. Without the link there is
// no result, so the next keeper that starts does it again.
func (k *keeper) finishSwitch(j *switching.Journal) {
	if err := k.moveBin(k.cfg.Layout.NestboxExe(j.To)); err != nil {
		k.switchLog(j).WarnErr("keeper.bin", logx.Code(err, "bin_not_moved"), "bin/nestbox cannot be moved to the new version.")
		return
	}
	k.endSwitch(j, switching.OutcomeDone, "", "")
}

// knownStage says whether this version knows a stage; a switch in another one
// counts as one that converts the data.
func knownStage(stage string) bool {
	return slices.Contains(keeperStages, stage) || slices.Contains([]string{switching.StageFetch, switching.StageCheck,
		switching.StageWarden, switching.StageServices, switching.StageStart, switching.StageDone}, stage)
}
