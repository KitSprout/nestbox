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
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/setup/ctrlc"
	"nestbox/internal/setup/entryplace"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/prompt"
	"nestbox/internal/setup/purging"
	"nestbox/internal/setup/reach"
	"nestbox/internal/setup/records"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/store"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
)

// Platform is the system service manager of this host as install uses it:
// *service.Manager is the real one.
type Platform interface {
	sysservice.Service
	// Files are the start-at-boot files of spec, whose hashes install records.
	Files(spec sysservice.Spec) []sysservice.File
	// HasBootService reports whether this platform has an administrator-level
	// boot system service to offer (macOS).
	HasBootService() bool
	// BootTodo is the command a person has to run for the system service to
	// start with the host, "" when nothing is left to do.
	BootTodo() string
	// InstallBootService installs it; it asks for the administrator password.
	InstallBootService(ctx context.Context, spec sysservice.Spec) error
	// RemoveBootService takes it away again; it asks for the password.
	RemoveBootService(ctx context.Context) error
	// OtherInstall is the other install whose definition file the loaded
	// system service of this install's name came from; nil when none.
	OtherInstall(ctx context.Context) (*sysservice.OtherInstall, error)
	// Stop unloads the system service and leaves its definition, by which
	// Start loads it again.
	Stop(ctx context.Context) error
	Start(ctx context.Context) error
	// Reachable is why the system service manager does not answer the user.
	Reachable(ctx context.Context) error
	// Supervised says that a package's own supervisor starts nestbox after
	// install.
	Supervised() bool
	// RestartApart asks for the system service's restart from a process
	// inside it, without waiting for it.
	RestartApart(ctx context.Context) error
}

var _ Platform = (*sysservice.Manager)(nil)

// Config is what install needs. Layout, Platform, Dist and Claude are
// required; the rest have defaults.
type Config struct {
	Layout   layout.Layout
	In       io.Reader // answers and the login code; nil: no input
	Out, Err io.Writer // progress; warnings; nil: dropped
	// Self is the executable that runs install: it is copied into the data
	// location. Version names the copy's folder.
	Self    string
	Version string
	// Reader is this program's database reader version (see store.Options).
	Reader int
	// Environ is the process environment in os.Environ form: PATH goes into
	// the system service definition, and Claude Code runs with it.
	Environ []string
	User    string // the account name, for systemd's linger
	// GOOS is the system install words the PATH hint for, as runtime.GOOS
	// names it; "": runtime.GOOS.
	GOOS string
	// Terminal says that input and output are a real terminal, which
	// uninstall requires.
	Terminal bool

	Clock clock.Clock
	Log   *logx.Logger
	// CtrlC gives each Ctrl+C that is typed while install runs; nil: none.
	CtrlC <-chan os.Signal

	Platform Platform
	Dist     download.Dist
	// Claude returns the Claude Code at exe run with env; the real one is
	// claudecli.New.
	Claude func(exe string, env []string) (claudecli.Claude, error)
	Needs  []claudecheck.Need // of the Claude Code taken, by the settings

	// Warden is the running warden, which install asks about the entry. The
	// real one is that of the package socket.
	Warden reach.Warden
	// AddWait is how long install waits for the entry to come online: the
	// value of the setting for a new folder's wait.
	AddWait time.Duration

	// HostName is the name this host takes in session addresses:
	// install writes it as host_name unless host.toml has one. "": none
	// is written, and the setting's default (the hostname) holds.
	HostName string

	// Entry is the place given by --entry for the entry's working folder;
	// "": the recorded place, else the default beside the data location.
	Entry string
	// Listed are the paths of the listed folders, which a new place of the
	// entry may not be, contain or lie in (the home directory excepted).
	Listed []string
	// EntryText is the entry's own CLAUDE.md, written over one already in
	// the given place only when the user says yes.
	EntryText []byte
	// OwnText says whether a CLAUDE.md is a text of nestbox's own, of this version
	// or an earlier one; nil: EntryText alone is.
	OwnText func([]byte) bool

	// TerminalLookPath runs shell as a login of this account starts it,
	// with env, and returns the path `command -v name` gives there, ""
	// when none; the real one is proc.TerminalLookPath. nil: no shell is
	// run, and a link's folder off PATH counts as off PATH after a new
	// login too.
	TerminalLookPath func(ctx context.Context, shell string, env []string, name string) (string, error)

	// WritePlugin writes the plugin of this version into dir for the
	// executable exe. nil: the plugin is written by a later part of install.
	WritePlugin func(dir, exe, version string) error
	// WriteMarket writes the local marketplace of sessions opened by hand
	// into the folder of version and points its fixed path there. nil:
	// nothing is written, and the warden writes it at its start.
	WriteMarket func(lay layout.Layout, version string) error

	// Forms looks at the forms of the data stored on this host; nil: the data
	// fits.
	Forms func(ctx context.Context) (DataForms, error)
	// SetSize is how many bytes the copy of the stored data holds that is made
	// before a conversion; nil: free space is not checked.
	SetSize func(ctx context.Context) (int64, error)
	// FreeSpace is the free space of the disk that holds path; nil: the
	// system's answer.
	FreeSpace func(path string) (int64, error)
	// CheckExtensions names the installed extensions that the program exe cannot
	// run, only those named in versions, and at those, where that is given; nil: none is
	// named.
	CheckExtensions func(ctx context.Context, exe string, versions map[string]string) ([]placing.Resting, error)

	// Target is the version given by --version, "" for the running program. Releases
	// is the site it is fetched from, an error with a code where none can be used;
	// FormsFor is Forms for a program that reads up to the forms in reads; ReadExe
	// has a fetched program say what it is, nil: placing.ReadExe.
	Target string
	// Update has the newest release installed and nothing else done: what `nestbox update`
	// does beside a database that this version does not read.
	Update   bool
	Releases func() (*releases.Source, error)
	FormsFor func(ctx context.Context, reads map[string]int) (DataForms, error)
	ReadExe  func(ctx context.Context, clk clock.Clock, exe string) (placing.Says, error)
	// Back gives what a way back to an earlier version goes by, but for the versions and
	// the releases; nil: nothing of the data stands against one. Declares is what the running
	// program says of itself as a release.
	Back     func(ctx context.Context) (goback.In, error)
	Declares func() releases.Info
	// After is what the install of another program did before it went on with this one;
	// nil for none.
	After *outcome.After

	// KeeperProcs reads which processes the keeper's state names; nil: none.
	KeeperProcs func() stopping.KeeperProcs
	// StopSessions ends the sessions that nestbox opened in Claude Code's background,
	// by the records in db; newest is nestbox's newest Claude Code, "" for none, and
	// env what it runs with. nil: there are none.
	StopSessions func(ctx context.Context, db *store.DB, newest string, env []string) error
	// OpenSessions is how many of them run. nil: none.
	OpenSessions func(ctx context.Context, db *store.DB) (int, error)
	// Procs is the process table install and uninstall read to see that this
	// install's warden and services have ended, and who drives a switch of
	// versions; nil: the system's.
	Procs proc.Proc
	// StopWait is how long they wait for the system service and this
	// install's processes to end; 0: the package stopping's own limit.
	StopWait time.Duration

	// afterPurge runs right after uninstall deleted the data location: a
	// test's writer that comes back.
	afterPurge func()
	// contents is purging.Contents; a test has it fail.
	contents func(layout.Layout) error
}

