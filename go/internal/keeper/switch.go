package keeper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/switching"
)

// The keeper's part of a switch to another version of nestbox that its journal
// (switching.Journal) describes. Whoever asks for the switch writes the
// journal without a driver and has the warden send the message switch; the
// keeper takes itself in as the driver and goes through the stages:
//
//   - backup: the warden ends, and the target copies the data into a set;
//   - convert: each release on the way, then the target, converts the data;
//   - keeper: the services stop, and the target's keeper replaces this one in
//     the same process.
//
// The services run until the last of them. A stage that fails is followed by
// the way back: the data is put back from the set, the result written, and the
// known-good warden started again. The keeper itself neither opens the
// database nor converts: the target's own command does (switchcommand.go).
//
// The stages before the last run in a goroutine of their own (prepareSwitch),
// so the loop goes on supervising the services meanwhile. It and what it calls
// touch nothing of the loop's but what never changes: the configuration, the
// clocks, the process table and the log.
//
// The loop's interface: onSwitch for the request, switchStep at each turn,
// onSwitchEnd when the goroutine has ended, handOver once the data is ready.
// What a keeper that starts does with a switch it finds is in switchstart.go.

// switchConvertLimit is how long one command of a switch (the copy, or one
// release's conversion) may take before it is ended and the stage has failed.
const switchConvertLimit = 15 * time.Minute

// switchRun is a switch this keeper carries out while it runs.
type switchRun struct {
	to string
	j  *switching.Journal // the goroutine's own while it runs
	// ready says that only the stage keeper is left: the loop hands over.
	ready bool
	// done gets how the goroutine ended (prepareSwitch); nil before it runs.
	done chan switchEnd
}

// switchEnd is how the stages before the hand-over ended.
type switchEnd int

const (
	switchStopped  switchEnd = iota // the keeper is stopping; the journal stays as it is
	switchReady                     // the process can be handed on
	switchReturned                  // a stage failed, and the data is as it was before
)

// stageError is why a stage failed, as the journal's result tells it.
type stageError struct{ code, detail string }

func (e *stageError) Error() string { return e.detail }

// failedAs is err as the failure of a stage with code.
func failedAs(code string, err error) error { return &stageError{code: code, detail: err.Error()} }

// onSwitch handles the message switch: the journal it names is checked and
// this keeper written into it as the driver before the answer goes. On a
// refusal, which carries a code, nothing was stopped or written; the one who
// asked writes the result. The loop then carries the switch out (switchStep).
func (k *keeper) onSwitch(m ipc.Message, ack func(error)) {
	log := k.log.WithCID(m.CID)
	j, err := k.acceptSwitch(m.Journal)
	if err != nil {
		log.WarnErr("keeper.switch", err, "The switch to another version is refused.", "journal", m.Journal)
		ack(err)
		return
	}
	ack(nil)
	k.sw = &switchRun{to: j.To, j: j, ready: j.Stage == switching.StageKeeper}
	log.Info("keeper.switch", "Switching to another version.", "id", j.ID, "caller", j.Caller, "switch_kind", j.Kind,
		"from", j.From, "to", j.To, "by_way", len(j.ByWay), "stage", j.Stage)
	if !k.ready() {
		k.endWarden() // no other starts before the switch has ended
	}
}

func (k *keeper) ready() bool { return k.sw != nil && k.sw.ready }

