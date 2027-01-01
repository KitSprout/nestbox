// Package sysservice starts nestbox at boot through the platform's service
// manager (launchd on macOS, systemd on Linux) and checks and puts back the
// start-at-boot file. The platform is chosen by the layout's installation
// kind; every call to the system service manager goes through an injected Runner, so
// tests never reach a real one. It registers nothing with the core: the caller
// (setup at install, the warden for the periodic check) drives it.
package sysservice

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
	"syscall"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
	"nestbox/internal/pattern"
	"nestbox/internal/proc"
)

// Fixed values.
const (
	// KeeperLabel is the launchd label of the keeper's LaunchAgent at the
	// account's default data location (Names gives an install's own).
	KeeperLabel = "nestbox.keeper"
	// BootLabel is the launchd label of the macOS boot system service, a
	// LaunchDaemon whose only action at boot is to bootstrap the keeper's
	// LaunchAgent into the user's background domain.
	BootLabel = "nestbox.boot"
	// SystemdUnit is the name of the systemd user unit.
	SystemdUnit = "nestbox.service"
	// LaunchdExitTimeoutSeconds is how long launchd waits after SIGTERM
	// before SIGKILL: the keeper stops every service gracefully and gives up
	// waiting after 15 s.
	//
	//nestbox:fixed launchd_exit_timeout
	LaunchdExitTimeoutSeconds = 30
	// DefaultPlugin is the Unraid plugin's name when the environment names none.
	DefaultPlugin = "nestbox"
	// DefaultS6Dir is where s6-overlay keeps a running longrun's supervision
	// folder.
	DefaultS6Dir = "/run/service/nestbox"
	// SystemdStopTimeoutSeconds is the same wait for systemd.
	SystemdStopTimeoutSeconds = 30
)

// ErrUnsupported is returned for an installation kind that has no service
// manager handled here.
var ErrUnsupported = errors.New("system service: no start at boot is built for this installation")

// Environment is the installation this process runs in, read from its
// platform, its environment and the files that mark Unraid.
func Environment() (layout.Env, error) {
	return layout.Detect(runtime.GOOS, os.Getenv, func(p string) bool { _, err := os.Stat(p); return err == nil })
}

// Here is the manager of the installation this process runs in, with its
// layout.
func Here(lay layout.Layout, env layout.Env) (*Manager, error) {
	return New(Config{Layout: lay, Env: env, Plugin: PluginName(os.Getenv)})
}

// Service is the platform's way of starting the keeper at boot.
type Service interface {
	// Install writes the definition and loads it, so the keeper runs now and
	// at every boot. Calling it again rewrites the definition and keeps the
	// service loaded.
	Install(ctx context.Context, spec Spec) error
	// Remove unloads the service and deletes its definition. It may return
	// while the keeper still stops its services; Running reports the
	// service until the manager has let it go.
	Remove(ctx context.Context) error
	// Running reports whether the system service manager has the service loaded
	// and running.
	Running(ctx context.Context) (bool, error)
	// Restart restarts the loaded service in place, so the keeper runs the
	// executable the bin link names now.
	Restart(ctx context.Context) error
	// StartsAtBoot is what starts nestbox with the host; own says that it is
	// this service, by nestbox's own files.
	StartsAtBoot() (by string, own bool)
	// OwnFiles are nestbox's own start-at-boot files, whoever starts it.
	OwnFiles(spec Spec) []File
}

// Spec is what a definition is made from.
type Spec struct {
	Exe  string            `json:"exe"`            // absolute path the service starts, with the argument "keeper"
	Env  map[string]string `json:"env,omitempty"`  // environment of the keeper (PATH, CLAUDE_CONFIG_DIR and the data location's variable among it)
	User string            `json:"user,omitempty"` // account name, for systemd's linger; may be empty
}

// ExitError is a command that ran and exited with a status other than 0, which
// can be its answer. One that could not be started, or that RealRunner saw cut off
// before it answered, is any other error.
type ExitError struct {
	Code int
	Out  []byte
}