// defaults fills in what a command needs and was not given.
func (c *Config) defaults() {
	if c.Out == nil {
		c.Out = io.Discard
	}
	if c.Err == nil {
		c.Err = io.Discard
	}
	if c.Clock == nil {
		c.Clock = clock.Real()
	}
	if c.contents == nil {
		c.contents = purging.Contents
	}
}

func (c Config) ownText(b []byte) bool {
	if c.OwnText != nil {
		return c.OwnText(b)
	}
	return len(b) > 0 && bytes.Equal(b, c.EntryText)
}

// state is what the steps share during one run.
type state struct {
	cfg   Config
	rec   records.Table
	lines *prompt.Lines
	out   io.Writer
	warn  io.Writer

	report outcome.Report

	// keys gives Ctrl+C to the part of install that is at work: all of it, or one
	// in which it means something else. handOver is the part of a switch in which
	// it cancels nothing any more once that is goingOn.
	keys          *ctrlc.Keys
	all, handOver *ctrlc.Part
	goingOn       atomic.Bool
	// What is left once the steps have run: why there is no login on a host where
	// nestbox was in place, why the entry is not online, and a warden that does
	// not answer. waitEnded: the user ended the wait.
	// entryAgain: the next install waits for the entry. handUnread is why it is not known whether the
	// plugin is on in the sessions that the user opens.
	noLogin, entryIs      string
	late, handUnread      error
	waitEnded, entryAgain bool

	// removal are the options of an uninstall, nil for anything else.
	removal *UninstallOptions
	// during: a switch is under way, or it is not known; recordsGone: none of the
	// records can be read for it.
	during, recordsGone bool
	saidWait            bool      // the wait for a switch was said
	untaken             time.Time // when a switch that nobody drove was seen first
	// target is the release that this install fetched; nil for the running program,
	// whose version is program0.
	target *published
	along  *switchlog.Claude // the Claude Code that comes along with the switch, nil for none
	// keepClaude is the lock under which the versions of Claude Code are swept, held from
	// before the journal names one of them until the switch is over for this process: the
	// warden before may know nothing of what a journal names.
	keepClaude func()
	program0   string
	// forms0 are the forms of the stored data for the running program.
	forms0 func(ctx context.Context) (DataForms, error)
	// back is the way that this install goes back to an earlier version, nil for none;
	// agreed is what the user said yes to for it.
	back, agreed *goingBack
	saidUnread   bool
	tookOut      bool // of the plugin in the sessions opened by hand
	// restores: the switch puts a saved copy of the data back.
	restores bool
	// over is the switch that waits for idle folders and whose place this install's
	// takes; nil for none.
	over *waiting
	// binChanged: this run placed the first version beside a system service
	// that ran, so a running keeper must restart to run it.
	binChanged bool
	// switched: this run changed the version in place; wereOnline are the
	// folders whose service was online before.
	switched   bool
	wereOnline []string
	// wasUp: nestbox ran when install came, or an install that was killed had
	// stopped it (leftDown), so it runs again whatever comes of this one.
	wasUp, leftDown bool
	// stopsYet are the processes of a stop that was asked for and whose end was
	// not seen.
	stopsYet *stopping.KeeperProcs
	// pending is the switch that the keeper goes on with once the step of the
	// system service has started it.
	pending string
	// byItself: this process drives the switch, not the keeper.
	byItself bool
	said     map[string]bool // the stages of the switch already said
	// wasRunning: the system service was loaded before the system service step.
	wasRunning bool
	// restarted: this run restarted the system service, so the entry is waited for
	// again; firstEntry: this run brought the entry online the first time.
	restarted, firstEntry bool
	// restartLast: install runs inside the system service, so the restart
	// it needs, which ends install too, waits until everything is recorded.
	restartLast bool
	// platformStarts: this version is in place where a package's own supervisor starts
	// nestbox, which does not run yet: the steps put back what is missing, and starting
	// it, the login and the entry are left to what comes after install.
	platformStarts bool
	// unread is why the running warden could not be asked for its version.
	unread error
	// spec is the system service Spec this run works from, once decided.
	spec      *sysservice.Spec
	claudeVer string // the verified Claude Code version
	claudeExe string
	hint      string // printed after the last step
	// runAs is how the next step's command is typed in this terminal: the
	// link's path when its folder is not on PATH; "": nestbox.
	runAs string
	// ran: a step did something this run (one not done before, or one that
	// printed what it did); a rerun with none says nestbox is installed.
	ran bool
	// fresh: the step running has no record, so this is its first run; a
	// step that reads reality on every run reports only then or when it
	// changed something.
	fresh bool
}

