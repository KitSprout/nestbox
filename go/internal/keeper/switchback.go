package keeper

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/statefile"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// returns says whether the version before runs again when j fails once the
// services have stopped; an install leaves the new version in place.
func returns(j *switchlog.Journal) bool {
	if j.Kind == switchlog.KindRestore {
		return false // the data of the version before is gone
	}
	if j.OnFailure == "" {
		return j.Caller != switchlog.CallerInstall
	}
	return j.OnFailure == switchlog.OnFailureReturn
}

// switchFailed is what follows a stage that failed, with err's code: until the
// services have stopped the version before goes on here; afterwards the process
// goes back to it, or the failure of an install is told.
func (k *keeper) switchFailed(err error) {
	s := k.sw.now
	k.sw.wait.clear()
	code, detail := logx.CodeOf(err), oneLine(err.Error())
	s.log.WarnErr("switch.fail", err, "A stage of the switch failed.", "stage", s.j.Stage)
	switch s.j.Stage {
	case switchlog.StageWarden, switchlog.StageServices:
		k.rollingFailed(code, detail)
		return
	case switchlog.StageBackup, switchlog.StageConvert:
		if s.j.Kind == switchlog.KindRestore && s.j.Stage == switchlog.StageConvert {
			// The data is that of the other version already: there is no way but on.
			k.again(func() { k.goTo(switchlog.StageKeeper) })
			return
		}
		k.returnHere(code, detail)
		return
	case switchlog.StageStart:
		k.noteFailure(code, detail)
	}
	if !returns(s.j) {
		k.stopTrialWatchdog()
		k.endSwitch(switchlog.OutcomeFailed, code, detail)
		k.tellSwitch()
		if k.wardenExit == nil && k.wardenTimer == nil {
			k.scheduleWarden()
		}
		return
	}
	if s.j.Stage == switchlog.StageStart && s.j.Trial.Attempts < attemptLimit(s.j) {
		k.leave = k.startAgain
		return
	}
	k.leave = func(ctx context.Context) error { return k.goBack(ctx, code, detail) }
}

// again tries do once more after the next of the restart delays.
func (k *keeper) again(do func()) {
	s := k.sw.now
	k.sw.wait.set(k.clk, k.retryDelay(s.tries), do)
	s.tries++
}

func (k *keeper) retryDelay(tries int) time.Duration {
	return scaled(ipc.DefaultRestart().DelayFor(tries), k.cfg.TimerScale)
}

// setBefore is the backup set that holds the data as the version before had
// it; none where the switch converts nothing, or puts a set back itself.
func setBefore(j *switchlog.Journal) string {
	if !j.Converts() {
		return ""
	}
	return j.Set
}

// returnHere ends the switch in this keeper, which is of the version before:
// the data is put back, the result is written, and then its warden starts.
func (k *keeper) returnHere(code, detail string) {
	if !k.usual {
		k.armWardenWait() // the services do not wait for the data
	}
	k.putBack(setBefore(k.sw.now.j), func() {
		k.endSwitch(switchlog.OutcomeReturned, code, detail)
		if !k.usual {
			k.startAsUsual()
			return
		}
		k.wardenTries = 0
		k.startWarden()
	})
}

// putBack puts the backup set back and then does what follows. While that
// fails no warden starts, since the data may be half of each version, and it is
// tried again; the services go on without one.
func (k *keeper) putBack(set string, then func()) {
	k.job(func(ctx context.Context) error { return k.putBackSet(ctx, set) }, func(err error) {
		if err != nil {
			k.notPutBack(err)
			k.again(func() { k.putBack(set, then) })
			return
		}
		k.sw.now.tries = 0
		then()
	})
}

func (k *keeper) notPutBack(err error) {
	k.sw.now.log.WarnErr("switch.put_back", logx.Code(err, "put_back_failed"), "The data could not be put back whole; no warden starts before it is.")
}

// putBackSet puts set back ("": nothing) under the lock, for which it waits: a
// command that still writes the data holds it until it has ended.
func (k *keeper) putBackSet(ctx context.Context, set string) error {
	log := k.log
	told := k.clk.AfterFunc(switchLockTold, func() {
		log.Warn("switch.lock", "switch_locked", "Waiting for the lock on the stored data, which a process still holds that works on it.", "path", k.cfg.Layout.SwitchLock())
	})
	release, err := switchlog.Lock(ctx, k.clk, k.cfg.Layout)
	told.Stop()
	if err != nil {
		return err
	}
	defer release()
	if set == "" {
		return nil
	}
	return switchlog.PutBack(k.cfg.Layout, set)
}

