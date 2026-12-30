package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/core/settingsfile"
	"nestbox/internal/folders"
	"nestbox/internal/fsx"
	"nestbox/internal/ipc"
	"nestbox/internal/keeper"
	"nestbox/internal/layout"
	"nestbox/internal/logx"
	"nestbox/internal/resources"
	"nestbox/internal/settings"
	"nestbox/internal/store"
	"nestbox/internal/sysservice"
)

// testBuild is "1" only in the tests' own build, set with
// -ldflags "-X nestbox/internal/app.testBuild=1"; a release never sets it.
// It lets the test variables (NESTBOX_TEST_*) through.
var testBuild = ""

func isTestBuild() bool { return testBuild == "1" }

// Places and names of the two long-running roles.
const (
	// keeperScaleEnv, read only in a test build, multiplies the waits the
	// keeper times itself (keeper.Config.TimerScale).
	keeperScaleEnv = "NESTBOX_TEST_KEEPER_TIMER_SCALE"
	// applyFollowScaleEnv, read only in a test build, multiplies the wait of a
	// command for a confirmed change still being applied.
	applyFollowScaleEnv = "NESTBOX_TEST_APPLY_FOLLOW_SCALE"
	// wardenScaleEnv, read only in a test build, multiplies the waits the
	// warden times itself: the health request to the keeper and the online
	// module's wait for a started service to register. A scenario sets it
	// with the keeper's scale, so the two stay in proportion.
	wardenScaleEnv = "NESTBOX_TEST_WARDEN_TIMER_SCALE"
	testEnvPrefix  = "NESTBOX_TEST_"
	// keeperFD is the warden's end of its connection to the keeper.
	keeperFD = 3
	// logFileBytes is the size at which the keeper's and the warden's log
	// files are rotated until the settings are read: the default of the
	// setting limits.log_file_mb.
	logFileBytes = 10 << 20
	// defaultHostName names the host when the hostname gives no
	// usable name.
	defaultHostName = "host"
)

// keeperSignals takes over SIGTERM and SIGINT for the keeper role; until it
// runs, the Go runtime ends the process on either.
var keeperSignals = func() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
}

// Keeper is the role "nestbox keeper", which the system service manager starts: it
// holds the warden and the services until SIGTERM or SIGINT, then stops them.
// The signals are taken over first: a keeper that has just replaced itself
// with a new version (the same process) is asked to stop by the system
// service manager at any moment, and a stop that ended it by the signal would have the
// system service manager start the previous keeper again.
func Keeper(stderr io.Writer, e env) int {
	ctx, stop := keeperSignals()
	defer stop()
	lay, err := e.Layout()
	if err != nil {
		fmt.Fprintf(stderr, "nestbox keeper: the data location cannot be worked out: %v\n", err)
		return 1
	}
	exe, err := os.Executable()
	if err != nil {
		fmt.Fprintf(stderr, "nestbox keeper: %v\n", err)
		return 1
	}
	if err := prepare(lay); err != nil {
		fmt.Fprintf(stderr, "nestbox keeper: %v\n", err)
		return 1
	}
	clk := clock.Real()
	sink, err := logx.OpenFile(lay.KeeperLog(), clk, logFileBytes)
	if err != nil {
		fmt.Fprintf(stderr, "nestbox keeper: %v\n", err)
		return 1
	}
	defer sink.Close()
	levels := logx.NewLevels()
	log := logx.New(sink, clk, levels, "keeper")
	tuneKeeperLogs(lay, sink, levels, log)
	err = keeper.Run(ctx, keeper.Config{Layout: lay, Clock: clk, WardenExe: exe, WardenArgs: []string{"warden"},
		WardenEnv: processEnv(os.Environ(), isTestBuild()), Version: version,
		Log: log, Levels: levels, SetLogFileBytes: sink.SetMaxBytes, TimerScale: timerScale(os.Getenv, isTestBuild())})
	if err != nil {
		fmt.Fprintf(stderr, "nestbox keeper: %v\n", err)
		return 1
	}
	return 0
}