// acceptSwitch checks a request for a switch and takes this keeper in as the
// driver of its journal, with its first stage begun.
func (k *keeper) acceptSwitch(path string) (*switching.Journal, error) {
	if err := k.switchBusy(); err != nil {
		return nil, logx.Code(err, switching.CodeSwitchRunning)
	}
	want := k.cfg.Layout.SwitchJournal()
	if path != want {
		return nil, logx.Code(fmt.Errorf("the journal %q is not %s", path, want), switching.CodeNotRecorded)
	}
	j, err := switching.Read(want)
	switch {
	case err != nil:
		return nil, err
	case j == nil:
		return nil, logx.Code(fmt.Errorf("there is no journal %s", want), switching.CodeNotRecorded)
	case !j.Under():
		return nil, logx.Code(errors.New("the journal describes no switch of nestbox that is under way"), switching.CodeNotRecorded)
	case j.Driver != nil:
		return nil, logx.Code(fmt.Errorf("the switch %s has a driver already (pid %d)", j.ID, j.Driver.PID), switching.CodeSwitchRunning)
	case !slices.Contains(keeperStages, j.Stage) || !knownKind(j.Kind):
		return nil, logx.Code(fmt.Errorf("the journal is at the stage %q of the kind %q, which this keeper cannot begin with", j.Stage, j.Kind), switching.CodeNotRecorded)
	}
	versions := []string{j.To}
	if j.Stage != switching.StageKeeper {
		versions = append(slices.Clone(j.ByWay), j.To)
		// Without a usable name the data could not be put back.
		if _, err := switching.ReadSet(k.cfg.Layout, j.Set); err != nil && !errors.Is(err, switching.ErrNoList) {
			return nil, logx.Code(err, switching.CodeNotRecorded)
		}
	}
	for _, v := range versions {
		if err := k.checkTarget(v); err != nil {
			return nil, logx.Code(err, switching.CodeFileRefused)
		}
	}
	if err := k.driveFrom(j, j.Stage); err != nil {
		return nil, logx.Code(err, switching.CodeNotRecorded)
	}
	return j, nil
}

// switchBusy says why this keeper cannot begin a switch now, nil when it can.
func (k *keeper) switchBusy() error {
	switch t := k.trial(); {
	case k.shuttingDown:
		return errors.New("the keeper is shutting down")
	case k.sw != nil:
		return errSwitching(k.sw.to)
	case t != nil:
		return fmt.Errorf("a warden trial is running (%s, start %d of %d)", t.Version, t.Attempts, trialFailLimit)
	case k.onKeeperTrial():
		return errOnTrial(k.st.KeeperTrial)
	}
	return nil
}

// errSwitching is the refusal of an upgrade or of a second switch while this
// keeper carries one out.
func errSwitching(to string) error {
	return logx.Code(fmt.Errorf("a switch to version %s is under way", to), switching.CodeSwitchRunning)
}

// keeperStages are the stages the keeper carries out, in order.
var keeperStages = []string{switching.StageBackup, switching.StageConvert, switching.StageKeeper}

func knownKind(kind string) bool {
	return kind == switching.KindRolling || kind == switching.KindConversion || kind == switching.KindRestore
}

// checkTarget checks the executable of version v, which this keeper is about
// to run: at its own place and passing the file checks. The error's text
// begins with the check that failed.
func (k *keeper) checkTarget(v string) error {
	exe := k.cfg.Layout.NestboxExe(v)
	err := k.checkVersionPath(exe, v)
	if err == nil {
		_, err = k.checkVersionFile(exe, v)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", logx.CodeOf(err), err)
	}
	return nil
}

// takeSwitch makes this process the journal's driver, not yet written.
func (k *keeper) takeSwitch(j *switching.Journal) error {
	self, err := switching.Self(k.procs)
	if err != nil {
		return err
	}
	j.Driver = &self
	return nil
}

// driveFrom writes this process into the journal as its driver, at the
// beginning of stage.
func (k *keeper) driveFrom(j *switching.Journal, stage string) error {
	if err := k.takeSwitch(j); err != nil {
		return err
	}
	return k.beginStage(j, stage)
}

// beginStage writes that stage begins; a stage that cannot be written is not
// begun.
func (k *keeper) beginStage(j *switching.Journal, stage string) error {
	j.Begin(stage, k.clk.Now())
	return switching.Write(k.cfg.Layout.SwitchJournal(), j)
}

func (k *keeper) switchLog(j *switching.Journal) *logx.Logger {
	return k.log.WithCID(j.ID).With("to", j.To, "stage", j.Stage)
}

// switchStep carries the switch on at a turn of the loop: the stages before
// the hand-over begin once the warden has ended.
func (k *keeper) switchStep(ctx context.Context) {
	s := k.sw
	if s == nil || s.ready || s.done != nil || k.wardenExit != nil {
		return
	}
	done := make(chan switchEnd, 1)
	s.done = done
	go func() { done <- k.prepareSwitch(ctx, s.j) }()
}