func (e *ExitError) Error() string {
	s := fmt.Sprintf("exit status %d", e.Code)
	if out := outText(e.Out); out != "" {
		s += ": " + out
	}
	return s
}

// failed is the error of a command: what it was, how it ended and, where that
// does not say it already, what it printed.
func failed(what string, out []byte, err error) error {
	if text := outText(out); text != "" && !strings.Contains(err.Error(), text) {
		return fmt.Errorf("%s: %w: %s", what, err, text)
	}
	return fmt.Errorf("%s: %w", what, err)
}

// Runner runs a system service manager's command and returns its combined output. A
// non-zero exit is an *ExitError.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// RealRunner runs the command for real, without a terminal. One that is
// cancelled ends with whatever it started. One that ends by ctx or by a signal
// has not answered: its error is that of ctx or names the signal.
func RealRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	return runReal(ctx, 0, name, args...)
}

// runReal is RealRunner with the time for which an output that stayed open is
// read; 0 is proc.Run's own.
func runReal(ctx context.Context, outputWait time.Duration, name string, args ...string) ([]byte, error) {
	c := proc.Command{Path: name, Args: args, Stdout: proc.Output{Keep: proc.All}, Joined: true, OutputWait: outputWait, Clock: clock.Real()}
	if name == "loginctl" {
		// It may ask for a password at the terminal. For any other, Ctrl+C there is
		// for the caller, not for a stop or a start that is under way.
		c.Group = proc.CallersGroup
	}
	e, err := proc.Run(ctx, c)
	if err != nil {
		return nil, err
	}
	// Ended.OutputErr is no failure: something the command started keeps its
	// output open. Ended.KillErr has no place here: there is no log, and that the
	// command was cut off is told.
	switch {
	case e.Why != proc.ByItself:
		return e.Stdout, ctx.Err()
	case e.Signal != 0:
		return e.Stdout, e.Err()
	}
	return e.Stdout, wrapExit(e.Stdout, e.Err())
}

// TerminalRunner runs the command for real attached to the user's terminal,
// for a command that asks for the administrator password. An end by a signal is
// an *ExitError here too.
func TerminalRunner(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return nil, wrapExit(nil, cmd.Run())
}

// ApartRunner starts the command for real in a session of its own and does
// not wait for it: it asks for a restart that ends the caller, whose stop
// would end a waited command (the caller's context is cancelled, its waiter
// sees a signal) before it could report. Only a command that cannot be
// started is an error.
func ApartRunner(_ context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.Command(name, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return nil, nil
}

func wrapExit(out []byte, err error) error {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &ExitError{Code: ee.ExitCode(), Out: out}
	}
	return err
}

func exitedNonZero(err error) bool {
	var ee *ExitError
	return errors.As(err, &ee)
}

func outText(out []byte) string { return strings.TrimSpace(string(out)) }

// Config is what a Manager needs. Zero fields take the real values.
type Config struct {
	Layout layout.Layout
	Env    layout.Env // the installation kind; it chooses the platform
	Run    Runner     // nil: RealRunner
	// RunTTY runs the commands that ask for an administrator password; nil:
	// TerminalRunner.
	RunTTY Runner
	// Apart starts a command that must outlive the caller and is not
	// waited for (ApartRunner); nil: ApartRunner, or Run where Run is given.
	Apart Runner
	UID   int // user id for launchd's domain; zero: the process's own
	// SystemDir is the folder of system LaunchDaemons; empty:
	// /Library/LaunchDaemons. Tests give a temporary folder.
	SystemDir string
	// Plugin is the Unraid plugin whose control script and files are used;
	// empty: DefaultPlugin.
	Plugin string
	// Root is the root of the Unraid system's files (the boot device and the
	// plugin's folder); empty: /. Tests give a temporary folder.
	Root string
	// S6Dir is the supervision folder of the add-on's s6 longrun; empty:
	// DefaultS6Dir.
	S6Dir string
	// AccountHome is the home of the account in the user database, which
	// the default data location is worked out from; empty: the real one.
	AccountHome string
	// User is the account whose lingering starts a systemd user service with
	// the host; empty: the one this process runs as. LingerDir is where
	// systemd keeps who has it; empty: /var/lib/systemd/linger.
	User, LingerDir string
	// SystemdDir is the folder that is there where systemd started the host;
	// empty: /run/systemd/system.
	SystemdDir string
	// Starter starts nestbox with the host in the place of nestbox's own files; nil:
	// nobody does. Tests give a stand-in.
	Starter Starter

	names Names // worked out by New
}