// Warden is the role "nestbox warden", which the keeper starts with its end
// of their connection as file descriptor 3: the core with the program's
// modules, serving the local socket until SIGTERM or SIGINT, or until the
// keeper's connection ends (the keeper is gone, and a new keeper starts a new
// warden).
func Warden(stderr io.Writer, e env) int {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	// Before the layout, which reads the entry's place from the database.
	places, err := platformLayout()
	if err != nil {
		fmt.Fprintf(stderr, "nestbox warden: the data location cannot be worked out: %v\n", err)
		return 1
	}
	release, err := holdStoredData(ctx, places)
	if err != nil {
		fmt.Fprintf(stderr, "nestbox warden: %v\n", err)
		return 1
	}
	defer release()
	lay, err := e.Layout()
	if err != nil {
		fmt.Fprintf(stderr, "nestbox warden: the data location cannot be worked out: %v\n", err)
		return 1
	}
	conn, err := keeperConn(keeperFD)
	if err != nil {
		fmt.Fprintf(stderr, "nestbox warden: no connection to the keeper on file descriptor %d (the keeper starts "+
			"the warden; run nestbox keeper or start the system service instead): %v\n", keeperFD, err)
		return 1
	}
	defer conn.Close()
	if err := prepare(lay); err != nil {
		fmt.Fprintf(stderr, "nestbox warden: %v\n", err)
		return 1
	}
	hostname, _ := os.Hostname()
	kind, _ := sysservice.Environment() // an unsupported platform stops at layout above
	err = runWarden(ctx, wardenSetup{lay: lay, env: kind, keeper: conn, clk: clock.Real(), host: hostName(hostname),
		keeperPID: os.Getppid(), passed: release})
	if err != nil {
		fmt.Fprintf(stderr, "nestbox warden: %v\n", err)
		return 1
	}
	return 0
}

// keeperConn is the connection the warden inherited from the keeper as file
// descriptor fd. Anything there but a socket is left alone: the descriptor
// may belong to something else of this process.
func keeperConn(fd int) (net.Conn, error) {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return nil, fmt.Errorf("not open: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFSOCK {
		return nil, errors.New("not a socket")
	}
	f := os.NewFile(uintptr(fd), "keeper")
	defer f.Close()
	return net.FileConn(f)
}

// wardenSetup is what runWarden needs beyond the modules.
type wardenSetup struct {
	lay       layout.Layout
	env       layout.Env // the kind of installation; zero: the platform's plain one
	keeper    io.ReadWriter
	clk       clock.Clock
	host      string
	keeperPID int
	passed    func()               // core.Options.Passed
	modules   func() []core.Module // for a test in this process; nil for the program's
}

// runWarden runs the core over the program's modules until ctx ends or the
// keeper's connection ends, with its records in the warden's log file.
func runWarden(ctx context.Context, s wardenSetup) error {
	sink, err := logx.OpenFile(s.lay.WardenLog(), s.clk, logFileBytes)
	if err != nil {
		return err
	}
	defer sink.Close()
	levels := logx.NewLevels()
	log := logx.New(sink, s.clk, levels, "warden")
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	link := &endOnClose{rw: s.keeper, end: func(err error) {
		log.Info("warden.keeper_gone", "the keeper's connection ended; the warden ends", "error", errText(err))
		cancel()
	}}
	host := s.host
	if host == "" {
		host = defaultHostName
	}
	if isTestBuild() {
		log.Info("warden.test_flush", "the tests' own build: whether written files wait for the disk", "files", fsx.Flushes())
	}
	mods, standIns := wardenModules(os.Getenv, isTestBuild())
	if s.modules != nil {
		mods = s.modules()
	}
	if len(standIns) > 0 {
		log.Info("warden.test_sites", "the tests' own build: stand-in release sites", "modules", strings.Join(standIns, ","))
	}
	for _, m := range mods {
		if r, ok := m.(*resources.Module); ok {
			r.SetLogs(resources.Logs{Sink: sink, Levels: levels})
		}
	}
	unknown := &settingsfile.UnknownKeys{}
	w, err := core.New(core.Options{WaysOut: func(n *store.NewerError) string { return waysOut(s.lay, s.env, n, log) }, Layout: s.lay, Env: s.env, Version: version, Reader: readerVersion, Host: host,
		Clock: s.clk, Log: log, Keeper: link, KeeperPID: s.keeperPID, Passed: s.passed, Socket: true, BeforeSocket: func(set *settings.Set) {
			toolRules(ctx, s.lay, set, s.clk, log, version)
		}, UID: os.Getuid(),
		Settings: loadSettings(s.lay, log, unknown), UnknownKeys: unknown, TimerScale: wardenScale(os.Getenv, isTestBuild())}, mods...)
	if err != nil {
		return err
	}
	if err := w.Run(ctx); err != nil {
		w.Close()
		return err
	}
	log.Info("warden.end", "the warden ended")
	return nil
}

