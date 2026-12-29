package keeper

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"nestbox/internal/ipc"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

const (
	// trialFailLimit is how many attempts the switch of an install, or of an
	// automatic update that converts nothing, has before the version counts as one
	// that does not run here.
	//
	//nestbox:fixed trial_fail_limit
	trialFailLimit = 3
	// wardenHelloTimeout is how long a new version's warden has for its hello.
	//
	//nestbox:fixed warden_hello_timeout
	wardenHelloTimeout = 60 * time.Second
	// switchLook is how often a keeper looks again at a switch that another
	// process drives.
	switchLook = time.Second
	// switchAskerEnds is how long the command that asked for a switch from a
	// session has to end before the services are stopped.
	switchAskerEnds = time.Second
	// switchLockTold is how long the lock on the data may be held before the log
	// says that the keeper waits for it.
	switchLockTold = 5 * time.Second
	// switchCanaryWithin is how long a new warden has, from its hello, to say
	// how the first service on the new version did. Its own waits end well
	// before: half a minute for the launch specs and three minutes for the
	// service to come online, which it may start twice. This one ends a warden
	// that says nothing.
	switchCanaryWithin = 10 * time.Minute
)

// settleSwitch settles, at the keeper's start and before any warden, a switch
// that the journal has under way:
//   - one whose driver is another process that still runs is waited for;
//   - one in the stage `done` had succeeded: what is missing is made up for;
//   - the new version's keeper goes on with `start` from the hand-over on;
//   - one that was handed on, or that converts nothing, goes on from its stage;
//   - any other was cut off while the data was converted, or after: the data is
//     put back.
//
// A journal that cannot be read for the moment is tried again. Anything else in
// the journal is over or had changed nothing, and the keeper starts as usual.
func (k *keeper) settleSwitch() {
	path := k.cfg.Layout.SwitchJournal()
	j, err := switchlog.Read(path)
	if err == nil && j.UnderWay() && j.Set != "" {
		err = switchlog.CheckSet(j.Set)
	}
	if switchlog.ForNow(err) {
		k.journalLater(path, err)
		return
	}
	if k.sw.blind && len(k.sups) == 0 {
		k.open(j) // the state as the journal has it, which can be read now
	}
	k.sw.blind = false
	if err != nil {
		k.unreadableJournal(path, err)
		return
	}
	if !j.UnderWay() || !j.Changed() {
		k.startAsUsual()
		return
	}
	holder := j.DrivenBy(k.procs, switchlog.Self(k.procs))
	if holder == switchlog.Running {
		if !k.sw.waited {
			k.log.WithCID(j.ID).Info("switch.wait", "Another process drives a switch of versions; waiting for it.", "pid", j.Driver.PID, "stage", j.Stage)
		}
		k.sw.waited = true
		k.sw.wait.set(k.clk, scaled(switchLook, k.cfg.TimerScale), k.settleSwitch)
		return
	}
	if k.sw.waited && len(k.sups) == 0 {
		k.open(j) // the state as the switch stands now
	}
	k.sw.now = k.newSwitching(j)
	k.sw.now.log.Info("switch.found", "A switch of versions has not ended.", "stage", j.Stage, "kind", j.Kind, "handed_on", holder == switchlog.HandedOn)
	// Before the hand-over the data is not yet the new version's, also where the
	// keeper has its number: the two can have one number, from two files.
	handedOver := j.Stage == switchlog.StageKeeper || j.Stage == switchlog.StageStart
	mine := j.To == k.cfg.Version && handedOver
	// The attempt under way is this one where the process was handed on; else
	// it has ended.
	goesOn := mine && holder == switchlog.Own && openAttempt(j)
	if (handedOver || j.Stage == switchlog.StageWarden) && !goesOn && openAttempt(j) {
		k.noteFailure(switchlog.CodeCutOff, "the new version ended or was cut off before it had started")
	}
	switch {
	case j.Stage == switchlog.StageDone:
		k.settleFoundDone()
	case mine && !returns(j) && !goesOn && attemptsUsed(j):
		k.giveUpStart()
	case mine:
		k.beginStart(goesOn)
	case holder == switchlog.HandedOn || !j.Converts():
		k.goOn(holder)
	default:
		k.cutOff()
	}
}

