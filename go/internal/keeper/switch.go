package keeper

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper/versionfile"
	"nestbox/internal/logx"
	"nestbox/internal/switchlog"
)

// A switch of versions. The keeper drives it by the journal (package
// switchlog) and writes the journal before each stage begins: `backup` and
// `convert` run the target's executable while the services run on and no warden
// does (switchchild.go); `keeper` stops the services and the warden and
// replaces this process by the target's keeper; that one begins `start`, looks
// whether the new version works (switchstart.go) and ends the switch with
// `done`. An update that converts nothing comes to `keeper` by the stages
// `warden` and `services` (switchrolling.go). A stage that fails brings the
// version before back or, for an install that has got as far as `keeper`, is
// only told (switchback.go). A keeper that finds a switch when it starts settles
// it before it starts a warden (switchstart.go).
//
// The loop's interface: settleSwitch at the keeper's start, onSwitch,
// onSwitchCanary and onSwitchProceed for the warden's messages, keepsAnswering
// at each health request, switchHello and greeted for its hello,
// switchWardenExited when its process has ended, the two waits and the jobs of
// k.sw, stopSwitch when the keeper is asked to stop, and k.leave, by which the
// loop ends in another program.

// switches is the keeper's part in switches of versions.
type switches struct {
	now  *switching         // the one this keeper drives, nil when none
	wait later              // the one thing waited for: the warden, the canary, another try, another driver
	jobs chan func()        // what follows a job, for the loop
	tell *ipc.Message       // how a switch ended, until a warden has been told
	kept *switchlog.Journal // a journal with a result that could not be written yet
	save later              // the next try to write it
	// waited: another process drove the switch when this keeper started.
	waited bool
	// unread counts how often the journal could not be read for the moment;
	// blind: the state was opened without knowing what it says.
	unread int
	blind  bool
}

// switching is a switch under way.
type switching struct {
	j     *switchlog.Journal
	log   *logx.Logger
	next  func() // what follows once the warden has ended, while it is awaited
	fresh bool   // in the stage `warden`: the old warden has ended, and the new version's was started
	hello bool   // in the stages `warden` and `start`: the new warden has said its hello
	// passed: in the stage `start`, the start check is over and the trial's
	// time is not (startPassed).
	passed bool
	tries  int    // of what is tried again until it succeeds
	stop   func() // ends the job under way and waits for its end, nil when none
}

// later is something the loop does once a wait has passed.
type later struct {
	timer clock.Timer
	do    func()
}

func (l *later) set(clk clock.Clock, d time.Duration, do func()) {
	l.clear()
	l.timer, l.do = clk.NewTimer(d), do
}

func (l *later) clear() {
	if l.timer != nil {
		l.timer.Stop()
	}
	l.timer, l.do = nil, nil
}

func (l *later) c() <-chan time.Time {
	if l.timer == nil {
		return nil
	}
	return l.timer.C()
}

func (l *later) fire() {
	do := l.do
	l.clear()
	do()
}

// job runs run in a goroutine of its own, so that the loop goes on answering,
// and then, in the loop, does what follows. A switch has one job at a time.
func (k *keeper) job(run func(context.Context) error, then func(error)) {
	s := k.sw.now
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	s.stop = func() { cancel(); <-ended }
	go func() {
		err := run(ctx)
		close(ended)
		k.sw.jobs <- func() {
			cancel()
			s.stop = nil
			then(err)
		}
	}()
}

// stopSwitch leaves the switch under way as its journal has it, for the keeper
// that starts next: this one was asked to stop.
func (k *keeper) stopSwitch() {
	k.sw.wait.clear()
	k.sw.save.clear()
	if s := k.sw.now; s != nil && s.stop != nil {
		s.stop()
	}
}

// errSwitching refuses what would get in the way of a switch.
func (k *keeper) errSwitching() error {
	j := k.sw.now.j
	return logx.Code(fmt.Errorf("a switch to version %s is under way (%s)", j.To, j.Stage), switchlog.CodeRunning)
}