// endSwitch writes how the switch ended. A result that cannot be written keeps
// nothing waiting: the journal without it leads a later keeper to the same end.
func (k *keeper) endSwitch(outcome, code, detail string) {
	s := k.sw.now
	j := s.j.Clone()
	j.End(outcome, code, detail, k.clk.Now())
	s.log.Info("switch.end", "The switch ended.", "outcome", outcome, "stage", j.Stage, "why", code, "detail", detail)
	k.noteSwitch(switchlog.NoteEnd(k.cfg.Layout, k.clk, j))
	if outcome == switchlog.OutcomeReturned && j.Result.AgainstVersion() && j.Caller != switchlog.CallerInstall {
		if v := k.versions(); !slices.Contains(v.Bad, j.To) {
			v.Bad = append(v.Bad, j.To)
			k.save()
		}
	}
	k.sw.kept = j
	k.saveResult(0)
	k.switchEnded(j)
}

// switchEnded leaves the switch behind; the warden is told once.
func (k *keeper) switchEnded(j *switchlog.Journal) {
	k.sw.wait.clear()
	told := switchMessage(j)
	k.sw.now, k.sw.tell = nil, &told
}

// saveResult writes the journal kept with its result, unless another switch has
// begun since, and tries again later when that fails.
func (k *keeper) saveResult(tries int) {
	path, j := k.cfg.Layout.SwitchJournal(), k.sw.kept
	now, err := switchlog.Read(path)
	if err == nil && now != nil && now.ID != j.ID {
		k.sw.kept = nil
		return
	}
	if !switchlog.ForNow(err) && !errors.Is(err, switchlog.ErrNewer) { // else it may be another switch's
		err = switchlog.Write(path, j)
	}
	if err != nil {
		k.log.WithCID(j.ID).WarnErr("switch.journal", logx.Code(err, switchlog.CodeNotRecorded), "The result of the switch could not be written; it is tried again.")
		k.sw.save.set(k.clk, k.retryDelay(tries+1), func() { k.saveResult(tries + 1) })
		return
	}
	k.sw.kept = nil
	if tries > 0 { // the warden reads the journal when it is told, and it had no result then
		told := switchMessage(j)
		k.sw.tell = &told
		k.tellSwitch()
	}
}

// goBack ends a switch that failed once the services had stopped, in the new
// version's keeper: everything of it stops, the data is put back, the result is
// written, and the process goes back to the keeper that bin/nestbox names. Where
// the data cannot be put back at once, the process goes back without a result:
// that keeper finds the switch, starts the services without a warden and goes
// on trying, while here nothing could run.
func (k *keeper) goBack(ctx context.Context, code, detail string) error {
	s := k.sw.now
	k.st.Desired = k.fallback // the state of the version before
	k.stopAll()
	within, cancel := clock.WithTimeout(ctx, k.clk, switchLockTold)
	err := k.putBackSet(within, setBefore(s.j))
	cancel()
	if ctx.Err() != nil {
		return nil // the keeper that starts next puts it back, if it is not
	}
	if err != nil {
		k.notPutBack(err)
		if err := k.writeJournal(); err != nil { // the reason, for that keeper
			s.log.WarnErr("switch.journal", err, "Why the start failed could not be written into the journal.")
		}
		return k.backToBin(ctx, s.log)
	}
	k.endSwitch(switchlog.OutcomeReturned, code, detail)
	return k.backToBin(ctx, s.log)
}

// backToBin hands the process to the keeper that bin/nestbox names, unless the
// keeper was asked to stop meanwhile.
func (k *keeper) backToBin(ctx context.Context, log *logx.Logger) error {
	if ctx.Err() != nil {
		return nil
	}
	exe, err := k.binTarget()
	if err == nil {
		log.Info("keeper.exec", "Going back to the keeper that bin/nestbox names.", "pid", os.Getpid(), "exe", exe)
		if err = k.execKeeper(exe); err == nil {
			return nil // only a test's Exec returns
		}
	}
	err = logx.Code(fmt.Errorf("handing the process back to %s: %w", k.cfg.Layout.Bin(), err), "keeper_exec_failed")
	log.Error("keeper.exec", err, "The keeper that bin/nestbox names could not be started here; exiting, so that the system service manager starts it.")
	return err
}