// attemptsUsed says whether the switch is not tried again. Where the only attempt was cut
// off, by the end of the keeper or of the host, it has a second one, since that says nothing
// of the version; no third, so that a version that takes the keeper or the host down with it
// is not tried without end.
func attemptsUsed(j *switchlog.Journal) bool {
	if j.Trial == nil {
		return false
	}
	limit := attemptLimit(j)
	if slices.ContainsFunc(j.Trial.Failures, func(f switchlog.Failure) bool { return f.Code == switchlog.CodeCutOff }) {
		limit = max(limit, 2)
	}
	return j.Trial.Attempts >= limit
}

// notStarted says how often the new version was tried, and what is known of why
// it did not start.
func notStarted(j *switchlog.Journal) (code, detail string) {
	code, why := whyEnded(j)
	return code, oneLine(fmt.Sprintf("version %s did not start in %d attempts: %s", j.To, j.Trial.Attempts, why))
}

// giveUpStart ends an install whose start was cut off as often as it is tried:
// the new version stays, and its keeper goes on as after any start.
func (k *keeper) giveUpStart() {
	k.ownOnly = true
	_, detail := notStarted(k.sw.now.j)
	k.endSwitch(switchlog.OutcomeFailed, switchlog.CodeStartFailed, detail)
	k.startAsUsual()
}

// journalLater is a journal that cannot be read for the moment: it is tried
// again after the restart delays, and until then no warden starts, since the
// data may be another version's. The services start after the usual wait.
func (k *keeper) journalLater(path string, err error) {
	if k.sw.unread == 0 {
		k.armWardenWait()
	}
	d := k.retryDelay(k.sw.unread)
	k.sw.unread++
	k.log.WarnErr("switch.journal", logx.Code(err, "journal_unreadable_now"),
		"The journal of the last switch cannot be read for now; no warden starts until it can, and it is tried again.", "path", path, "wait", d)
	k.sw.wait.set(k.clk, d, k.settleSwitch)
}

// unreadableJournal moves a journal that cannot be read, damaged or of a later
// form, out of the way and names the backup sets that lie there, which stay.
// Then the version starts that bin/nestbox names: the numbers of the stored
// forms keep it from data it does not read.
func (k *keeper) unreadableJournal(path string, err error) {
	aside, sets, rerr := switchlog.SetAside(k.cfg.Layout)
	if rerr != nil {
		k.log.WarnErr("switch.journal", logx.Code(rerr, "journal_not_moved"), "The journal of the last switch cannot be read and could not be moved aside either.", "path", path)
	}
	k.log.WarnErr("switch.journal", logx.Code(err, "journal_unreadable"),
		"The journal of the last switch cannot be read; it is moved aside, and the version that bin/nestbox names starts. The backup sets stay.",
		"moved_to", aside, "sets", strings.Join(sets, " "))
	if exe, err := k.binTarget(); err == nil && exe != k.ownExe() {
		k.leave = func(ctx context.Context) error {
			k.stopStarted()
			return k.backToBin(ctx, k.log)
		}
		return
	}
	k.startAsUsual()
}

// settleFoundDone ends a switch that had succeeded. A keeper of another version
// than the new one hands its process on, whatever could not be made up for:
// the new one finds the same journal.
func (k *keeper) settleFoundDone() {
	s := k.sw.now
	if s.j.To == k.cfg.Version {
		k.ownOnly = true // the link may still name the version before
		k.startAsUsual()
		k.finishSwitch()
		return
	}
	if err := k.settleDone(); err != nil {
		s.log.WarnErr("switch.done", err, "The switch succeeded but could not be ended; the new version ends it.")
	}
	k.leave = k.handOn
}

// goOn carries a switch on from its stage at a keeper's start, where no service
// and no warden runs: from `services` on, that is to hand the process on at
// once. Services that run all the same, since the journal could not be read
// until now, are waited for as before the cut.
func (k *keeper) goOn(holder switchlog.Holder) {
	s := k.sw.now
	restore := s.j.Kind == switchlog.KindRestore
	stage := s.j.Stage
	switch stage {
	case switchlog.StageBackup, switchlog.StageConvert:
		k.armWardenWait() // the services do not wait for the data
	case switchlog.StageWarden, switchlog.StageServices, switchlog.StageKeeper, switchlog.StageStart:
		if attemptsUsed(s.j) && !restore {
			k.returnHere(notStarted(s.j))
			return
		}
		switch {
		case stage == switchlog.StageWarden:
			k.armWardenWait()
		case len(k.sups) > 0 && (stage == switchlog.StageServices || stage == switchlog.StageKeeper && s.j.Caller == switchlog.CallerAutomatic):
			k.toServices()
			return
		default:
			stage = switchlog.StageKeeper
		}
	default: // of a later version, which alone knows how to go on
		k.cutOff()
		return
	}
	if restore && (stage == switchlog.StageBackup || stage == switchlog.StageConvert && holder == switchlog.HandedOn) {
		// Not begun yet. Later a set without a list is one that was put back.
		if err := k.hasList(s.j.Set); err != nil {
			s.log.WarnErr("switch.fail", err, "The switch cannot go on; this version starts.")
			k.sw.now.j.Stage = switchlog.StageBackup // nothing of the set was moved
			k.returnHere(switchlog.CodeConvertFailed, oneLine(err.Error()))
			return
		}
	}
	if err := k.begin(stage, nil); err != nil {
		if restore && s.j.Stage != switchlog.StageBackup {
			s.log.WarnErr("switch.stage", err, "The switch cannot go on yet; it is tried again.")
			k.armWardenWait()
			k.again(func() { k.goOn(holder) })
			return
		}
		s.log.WarnErr("switch.fail", err, "The switch cannot go on; this version starts.")
		k.returnHere(switchlog.CodeNotRecorded, oneLine(err.Error()))
		return
	}
	k.carryOn()
}