// File is one start-at-boot file: where it is, what install writes there, and
// whether nestbox may put it back by itself.
type File struct {
	Path       string
	Content    []byte
	Restorable bool        // false for a file that needs administrator rights
	Mode       os.FileMode // 0: 0644
}

// backend is one platform's system service manager.
type backend interface {
	files(spec Spec) []File
	install(ctx context.Context, spec Spec) error
	remove(ctx context.Context) error
	running(ctx context.Context) (bool, error)
	restart(ctx context.Context) error
	// stop unloads the service and leaves its definition; start loads it by
	// the definition that is there.
	stop(ctx context.Context) error
	start(ctx context.Context) error
	// restartApart asks for a restart that ends the caller, apart from it
	// and without waiting: an error only when it could not be asked for.
	restartApart(ctx context.Context) error
	// reload makes the system service manager know a file that was written;
	// back says that it was put back, so what install set for it is set again.
	reload(ctx context.Context, back bool) error
	// bootService is the administrator-level part, nil where there is none.
	bootService() bootService
	// definition is the system service's name and its definition file.
	definition() (name, file string)
	// loadedFrom is the definition file the system service manager reports
	// for a loaded system service of this name; "" when none is loaded or
	// the manager names none.
	loadedFrom(ctx context.Context) (string, error)
	// bootTodo is the command that makes the system service start with the
	// host, "" when it does or bootService is for it.
	bootTodo() string
}

// bootService is the macOS boot system service: install and remove need
// administrator rights.
type bootService interface {
	install(ctx context.Context, spec Spec) error
	remove(ctx context.Context) error
}

// Manager is the real Service for one installation kind, with the
// start-at-boot file check.
type Manager struct {
	b     backend
	cfg   Config
	names Names
}

var _ Service = (*Manager)(nil)

// New returns the Manager of cfg.Env.
func New(cfg Config) (*Manager, error) {
	if cfg.Apart == nil {
		cfg.Apart = cfg.Run
		if cfg.Apart == nil {
			cfg.Apart = ApartRunner
		}
	}
	if cfg.Run == nil {
		cfg.Run = RealRunner
	}
	if cfg.RunTTY == nil {
		cfg.RunTTY = TerminalRunner
	}
	if cfg.UID == 0 {
		cfg.UID = os.Getuid()
	}
	if cfg.SystemDir == "" {
		cfg.SystemDir = "/Library/LaunchDaemons"
	}
	if cfg.Plugin == "" {
		cfg.Plugin = DefaultPlugin
	}
	if cfg.Root == "" {
		cfg.Root = "/"
	}
	if cfg.S6Dir == "" {
		cfg.S6Dir = DefaultS6Dir
	}
	if cfg.AccountHome == "" {
		cfg.AccountHome = accountHome()
	}
	if cfg.User == "" {
		if u, err := user.Current(); err == nil {
			cfg.User = u.Username
		}
	}
	if cfg.LingerDir == "" {
		cfg.LingerDir = "/var/lib/systemd/linger"
	}
	if cfg.SystemdDir == "" {
		cfg.SystemdDir = "/run/systemd/system"
	}
	cfg.names = namesFor(cfg)
	m := &Manager{cfg: cfg, names: cfg.names}
	switch cfg.Env {
	case layout.HAAddon:
		m.b = &s6{cfg: cfg}
	case layout.Unraid:
		m.b = &unraid{cfg: cfg}
	case layout.MacOS:
		m.b = &launchd{cfg: cfg}
	case layout.Linux:
		m.b = &systemd{cfg: cfg}
	default:
		return nil, fmt.Errorf("%w (%v)", ErrUnsupported, cfg.Env)
	}
	if by := starterOf(cfg); by != nil {
		m.b = &taken{yielding: m.b.(yielding), by: by}
	}
	return m, nil
}