// onSwitch handles the message `switch`: the journal it names is taken over,
// which writes it, and only then acknowledged; then the stage it names begins.
func (k *keeper) onSwitch(m ipc.Message, ack func(error)) {
	if err := k.takeSwitch(m.Journal); err != nil {
		k.log.WithCID(m.CID).WarnErr("switch.refused", err, "The switch of versions is refused.", "journal", m.Journal)
		k.keepJournal()
		ack(err)
		return
	}
	ack(nil)
	if j := k.sw.now.j; j.Kind != switchlog.KindConversion && j.Stage != switchlog.StageWarden && j.AskedBy != nil && j.AskedBy.Type == switchlog.AskedBySession {
		// The command that asked runs in a service, and nothing takes long
		// before that one ends: it says first what follows, and ends itself.
		k.sw.wait.set(k.clk, switchAskerEnds, k.carryOn)
		return
	}
	k.carryOn()
}

// takeSwitch checks that the journal at path describes a switch this keeper can
// drive, and makes this process its driver. It takes the place of one that
// waits for idle folders, which gets no result: what fails then leads back to the
// version that one had begun from. Nothing has been stopped or changed when it
// refuses.
func (k *keeper) takeSwitch(path string) error {
	before := k.sw.now
	if before != nil && !(k.inServices() && before.j.WaitsIdle()) {
		return k.errSwitching()
	}
	if t := k.trial(); t != nil {
		return logx.Code(fmt.Errorf("a new warden is on trial (%s)", t.Version), switchlog.CodeRunning)
	}
	if k.onKeeperTrial() && k.binIsOwn() {
		// The warden moves the link to a keeper that was healthy in its trial
		// and may ask at once, before its next health request.
		k.keeperTrialOver()
	}
	if k.onKeeperTrial() {
		return logx.Code(errOnTrial(k.st.KeeperTrial), switchlog.CodeRunning)
	}
	if want := k.cfg.Layout.SwitchJournal(); path != want {
		return logx.Code(fmt.Errorf("the journal %q is not %s", path, want), switchlog.CodeNotRecorded)
	}
	j, err := switchlog.Read(path)
	if err != nil {
		return logx.Code(err, switchlog.CodeNotRecorded)
	}
	if before != nil && j.Caller == switchlog.CallerAutomatic {
		return k.errSwitching() // only the user puts another one in its place
	}
	if err := k.checkSwitch(j); err != nil {
		return err
	}
	if err := switchlog.CheckLock(k.cfg.Layout); err != nil {
		return err
	}
	k.sw.kept = nil
	k.sw.save.clear()
	if before != nil {
		j.From = before.j.From
	}
	k.sw.now = k.newSwitching(j)
	if err := k.begin(j.Stage, nil); err != nil {
		k.sw.now = before
		return err
	}
	k.sw.wait.clear()
	if before != nil {
		before.log.Info("switch.replaced", "Another switch takes the place of this one, which waited for idle folders.", "by", j.ID, "goes_to", j.To)
	}
	if j.Caller != switchlog.CallerAutomatic {
		k.forgetBad(j.To) // the user asked for it once more
	}
	return nil
}

func (k *keeper) newSwitching(j *switchlog.Journal) *switching {
	return &switching{j: j, log: k.log.WithCID(j.ID).With("from", j.From, "to", j.To)}
}

// checkSwitch refuses a journal that was not handed on to a keeper, or whose
// executables may not be started.
func (k *keeper) checkSwitch(j *switchlog.Journal) error {
	unusable := func(format string, args ...any) error {
		return logx.Code(fmt.Errorf(format, args...), switchlog.CodeNotRecorded)
	}
	if !j.UnderWay() {
		return unusable("the journal describes no switch that is under way")
	}
	if d := j.Driver; d != nil {
		return logx.Code(fmt.Errorf("the process %d drives the switch to version %s already", d.PID, j.To), switchlog.CodeRunning)
	}
	known := false
	switch j.Kind {
	case switchlog.KindRolling:
		// An install puts the program in place itself and has no new warden first.
		known = j.Stage == switchlog.StageKeeper || j.Stage == switchlog.StageWarden && j.Caller != switchlog.CallerInstall
	case switchlog.KindConversion, switchlog.KindRestore:
		known = j.Stage == switchlog.StageBackup || j.Stage == switchlog.StageConvert || j.Stage == switchlog.StageKeeper
	}
	if !known {
		return unusable("a switch of the kind %q is not carried on from the stage %q", j.Kind, j.Stage)
	}
	if j.Kind != switchlog.KindRolling && j.Stage != switchlog.StageKeeper {
		err := switchlog.CheckSet(j.Set)
		if err == nil && j.Kind == switchlog.KindRestore {
			err = k.hasList(j.Set)
		}
		if err != nil {
			return unusable("%w", err)
		}
	}
	for _, v := range targets(j) {
		if _, err := k.checkTarget(v); err != nil {
			return err
		}
	}
	return nil
}

