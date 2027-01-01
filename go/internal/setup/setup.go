// Package setup is nestbox's installer, the front end behind `nestbox
// install`. It runs as a short-lived process of its own, without a warden:
// it works on the files of the data location, the system service manager and Claude
// Code's release site through the foundation packages, and writes what it
// finished as rows of the setup_steps table.
//
// Install is a list of steps run in order (steps). Each finished step is
// recorded, so an interrupted install resumes where it stopped and a rerun
// skips what is done; a few steps are judged by what is on the host
// instead of by their record (the executable link and the system service
// definition, the login).
//
// This part of install runs the steps up to the verified Claude Code and the
// read of the login, and the link. Where the later steps attach is marked
// in steps.
package setup

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"nestbox/internal/fsx"
	"nestbox/internal/logx"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/prompt"
	"nestbox/internal/setup/records"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

// state is what the steps share during one run.
type state struct {
	hostswitch.Change
	rec records.Table

	// What is left once the steps have run: why there is no login on a host where
	// nestbox was in place, why the entry is not online, and a warden that does
	// not answer. waitEnded: the user ended the wait.
	// entryAgain: the next install waits for the entry.
	noLogin, entryIs      string
	late                  error
	waitEnded, entryAgain bool

	// during: a switch is under way, or it is not known; recordsGone: none of the
	// records can be read for it.
	during, recordsGone bool
	// binChanged: this run placed the first version beside a system service
	// that ran, so a running keeper must restart to run it.
	binChanged bool
	// wasRunning: the system service was loaded before the system service step.
	wasRunning bool
	// restarted: this run restarted the system service, so the entry is waited for
	// again; firstEntry: this run brought the entry online the first time.
	restarted, firstEntry bool
	// restartLast: install runs inside the system service, so the restart
	// it needs, which ends install too, waits until everything is recorded.
	restartLast bool
	// spec is the system service Spec this run works from, once decided.
	spec      *sysservice.Spec
	claudeVer string // the verified Claude Code version
	claudeExe string
	hint      string // printed after the last step
	// runAs is how the next step's command is typed in this terminal: the
	// link's path when its folder is not on PATH; "": nestbox.
	runAs string
	// fresh: the step running has no record, so this is its first run; a
	// step that reads reality on every run reports only then or when it
	// changed something.
	fresh bool
}

// step is one install step.
type step struct {
	name string // the recorded name
	text string // what it does, for the messages of a failure
	run  func(ctx context.Context, st *state) error
	// skip decides whether a step recorded as done is skipped. nil: it is.
	// A step that is judged by what is on the host says so here; done is
	// false for a step with no record, and then skip is not asked.
	skip func(ctx context.Context, st *state) (bool, error)
	// always: the step runs on every install, record or not (it reads
	// reality each time); it still reports and is recorded.
	always bool
	// after runs once the step ran or was skipped.
	after func(ctx context.Context, st *state) error
}

// installLogBytes is the size at which install's log file is rotated, the
// default of the log size setting that the keeper's and the warden's files
// follow.
const installLogBytes = 10 << 20

// Step names, as recorded.
const (
	stepHost          = "host"
	stepSystemService = "service"
	stepClaude        = "claude"
	stepLogin         = "login"
	stepAnswers       = "answers"
	stepEntry         = "entry"
	stepShortcut      = "shortcut"
)

// steps is the order of install. The pre-written consent and trust, the
// verified Claude Code and the login all come before the system service is
// started: its warden starts the entry's service as soon as a verified Claude
// Code is in place (at once on a reinstall that kept one), Claude Code reads
// the trust only when it starts, and a warden that found no login would hold
// the entry until its next read of the login. The entry is brought online
// once they are in place; the link stays last, so that it still runs when
// the entry is slow.
func steps() []step {
	return []step{
		{name: hostswitch.StepCopy, text: "placing the nestbox program", run: runCopy, skip: copyInPlace},
		{name: stepHost, text: "setting the host's name", run: runHostName},
		{name: stepAnswers, text: "writing the Remote Control consent and the entry folder's trust", run: runAnswers},
		{name: stepClaude, text: "downloading and verifying Claude Code", run: runClaude, skip: claudeInPlace},
		{name: stepLogin, text: "checking the login", run: runLogin, always: true},
		{name: stepSystemService, text: "registering nestbox's system service and starting it", run: runSystemService,
			skip: systemServiceInPlace, after: afterSystemService},
		{name: stepEntry, text: "bringing the host entry online", run: runEntry, skip: entryUnchanged},
		{name: stepShortcut, text: "linking the nestbox command", run: runShortcut, always: true},
	}
}