// finishSwitch is the stage `done`, after the start check: the links and the
// result, tried again until both stand, since the switch has succeeded.
func (k *keeper) finishSwitch() {
	s := k.sw.now
	if s.j.Stage != switchlog.StageDone {
		if err := k.begin(switchlog.StageDone, nil); err != nil {
			if returns(s.j) {
				k.switchFailed(err)
				return
			}
			s.log.WarnErr("switch.done", err, "The end of the switch could not be written down; it is tried again.")
			k.again(k.finishSwitch)
			return
		}
	}
	if err := k.settleDone(); err != nil {
		s.log.WarnErr("switch.done", err, "The switch succeeded but could not be ended; it is tried again.")
		k.again(k.finishSwitch)
		return
	}
	k.forgetBad(s.j.To)
	k.switchEnded(s.j)
	k.tellSwitch()
}

// settleDone moves the links that do not name the new version yet, writes the
// result, and only then deletes what the version before needed: the sets of
// earlier conversions, and with the last one made beside a version that wrote
// them the state file of the first form and the services' files at their former
// place.
func (k *keeper) settleDone() error {
	s := k.sw.now
	bin, market := switchlog.MoveLinks(k.cfg.Layout, s.j.To)
	if bin != nil {
		return logx.Code(bin, "link_failed")
	}
	if market != nil {
		s.log.WarnErr("switch.links", logx.Code(market, "link_failed"), "The link of the plugin's marketplace could not be moved; the warden writes it at its start.")
	}
	j := s.j.Clone()
	j.End(switchlog.OutcomeDone, "", "", k.clk.Now())
	if err := switchlog.Write(k.cfg.Layout.SwitchJournal(), j); err != nil {
		return logx.Code(err, switchlog.CodeNotRecorded)
	}
	s.j = j
	k.stopTrialWatchdog()
	s.log.Info("switch.end", "The switch ended.", "outcome", j.Result.Outcome)
	k.noteSwitch(switchlog.NoteEnd(k.cfg.Layout, k.clk, j))
	if j.Kind != switchlog.KindConversion || j.Set == "" {
		return nil
	}
	err := switchlog.DropSets(k.cfg.Layout, j.Set)
	if !statefile.WroteOlder(j.From) {
		if rerr := os.Remove(k.cfg.Layout.KeeperState()); !errors.Is(rerr, fs.ErrNotExist) {
			err = errors.Join(err, rerr)
		}
		err = errors.Join(err, dropOlderServiceFiles(k.cfg.Layout))
	}
	if err != nil {
		s.log.WarnErr("switch.sweep", logx.Code(err, "sweep_failed"), "Not everything of earlier conversions could be deleted.")
	}
	return nil
}

// dropOlderServiceFiles deletes the services' settings files at their former
// place, and the folders that are empty then. It goes through no link, and what
// is not a file that nestbox made there stays, with the folder it lies in.
func dropOlderServiceFiles(lay layout.Layout) error {
	root := lay.OlderServiceFiles()
	if !realDir(filepath.Dir(root)) || !realDir(root) {
		return nil
	}
	folders, err := os.ReadDir(root)
	for _, f := range folders {
		if !f.IsDir() {
			continue
		}
		dir := filepath.Join(root, f.Name())
		files, rerr := os.ReadDir(dir)
		err = errors.Join(err, rerr)
		for _, e := range files {
			if e.Type().IsRegular() && olderServiceFile(e.Name()) {
				err = errors.Join(err, os.Remove(filepath.Join(dir, e.Name())))
			}
		}
		_ = os.Remove(dir) // one that still holds something stays
	}
	_ = os.Remove(root)
	return err
}

// olderServiceFile reports whether nestbox makes a file of this name in a
// service's folder: a settings file, or what is left of an interrupted write of
// one.
func olderServiceFile(name string) bool {
	for _, n := range []string{"settings.json", "settings.next.json", "settings.prev.json"} {
		if name == n || strings.HasPrefix(name, "."+n+".tmp-") {
			return true
		}
	}
	return false
}

// realDir reports whether path is a folder and no link to one.
func realDir(path string) bool {
	fi, err := os.Lstat(path)
	return err == nil && fi.IsDir()
}