// cutOff brings the data back that a switch left behind when it was cut off.
func (k *keeper) cutOff() {
	s := k.sw.now
	me := switchlog.Self(k.procs)
	s.j.Driver = &me
	if err := k.writeJournal(); err != nil {
		s.log.WarnErr("switch.journal", err, "The journal could not be written; the data is put back all the same.")
	}
	k.returnHere(whyEnded(s.j))
}

// beginStart is the stage `start` in the new version's keeper: its own
// executable is the warden, and the start check begins. Its three steps: the
// keeper answers the warden's health (a watch of its own ends it otherwise,
// watchHealth); the warden says its hello; and, unless it is an install, the
// warden finds the first service online (onSwitchCanary). counted says that the
// keeper that handed the process on has counted this attempt.
func (k *keeper) beginStart(counted bool) {
	s := k.sw.now
	k.ownOnly = true
	k.usual = true
	k.armWardenWait()
	count := func(j *switchlog.Journal) {
		if t := trialOfSwitch(j); !counted {
			t.Attempts++
		}
	}
	if err := k.begin(switchlog.StageStart, count); err != nil {
		k.switchFailed(err)
		return
	}
	k.watchHealth(s.j.To, s.j.Trial.Attempts)
	k.startNewWarden()
}

// startNewWarden starts the new version's warden and waits for its hello.
func (k *keeper) startNewWarden() {
	s := k.sw.now
	s.hello = false
	if _, err := k.launchWarden(k.ownExe()); err != nil {
		k.startFailed(fmt.Errorf("the warden could not be started: %w", err))
		return
	}
	k.awaitHello()
}

// awaitHello bounds the wait for the hello of the new version's warden.
func (k *keeper) awaitHello() {
	d := scaled(wardenHelloTimeout, k.cfg.TimerScale)
	k.sw.wait.set(k.clk, d, func() { k.startFailed(fmt.Errorf("the warden said no hello within %s", wardenHelloTimeout)) })
}

func (k *keeper) startFailed(err error) { k.switchFailed(logx.Code(err, switchlog.CodeStartFailed)) }

// startWardenEnded is the end of the new warden inside the start check. One
// that ended by its own request starts again; any other end is a failed start.
func (k *keeper) startWardenEnded(err error) {
	s := k.sw.now
	switch {
	case s.hello && k.warden.askedEnd:
		s.log.Info("warden.asked_end", "The warden ended by its own request; it starts again at once.")
		k.startNewWarden()
	case s.hello && s.passed:
		k.startFailed(endedInTrial(s.j, err))
	case s.hello:
		k.startFailed(fmt.Errorf("the warden ended before the first service was online: %s", exitErrText(err)))
	default:
		k.startFailed(fmt.Errorf("the warden ended before its hello: %s", exitErrText(err)))
	}
}

// switchUnproven says whether the warden is a new version's that has not said
// its hello: what it asks for is refused until then.
func (k *keeper) switchUnproven() bool {
	s := k.sw.now
	return s != nil && !s.hello && (s.j.Stage == switchlog.StageStart || s.j.Stage == switchlog.StageWarden && s.fresh)
}

// switchHello says whether a hello counts: during the start check, and in the
// stage `warden`, only one of the new version's warden does, and not once that
// is being ended.
func (k *keeper) switchHello(m ipc.Message) bool {
	if !k.switchUnproven() || k.sw.now.next == nil && m.Program == "warden" && m.Version == k.sw.now.j.To {
		return true
	}
	k.sw.now.log.Warn("switch.hello", "hello_not_counted", "A hello during the start check is not counted.", "program", m.Program, "hello_version", m.Version)
	return false
}