// Run installs nestbox on this host. Where another version is in place, it
// switches to this one first; the steps then follow as a rerun's. A failed step
// ends it with an error that names the step and says to run install again; the
// steps finished before are recorded and skipped then. The report is filled
// whether it failed or not.
func Run(ctx context.Context, cfg config.Config) (outcome.Report, error) {
	cfg.Defaults()
	cfg.Err = &ctrlc.Writer{W: cfg.Err}
	st := &state{Change: hostswitch.Change{Cfg: cfg, Program0: cfg.Version, Forms0: cfg.Forms, Lines: prompt.New(cfg.In), Out: cfg.Out, Warn: cfg.Err}}
	st.Report = outcome.Report{Version: cfg.Version}
	defer st.Program().DropOwn()
	keys, stop := ctrlc.Watch(cfg.CtrlC)
	defer stop()
	st.Keys = keys
	ctx, st.All = keys.Context(ctx)
	defer st.All.End()
	err := st.byName(st.install(ctx))
	if own := (*outcome.Own)(nil); errors.As(err, &own) {
		return st.Report, own
	}
	if err != nil && !errors.Is(err, outcome.ErrNoNewerData) {
		if st.failed(err); st.Report.Log != "" {
			st.showLog(st.Report.Log)
		}
	}
	return st.Report, err
}

func (st *state) install(ctx context.Context) (err error) {
	lay := st.Cfg.Layout
	if st.Cfg.Update && (st.Cfg.Platform.Supervised() || !st.NewerData(ctx)) { // a platform brings the versions itself
		return outcome.ErrNoNewerData
	}
	if err := lay.CheckSocket(); err != nil {
		return err
	}
	if err := st.mayInstall(ctx); err != nil {
		return err
	}
	if err := notAnotherInstalls(ctx, st.Cfg, toInstallApart); err != nil {
		return err
	}
	entry, err := st.chooseEntry()
	var unread *entryplace.Unread
	later := errors.As(err, &unread) // chosen once the version has changed
	if err != nil && !later {
		return err
	}
	for _, dir := range lay.Dirs() {
		if err := fsx.EnsureDir(dir); err != nil {
			return fmt.Errorf("creating the data location failed: %w", cmp.Or(store.CopiesUnread(lay), err))
		}
	}
	if st.Cfg.Log == nil {
		// install's own log file, so a failure that scrolled off the screen
		// can still be read and a diagnostic bundle can include it
		if sink, err := logx.OpenFile(lay.InstallLog(), st.Cfg.Clock, installLogBytes); err == nil {
			defer sink.Close()
			st.Cfg.Log = logx.New(sink, st.Cfg.Clock, nil, "setup")
		}
	}
	if err := st.Aim(ctx); err != nil {
		if sw := (*outcome.SwitchError)(nil); ctx.Err() != nil && (!errors.As(err, &sw) || sw.Code != switchlog.CodeCancelled) {
			return interrupted(steps()[0])
		}
		return err
	}
	cfg := st.Cfg
	cfg.Log.Info("install.start", "install started", "version", cfg.Version, "data", lay.Data)
	ended, err := st.ChangeVersion(ctx)
	st.HandOver.End()
	if on := (*hostswitch.GoesOn)(nil); errors.As(err, &on) {
		return st.Leave(on)
	}
	if sw := (*outcome.SwitchError)(nil); ctx.Err() != nil && (!errors.As(err, &sw) || !sw.InPlace && !sw.Half && !sw.Onwards && sw.Code != switchlog.CodeCancelled) {
		return interrupted(steps()[0])
	}
	if err != nil || ended {
		return err
	}
	if st.Target != nil {
		return st.goesOver(ctx)
	}
	st.After()
	if err := st.ReadsData(ctx); err != nil {
		return err
	}
	if later || st.Switched {
		// A database that was lost has its records back only now.
		if entry, err = st.chooseEntry(); err != nil {
			return err
		}
	}
	db, err := store.Open(lay, store.Options{Reader: cfg.Reader, Version: cfg.Version, Clock: cfg.Clock, Log: cfg.Log,
		SettingsMayPrecede: true})
	if older := (*store.OlderError)(nil); errors.As(err, &older) {
		return older // its text says what to do
	}
	if err != nil {
		return fmt.Errorf("opening the database failed: %w", err)
	}
	defer db.Close()
	if rec := db.Recovery(); rec.Kind != store.NotRecovered {
		fmt.Fprintln(cfg.Err, recoveryWarning(rec))
	}
	if err := db.Migrate(records.Module()); err != nil {
		return fmt.Errorf("preparing the database failed: %w", err)
	}
	st.rec = records.Table{DB: db, Clk: cfg.Clock}
	st.Cfg.Layout.Entry = entry.Place.Path
	if err := st.theEntry().SetUp(ctx, entry); ctx.Err() != nil {
		return interrupted(step{text: "setting up the entry's working folder"})
	} else if err != nil {
		return fmt.Errorf("setting up the entry's working folder failed: %w", err)
	}
	said := &prompt.Counter{W: st.Out}
	told := &prompt.Counter{W: st.Warn}
	st.Out, st.Warn = said, told
	for _, s := range steps() {
		if err := st.runStep(ctx, s); err != nil {
			if on := (*hostswitch.GoesOn)(nil); errors.As(err, &on) {
				return st.Leave(on)
			}
			cfg.Log.Error("install.step", err, "an install step failed", "step", s.name, "result", "failed")
			if ctx.Err() != nil {
				return interrupted(s)
			}
			var sw *outcome.SwitchError
			var login *outcome.NoLogin
			if errors.As(err, &sw) || errors.As(err, &login) {
				return err
			}
			return stoppedAt(s, err)
		}
	}
	cfg.Log.Info("install.end", "install finished")
	st.Out, st.Warn = said.W, told.W
	return st.conclude(ctx, !st.Ran && said.N == 0 && told.N == 0)
}

