package app

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/clock"
	"nestbox/internal/core"
	"nestbox/internal/download"
	"nestbox/internal/ipc"
	"nestbox/internal/layout"
	"nestbox/internal/store"
	"nestbox/internal/versions/claudever"
	"nestbox/internal/versions/selfupdate"
)

func TestTheProcessesEnvironmentKeepsOnlyWhatNestboxAndTheServicesNeed(t *testing.T) {
	environ := []string{"HOME=/h", "PATH=/bin", "SECRET_TOKEN=x", "LC_ALL=C", "XDG_DATA_HOME=/d",
		"CLAUDE_CONFIG_DIR=/c", "https_proxy=http://p", "NESTBOX_TEST_KEEPER_TIMER_SCALE=0.1", "TERM=xterm",
		"XDG_RUNTIME_DIR=/run/user/1", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus", "SSL_CERT_FILE=/c.pem", "SSL_CERT_DIR=/certs",
		"NESTBOX_SYSTEM_SERVICE=s6", "NESTBOX_UNRAID_PLUGIN=nb", "NESTBOX_DATA_HOME=/nb"}
	got := processEnv(environ, false)
	want := []string{"HOME=/h", "PATH=/bin", "LC_ALL=C", "XDG_DATA_HOME=/d", "CLAUDE_CONFIG_DIR=/c", "https_proxy=http://p",
		"XDG_RUNTIME_DIR=/run/user/1", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1/bus", "SSL_CERT_FILE=/c.pem", "SSL_CERT_DIR=/certs",
		"NESTBOX_SYSTEM_SERVICE=s6", "NESTBOX_UNRAID_PLUGIN=nb", "NESTBOX_DATA_HOME=/nb"}
	if !slices.Equal(got, want) {
		t.Errorf("release build: %q, want %q", got, want)
	}
	got = processEnv(environ, true)
	if !slices.Contains(got, "NESTBOX_TEST_KEEPER_TIMER_SCALE=0.1") {
		t.Errorf("test build drops the test variables: %q", got)
	}
}

func TestTheKeepersTimerScaleIsReadOnlyInATestBuild(t *testing.T) {
	get := func(k string) string {
		if k == keeperScaleEnv {
			return "0.25"
		}
		return ""
	}
	if s := timerScale(get, false); s != 1 {
		t.Errorf("release build scale %v, want 1", s)
	}
	if s := timerScale(get, true); s != 0.25 {
		t.Errorf("test build scale %v, want 0.25", s)
	}
	for _, v := range []string{"", "0", "-1", "x", "+Inf", "NaN"} {
		if s := timerScale(func(string) string { return v }, true); s != 1 {
			t.Errorf("scale %q read as %v, want 1", v, s)
		}
	}
}

func TestTheHostNameComesFromTheHostName(t *testing.T) {
	for hostname, want := range map[string]string{
		"Studio-Mini.local":     "studio-mini",
		"nas_01":                "nas-01",
		"my__mac":               "my-mac",
		"--x--":                 "x",
		"":                      defaultHostName,
		"...":                   defaultHostName,
		strings.Repeat("a", 40): strings.Repeat("a", 32),
	} {
		if got := hostName(hostname); got != want {
			t.Errorf("hostName(%q) = %q, want %q", hostname, got, want)
		}
	}
}

func TestAWardenStartedWithoutTheKeepersConnectionEndsWithAReason(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "notasocket")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := keeperConn(int(f.Fd())); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Errorf("a regular file as the keeper's connection: %v", err)
	}
	if _, err := keeperConn(1 << 20); err == nil {
		t.Error("a closed descriptor gave a connection")
	}
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Close(fds[1])
	c, err := keeperConn(fds[0]) // takes fds[0] over
	if err != nil {
		t.Fatalf("a socket: %v", err)
	}
	c.Close()
}