// greeted follows a hello that counts: the warden is told of the switch, and the
// new version's has proved itself in the stage `warden`; in the start check its
// second step has passed, for an install the last.
func (k *keeper) greeted() {
	k.helloSeen = true
	if !k.switchUnproven() {
		k.tellSwitch()
		return
	}
	s := k.sw.now
	s.hello = true
	k.sw.wait.clear()
	s.log.Info("switch.hello", "The new version's warden said its hello.")
	if s.j.Stage == switchlog.StageWarden {
		k.newWardenGreeted()
		return
	}
	if s.j.Caller == switchlog.CallerInstall {
		k.finishSwitch()
		return
	}
	k.tellSwitch()
	if s.passed {
		k.awaitHealth()
		return
	}
	k.awaitCanary()
}

// awaitCanary bounds the wait for the word of how the first service did.
func (k *keeper) awaitCanary() {
	k.sw.wait.set(k.clk, scaled(switchCanaryWithin, k.cfg.TimerScale), func() {
		k.startFailed(fmt.Errorf("the warden did not say within %s how the first service did", switchCanaryWithin))
	})
}

// onSwitchCanary handles `switch_canary`: how the first service on the new
// version did, as the warden judged it. It is the last step of the start check;
// in the stage `services` the switch goes on by switch_proceed alone.
func (k *keeper) onSwitchCanary(m ipc.Message, ack func(error)) {
	s := k.sw.now
	inServices := k.inServices()
	if s == nil || m.Canary == nil || !inServices && (s.j.Stage != switchlog.StageStart || !s.hello || s.passed) {
		ack(logx.Code(errors.New("no switch of versions waits for how a first service did"), ipc.CodeNoCanaryAwaited))
		return
	}
	c := m.Canary
	k.sw.wait.clear()
	s.j.Canary = &switchlog.Canary{Folder: c.Folder, OK: c.OK, ClaudeOK: c.ClaudeOK, Reason: c.Reason}
	var unwritten error
	if inServices {
		unwritten = k.writeJournal() // the warden goes on by it, so the answer says that it stands there
	}
	ack(unwritten)
	s.log.Info("switch.canary", "The warden judged the first service on the new version.", "service", c.Folder, "ok", c.OK, "reason", c.Reason)
	if !c.OK {
		detail := "the first service did not come online"
		if c.Folder != "" {
			detail = "the service of " + c.Folder + " did not come online"
			if c.ClaudeOK != nil && !*c.ClaudeOK {
				detail = "the service of " + c.Folder + " does not work with the new Claude Code"
			}
		}
		if c.Reason != "" {
			detail += ": " + c.Reason
		}
		k.startFailed(errors.New(detail))
		return
	}
	if inServices {
		if unwritten != nil {
			k.switchFailed(unwritten)
			return
		}
		k.tellSwitch()
		return
	}
	k.startPassed()
}

// startAgain makes the next attempt of an automatic update whose start failed:
// everything stops, and this keeper starts once more.
func (k *keeper) startAgain(ctx context.Context) error {
	s := k.sw.now
	k.stopAll()
	if ctx.Err() != nil {
		if err := k.writeJournal(); err != nil {
			s.log.WarnErr("switch.journal", err, "The failed attempt could not be written into the journal.")
		}
		return nil
	}
	if err := k.countAttempt(); err != nil {
		return k.goBack(ctx, switchlog.CodeNotRecorded, oneLine(err.Error()))
	}
	exe := k.ownExe()
	s.log.Info("keeper.exec", "Starting this keeper again for the next attempt.", "attempts", s.j.Trial.Attempts)
	err := k.execKeeper(exe)
	if err == nil {
		return nil // only a test's Exec returns
	}
	err = logx.Code(fmt.Errorf("starting this keeper again: %w", err), "keeper_exec_failed")
	s.log.Error("keeper.exec", err, "The keeper could not be started again; exiting, so that the system service manager starts bin/nestbox.")
	return err
}

// knownGoodVersion is the version of the known-good warden as the warden is
// told it. During the start check that is still the version before, so a new
// warden knows that it is on trial.
func (k *keeper) knownGoodVersion() string {
	if s := k.sw.now; s != nil && s.j.Stage == switchlog.StageStart && s.j.From != "" {
		return s.j.From
	}
	_, version := k.knownGood()
	return version
}
