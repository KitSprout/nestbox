// Package config is what an install and an uninstall are given: the host, the program that
// runs, what it reads and how it asks.
package config

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"time"

	"nestbox/internal/claudecheck"
	"nestbox/internal/claudecli"
	"nestbox/internal/clock"
	"nestbox/internal/download"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/placing"
	"nestbox/internal/proc"
	"nestbox/internal/releases"
	"nestbox/internal/setup/goback"
	"nestbox/internal/setup/outcome"
	"nestbox/internal/setup/purging"
	"nestbox/internal/setup/reach"
	"nestbox/internal/setup/stopping"
	"nestbox/internal/store"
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
	// ExtensionServices is how many background services of extensions are on. nil: none.
	ExtensionServices func(ctx context.Context, db *store.DB) (int, error)
	// Procs is the process table install and uninstall read to see that this
	// install's warden and services have ended, and who drives a switch of
	// versions; nil: the system's.
	Procs proc.Proc
	// StopWait is how long they wait for the system service and this
	// install's processes to end; 0: the package stopping's own limit.
	StopWait time.Duration

	// AfterPurge runs right after uninstall deleted the data location: a
	// test's writer that comes back.
	AfterPurge func()
	// Contents is purging.Contents; a test has it fail.
	Contents func(layout.Layout) error
}

// Defaults fills in what a command needs and was not given.
func (c *Config) Defaults() {
	if c.Out == nil {
		c.Out = io.Discard
	}
	if c.Err == nil {
		c.Err = io.Discard
	}
	if c.Clock == nil {
		c.Clock = clock.Real()
	}
	if c.Contents == nil {
		c.Contents = purging.Contents
	}
}

// IsOwnText says whether b is nestbox's own text of the entry, by OwnText where that is given.
func (c Config) IsOwnText(b []byte) bool {
	if c.OwnText != nil {
		return c.OwnText(b)
	}
	return len(b) > 0 && bytes.Equal(b, c.EntryText)
}

// InsideService reports whether install runs inside one of this host's
// services, as a command of a session: their environment names the role.
func (c Config) InsideService() bool {
	for _, e := range c.Environ {
		if v, ok := strings.CutPrefix(e, ServiceRoleEnv+"="); ok && v != "" {
			return true
		}
	}
	return false
}

// ServiceRoleEnv is set in the environment of every service nestbox starts.
const ServiceRoleEnv = "NESTBOX_ROLE"

// ClaudeEnv is the environment Claude Code runs with during install: the
// process environment with CLAUDE_CONFIG_DIR exactly as the layout says (set
// when install was given one, absent otherwise).
func (c Config) ClaudeEnv() []string {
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

// UninstallOptions tune Uninstall.
type UninstallOptions struct {
	// Purge also deletes the data location and the entry's working folder:
	// the folder itself only if nestbox created it, otherwise what nestbox
	// put in it.
	Purge bool
}

// DataState is how the data stored on this host stands to the program that is
// installed.
type DataState int

const (
	DataFits   DataState = iota // this program reads it as it is
	DataOlder                   // it is converted first
	DataTooOld                  // it is older than this program converts
	DataTooNew                  // it is in a form later than this program reads
)

// DataForms is what a look at the forms of the stored data found.
type DataForms struct {
	State DataState
	// Forms are those that keep this program from reading the data as it is.
	Forms []DataForm
	// By is, for DataTooOld, the version to install first and, for
	// DataTooNew, the one that wrote the data; "" when it is not known.
	By string
	// Why says, for data that no version converts, what it is and what to do;
	// "" for any other.
	Why string
}

// DataForm is one long-kept format of the stored data: the form it has on this
// host and the highest one this program reads.
type DataForm struct {
	Name        string
	Have, Reads int
}

// ExtensionsUnread: the records of the extensions cannot be read, so that none can be
// checked, which stops no install.
type ExtensionsUnread struct{ Err error }

func (e *ExtensionsUnread) Error() string { return e.Err.Error() }

func (e *ExtensionsUnread) Unwrap() error { return e.Err }