// tilde writes a path under the home directory as ~/..., as a person types it.
func (st *state) tilde(p string) string {
	if h := st.cfg.Layout.Home; h != "" {
		if rel, ok := strings.CutPrefix(p, h+string(os.PathSeparator)); ok {
			return "~/" + rel
		}
	}
	return p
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
	stepCopy          = "copy"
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
		{name: stepCopy, text: "placing the nestbox program", run: runCopy, skip: copyInPlace},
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
func Run(ctx context.Context, cfg Config) (outcome.Report, error) {
	cfg.defaults()
	cfg.Err = &ctrlc.Writer{W: cfg.Err}
	st := &state{cfg: cfg, program0: cfg.Version, forms0: cfg.Forms, lines: prompt.New(cfg.In), out: cfg.Out, warn: cfg.Err}
	st.report = outcome.Report{Version: cfg.Version}
	defer st.program().DropOwn()
	keys, stop := ctrlc.Watch(cfg.CtrlC)
	defer stop()
	st.keys = keys
	ctx, st.all = keys.Context(ctx)
	defer st.all.End()
	err := st.byName(st.install(ctx))
	if own := (*outcome.Own)(nil); errors.As(err, &own) {
		return st.report, own
	}
	if err != nil && !errors.Is(err, outcome.ErrNoNewerData) {
		if st.failed(err); st.report.Log != "" {
			st.showLog(st.report.Log)
		}
	}
	return st.report, err
}

func (st *state) install(ctx context.Context) (err error) {
	lay := st.cfg.Layout
	if st.cfg.Update && (st.cfg.Platform.Supervised() || !st.newerData(ctx)) { // a platform brings the versions itself
		return outcome.ErrNoNewerData
	}
	if err := lay.CheckSocket(); err != nil {
		return err
	}
	if err := st.mayInstall(ctx); err != nil {
		return err
	}
	if err := notAnotherInstalls(ctx, st.cfg, toInstallApart); err != nil {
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
	if st.cfg.Log == nil {
		// install's own log file, so a failure that scrolled off the screen
		// can still be read and a diagnostic bundle can include it
		if sink, err := logx.OpenFile(lay.InstallLog(), st.cfg.Clock, installLogBytes); err == nil {
			defer sink.Close()
			st.cfg.Log = logx.New(sink, st.cfg.Clock, nil, "setup")
		}
	}
	if err := st.aim(ctx); err != nil {
		if sw := (*outcome.SwitchError)(nil); ctx.Err() != nil && (!errors.As(err, &sw) || sw.Code != switchlog.CodeCancelled) {
			return interrupted(steps()[0])
		}
		return err
	}
	cfg := st.cfg
	cfg.Log.Info("install.start", "install started", "version", cfg.Version, "data", lay.Data)
	ended, err := st.changeVersion(ctx)
	st.handOver.End()
	if on := (*goesOn)(nil); errors.As(err, &on) {
		return st.leave(on)
	}
	if sw := (*outcome.SwitchError)(nil); ctx.Err() != nil && (!errors.As(err, &sw) || !sw.InPlace && !sw.Half && !sw.Onwards && sw.Code != switchlog.CodeCancelled) {
		return interrupted(steps()[0])
	}
	if err != nil || ended {
		return err
	}
	if st.target != nil {
		return st.goesOver(ctx)
	}
	st.after()
	if err := st.readsData(ctx); err != nil {
		return err
	}
	if later || st.switched {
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
	st.cfg.Layout.Entry = entry.Place.Path
	if err := st.theEntry().SetUp(ctx, entry); ctx.Err() != nil {
		return interrupted(step{text: "setting up the entry's working folder"})
	} else if err != nil {
		return fmt.Errorf("setting up the entry's working folder failed: %w", err)
	}
	said := &prompt.Counter{W: st.out}
	told := &prompt.Counter{W: st.warn}
	st.out, st.warn = said, told
	for _, s := range steps() {
		if err := st.runStep(ctx, s); err != nil {
			if on := (*goesOn)(nil); errors.As(err, &on) {
				return st.leave(on)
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
	st.out, st.warn = said.W, told.W
	return st.conclude(ctx, !st.ran && said.N == 0 && told.N == 0)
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
	if err == nil || exe == "nestbox" && st.cfg.Target == "" {
		return err
	}
	return &said{installCommand.ReplaceAllStringFunc(err.Error(), func(cmd string) string {
		if st.cfg.Target != "" && strings.HasPrefix(cmd, "run ") && strings.HasSuffix(cmd, "install") {
			cmd += " --version " + st.cfg.Target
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
		st.cfg.Log.Info("install.step", "an install step was done earlier and skipped", "step", s.name, "result", "skipped")
	} else {
		st.fresh = !done
		if !done {
			st.ran = true
		}
		if err := s.run(ctx, st); errors.Is(err, errNotDone) {
			st.cfg.Log.Info("install.step", "an install step is left to the next install", "step", s.name, "result", "not_done")
			return nil
		} else if err != nil {
			return err
		}
		if !done || !s.always { // one that runs each time is recorded once
			if err := st.rec.Put(ctx, s.name, "done"); err != nil {
				return err
			}
		}
		st.cfg.Log.Info("install.step", "an install step finished", "step", s.name, "result", "done")
	}
	if s.after != nil {
		return s.after(ctx, st)
	}
	return nil
}

// insideService reports whether install runs inside one of this host's
// services, as a command of a session: their environment names the role.
func (c Config) insideService() bool {
	for _, e := range c.Environ {
		if v, ok := strings.CutPrefix(e, serviceRoleEnv+"="); ok && v != "" {
			return true
		}
	}
	return false
}

// serviceRoleEnv is set in the environment of every service nestbox starts.
const serviceRoleEnv = "NESTBOX_ROLE"

// claudeEnv is the environment Claude Code runs with during install: the
// process environment with CLAUDE_CONFIG_DIR exactly as the layout says (set
// when install was given one, absent otherwise).
func (c Config) claudeEnv() []string {
	var env []string
	for _, e := range c.Environ {
		if !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") {
			env = append(env, e)
		}
	}
	if c.Layout.ConfigDirFromEnv {
		env = append(env, "CLAUDE_CONFIG_DIR="+c.Layout.ConfigDir)
	}
	return env
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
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
