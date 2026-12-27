package keeper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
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
// err: its process was to be handed on.
func (k *keeper) settleSwitch(ctx context.Context) (goOn bool, err error) {
	j, again, _ := k.findSwitch()
	if !again {
		return k.settleFound(ctx, j)
	}
	s := &switchRun{}
	s.work = func(ctx context.Context) (end switchEnd) { s.j, end = k.waitForSwitch(ctx); return end }
	k.starting, k.sw = true, s // settleFound once it has ended
	return true, nil
}

// settleFound settles the switch j that a keeper has found at its start, nil
// for none.
//
// The order of the cases matters: a switch that had reached done has
// succeeded, whatever became of its driver; at keeper and start the version
// switched to runs, and goes on with its start; only then does it count
// whether the data was being converted.
func (k *keeper) settleFound(ctx context.Context, j *switching.Journal) (goOn bool, err error) {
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
	case known && handedOn && !own && !dataTouched(j) && k.onTrial():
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

// dataTouched says whether a switch that was handed on may have changed the
// data already, so that this version's warden must not start on it.
func dataTouched(j *switching.Journal) bool {
	return j.Kind != switching.KindRolling && (j.Stage == switching.StageConvert || startStage(j.Stage))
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
		if startStage(j.Stage) || !knownStage(j.Stage) {
			if k.untilDone(ctx, j, func() error { return k.endOtherKeepers(ctx) }) != nil {
				return switchStopped
			}
		}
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

// otherKeeperState is what this version reads of run/keeper.json, the state
// file of later versions' keepers: the processes that keeper runs, its warden
// and the services.
type otherKeeperState struct {
	Processes []struct {
		PID  int    `json:"pid"`
		Run  string `json:"run"`
		PGID int    `json:"pgid"`
	} `json:"processes"`
}

// endOtherKeepers ends what a later version's keeper that is gone left
// running, before its data is taken back: each process that the pid and the
// name of the start both still name, with its group where leftoverTarget
// allows it (the warden is in the keeper's group, which this process may have
// kept). It returns once they are gone. Without the file nothing is ended.
func (k *keeper) endOtherKeepers(ctx context.Context) error {
	path := filepath.Join(filepath.Dir(k.cfg.Layout.KeeperState()), "keeper.json")
	b, ok, err := fsx.ReadIfExists(path)
	if !ok && err == nil {
		return nil
	}
	var st otherKeeperState
	if err == nil {
		err = json.Unmarshal(b, &st)
	}
	if err != nil {
		k.log.WarnErr("keeper.leftover", logx.Code(err, "state_unreadable"), "The state file of a later version's keeper is unreadable; nothing it names is ended.")
		return nil
	}
	var left []error
	for _, p := range st.Processes {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r := ProcRef{PID: p.PID, PGID: p.PGID}
		if !leftoverCandidate(r) || p.PID == os.Getpid() || p.Run == "" {
			continue
		}
		// Only a process table that names no such process says that it is
		// gone; one that cannot be asked says nothing.
		runs := func() (live proc.Info, still bool, err error) {
			live, err = k.procs.Get(p.PID)
			if errors.Is(err, proc.ErrNotFound) {
				return live, false, nil
			}
			return live, err != nil || !live.Ended && live.Run == p.Run, err
		}
		live, still, err := runs()
		if err != nil {
			left = append(left, err)
			continue
		}
		if !still {
			continue
		}
		target, group := leftoverTarget(r, live, syscall.Getpgrp())
		k.log.Info("keeper.leftover", "Ending a process left by a later version's keeper.", "pid", p.PID, "with_group", group)
		if group {
			_ = k.procs.KillGroup(target, syscall.SIGKILL)
		} else {
			_ = k.procs.Signal(target, syscall.SIGKILL)
		}
		groupGone := func() bool { return !group || errors.Is(syscall.Kill(-target, 0), syscall.ESRCH) }
		for deadline := k.os.Now().Add(groupGoneWait); (still || !groupGone()) && ctx.Err() == nil && k.os.Now().Before(deadline); _, still, _ = runs() {
			sleepOS(k.os, osPoll)
		}
		if still {
			left = append(left, fmt.Errorf("process %d of a later version's keeper does not end", p.PID))
		}
	}
	return logx.Code(errors.Join(left...), "leftover_runs")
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
	if err != nil {
		k.log.WarnErr("keeper.switch", err, "The switch that was handed on cannot be taken up; the next keeper that starts looks at it.")
		return
	}
	if !j.Under() || j.Driver != nil || !knownKind(j.Kind) || !knownStage(j.Stage) || j.Stage == switching.StageDone {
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
// warden's hello ends it (landSwitch). The warden is this keeper's own: the
// state file may name one of the version the switch came from, known-good or
// on trial, or a keeper on trial, that an update begun under this version left
// there.
func (k *keeper) startOfSwitch(j *switching.Journal) {
	v, own := k.versions(), k.ownWarden()
	v.KnownGood = &own
	if v.Trial != nil {
		k.log.Info("warden.trial", "The warden trial is from before the switch to this version; it is dropped.",
			"version", v.Trial.Version, "starts", v.Trial.Attempts, "of", trialFailLimit)
		v.Trial = nil
	}
	if t := k.st.KeeperTrial; t != nil && t.Version != own.Version {
		k.log.Info("keeper.trial", "The keeper trial is of another version than the one switched to; it is dropped.",
			"version", t.Version, "from", t.From, "attempts", t.Attempts)
		k.st.KeeperTrial = nil
	}
	k.save()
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

// findSwitch reads the journal at the keeper's start. It returns the switch to
// settle, nil when there is none: no journal, one that has ended, one of
// Claude Code alone, one that was cut off before it had changed anything, or
// one that is damaged, which is set aside. It says whether to look again
// instead: another process that still runs drives the switch, or, with an
// error, the journal cannot be read now.
func (k *keeper) findSwitch() (j *switching.Journal, again bool, err error) {
	j, err = switching.Read(k.cfg.Layout.SwitchJournal())
	switch {
	case errors.Is(err, switching.ErrDamaged):
		k.setJournalAside(err)
		return nil, false, nil
	case err != nil:
		return nil, true, err
	case !j.Under() || j.Stage == switching.StageFetch || j.Stage == switching.StageCheck:
		return nil, false, nil
	}
	return j, switching.DriverOf(k.procs, j.Driver) == switching.DriverRuns, nil
}

// waitForSwitch looks at the journal until findSwitch has an answer: often at
// one that another process drives, and by the restart delays at one that
// cannot be read, of which nobody knows whether it ever can (holdUp). No warden
// runs meanwhile, so nobody asks this keeper for health.
func (k *keeper) waitForSwitch(ctx context.Context) (*switching.Journal, switchEnd) {
	told := false
	for failed := 0; ; {
		j, again, err := k.findSwitch()
		if !again {
			return j, switchFound
		}
		d := switchLook
		if err != nil {
			k.holdUp()
			d = scaled(ipc.DefaultRestart().DelayFor(failed), k.cfg.TimerScale)
			failed++
			k.log.WarnErr("keeper.switch.found", err, "The switch's journal cannot be read now; no warden starts before it is, and it is tried again after a delay.", "delay", d)
		} else if failed = 0; !told {
			told = true
			k.switchLog(j).Info("keeper.switch.wait", "Another process drives a switch to another version; waiting for it to end.", "pid", j.Driver.PID)
		}
		if clock.Sleep(ctx, k.clk, d) != nil {
			return nil, switchStopped
		}
	}
}

// setJournalAside moves a journal that is damaged or of a later form out of the way, in place of an earlier one, and names the backup sets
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

// landSwitch ends a switch to this keeper's own version once a warden of that
// version has said hello.
func (k *keeper) landSwitch(hello ipc.Message) {
	j := k.landing
	if j == nil {
		return
	}
	if hello.Program != "warden" || hello.Version != j.To {
		k.switchLog(j).Warn("keeper.switch.done", "hello_not_counted", "A hello of another version does not end the switch.",
			"program", hello.Program, "hello_version", hello.Version)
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
	k.tellResult()
}

// knownStage says whether this version knows a stage; a switch in another one
// counts as one that converts the data.
func knownStage(stage string) bool {
	return slices.Contains(keeperStages, stage) || slices.Contains([]string{switching.StageFetch, switching.StageCheck,
		switching.StageWarden, switching.StageServices, switching.StageStart, switching.StageDone}, stage)
}