// hasList refuses a set that cannot be put back.
func (k *keeper) hasList(set string) error {
	l, err := switchlog.ReadList(k.cfg.Layout.BackupSet(set))
	if err == nil && l == nil {
		err = errors.New("it has no list")
	}
	if err != nil {
		return fmt.Errorf("the backup set %s cannot be put back: %w", set, err)
	}
	return nil
}

// targets are the versions whose executables take part: the releases the data
// is converted by, in order, then the one the switch goes to.
func targets(j *switchlog.Journal) []string { return slices.Concat(j.ByWay, []string{j.To}) }

// checkTarget is the executable of version, when it passes the checks of a new
// version's file.
func (k *keeper) checkTarget(version string) (string, error) {
	exe := k.cfg.Layout.NestboxExe(version)
	err := versionfile.CheckPath(k.cfg.Layout, exe, version)
	if err == nil {
		_, err = versionfile.Check(k.cfg.Layout, exe, version)
	}
	if err != nil {
		return "", logx.Code(fmt.Errorf("the executable of version %s is refused: %s: %w", version, logx.CodeOf(err), err), switchlog.CodeFileRefused)
	}
	return exe, nil
}

// begin writes into the journal that stage begins, driven by this process, with
// what change adds. When it cannot be written the stage has not begun.
func (k *keeper) begin(stage string, change func(*switchlog.Journal)) error {
	s := k.sw.now
	j := s.j.Clone()
	me := switchlog.Self(k.procs)
	j.Driver = &me
	j.Begin(stage, k.clk.Now())
	if change != nil {
		change(j)
	}
	if err := switchlog.Write(k.cfg.Layout.SwitchJournal(), j); err != nil {
		return logx.Code(fmt.Errorf("the stage %s could not be written down: %w", stage, err), switchlog.CodeNotRecorded)
	}
	s.j = j
	s.log.Info("switch.stage", "A stage of the switch begins.", "stage", stage, "kind", j.Kind, "caller", j.Caller)
	k.noteSwitch(switchlog.NoteStage(k.cfg.Layout, k.clk, j))
	k.tellSwitch()
	return nil
}

// goTo begins stage and carries it out.
func (k *keeper) goTo(stage string) {
	if err := k.begin(stage, nil); err != nil {
		k.switchFailed(err)
		return
	}
	k.sw.now.tries = 0
	k.carryOn()
}

// carryOn carries out the stage that has begun, in the version before.
func (k *keeper) carryOn() {
	s := k.sw.now
	switch s.j.Stage {
	case switchlog.StageWarden:
		k.withoutWarden(k.tryNewWarden)
	case switchlog.StageBackup:
		k.withoutWarden(func() {
			if s.j.Kind == switchlog.KindRestore {
				k.goTo(switchlog.StageConvert) // there the warden ends, and nothing is copied
				return
			}
			k.runTargets("backup", []string{s.j.To}, switchlog.StageConvert)
		})
	case switchlog.StageConvert:
		k.withoutWarden(func() {
			if s.j.Kind == switchlog.KindRestore {
				k.putBack(s.j.Set, func() { k.goTo(switchlog.StageKeeper) })
				return
			}
			k.runTargets("convert", targets(s.j), switchlog.StageKeeper)
		})
	case switchlog.StageKeeper:
		if !k.usual && s.j.To == k.cfg.Version {
			// Found at its start by a keeper that bin/nestbox names and that is
			// the new version's already: nobody else is to take over.
			k.installLinks()
			k.beginStart(false)
			return
		}
		k.leave = k.handOn
	}
}

