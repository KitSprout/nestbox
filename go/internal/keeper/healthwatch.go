package keeper

import (
	"os"
	"syscall"
	"time"

	"nestbox/internal/switchlog"
)

// newKeeperHealthWithin is how long after its start a new version's keeper may go
// without answering a health request before it ends itself, so that the keeper
// bin/nestbox names starts; on the keeper's clock, scaled by TimerScale. Folders are
// offline while a new keeper cannot run them, so it stays within the five minutes in
// which an offline folder is brought back.
//
//nestbox:fixed keeper_trial_health_within
const newKeeperHealthWithin = 5 * time.Minute

// noteWithin is how long the watch waits for its note in the journal to be written.
const noteWithin = 5 * time.Second

// watchHealth ends a new version's keeper of version ver that has answered no
// health within newKeeperHealthWithin of its start (Config.Exit): the system
// service manager then starts bin/nestbox, whose keeper counts the attempt. It runs
// in its own goroutine with its own timer and reads only the healthAnswered mark,
// so a loop that hangs is covered too; it never writes the state file. That the new version failed it notes in the
// journal as that stands on the disk, since the end of this keeper alone would be a cut. A keeper that
// has answered is left to the switch's own waits and the warden's rule for a stuck
// keeper.
func (k *keeper) watchHealth(ver string, attempt int) {
	k.stopHealthWatch()
	d := scaled(newKeeperHealthWithin, k.cfg.TimerScale)
	timer := k.clk.NewTimer(d)
	stop := make(chan struct{})
	k.healthWatch = stop
	exit := k.cfg.Exit
	if exit == nil {
		exit = os.Exit
	}
	go func() {
		var at time.Time
		select {
		case <-stop:
			timer.Stop()
			return
		case at = <-timer.C():
		}
		select {
		case <-stop: // stopping already
			return
		default:
		}
		if k.healthAnswered.Load() {
			k.log.Info("keeper.health_watch", "The new version's keeper answered health in time.", "version", ver, "within", d)
			return
		}
		k.log.Warn("keeper.health_watch", "no_health", "The new version's keeper answered no health in time: exiting, so that the system service manager starts bin/nestbox.",
			"version", ver, "within", d, "attempt", attempt)
		noted, late := make(chan struct{}), k.clk.NewTimer(noteWithin)
		go func() { // what hangs may be the disk
			defer close(noted)
			k.noteNoHealth(ver, d, at)
		}()
		select {
		case <-noted:
		case <-late.C():
		}
		// Its services do not stay behind: not every system service manager ends
		// them, and the keeper that starts next may be of a version that does not
		// know them.
		for _, pgid := range k.groups.end(func(pgid int) { _ = k.procs.KillGroup(pgid, syscall.SIGKILL) }) {
			waitGroupGone(k.os, pgid, groupGoneWait)
		}
		exit(1)
	}()
}

// noteNoHealth writes that the attempt under way failed, for the keeper that starts next.
func (k *keeper) noteNoHealth(ver string, within time.Duration, at time.Time) {
	path := k.cfg.Layout.SwitchJournal()
	j, err := switchlog.Read(path)
	if err != nil || !j.UnderWay() || j.Stage != switchlog.StageStart || j.To != ver || !openAttempt(j) {
		return
	}
	j.Trial.Failures = append(j.Trial.Failures, switchlog.Failure{Stage: j.Stage, At: switchlog.At(at), Code: switchlog.CodeStartFailed,
		Detail: "the keeper answered no health within " + spanText(within)})
	if err := switchlog.Write(path, j); err != nil {
		k.log.WarnErr("switch.journal", err, failureUnwritten)
	}
}

// stopHealthWatch ends the watch, if one runs.
func (k *keeper) stopHealthWatch() {
	if k.healthWatch != nil {
		close(k.healthWatch)
		k.healthWatch = nil
	}
}