// fakeKeeperEnd answers the warden's hello on its end of the connection and
// records the types of the messages it reads.
func fakeKeeperEnd(t *testing.T, c net.Conn) (<-chan []string, <-chan struct{}) {
	t.Helper()
	got := make(chan []string, 1)
	hello := make(chan struct{})
	go func() {
		// The keeper's hello comes first, naming this version as known-good: no trial.
		_ = ipc.WriteMessage(c, ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Program: "keeper", Version: "9.9.9", KnownGoodWarden: version})
		var types []string
		defer func() { got <- types }()
		for {
			m, err := ipc.ReadMessage(c)
			if err != nil {
				return
			}
			types = append(types, m.Type)
			if m.Type == ipc.TypeHello {
				select {
				case <-hello:
				default:
					close(hello)
				}
				_ = ipc.WriteMessage(c, ipc.Message{V: ipc.ProtocolVersion, Type: ipc.TypeHello, Version: "9.9.9"})
			}
		}
	}()
	return got, hello
}

// offlineModules are the program's modules for a warden that runs in a test's own
// process: none of them asks an official release site, let alone fetches from it.
func offlineModules() []core.Module {
	mods := programModules()
	for i, m := range mods {
		switch m.(type) {
		case *selfupdate.Module:
			mods[i] = selfupdate.New(selfupdate.WithoutKeys())
		case *claudever.Module:
			mods[i] = claudever.New(claudever.WithDist(func(core.Core) (download.Dist, error) { return nil, errors.New("no release site in a test") }))
		}
	}
	return mods
}

func TestTheWardenServesTheSocketAndEndsWhenTheKeeperConnectionCloses(t *testing.T) {
	t.Setenv("SHELL", "") // the warden would run the user's login shell for the services' environment
	lay := tempLayout(t)
	if err := prepare(lay); err != nil {
		t.Fatal(err)
	}
	wardenEnd, keeperEnd := net.Pipe()
	got, hello := fakeKeeperEnd(t, keeperEnd)
	done := make(chan error, 1)
	go func() {
		done <- runWarden(context.Background(), wardenSetup{lay: lay, keeper: wardenEnd, clk: clock.Real(), modules: offlineModules})
	}()

	// The warden answers a status query on its socket, from the module list.
	resp := callSocket(t, lay.Socket(), "status")
	if !resp.OK {
		t.Fatalf("status: %+v", resp.Error)
	}
	// The warden's hello follows its own self-test.
	wait, stop := clock.WithTimeout(context.Background(), clock.Real(), patienceForStart)
	defer stop()
	select {
	case <-hello:
	case <-wait.Done():
		t.Fatal("the warden said no hello")
	}
	keeperEnd.Close()
	if err := <-done; err != nil {
		t.Fatalf("the warden ended with %v", err)
	}
	if types := <-got; !slices.Contains(types, ipc.TypeHello) {
		t.Errorf("the keeper read %q; want the warden's hello among them", types)
	}
	if _, err := os.Stat(lay.WardenLog()); err != nil {
		t.Errorf("no warden log: %v", err)
	}
}

// Copies on a volume that is away end no start: a whole database is opened without
// them, and a lost one waits for them and says so.
func TestAStartWithTheFolderOfTheCopiesAway(t *testing.T) {
	t.Setenv("SHELL", "") // the warden would run the user's login shell for the services' environment
	for _, lost := range []bool{false, true} {
		lay := tempLayout(t)
		if err := prepare(lay); err != nil {
			t.Fatal(err)
		}
		if !lost {
			d, err := store.Open(lay, store.Options{Reader: readerVersion, Version: version})
			if err != nil {
				t.Fatal(err)
			}
			d.Close()
		}
		if err := errors.Join(os.Remove(lay.DBBackups()), os.Symlink(filepath.Join(t.TempDir(), "volume"), lay.DBBackups())); err != nil {
			t.Fatal(err)
		}
		if err := prepare(lay); err != nil {
			t.Fatalf("lost %v: %v", lost, err)
		}
		wardenEnd, keeperEnd := net.Pipe()
		_, _ = fakeKeeperEnd(t, keeperEnd)
		done := make(chan error, 1)
		go func() {
			done <- runWarden(context.Background(), wardenSetup{lay: lay, keeper: wardenEnd, clk: clock.Real(), modules: offlineModules})
		}()
		switch resp := callSocket(t, lay.Socket(), "status"); {
		case !lost && !resp.OK:
			t.Errorf("with a whole database: %+v", resp.Error)
		case lost && (resp.OK || resp.Error.Code != "copies_unreadable" || !strings.Contains(resp.Error.Message, lay.DBBackups()) ||
			!strings.Contains(resp.Error.Where, "bring that folder back")):
			t.Errorf("with a lost one: %+v", resp)
		}
		keeperEnd.Close()
		if err := <-done; err != nil {
			t.Errorf("lost %v: the warden ended with %v", lost, err)
		}
	}
}