// switchDone is the end of the switch's goroutine for the loop's select (nil
// when none runs).
func (k *keeper) switchDone() <-chan switchEnd {
	if k.sw == nil {
		return nil
	}
	return k.sw.done
}

// onSwitchEnd is the loop's turn after the stages before the hand-over.
func (k *keeper) onSwitchEnd(end switchEnd) {
	switch end {
	case switchReady:
		k.sw.ready = true
	case switchReturned:
		k.sw = nil
		k.wardenTries = 0
		k.startWarden()
	}
}

// stopSwitch waits, at the keeper's stop, until the switch's goroutine has
// ended its command (ctx has ended too).
func (k *keeper) stopSwitch() {
	if done := k.switchDone(); done != nil && !k.sw.ready {
		<-done
	}
}

// prepareSwitch goes from the journal's stage, which has begun and has this
// process as its driver, to the point where the process can be handed on. A
// stage that failed, or that could not be written, is followed by the way back.
func (k *keeper) prepareSwitch(ctx context.Context, j *switching.Journal) switchEnd {
	for {
		k.switchLog(j).Info("keeper.switch.stage", "A stage of the switch begins.")
		err := k.runStage(ctx, j)
		if ctx.Err() != nil && err != nil {
			return switchStopped
		}
		if err != nil {
			return k.switchBack(ctx, j, err)
		}
		next := slices.Index(keeperStages, j.Stage) + 1
		if next == 0 || next == len(keeperStages) {
			return switchReady
		}
		if err := k.beginStage(j, keeperStages[next]); err != nil {
			return k.switchBack(ctx, j, failedAs(switching.CodeNotRecorded, err))
		}
	}
}

// runStage does what the journal's stage asks for; the stage keeper, and a
// start that is tried again, here only the check of the target's file, before
// anything stops.
func (k *keeper) runStage(ctx context.Context, j *switching.Journal) error {
	restore := j.Kind == switching.KindRestore
	switch j.Stage {
	case switching.StageBackup:
		if restore {
			return nil // the set is there already
		}
		return k.switchCommand(ctx, j, j.To, "backup")
	case switching.StageConvert:
		if restore {
			return k.putBack(ctx, j)
		}
		for _, v := range append(slices.Clone(j.ByWay), j.To) {
			if err := k.switchCommand(ctx, j, v, "convert"); err != nil {
				return err
			}
		}
		return nil
	default:
		if err := k.checkTarget(j.To); err != nil {
			return failedAs(switching.CodeFileRefused, err)
		}
		return nil
	}
}

// switchBack is the way back after a stage that failed for cause: the data is
// put back, then the result written. The command of the stage has ended
// before. It does not depend on the journal: a result that cannot be written
// is logged, and the version before runs on its data all the same.
func (k *keeper) switchBack(ctx context.Context, j *switching.Journal, cause error) switchEnd {
	log := k.switchLog(j)
	why := &stageError{code: switching.CodeConvertFailed, detail: cause.Error()}
	errors.As(cause, &why)
	log.Warn("keeper.switch.fail", why.code, "The switch has failed; the version before goes on with the data as it was.", "detail", why.detail)
	if err := k.putBack(ctx, j); err != nil {
		return switchStopped
	}
	k.endSwitch(j, switching.OutcomeReturned, why.code, why.detail)
	return switchReturned
}

// endSwitch writes how the switch ended.
func (k *keeper) endSwitch(j *switching.Journal, outcome, code, detail string) {
	j.End(outcome, code, detail, k.clk.Now())
	log := k.switchLog(j)
	if err := switching.Write(k.cfg.Layout.SwitchJournal(), j); err != nil {
		log.WarnErr("keeper.switch.result", err, "The result of the switch cannot be written.", "outcome", outcome)
		return
	}
	log.Info("keeper.switch.result", "The switch has ended.", "outcome", outcome, "result", code)
}