// installLinks moves the links in the stage `keeper` of an install.
func (k *keeper) installLinks() {
	s := k.sw.now
	if s.j.Caller != switchlog.CallerInstall {
		return
	}
	if bin, market := switchlog.MoveLinks(k.cfg.Layout, s.j.To); bin != nil || market != nil {
		s.log.WarnErr("switch.links", logx.Code(errors.Join(bin, market), "link_failed"), "The links could not be moved to the new version; it moves them itself.")
	}
}

// withoutWarden does what follows once no warden runs, and none starts.
func (k *keeper) withoutWarden(next func()) {
	if k.wardenTimer != nil {
		k.wardenTimer.Stop()
		k.wardenTimer = nil
	}
	if k.wardenExit == nil {
		next()
		return
	}
	k.sw.now.next = next
	k.endWarden()
}

// switchWardenExited is the switch's part in the end of the warden's process;
// it says whether nothing else follows from it.
func (k *keeper) switchWardenExited(err error) bool {
	if k.leave != nil { // what the warden said last has decided it
		k.stopGrace()
		return true
	}
	s := k.sw.now
	if s == nil {
		return false
	}
	if next := s.next; next != nil {
		k.stopGrace()
		s.next = nil
		next()
		return true
	}
	switch s.j.Stage {
	case switchlog.StageWarden:
		k.stopGrace()
		k.newWardenEnded(err)
	case switchlog.StageStart:
		k.stopGrace()
		k.startWardenEnded(err)
	default:
		return false
	}
	return true
}

// runTargets runs verb by each of versions in turn, then goes to the stage
// that follows.
func (k *keeper) runTargets(verb string, versions []string, following string) {
	k.job(func(ctx context.Context) error {
		for _, v := range versions {
			exe, err := k.checkTarget(v)
			if err != nil {
				return err
			}
			if err := k.runTarget(ctx, exe, verb); err != nil {
				return err
			}
		}
		return nil
	}, func(err error) {
		if err != nil {
			k.switchFailed(err)
			return
		}
		k.goTo(following)
	})
}

// handOn is the stage `keeper`: the services stop, then the warden, in an
// install the links move, and the target's keeper takes this process over.
// Where it cannot, the keeper ends, and the one that the system service manager
// starts settles the switch.
func (k *keeper) handOn(ctx context.Context) error {
	s := k.sw.now
	k.stopAll()
	if ctx.Err() != nil {
		s.log.Info("switch.hand_on", "Asked to stop while the version is switched: stopping, without starting the other keeper.")
		return nil
	}
	exe, err := k.checkTarget(s.j.To)
	if err == nil {
		k.installLinks()
	}
	if err == nil && s.j.Result == nil {
		if cerr := k.countAttempt(); cerr != nil && returns(s.j) {
			// Not counted, it could be made without end.
			return k.goBack(ctx, switchlog.CodeNotRecorded, oneLine(cerr.Error()))
		}
	}
	if err == nil {
		s.log.Info("keeper.exec", "Replacing this keeper by that of the other version.", "pid", os.Getpid(), "exe", exe)
		if err = k.execKeeper(exe); err == nil {
			return nil // only a test's Exec returns
		}
	}
	if s.j.Result == nil {
		if !openAttempt(s.j) {
			trialOfSwitch(s.j).Attempts++
		}
		k.noteFailure(switchlog.CodeStartFailed, err.Error())
		if werr := k.writeJournal(); werr != nil {
			s.log.WarnErr("switch.journal", werr, "The failed attempt could not be written into the journal.")
		}
	}
	err = logx.Code(fmt.Errorf("handing the process on to the keeper of version %s: %w", s.j.To, err), "keeper_exec_failed")
	s.log.Error("keeper.exec", err, "The other keeper could not be started; exiting, so that the system service manager starts bin/nestbox.")
	return err
}

// countAttempt writes down an attempt to bring the new version up before it is
// made, so that a keeper that ends before it can write anything is not started
// without end. Each attempt that has ended has its failure in the journal; one
// more attempt than failures is one under way (openAttempt).
func (k *keeper) countAttempt() error {
	trialOfSwitch(k.sw.now.j).Attempts++
	err := k.writeJournal()
	if err != nil {
		k.sw.now.j.Trial.Attempts--
	}
	return err
}

