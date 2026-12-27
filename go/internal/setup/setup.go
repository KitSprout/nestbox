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
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/fsx"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/proc"
	"nestbox/internal/setup/outcome"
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

	Platform Platform
	Dist     download.Dist
	// Claude returns the Claude Code at exe run with env; the real one is
	// claudecli.New.
	Claude func(exe string, env []string) (claudecli.Claude, error)

	// Warden is the running warden, which install asks about the entry. The
	// real one is SocketWarden.
	Warden Warden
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
	// CheckExtensions names the installed extensions that this version cannot
	// run; nil: none is named.
	CheckExtensions func(ctx context.Context) ([]switchlog.Extension, error)

	// KeeperProcs reads which processes the keeper's state names; nil: none.
	KeeperProcs func() stopping.KeeperProcs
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
	rec   records
	lines *lineReader
	out   io.Writer
	warn  io.Writer

	report outcome.Report

	// removal are the options of an uninstall, nil for anything else.
	removal *UninstallOptions
	// during: a switch is under way, or it is not known; recordsGone: none of the
	// records can be read for it.
	during, recordsGone bool
	saidWait            bool      // the wait for a switch was said
	untaken             time.Time // when a switch that nobody drove was seen first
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
	st := &state{cfg: cfg, lines: newLineReader(cfg.In), out: cfg.Out, warn: cfg.Err}
	st.report = outcome.Report{Version: cfg.Version}
	defer st.dropOwn()
	err := st.install(ctx)
	if err != nil {
		if st.failed(err); st.report.Log != "" {
			st.showLog(st.report.Log)
		}
	}
	return st.report, err
}

