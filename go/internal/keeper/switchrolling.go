package keeper

import (
	"errors"
	"fmt"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// The two stages that only an update without a conversion has, both in the
// keeper of the version before and with the services running:
//
//   - `warden`: the old warden ends and the new version's starts, until
//     attemptsUsed. It says its hello, and in an automatic update then
//     runs on for the trial's time. Each start is an attempt, written down
//     before it is made.
//   - `services`: that warden brings the services onto the new version and says
//     when that is over (switch_proceed), which can take days in an automatic
//     update. The first service may be judged here (switch_canary).
//
// What fails in either brings the known-good warden back, which bin/nestbox
// still names; the services never stop for it.
//
// The time of a trial is waited for twice in an automatic update: here for the
// warden, and in the stage `start` for the new keeper (keepsAnswering).

// stabilityWait is how long the new version must run well before an automatic
// update goes on; none in any other switch.
func stabilityWait(j *switchlog.Journal) time.Duration {
	if j.Caller != switchlog.CallerAutomatic || j.Trial == nil {
		return 0
	}
	return max(time.Duration(j.Trial.Seconds)*time.Second, 0)
}

// inServices says whether the switch is in its stage `services`, and not on the
// way back from there with the warden about to end.
func (k *keeper) inServices() bool {
	s := k.sw.now
	return s != nil && s.j.Stage == switchlog.StageServices && s.next == nil
}

// tryNewWarden makes an attempt at the stage `warden`, once no warden runs.
func (k *keeper) tryNewWarden() {
	if err := k.countAttempt(); err != nil {
		k.switchFailed(err) // not counted, it could be made without end
		return
	}
	k.tellSwitch()
	k.launchNewWarden()
}

// launchNewWarden starts the new version's warden, whose file is checked once
// more, and waits for its hello.
func (k *keeper) launchNewWarden() {
	s := k.sw.now
	s.fresh, s.hello = true, false
	exe, err := k.newWardenFile()
	if err != nil {
		k.switchFailed(err)
		return
	}
	pid, err := k.launchWarden(exe)
	if err != nil {
		k.startFailed(fmt.Errorf("the warden could not be started: %w", err))
		return
	}
	s.log.Info("switch.warden", "A start of the new version's warden; waiting for its hello.", "pid", pid, "attempt", s.j.Trial.Attempts)
	k.awaitHello()
}

// newWardenFile is the new version's executable; one that fails its check is
// also noted for the next warden.
func (k *keeper) newWardenFile() (string, error) {
	to := k.sw.now.j.To
	exe, err := versionfile.Check(k.cfg.Layout, k.cfg.Layout.NestboxExe(to), to)
	if err != nil {
		k.refuseWardenFile(to, err, "The new version's warden fails its file check; it is not started.")
		return "", logx.Code(fmt.Errorf("the executable of version %s is refused: %s: %w", to, logx.CodeOf(err), err), switchlog.CodeFileRefused)
	}
	return exe, nil
}

// newWardenGreeted follows the hello of the new version's warden in the stage
// `warden`.
func (k *keeper) newWardenGreeted() {
	s := k.sw.now
	wait := scaled(stabilityWait(s.j), k.cfg.TimerScale)
	if wait <= 0 {
		k.toServices()
		return
	}
	left := max(wait-k.clk.Now().Sub(k.wardenStart), 0)
	k.sw.wait.set(k.clk, left, k.toServices)
	k.trialEnds(k.clk.Now().Add(left))
}

// trialEnds notes when the trial's time is over and tells the warden.
func (k *keeper) trialEnds(at time.Time) {
	end := switchlog.At(at)
	trialOfSwitch(k.sw.now.j).EndsAt = &end
	k.noteJournal("The end of the trial could not be written into the journal.")
	k.tellSwitch()
}

// failureUnwritten: the keeper that starts next takes the attempt for one that was cut off.
const failureUnwritten = "The failed attempt could not be written into the journal."

// noteJournal writes the journal where nothing depends on it.
func (k *keeper) noteJournal(failed string) {
	if err := k.writeJournal(); err != nil {
		k.sw.now.log.WarnErr("switch.journal", err, failed)
	}
}

// toServices begins the stage `services`. After `warden` its attempts are over:
// those that are counted from here on are at the hand-over and the start.
func (k *keeper) toServices() {
	tried := k.sw.now.j.Stage == switchlog.StageWarden
	err := k.begin(switchlog.StageServices, func(j *switchlog.Journal) {
		if t := j.Trial; t != nil && tried {
			t.Attempts, t.Failures, t.EndsAt = 0, nil, nil
		}
		if j.Caller == switchlog.CallerAutomatic {
			j.WaitingFor = &switchlog.Waiting{What: switchlog.WaitIdle}
		}
	})
	if err != nil {
		k.switchFailed(err)
		return
	}
	k.sw.now.tries = 0
	if k.sw.now.j.Caller != switchlog.CallerAutomatic {
		k.awaitCanary()
	}
	k.usual = true           // a warden runs from here on, also where the update was found at the keeper's start
	if k.wardenExit == nil { // found by a keeper whose services run already
		k.startWarden()
	}
}

// servicesWardenEnded is the end of the new version's warden in the stage `services`.
// It starts again like any other, but one that has ended trialFailLimit times in a
// row, none of them after the running time that counts as stable, does not run here. It
// says whether that has ended the stage.
func (k *keeper) servicesWardenEnded(err error) bool {
	s := k.sw.now
	switch {
	case k.warden.askedEnd:
		return false
	case !k.wardenStart.IsZero() && k.clk.Now().Sub(k.wardenStart) >= time.Duration(ipc.DefaultRestart().StableAfter):
		s.ended = 0
	default:
		s.ended++
	}
	if s.ended < trialFailLimit {
		return false
	}
	k.stopGrace()
	k.startFailed(fmt.Errorf("the warden ended %d times in a row while the services came over: %s", s.ended, exitErrText(err)))
	return true
}

// startServicesWarden starts the new version's warden again in the stage
// `services`, where it has proved itself: it is started like any other after
// that, but for a file that can no longer be used.
func (k *keeper) startServicesWarden() {
	exe, err := k.newWardenFile()
	if err != nil {
		k.switchFailed(err)
		return
	}
	switch _, err := k.launchWarden(exe); {
	case err == nil:
	case fileError(err):
		k.startFailed(fmt.Errorf("the warden could not be started: %w", err))
	default:
		k.log.WarnErr("warden.start", logx.Code(err, "warden_start_failed"), "Starting the warden failed.")
		k.scheduleWarden()
	}
}

// rollingFailed is what follows a failure in the stages `warden` and
// `services`: another attempt at the first, or the version before.
func (k *keeper) rollingFailed(code, detail string) {
	s := k.sw.now
	if s.j.Stage == switchlog.StageWarden && code != switchlog.CodeNotRecorded {
		k.noteFailure(code, detail)
		k.noteJournal(failureUnwritten)
		if tried := s.j.Trial.Attempts; !attemptsUsed(s.j) {
			k.withoutWarden(func() {
				d := k.retryDelay(tried)
				k.sw.wait.set(k.clk, d, k.tryNewWarden)
				s.log.Info("switch.retry", "The next attempt at the new version's warden follows after a delay.", "attempts", tried, "delay", d)
			})
			return
		}
	}
	k.withoutWarden(func() { k.returnHere(code, detail) })
}

// newWardenEnded is the end of the new version's warden in the stage `warden`.
// One that ended by its own request starts again, within the same attempt.
func (k *keeper) newWardenEnded(err error) {
	s := k.sw.now
	k.sw.wait.clear()
	switch {
	case s.hello && k.warden.askedEnd:
		s.log.Info("warden.asked_end", "The warden ended by its own request; it starts again at once.")
		k.launchNewWarden()
	case s.hello:
		k.startFailed(endedInTrial(s.j, err))
	default:
		k.startFailed(fmt.Errorf("the warden ended before its hello: %s", exitErrText(err)))
	}
}

func endedInTrial(j *switchlog.Journal, err error) error {
	return fmt.Errorf("the warden ended before the trial of %s was over: %s", spanText(stabilityWait(j)), exitErrText(err))
}

// spanText is a span as a person reads it, whole minutes as such.
func spanText(d time.Duration) string {
	if d%time.Minute == 0 {
		return fmt.Sprintf("%dm", int(d/time.Minute))
	}
	return d.String()
}

// onSwitchProceed handles `switch_proceed`: every service runs the new version
// and none is at work, so the keepers change. A word for another switch or
// stage, or the same once more, changes nothing.
func (k *keeper) onSwitchProceed(m ipc.Message, ack func(error)) {
	if !k.inServices() || m.SwitchID != k.sw.now.j.ID {
		ack(logx.Code(errors.New("no such switch of versions waits for its services"), ipc.CodeNoProceed))
		return
	}
	err := k.begin(switchlog.StageKeeper, func(j *switchlog.Journal) {
		if a := m.Asked; a != nil { // from here on it is one that the user asked for: without a trial, that folder last
			j.Caller, j.Trial = switchlog.CallerUpdate, nil
			j.AskedBy = &switchlog.Asker{Type: a.Type, Folder: a.Folder, Session: a.Session, Address: a.Address}
		}
	})
	ack(err)
	if err != nil {
		k.switchFailed(err)
		return
	}
	k.carryOn()
}

// startPassed follows the start check of the new version's keeper: an automatic
// update ends once that keeper has answered health for the trial's time too.
func (k *keeper) startPassed() {
	s := k.sw.now
	if stabilityWait(s.j) <= 0 {
		k.finishSwitch()
		return
	}
	s.passed = true
	k.endTrialOfStart()
}

// endTrialOfStart ends the switch once the trial's time is over; until then it
// waits for the next health request.
func (k *keeper) endTrialOfStart() {
	wait := scaled(stabilityWait(k.sw.now.j), k.cfg.TimerScale)
	if k.healthFrom.IsZero() || k.clk.Now().Sub(k.healthFrom) < wait {
		k.awaitHealth()
		return
	}
	k.sw.wait.clear()
	k.finishSwitch()
}

// keepsAnswering is the trial's part in each health request that a new
// version's keeper answers in the stage `start`, before the reply: the first one
// begins the trial's time, and the first one after it ends the switch, unless
// the start check has not passed yet.
func (k *keeper) keepsAnswering() {
	s := k.sw.now
	if s == nil || s.j.Stage != switchlog.StageStart || stabilityWait(s.j) <= 0 {
		return
	}
	if k.healthFrom.IsZero() {
		k.healthFrom = k.clk.Now()
		k.trialEnds(k.healthFrom.Add(scaled(stabilityWait(s.j), k.cfg.TimerScale)))
	}
	if s.passed {
		k.endTrialOfStart()
	}
}

// awaitHealth bounds the wait for the health request that ends the trial.
func (k *keeper) awaitHealth() {
	left := scaled(stabilityWait(k.sw.now.j)+newKeeperHealthWithin, k.cfg.TimerScale)
	if !k.healthFrom.IsZero() {
		left -= k.clk.Now().Sub(k.healthFrom)
	}
	k.sw.wait.set(k.clk, max(left, 0), func() {
		k.startFailed(fmt.Errorf("the warden asked for no health within %s of the end of the trial", spanText(newKeeperHealthWithin)))
	})
}

// keepJournal puts the journal of the switch under way back, over which one that
// is refused was written.
func (k *keeper) keepJournal() {
	if k.sw.now == nil {
		return
	}
	if err := k.writeJournal(); err != nil {
		k.sw.now.log.WarnErr("switch.journal", err, "The journal of the switch under way could not be put back; it is tried again.")
		k.sw.save.set(k.clk, k.retryDelay(1), k.keepJournal)
	}
}

// noteSwitch adds a line to the log of the switches; the keeper's own log has
// the same, so nothing depends on it.
func (k *keeper) noteSwitch(err error) {
	if err != nil {
		k.log.WarnErr("switch.log", logx.Code(err, "log_write_failed"), "A line could not be added to the log of the switches.")
	}
}