func openAttempt(j *switchlog.Journal) bool {
	return j.Trial != nil && j.Trial.Attempts > len(j.Trial.Failures)
}

// attemptLimit is how many attempts a switch has: more than one where nobody
// waits for it and nothing goes back, or where nothing would bring the version
// before back.
func attemptLimit(j *switchlog.Journal) int {
	if j.Caller == switchlog.CallerInstall || j.Caller == switchlog.CallerAutomatic && !j.Converts() {
		return trialFailLimit
	}
	return 1
}

// whyEnded is what is known of why the attempts ended: the last reason that is
// more than a cut.
func whyEnded(j *switchlog.Journal) (code, detail string) {
	code, detail = switchlog.CodeCutOff, "cut off in the stage "+j.Stage
	if j.Trial == nil {
		return code, detail
	}
	for _, f := range slices.Backward(j.Trial.Failures) {
		if f.Code != switchlog.CodeCutOff {
			return f.Code, f.Detail
		}
	}
	return code, detail
}

// writeJournal writes the journal as it stands.
func (k *keeper) writeJournal() error {
	return logx.Code(switchlog.Write(k.cfg.Layout.SwitchJournal(), k.sw.now.j), switchlog.CodeNotRecorded)
}

func trialOfSwitch(j *switchlog.Journal) *switchlog.Trial {
	if j.Trial == nil {
		j.Trial = &switchlog.Trial{}
	}
	return j.Trial
}

func (k *keeper) noteFailure(code, detail string) {
	j := k.sw.now.j
	t := trialOfSwitch(j)
	f := switchlog.Failure{Stage: j.Stage, At: switchlog.At(k.clk.Now()), Code: code, Detail: oneLine(detail)}
	t.Failures, t.EndsAt = append(t.Failures, f), nil
	k.noteSwitch(switchlog.NoteFailure(k.cfg.Layout, k.clk, j, f))
}

// execKeeper replaces this process by the keeper exe: [exe, "keeper"] with this
// one's environment. It returns only when that failed, or in a test.
func (k *keeper) execKeeper(exe string) error {
	exec := k.cfg.Exec
	if exec == nil {
		exec = syscall.Exec
	}
	return exec(exe, []string{exe, "keeper"}, os.Environ())
}

// stopAll stops the services, then the warden, so that it still takes what their
// hooks send as they end; it is not told of their end. The keeper starts nothing afterwards; it ends or becomes
// another program.
func (k *keeper) stopAll() {
	k.shuttingDown = true
	k.stopTrialWatchdog()
	k.sw.wait.clear()
	k.log.Info("keeper.stop", "Stopping for a switch of versions: ending every service gracefully, then the warden.")
	k.endProcesses(false)
	k.endProcesses(true)
	k.noteUnsent()
	k.noProcesses()
	k.save()
}

// tellSwitch sends the warden the switch under way, or once how it ended.
func (k *keeper) tellSwitch() {
	if k.conn == nil || !k.helloSeen {
		return
	}
	switch {
	case k.sw.now != nil:
		k.write(switchMessage(k.sw.now.j))
	case k.sw.tell != nil:
		k.write(*k.sw.tell)
		k.sw.tell = nil
	}
}

// switchMessage tells of a switch as its journal has it.
func switchMessage(j *switchlog.Journal) ipc.Message {
	st := &ipc.SwitchState{To: j.To, Stage: j.Stage, Since: j.Since[j.Stage].Time}
	if t := j.Trial; t != nil {
		st.Attempts = t.Attempts
		if t.EndsAt != nil {
			st.EndsAt = t.EndsAt.Time
		}
	}
	if r := j.Result; r != nil {
		st.Result = &ipc.SwitchResult{Outcome: r.Outcome, Stage: r.Stage, Code: r.Code, Detail: r.Detail, At: r.At.Time}
	}
	return ipc.Message{Type: ipc.TypeSwitchState, CID: j.ID, Switch: st}
}

// binTarget is the executable bin/nestbox names.
func (k *keeper) binTarget() (string, error) { return filepath.EvalSymlinks(k.cfg.Layout.Bin()) }