func (st *state) install(ctx context.Context) (err error) {
	lay := st.cfg.Layout
	if err := lay.CheckSocket(); err != nil {
		return err
	}
	if err := notAnotherInstalls(ctx, st.cfg, toInstallApart); err != nil {
		return err
	}
	entry, err := chooseEntry(st.cfg)
	var unread *recordsUnread
	later := errors.As(err, &unread) // chosen once the version has changed
	if err != nil && !later {
		return err
	}
	for _, dir := range lay.Dirs() {
		if err := fsx.EnsureDir(dir); err != nil {
			return fmt.Errorf("creating the data location failed: %w", err)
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
	cfg := st.cfg
	cfg.Log.Info("install.start", "install started", "version", cfg.Version, "data", lay.Data)
	ended, err := st.changeVersion(ctx)
	if sw := (*outcome.SwitchError)(nil); ctx.Err() != nil && (!errors.As(err, &sw) || !sw.InPlace && !sw.Half) {
		return interrupted(steps()[0])
	}
	if err != nil || ended {
		return err
	}
	if later || st.switched {
		// A database that was lost has its records back only now.
		if entry, err = chooseEntry(cfg); err != nil {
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
	if err := db.Migrate(Module()); err != nil {
		return fmt.Errorf("preparing the database failed: %w", err)
	}
	st.rec = records{db: db, clk: cfg.Clock}
	if err := st.setUpEntry(ctx, entry); err != nil {
		return fmt.Errorf("setting up the entry's working folder failed: %w", err)
	}
	said := &countingWriter{w: st.out}
	told := &countingWriter{w: st.warn}
	st.out, st.warn = said, told
	for _, s := range steps() {
		if err := st.runStep(ctx, s); err != nil {
			cfg.Log.Error("install.step", err, "an install step failed", "step", s.name, "result", "failed")
			if ctx.Err() != nil {
				return interrupted(s)
			}
			if sw := (*outcome.SwitchError)(nil); errors.As(err, &sw) {
				return err
			}
			return stoppedAt(s, err)
		}
	}
	cfg.Log.Info("install.end", "install finished")
	st.out, st.warn = said.w, told.w
	if st.unread != nil {
		defer fmt.Fprintf(st.warn, "It is not known which nestbox version runs. If it is an earlier one, %s runs from the "+
			"system service's next start, such as after a restart of this host.\n", st.cfg.Version)
	}
	defer func() {
		if st.restartLast {
			if err = st.restartApart(ctx); err != nil {
				err = fmt.Errorf("the new nestbox program is in place but %w; it runs from the system service's next start", err)
			}
		}
	}()
	// The result goes to standard output; progress and hint lines to
	// standard error.
	end := func(how, line string) {
		st.report.Outcome, st.report.Message = how, line
		fmt.Fprintln(st.out, line)
		fmt.Fprint(st.warn, st.hint)
	}
	if !st.ran && said.n == 0 && told.n == 0 {
		// A rerun that found every step done says so, and how the entry is.
		end(outcome.AlreadyInstalled, "nestbox is already installed. "+st.entryLine(ctx))
		st.wardenSilent()
		return nil
	}
	if st.switched {
		left, err := st.waitOnline(ctx, st.wereOnline)
		switch {
		case ctx.Err() != nil:
			return interrupted(steps()[0])
		case err != nil:
			return &outcome.SwitchError{From: st.report.From, To: cfg.Version, Stage: switchlog.StageStart, Code: switchlog.CodeStartFailed,
				Reason: "the warden does not answer: " + err.Error(), InPlace: true, Log: lay.KeeperLog(), Err: err}
		case len(left) > 0:
			st.report.NotOnline = left
			end(outcome.Installed, notOnlineLine(left))
			return nil
		}
	}
	if st.unread != nil || st.switched && !slices.Contains(st.wereOnline, entryShort) {
		end(outcome.Installed, "nestbox is installed. "+st.entryLine(ctx))
		st.wardenSilent()
		return nil
	}
	// The entry starts with no session, so the app shows it only as a folder of
	// this computer.
	st.report.Entry = stateOnline
	end(outcome.Installed, "nestbox is installed. The entry is online in the Claude app: Code, Devices, this computer, "+
		filepath.Base(st.cfg.Layout.Entry)+".")
	if st.firstEntry {
		runAs := st.runAs
		if runAs == "" {
			runAs = "nestbox"
		}
		fmt.Fprintf(st.warn, "Next: %s add <path>\n", runAs)
	}
	return nil
}

// wardenSilent gives the exit code of an install beside a warden that did not
// answer.
func (st *state) wardenSilent() {
	if st.unread != nil {
		st.report.Exit = api.ExitWardenDown
	}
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

// countingWriter counts what the steps print.
type countingWriter struct {
	w io.Writer
	n int
}

// LineEnded passes the end of an open line on to an output that lays out
// lines.
func (c *countingWriter) LineEnded() {
	if e, ok := c.w.(lineEnder); ok {
		e.LineEnded()
	}
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += n
	return n, err
}

// entryLine is the entry's state as a rerun reads it: online, another
// state with its reason, or unknown when the warden does not answer.
func (st *state) entryLine(ctx context.Context) string {
	switch {
	case st.cfg.Warden == nil:
		return "The entry's state is unknown."
	case errors.Is(st.unread, api.ErrNoWarden):
		return "The entry's state is unknown: the warden is not answering yet."
	case st.unread != nil:
		return "The entry's state is unknown: " + st.unread.Error() + "."
	}
	state, reason, err := st.entryState(ctx)
	if err == nil {
		st.report.Entry = state
	}
	switch {
	case err != nil:
		return "The entry's state is unknown: " + err.Error() + "."
	case reason != "":
		return fmt.Sprintf("The entry is %s (%s).", state, reasonWords(reason))
	}
	return "The entry is " + state + "."
}

func (st *state) runStep(ctx context.Context, s step) error {
	_, done, err := st.rec.get(ctx, s.name)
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
		if err := s.run(ctx, st); err != nil {
			return err
		}
		if err := st.rec.put(ctx, s.name, "done"); err != nil {
			return err
		}
		st.cfg.Log.Info("install.step", "an install step finished", "step", s.name, "result", "done")
	}
	if s.after != nil {
		return s.after(ctx, st)
	}
	return nil
}

// lineReader reads answers and the pasted code line by line, so that a wait
// for input ends with the context.
type lineReader struct {
	r *bufio.Reader
	// ended says the last line read ended with the Enter the terminal
	// echoed, so the cursor is already on a new line.
	ended bool
}

// endLine moves the output to a new line after an answer, unless the
// terminal's echo of Enter already did.
func (st *state) endLine() {
	if !st.lines.ended {
		fmt.Fprintln(st.out)
		return
	}
	if e, ok := st.out.(lineEnder); ok {
		e.LineEnded()
	}
}

// lineEnder is an output that lays out whole lines (textfmt's LineWriter):
// it is told when the terminal's echo ended the line it left open.
type lineEnder interface{ LineEnded() }

func newLineReader(in io.Reader) *lineReader {
	if in == nil {
		return &lineReader{}
	}
	return &lineReader{r: bufio.NewReader(in)}
}

// errNoInput: the input ended before a line came.
var errNoInput = errors.New("the input ended before an answer came")

// line reads one line, without its end; at the end of input a half line is
// returned, and none is errNoInput.
func (l *lineReader) line(ctx context.Context) (string, error) {
	if l.r == nil {
		l.ended = false
		return "", errNoInput
	}
	type result struct {
		s   string
		err error
	}
	ch := make(chan result, 1)
	go func() {
		s, err := l.r.ReadString('\n')
		ch <- result{s, err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case r := <-ch:
		l.ended = strings.HasSuffix(r.s, "\n")
		if r.err != nil && r.s == "" {
			return "", errNoInput
		}
		return strings.TrimSpace(r.s), nil
	}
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