func errText(err error) string {
	if err == nil || errors.Is(err, io.EOF) {
		return "closed"
	}
	return err.Error()
}

// endOnClose is the keeper's connection as the core reads it: the first read
// that fails (the keeper closed its end, or is gone) calls end once.
type endOnClose struct {
	rw    io.ReadWriter
	end   func(error)
	ended bool
}

func (c *endOnClose) Read(p []byte) (int, error) {
	n, err := c.rw.Read(p)
	if err != nil && !c.ended { // only the core's one reading goroutine reads
		c.ended = true
		c.end(err)
	}
	return n, err
}

func (c *endOnClose) Write(p []byte) (int, error) { return c.rw.Write(p) }

// prepare makes the fixed directories of the data location, so the keeper
// and the warden find the places they write. The folder of the database's copies can
// be another account's, whose mode stays as it is: what that means the opening of
// the database says.
func prepare(lay layout.Layout) error {
	if err := lay.CheckSocket(); err != nil {
		return err
	}
	for _, d := range lay.Dirs() {
		err := fsx.EnsureDir(d)
		if fi, serr := os.Stat(d); d == lay.DBBackups() && serr == nil && fi.IsDir() {
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// processEnv is the part of environ the warden is started with: what
// nestbox's own processes need (the home, the path, the language, the data
// location and Claude Code's config folder, the proxy and the certificate
// files its downloads use, and the session variables systemctl --user needs to
// find the user's system service manager), and in a test build the test variables. Services get their
// environment from their launch specs, not from this list.
func processEnv(environ []string, test bool) []string {
	keep := map[string]bool{"HOME": true, "USER": true, "LOGNAME": true, "PATH": true, "LANG": true, "SHELL": true,
		"TMPDIR": true, "TZ": true, "XDG_DATA_HOME": true, "CLAUDE_CONFIG_DIR": true,
		"XDG_RUNTIME_DIR": true, "DBUS_SESSION_BUS_ADDRESS": true, layout.SystemServiceEnvVar: true, layout.UnraidPluginEnv: true, layout.DataHomeEnv: true, "SSL_CERT_FILE": true, "SSL_CERT_DIR": true,
		"HTTPS_PROXY": true, "https_proxy": true, "HTTP_PROXY": true, "http_proxy": true,
		"NO_PROXY": true, "no_proxy": true, "ALL_PROXY": true, "all_proxy": true}
	var out []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if keep[k] || strings.HasPrefix(k, "LC_") || test && strings.HasPrefix(k, testEnvPrefix) {
			out = append(out, kv)
		}
	}
	return out
}

// timerScale is the keeper's timer scale: in a test build the positive
// number in keeperScaleEnv, else 1.
func timerScale(getenv func(string) string, test bool) float64 {
	return scaleFrom(getenv(keeperScaleEnv), test)
}

// wardenScale is the warden's timer scale, read the same way from
// wardenScaleEnv.
func wardenScale(getenv func(string) string, test bool) float64 {
	return scaleFrom(getenv(wardenScaleEnv), test)
}

func scaleFrom(v string, test bool) float64 {
	if !test {
		return 1
	}
	s, err := strconv.ParseFloat(v, 64)
	if err != nil || !(s > 0) || math.IsInf(s, 1) {
		return 1
	}
	return s
}

// hostName is the host's name from its hostname, until the
// host_name setting is read: the setting's own default.
func hostName(hostname string) string { return folders.HostNameFrom(hostname) }

// tuneKeeperLogs gives the keeper's log file the size the settings say and its
// levels the debug selectors of the setting and of the switch still in
// effect; the warden tells it any change afterwards.
func tuneKeeperLogs(lay layout.Layout, sink *logx.FileSink, levels *logx.Levels, log *logx.Logger) {
	set := settingsOrDefaults(lay, log)
	if set == nil {
		return
	}
	sink.SetMaxBytes(resources.FileBytes(set))
	var switches []ipc.DebugSelector
	if b, err := os.ReadFile(lay.LogDebug()); err == nil {
		if sel, err := logx.DecodeSwitch(b); err == nil {
			switches = sel
		}
	}
	levels.Set(resources.DebugSelectors(set), switches)
}