// putBack puts the data back as the journal's set holds it, and deletes a set
// that was not finished. It is tried again by the restart delays until it is
// done: no warden may start on data that is half back. An error means that
// ctx has ended.
func (k *keeper) putBack(ctx context.Context, j *switching.Journal) error {
	return k.underSwitchLock(ctx, j, func() error {
		if j.Set == "" {
			return nil // nothing was copied, so nothing was converted
		}
		err := switching.PutBack(k.cfg.Layout, j.Set)
		if errors.Is(err, switching.ErrNoList) {
			return switching.DeleteSet(k.cfg.Layout, j.Set)
		}
		return err
	})
}

// underSwitchLock calls do under the lock over the data: a command whose
// keeper is gone may still hold it, and is waited for. What fails is tried
// again by the restart delays until ctx ends, whose error it returns then.
func (k *keeper) underSwitchLock(ctx context.Context, j *switching.Journal, do func() error) error {
	for n := 0; ; n++ {
		release, err := switching.Lock(ctx, k.clk, k.cfg.Layout)
		if err == nil {
			err = do()
			release()
		}
		if err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		d := scaled(ipc.DefaultRestart().DelayFor(n), k.cfg.TimerScale)
		k.switchLog(j).WarnErr("keeper.switch.back", logx.Code(err, "put_back_failed"),
			"The data cannot be put back; no warden starts before it is, and it is tried again after a delay.", "set", j.Set, "delay", d)
		if err := clock.Sleep(ctx, k.clk, d); err != nil {
			return err
		}
	}
}

// handOver is the last stage of this keeper's part: every service and the
// warden are stopped as at a stop, which saves the state without a service in
// it for the target to read, bin/nestbox moves where install asked for the
// switch, and the target's keeper replaces this one in the same process. When
// that fails, the keeper returns an error, so the keeper role exits non-zero
// and the system service manager starts bin/nestbox. A stop asked for
// meanwhile wins: nothing is executed, and the next keeper finds the switch
// cut off.
func (k *keeper) handOver(ctx context.Context, j *switching.Journal) error {
	k.shutdown()
	log := k.switchLog(j)
	if ctx.Err() != nil {
		log.Info("keeper.switch", "Asked to stop during the switch: stopping, without starting the new version.")
		return nil
	}
	exe := k.cfg.Layout.NestboxExe(j.To)
	install, over := j.Caller == switching.CallerInstall, j.Stage == switching.StageDone
	if install && !over {
		if err := k.moveBin(exe); err != nil {
			err = fmt.Errorf("bin/nestbox cannot be moved to version %s: %w", j.To, err)
			k.switchBack(ctx, j, failedAs(switching.CodeStartFailed, err))
			return err
		}
	}
	log.Info("keeper.exec", "Replacing this keeper with the new version's.", "from", k.cfg.Version, "pid", os.Getpid(), "exe", exe)
	err := k.exec(exe)
	if err == nil {
		return nil // only a test's Exec returns
	}
	err = logx.Code(fmt.Errorf("starting the keeper of version %s: %w", j.To, err), "keeper_exec_failed")
	log.Error("keeper.exec", err, "Starting the new version's keeper failed; exiting, so that the system service manager starts bin/nestbox.")
	// Converted data stays for the keeper that starts next, which finds the
	// switch cut off; after an install that is the new version's. Where
	// neither holds, the switch ends here: the next keeper would only try the
	// same again, without end.
	if j.Kind != switching.KindConversion && !install && !over {
		k.endSwitch(j, switching.OutcomeReturned, switching.CodeStartFailed, err.Error())
	}
	return err
}

// moveBin points bin/nestbox, which the system service manager starts, at exe
// if it does not lead there. The link is replaced by renaming a new link over
// it, never removed first.
func (k *keeper) moveBin(exe string) error {
	target, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return err
	}
	bin := k.cfg.Layout.Bin()
	if now, err := filepath.EvalSymlinks(bin); err == nil && now == target {
		return nil
	}
	tmp := bin + ".new"
	_ = os.Remove(tmp)
	if err := os.Symlink(exe, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, bin); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	k.log.Info("keeper.bin", "bin/nestbox points at the new version.", "exe", exe)
	return nil
}
