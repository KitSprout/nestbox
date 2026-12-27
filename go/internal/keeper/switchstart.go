package keeper

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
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
// warden runs and anything reads the database. It says whether the keeper goes
// on: as usual, or first with the work it leaves in k.sw, which the loop
// carries out before the usual start (startUsual). If not, the keeper returns
// err: it was asked to stop, or its process was to be handed on.
//
// The order of the cases matters: a switch that had reached done has
// succeeded, whatever became of its driver; at keeper and start the version
// switched to runs, and goes on with its start; only then does it count
// whether the data was being converted.
func (k *keeper) settleSwitch(ctx context.Context) (goOn bool, err error) {
	j, err := k.waitForDriver(ctx)
	if err != nil {
		return false, nil // asked to stop
	}
	if j == nil {
		return true, nil
	}
	log := k.switchLog(j)
	handedOn, own := j.Driver == nil, j.To == k.cfg.Version
	log.Info("keeper.switch.found", "A switch to another version has not ended.", "id", j.ID, "caller", j.Caller, "switch_kind", j.Kind,
		"handed_on", handedOn, "running", k.cfg.Version)
	if err := k.takeSwitch(j); err != nil {
		log.WarnErr("keeper.switch.found", logx.Code(err, switching.CodeNotRecorded), "This keeper cannot name itself as the driver of the switch.")
	}
	known := knownStage(j.Stage) && knownKind(j.Kind)
	work := k.carryOn(j, handedOn)
	switch {
	case j.Stage == switching.StageDone:
		k.finishSwitch(j)
		if own {
			return true, nil
		}
		return false, k.handOver(ctx, j)
	case known && own && startStage(j.Stage):
		k.startOfSwitch(j)
		return true, nil
	case known && handedOn && k.onTrial():
		log.Info("keeper.switch.found", "A new warden or keeper is on trial; the switch begins when the trial is over.")
		k.handedOn = true // takeHandedOn
		return true, nil
	case !known || j.Kind == switching.KindConversion && !handedOn && !own:
		work = k.cutOff(j)
	}
	k.starting = true
	k.sw = &switchRun{to: j.To, j: j, work: work}
	return true, nil
}

// startStage says whether the version switched to runs at stage.
func startStage(stage string) bool {
	return stage == switching.StageKeeper || stage == switching.StageStart
}

// cutOff is the work after a switch that was cut off while its data was
// converted: the way back.
func (k *keeper) cutOff(j *switching.Journal) func(context.Context) switchEnd {
	return func(ctx context.Context) switchEnd {
		k.writeDriver(j)
		return k.switchBack(ctx, j, &stageError{code: switching.CodeCutOff})
	}
}

// writeDriver writes this keeper into the journal as the driver, so that a
// command that reads it sees the switch in hand while the data is put back.
// The work goes on without it.
func (k *keeper) writeDriver(j *switching.Journal) {
	if err := switching.Write(k.cfg.Layout.SwitchJournal(), j); err != nil {
		k.switchLog(j).WarnErr("keeper.switch.found", err, "This keeper cannot be written into the journal as the driver.")
	}
}

// carryOn is the work on a switch that was handed on, or cut off with nothing
// converted: from its stage to the hand-over. When the version switched to is
// this one, there is no other keeper to hand the process on to: what a set
// holds is put back, and this version starts.
func (k *keeper) carryOn(j *switching.Journal, handedOn bool) func(context.Context) switchEnd {
	own := j.To == k.cfg.Version
	return func(ctx context.Context) switchEnd {
		if own && (j.Stage == switching.StageBackup || j.Stage == switching.StageConvert) {
			k.writeDriver(j)
			if k.putBack(ctx, j) != nil {
				return switchStopped
			}
			return switchHere
		}
		if !handedOn { // a command of the driver that is gone ends first
			if k.underSwitchLock(ctx, j, func() error { return nil }) != nil {
				return switchStopped
			}
		}
		if err := k.begin(ctx, j, func() error { return k.goOnFrom(j) }); err != nil {
			if ctx.Err() != nil {
				return switchStopped
			}
			return k.switchBack(ctx, j, err)
		}
		end := k.prepareSwitch(ctx, j)
		if end == switchReady && own {
			return switchHere
		}
		return end
	}
}

// onTrial says whether the state holds a trial of a new warden, or this
// keeper's own that bin/nestbox does not name yet. Until such a trial is over
// no switch begins: a restart could start the version before on data that this
// one has converted.
func (k *keeper) onTrial() bool {
	return k.trial() != nil || k.onKeeperTrial() && !k.binIsOwn()
}

// takeHandedOn takes up, at a turn of the loop, the switch that the keeper left
// alone at its start, once the trial is over.
func (k *keeper) takeHandedOn() {
	if !k.handedOn || k.switchBusy() != nil {
		return
	}
	k.handedOn = false
	j, err := switching.Read(k.cfg.Layout.SwitchJournal())
	if err != nil || !j.Under() || j.Driver != nil || !knownKind(j.Kind) || !knownStage(j.Stage) || j.Stage == switching.StageDone {
		return // no longer the switch that was left
	}
	log := k.switchLog(j)
	if err := k.takeSwitch(j); err != nil {
		log.WarnErr("keeper.switch", logx.Code(err, switching.CodeNotRecorded), "This keeper cannot name itself as the driver of the switch.")
	}
	k.sw = &switchRun{to: j.To, j: j, work: k.carryOn(j, true)}
	log.Info("keeper.switch", "The trial is over; switching to another version.", "id", j.ID, "caller", j.Caller, "switch_kind", j.Kind)
	if k.wardenTimer != nil {
		k.wardenTimer.Stop()
		k.wardenTimer = nil
	}
	k.endWarden()
}

// startOfSwitch begins the start of the version switched to, this one; the
// warden's hello ends it (landSwitch).
func (k *keeper) startOfSwitch(j *switching.Journal) {
	if err := k.beginStage(j, switching.StageStart); err != nil {
		k.switchLog(j).WarnErr("keeper.switch.found", err, "The start of this version cannot be written into the journal.")
	}
	k.landing = j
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
			k.setJournalAside(err)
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

// setJournalAside moves a journal that cannot be read, damaged or of a later
// form, out of the way, in place of an earlier one, and names the backup sets
// that lie there: what they are for, no journal says any more.
func (k *keeper) setJournalAside(why error) {
	journal := k.cfg.Layout.SwitchJournal()
	aside := journal + ".unreadable"
	sets, _ := filepath.Glob(k.cfg.Layout.BackupSet("set-*"))
	for i := range sets {
		sets[i] = filepath.Base(sets[i])
	}
	k.log.WarnErr("keeper.switch.found", why, "The switch's journal cannot be read; it is moved aside, and nestbox starts as usual.",
		"aside", aside, "sets", strings.Join(sets, " "))
	err := os.RemoveAll(aside)
	if err == nil {
		err = os.Rename(journal, aside)
	}
	if err != nil {
		k.log.WarnErr("keeper.switch.found", logx.Code(err, "not_moved"), "The switch's journal cannot be moved aside.")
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
	k.untold = j
}

// knownStage says whether this version knows a stage; a switch in another one
// counts as one that converts the data.
func knownStage(stage string) bool {
	return slices.Contains(keeperStages, stage) || slices.Contains([]string{switching.StageFetch, switching.StageCheck,
		switching.StageWarden, switching.StageServices, switching.StageStart, switching.StageDone}, stage)
}