// The other folders of the data location are needed: the error names the one that is
// away.
func TestAStartWithoutAFolderNamesIt(t *testing.T) {
	lay := tempLayout(t)
	if err := prepare(lay); err != nil {
		t.Fatal(err)
	}
	away := filepath.Join(t.TempDir(), "volume")
	if err := errors.Join(os.Remove(lay.UsageDir()), os.Symlink(away, lay.UsageDir())); err != nil {
		t.Fatal(err)
	}
	if err := prepare(lay); err == nil || !strings.Contains(err.Error(), lay.UsageDir()+" is a link to "+away+", which is not there") {
		t.Errorf("%v", err)
	}
}

func TestTheWardenEndsOnItsContext(t *testing.T) {
	t.Setenv("SHELL", "") // the warden would run the user's login shell for the services' environment
	lay := tempLayout(t)
	if err := prepare(lay); err != nil {
		t.Fatal(err)
	}
	wardenEnd, keeperEnd := net.Pipe()
	defer keeperEnd.Close()
	_, _ = fakeKeeperEnd(t, keeperEnd)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runWarden(ctx, wardenSetup{lay: lay, keeper: wardenEnd, clk: clock.Real(), modules: offlineModules})
	}()
	callSocket(t, lay.Socket(), "status")
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("the warden ended with %v", err)
	}
}

// Waits for a warden that starts in-process.
const (
	patienceForStart = 10 * time.Second
	pollStart        = 20 * time.Millisecond
)

// callSocket sends one request to the warden's socket, waiting for the
// socket to appear.
func callSocket(t *testing.T, path, op string) api.Response {
	t.Helper()
	clk := clock.Real()
	deadline := clk.Now().Add(patienceForStart)
	for {
		c, err := api.Dial(context.Background(), path)
		if err == nil {
			defer c.Close()
			req, _ := api.NewRequest(op, "", nil)
			resp, err := api.Call(c, req)
			if err != nil {
				t.Fatal(err)
			}
			return resp
		}
		if clk.Now().After(deadline) {
			t.Fatalf("no warden on %s: %v", path, err)
		}
		clock.Sleep(context.Background(), clk, pollStart)
	}
}

// orderEnv records when the keeper role asks for the data location, and then
// fails it, so the role ends there.
type orderEnv struct{ steps *[]string }

func (e orderEnv) Layout() (layout.Layout, error) {
	*e.steps = append(*e.steps, "layout")
	return layout.Layout{}, errors.New("no data location in this test")
}

// The keeper role takes over SIGTERM and SIGINT before anything else of its
// start: a keeper that has just replaced itself with a new version is ended
// by a stop request only in the moment before its runtime runs any of its
// code, not while it reads its data location, settings and log files.
func TestTheKeeperRoleHandlesStopSignalsBeforeAnythingElse(t *testing.T) {
	var steps []string
	was := keeperSignals
	t.Cleanup(func() { keeperSignals = was })
	keeperSignals = func() (context.Context, context.CancelFunc) {
		steps = append(steps, "signals")
		return context.WithCancel(context.Background())
	}
	if code := Keeper(io.Discard, orderEnv{&steps}); code != 1 {
		t.Fatalf("exit %d, want 1 (no data location)", code)
	}
	if !slices.Equal(steps, []string{"signals", "layout"}) {
		t.Fatalf("steps %q, want the stop signals taken over first", steps)
	}
}