func (m *Manager) Install(ctx context.Context, spec Spec) error { return m.b.install(ctx, spec) }
func (m *Manager) Remove(ctx context.Context) error             { return m.b.remove(ctx) }
func (m *Manager) Running(ctx context.Context) (bool, error)    { return m.b.running(ctx) }
func (m *Manager) Restart(ctx context.Context) error            { return m.b.restart(ctx) }

// Stop unloads the system service and leaves its definition, so that Start
// loads it again as it was. It may return while the keeper still stops its
// services, as Remove does.
func (m *Manager) Stop(ctx context.Context) error { return m.b.stop(ctx) }

// Start loads the system service by the definition that is there.
func (m *Manager) Start(ctx context.Context) error { return m.b.start(ctx) }

// Reachable is why the system service manager of this host does not answer the user,
// nil where it does or where nestbox does not run by it: the user's systemd is not
// there for a shell without a login session.
func (m *Manager) Reachable(ctx context.Context) error {
	if s, ok := m.b.(*systemd); ok {
		return s.reachable(ctx)
	}
	return nil
}

// Supervised says that a package's own supervisor starts nestbox after the
// package ran install, so that install does not start it where it did not run.
func (m *Manager) Supervised() bool { return m.cfg.Env == layout.HAAddon }

// RestartApart restarts the system service from a process inside it, such as
// a command in one of its sessions: the request is made so that the restart,
// which ends the caller, still happens, and is not waited for.
func (m *Manager) RestartApart(ctx context.Context) error { return m.b.restartApart(ctx) }

// Files returns the start-at-boot files of spec: the keeper's definition and,
// on macOS, the boot system service's definition.
func (m *Manager) Files(spec Spec) []File { return m.b.files(spec) }

// Enabled asks the system service manager whether it starts nestbox by the definition it
// has. One where that cannot be turned off beside the definition says yes.
func (m *Manager) Enabled(ctx context.Context) (bool, error) {
	if b, ok := m.b.(interface {
		enabled(context.Context) (bool, error)
	}); ok {
		return b.enabled(ctx)
	}
	return true, nil
}

// BootTodo is the command a person has to run for the system service to start
// with the host and outlive their login, "" when nothing is left to do or the
// boot system service is for it (HasBootService).
func (m *Manager) BootTodo() string { return m.b.bootTodo() }

// HasBootService reports whether this platform has an administrator-level
// boot system service to offer (macOS).
func (m *Manager) HasBootService() bool { return m.b.bootService() != nil }

// InstallBootService installs the boot system service through sudo, which asks for the
// administrator password on the terminal.
func (m *Manager) InstallBootService(ctx context.Context, spec Spec) error {
	bs := m.b.bootService()
	if bs == nil {
		return ErrUnsupported
	}
	return bs.install(ctx, spec)
}

// RemoveBootService removes the boot system service through sudo.
func (m *Manager) RemoveBootService(ctx context.Context) error {
	bs := m.b.bootService()
	if bs == nil {
		return ErrUnsupported
	}
	return bs.remove(ctx)
}

// Hash is the SHA-256 recorded at install for a file's content, in hex.
func Hash(content []byte) string {
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

// shQuote quotes s for a POSIX shell: inside single quotes, each ' as '\”.
func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

var envName = pattern.Late(`^[A-Za-z_][A-Za-z0-9_]*$`)

// checkEnv refuses an environment a shell file cannot hold: a name that is not
// a shell variable name, or a value with a line break or a NUL.
func checkEnv(env map[string]string) error {
	for k, v := range env {
		if !envName().MatchString(k) || strings.ContainsAny(v, "\n\x00") {
			return fmt.Errorf("the environment variable %q cannot be written into a shell file", k)
		}
	}
	return nil
}

// xmlEscape escapes text for a plist.
func xmlEscape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&apos;").Replace(s)
}

func asExit(err error, target **ExitError) bool { return errors.As(err, target) }