// installCommand is the command as the errors of install name it, with a version where
// they name one, and "run " where they ask for it again.
var installCommand = regexp.MustCompile(`(\brun )?\bnestbox (?:install\b(?: --version)?|update\b)`)

// said is an error in other words.
type said struct {
	text string
	err  error
}

func (e *said) Error() string { return e.text }
func (e *said) Unwrap() error { return e.err }

// byName has err name a command that can be typed: the link is the last step, so
// before that nestbox is run by its path. An install that was to bring a release is run
// again for it.
func (st *state) byName(err error) error {
	exe := st.typed()
	if err == nil || exe == "nestbox" && st.Cfg.Target == "" {
		return err
	}
	return &said{installCommand.ReplaceAllStringFunc(err.Error(), func(cmd string) string {
		if st.Cfg.Target != "" && strings.HasPrefix(cmd, "run ") && strings.HasSuffix(cmd, "install") {
			cmd += " --version " + st.Cfg.Target
		}
		return strings.Replace(cmd, "nestbox", exe, 1)
	}), err}
}

// interrupted is the error of an install that was ended at a step.
func interrupted(s step) error {
	return fmt.Errorf("install was interrupted at the step \"%s\"; run nestbox install again, steps already done are skipped", s.text)
}

// recoveryWarning is install's line for a database it found missing or
// damaged and replaced.
func recoveryWarning(rec store.Recovery) string {
	what := "missing"
	if rec.Cause == store.Corrupt {
		what = "damaged"
		if rec.Reason != "" {
			what += " (" + rec.Reason + ")"
		}
	}
	done := "started empty"
	if rec.Kind == store.Restored {
		done = "restored from the copy " + rec.From
	}
	return "warning: the database was " + what + " and was " + done + "; steps finished earlier may run again"
}

func (st *state) runStep(ctx context.Context, s step) error {
	_, done, err := st.rec.Get(ctx, s.name)
	if err != nil {
		return err
	}
	skip := done && !s.always
	if skip && s.skip != nil {
		if skip, err = s.skip(ctx, st); err != nil {
			return err
		}
	}
	if skip {
		st.Cfg.Log.Info("install.step", "an install step was done earlier and skipped", "step", s.name, "result", "skipped")
	} else {
		st.fresh = !done
		if !done {
			st.Ran = true
		}
		if err := s.run(ctx, st); errors.Is(err, errNotDone) {
			st.Cfg.Log.Info("install.step", "an install step is left to the next install", "step", s.name, "result", "not_done")
			return nil
		} else if err != nil {
			return err
		}
		if !done || !s.always { // one that runs each time is recorded once
			if err := st.rec.Put(ctx, s.name, "done"); err != nil {
				return err
			}
		}
		st.Cfg.Log.Info("install.step", "an install step finished", "step", s.name, "result", "done")
	}
	if s.after != nil {
		return s.after(ctx, st)
	}
	return nil
}

// stoppedAt is the error of a failed step. A step's own error that already
// says to run install again (setup's own "run nestbox install again", or
// launchd's "run install again") is not followed by the same advice twice;
// the test lists those texts.
func stoppedAt(s step, err error) error {
	if msg := strings.ToLower(err.Error()); strings.Contains(msg, "run nestbox install again") || strings.Contains(msg, "run install again") {
		return fmt.Errorf("install stopped at the step \"%s\" (%s): %w; steps already done are skipped", s.text, s.name, err)
	}
	return fmt.Errorf("install stopped at the step \"%s\" (%s): %w. Fix the problem and run nestbox install again; steps already done are skipped",
		s.text, s.name, err)
}
