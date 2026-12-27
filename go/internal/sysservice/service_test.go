package sysservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/clock"
	"nestbox/internal/layout"
)

// fakeRun records every command and answers from a table keyed by the
// command line prefix; an unknown command succeeds.
type fakeRun struct {
	mu    sync.Mutex
	calls []string
	reply map[string]error
	out   map[string]string
}

func (f *fakeRun) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, line)
	for prefix, err := range f.reply {
		if strings.HasPrefix(line, prefix) {
			return []byte(f.out[prefix]), err
		}
	}
	return nil, nil
}

func (f *fakeRun) has(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func newMgr(t *testing.T, env layout.Env) (*Manager, *fakeRun, *fakeRun, layout.Layout, string) {
	t.Helper()
	home := t.TempDir()
	l, err := layout.New(env, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	run, tty := &fakeRun{reply: map[string]error{}, out: map[string]string{}}, &fakeRun{reply: map[string]error{}, out: map[string]string{}}
	sysDir := filepath.Join(home, "system-daemons")
	m, err := New(Config{Layout: l, Env: env, Run: run.run, RunTTY: tty.run, UID: 501, SystemDir: sysDir, AccountHome: home})
	if err != nil {
		t.Fatal(err)
	}
	return m, run, tty, l, sysDir
}

var spec = Spec{Exe: "/data/bin/nestbox", Env: map[string]string{"CLAUDE_CONFIG_DIR": "/c d/&x", "A": "100%"}, User: "bob"}

func TestUnsupportedEnvironments(t *testing.T) {
	for _, e := range []layout.Env{0, 99} {
		if _, err := New(Config{Env: e}); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%v: %v", e, err)
		}
	}
}

func TestLaunchdInstallWritesAgentAndBootstraps(t *testing.T) {
	m, run, _, l, _ := newMgr(t, layout.MacOS)
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(l.Home, "Library", "LaunchAgents", "nestbox.keeper.plist")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"<string>nestbox.keeper</string>", "<string>/data/bin/nestbox</string>", "<string>keeper</string>",
		"<key>ExitTimeOut</key>\n\t<integer>30</integer>", "<string>Background</string>", "/c d/&amp;x", l.KeeperLog()} {
		if !strings.Contains(string(b), want) {
			t.Errorf("plist lacks %q:\n%s", want, b)
		}
	}
	if !run.has("launchctl bootstrap user/501 " + path) {
		t.Errorf("calls %v", run.calls)
	}
	if _, err := os.Stat(l.Logs()); err != nil {
		t.Error("logs folder not made")
	}
}

func TestLaunchdBootstrapAlreadyLoadedIsNoFailure(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.MacOS)
	run.reply["launchctl bootstrap"] = &ExitError{Code: 5}
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
}

func TestLaunchdRefusedDomainNamesIt(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.MacOS)
	run.reply["launchctl bootstrap"] = &ExitError{Code: 125}
	run.reply["launchctl print"] = &ExitError{Code: 113}
	err := m.Install(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "user/501") {
		t.Fatalf("got %v", err)
	}
}

func TestLaunchdRunningRestartRemove(t *testing.T) {
	m, run, _, l, _ := newMgr(t, layout.MacOS)
	ctx := context.Background()
	if ok, err := m.Running(ctx); !ok || err != nil {
		t.Fatalf("loaded: %v %v", ok, err)
	}
	run.reply["launchctl print"] = &ExitError{Code: 113}
	if ok, err := m.Running(ctx); ok || err != nil {
		t.Fatalf("not loaded: %v %v", ok, err)
	}
	run.reply["launchctl print"] = errors.New("cannot start")
	if _, err := m.Running(ctx); err == nil {
		t.Fatal("a command that cannot start must be an error")
	}
	if err := m.Restart(ctx); err != nil || !run.has("launchctl kickstart -k user/501/nestbox.keeper") {
		t.Fatalf("restart %v %v", err, run.calls)
	}
	delete(run.reply, "launchctl print")
	_ = m.Install(ctx, spec)
	if err := m.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	if !run.has("launchctl bootout user/501/nestbox.keeper") {
		t.Error("no bootout")
	}
	if _, err := os.Stat(filepath.Join(l.Home, "Library", "LaunchAgents", "nestbox.keeper.plist")); !os.IsNotExist(err) {
		t.Error("plist left")
	}
	if err := m.Remove(ctx); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

// launchd may answer a bootout with "Operation now in progress" while the
// keeper still stops its services: the removal is under way, and the caller
// waits for its end.
func TestLaunchdBootoutUnderWayIsNoFailure(t *testing.T) {
	m, run, _, _, _ := newMgr(t, layout.MacOS)
	run.reply["launchctl bootout"] = &ExitError{Code: 36}
	run.out["launchctl bootout"] = "Boot-out failed: 36: Operation now in progress"
	if err := m.Remove(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestBootServiceInstallThroughSudoOnly(t *testing.T) {
	m, run, tty, l, sysDir := newMgr(t, layout.MacOS)
	if !m.HasBootService() {
		t.Fatal("macOS has a boot system service")
	}
	if err := m.InstallBootService(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	if len(run.calls) != 0 {
		t.Errorf("unprivileged runner used: %v", run.calls)
	}
	want := "sudo /usr/bin/install -m 644 -o root -g wheel " + filepath.Join(l.Tmp(), "nestbox.boot.plist") + " " + filepath.Join(sysDir, "nestbox.boot.plist")
	if len(tty.calls) != 2 || tty.calls[0] != want || !strings.HasPrefix(tty.calls[1], "sudo launchctl bootstrap system ") {
		t.Errorf("calls %v", tty.calls)
	}
	if _, err := os.Stat(filepath.Join(l.Tmp(), "nestbox.boot.plist")); !os.IsNotExist(err) {
		t.Error("staged file left")
	}
}

func TestBootServiceFailureAndRemove(t *testing.T) {
	m, _, tty, _, sysDir := newMgr(t, layout.MacOS)
	tty.reply["sudo /usr/bin/install"] = &ExitError{Code: 1}
	if err := m.InstallBootService(context.Background(), spec); err == nil {
		t.Fatal("a refused password must fail")
	}
	tty.calls = nil
	if err := m.RemoveBootService(context.Background()); err != nil || len(tty.calls) != 0 {
		t.Fatalf("absent daemon: %v %v", err, tty.calls)
	}
	_ = os.MkdirAll(sysDir, 0o755)
	_ = os.WriteFile(filepath.Join(sysDir, "nestbox.boot.plist"), []byte("x"), 0o644)
	if err := m.RemoveBootService(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(tty.calls, "\n"), "sudo rm -f "+filepath.Join(sysDir, "nestbox.boot.plist")) {
		t.Errorf("calls %v", tty.calls)
	}
}

func TestBootDaemonRunsOnlyTheBootstrap(t *testing.T) {
	m, _, _, l, _ := newMgr(t, layout.MacOS)
	var d string
	for _, f := range m.Files(spec) {
		if strings.HasSuffix(f.Path, "nestbox.boot.plist") {
			d = string(f.Content)
			if f.Restorable {
				t.Error("the boot system service needs administrator rights and is never put back")
			}
		}
	}
	agent := filepath.Join(l.Home, "Library", "LaunchAgents", "nestbox.keeper.plist")
	for _, want := range []string{"<string>nestbox.boot</string>", "<string>/bin/launchctl</string>", "<string>bootstrap</string>", "<string>user/501</string>", "<string>" + agent + "</string>", "<key>RunAtLoad</key>"} {
		if !strings.Contains(d, want) {
			t.Errorf("daemon lacks %q:\n%s", want, d)
		}
	}
	if strings.Contains(d, "KeepAlive") {
		t.Error("the daemon only bootstraps once")
	}
}

func TestSystemdInstall(t *testing.T) {
	m, run, _, l, _ := newMgr(t, layout.Linux)
	if m.HasBootService() || m.InstallBootService(context.Background(), spec) == nil {
		t.Fatal("Linux has no boot system service")
	}
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(l.Home, ".config", "systemd", "user", "nestbox.service"))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`ExecStart="/data/bin/nestbox" keeper`, "Restart=always", "KillMode=mixed", "OOMPolicy=continue", "StartLimitIntervalSec=0", "TimeoutStopSec=30", `Environment="A=100%%"`, "WantedBy=default.target"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("unit lacks %q:\n%s", want, b)
		}
	}
	want := []string{"systemctl --user show -p UnitPath", "systemctl --user daemon-reload", "systemctl --user enable --now nestbox.service",
		"loginctl enable-linger bob"}
	if strings.Join(run.calls, "|") != strings.Join(want, "|") {
		t.Errorf("calls %v", run.calls)
	}
}

// The user's systemd that was given XDG_CONFIG_HOME looks for units there and
// not in ~/.config; its search path says so, the environment it gives to
// services does not.
func TestTheSystemdUnitIsWhereTheUsersSystemdLooksForIt(t *testing.T) {
	const ask = "systemctl --user show -p UnitPath"
	for _, c := range []struct {
		path, dir string
		fails     bool
	}{
		{path: "UnitPath=/cfg/x/systemd/user.control /run/user/1/systemd/transient /cfg/x/systemd/user /etc/systemd/user\n", dir: "/cfg/x/systemd/user"},
		{path: "UnitPath=\n"},
		{path: "UnitPath=/cfg/x/systemd/user\n", fails: true},
	} {
		m, run, _, l, _ := newMgr(t, layout.Linux)
		dir := c.dir
		if dir == "" {
			dir = filepath.Join(l.Home, ".config", "systemd", "user")
		}
		want := filepath.Join(dir, "nestbox.service")
		run.out[ask], run.reply[ask] = c.path, nil
		if c.fails {
			run.reply[ask] = &ExitError{Code: 1}
		}
		run.out["systemctl --user show -p FragmentPath"], run.reply["systemctl --user show -p FragmentPath"] = "FragmentPath="+want+"\n", nil
		if o, err := m.OtherInstall(context.Background()); o != nil || err != nil {
			t.Errorf("%q: its own unit is taken for another install's: %+v %v", c.path, o, err)
		}
		asked := len(run.calls)
		if _, file := m.Definition(); file != want {
			t.Errorf("%q: the unit is at %s, want %s", c.path, file, want)
		}
		if got := m.Files(spec)[0].Path; got != want {
			t.Errorf("%q: the file to check is %s, want %s", c.path, got, want)
		}
		if len(run.calls) != asked { // the warden's loop asks for these
			t.Errorf("%q: naming the file ran %v", c.path, run.calls[asked:])
		}
	}
}

// Without lingering a user's systemd ends with the last login and does not
// start with the host.
func TestAHostWithoutLingeringSaysWhatToRun(t *testing.T) {
	home, dir := t.TempDir(), t.TempDir()
	l, err := layout.New(layout.Linux, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	m, err := New(Config{Layout: l, Env: layout.Linux, Run: (&fakeRun{}).run, AccountHome: home, User: "bob", LingerDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if got := m.BootTodo(); got != "sudo loginctl enable-linger bob" {
		t.Errorf("without lingering: %q", got)
	}
	if err := os.WriteFile(filepath.Join(dir, "bob"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := m.BootTodo(); got != "" {
		t.Errorf("with lingering: %q", got)
	}
	// systemd writes a backslash in the name of an account twice.
	m, _ = New(Config{Layout: l, Env: layout.Linux, Run: (&fakeRun{}).run, AccountHome: home, User: `DOM\bob`, LingerDir: dir})
	if err := os.WriteFile(filepath.Join(dir, `DOM\\bob`), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := m.BootTodo(); got != "" {
		t.Errorf("an account of a domain: %q", got)
	}
	mac, _, _, _, _ := newMgr(t, layout.MacOS)
	if got := mac.BootTodo(); got != "" {
		t.Errorf("on macOS: %q", got)
	}
}

func TestSystemdRunningRestartRemove(t *testing.T) {
	m, run, _, l, _ := newMgr(t, layout.Linux)
	ctx := context.Background()
	if ok, _ := m.Running(ctx); !ok {
		t.Fatal("enabled and active is running")
	}
	run.reply["systemctl --user is-active"] = &ExitError{Code: 3}
	if ok, err := m.Running(ctx); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if err := m.Restart(ctx); err != nil || !run.has("systemctl --user restart nestbox.service") {
		t.Fatal(err, run.calls)
	}
	_ = m.Install(ctx, spec)
	if err := m.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(l.Home, ".config", "systemd", "user", "nestbox.service")); !os.IsNotExist(err) {
		t.Error("unit left")
	}
	run.reply["systemctl --user restart"] = &ExitError{Code: 1}
	if m.Restart(ctx) == nil {
		t.Error("a failed restart must be an error")
	}
}

func TestRealRunnerWrapsAStartFailureNotAsExitStatus(t *testing.T) {
	if _, err := RealRunner(context.Background(), "/nonexistent/binary"); err == nil || exitedNonZero(err) {
		t.Fatalf("a command that cannot start is not an exit status: %v", err)
	}
}

// A command of the service manager is in a process group of its own, so that
// Ctrl+C at the terminal does not end it.
func TestACommandIsNotInTheTerminalsGroup(t *testing.T) {
	t.Parallel()
	out, err := RealRunner(context.Background(), "sh", "-c", "ps -o pgid= -p $$; echo $$")
	f := strings.Fields(string(out))
	if err != nil || len(f) != 2 || f[0] != f[1] {
		t.Errorf("the group and the pid are %q, %v", f, err)
	}
}

// loginctl may ask for a password at the terminal, so it stays in the group of
// the caller. A script stands in for it.
func TestLoginctlStaysInTheCallersGroup(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "loginctl"), []byte("#!/bin/sh\necho \"$*\"; ps -o pgid= -p $$\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	out, err := RealRunner(context.Background(), "loginctl", "enable-linger", "someone")
	f := strings.Fields(string(out))
	if err != nil || len(f) != 3 || f[0] != "enable-linger" || f[2] != strconv.Itoa(syscall.Getpgrp()) {
		t.Errorf("%q, %v; the caller's group is %d", out, err, syscall.Getpgrp())
	}
}

// What a command printed, on both its outputs in the order it wrote them, comes
// with how it ended.
func TestWhatACommandPrintedComesWithItsEnd(t *testing.T) {
	t.Parallel()
	const body = "echo one; echo two >&2; echo three; "
	for end, want := range map[string]struct {
		code int
		text string
	}{
		"exit 0":     {0, ""},
		"exit 5":     {5, "exit status 5: one\ntwo\nthree"},
		"kill -9 $$": {-1, "signal: killed"}, // cut off, so not a status
	} {
		out, err := RealRunner(context.Background(), "sh", "-c", body+end)
		if string(out) != "one\ntwo\nthree\n" {
			t.Errorf("%s: %q", end, out)
		}
		var ee *ExitError
		if want.code == 0 {
			if err != nil {
				t.Errorf("%s: %v", end, err)
			}
		} else if asExit(err, &ee) != (want.code > 0) || ee != nil && ee.Code != want.code || err.Error() != want.text {
			t.Errorf("%s: %v", end, err)
		}
	}
}

// Where the caller has stopped already nothing is started, and that is not a
// command that failed.
func TestACommandOfACallerThatHasStoppedIsNotStarted(t *testing.T) {
	t.Parallel()
	ran := filepath.Join(t.TempDir(), "ran")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RealRunner(ctx, "sh", "-c", `: >"$0"`, ran); !errors.Is(err, context.Canceled) || exitedNonZero(err) {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("it was started")
	}
}

// asked is a manager whose commands are run for real, with a script that runs
// body in the place of each: nothing else is in PATH. begun waits until a script
// has said so with $begun.
func asked(t *testing.T, env layout.Env, body string) (m *Manager, begun func()) {
	t.Helper()
	home, bin := t.TempDir(), t.TempDir()
	pipe := filepath.Join(bin, "begun")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(pipe, os.O_RDWR, 0) // both ways, so that neither end waits for the other to open it
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.Close() })
	for _, name := range []string{"launchctl", "systemctl", "s6-svstat"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\nbegun='"+pipe+"'\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
	l, err := layout.New(env, home, func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	if m, err = New(Config{Layout: l, Env: env, UID: 501, SystemDir: home, AccountHome: home}); err != nil {
		t.Fatal(err)
	}
	return m, func() { _, _ = f.Read(make([]byte, 1)) }
}

// A question to the service manager that was cut off has no answer: it does not
// say that the service is not loaded.
//
//gate:slow it starts many scripts written anew, which macOS checks first
func TestAQuestionThatWasCutOffIsNotAnsweredWithNo(t *testing.T) {
	questions := map[string]func(*Manager, context.Context) (bool, error){
		"Running": func(m *Manager, ctx context.Context) (bool, error) { return m.Running(ctx) },
		"OtherInstall": func(m *Manager, ctx context.Context) (bool, error) {
			o, err := m.OtherInstall(ctx)
			return o != nil, err
		},
	}
	for _, env := range []layout.Env{layout.MacOS, layout.Linux, layout.HAAddon} {
		for name, ask := range questions {
			if env == layout.HAAddon && name == "OtherInstall" {
				continue // asks nobody
			}
			t.Run(fmt.Sprint(env, " ", name), func(t *testing.T) {
				m, _ := asked(t, env, "exit 3")
				if yes, err := ask(m, t.Context()); yes || err != nil {
					t.Errorf("answered with a status: %v, %v", yes, err)
				}
				m, _ = asked(t, env, "kill -9 $$")
				if _, err := ask(m, t.Context()); err == nil || !strings.Contains(err.Error(), "signal: killed") {
					t.Errorf("ended by a signal: %v", err)
				}
				m, begun := asked(t, env, `echo >"$begun"; exec /bin/sleep 60`)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go func() { begun(); cancel() }()
				if _, err := ask(m, ctx); !errors.Is(err, context.Canceled) {
					t.Errorf("cancelled: %v", err)
				}
			})
		}
	}
}

// A cancelled command ends with all that it has started, also where something
// keeps its output open.
//
//gate:slow it waits for a process to begin
func TestACancelledCommandEndsWithItsGroup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ended := make(chan error, 1)
	go func() {
		_, err := RealRunner(ctx, "sh", "-c", `sleep 60 & echo $! > "$0/pid.new" && mv "$0/pid.new" "$0/pid"; wait`, dir)
		ended <- err
	}()
	var pid int
	for range 5000 {
		if b, err := os.ReadFile(filepath.Join(dir, "pid")); err == nil {
			pid, _ = strconv.Atoi(strings.TrimSpace(string(b)))
			break
		}
		_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
	}
	if pid == 0 {
		t.Fatal("the command did not begin")
	}
	cancelled := clock.Real().Now()
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) || exitedNonZero(err) {
		t.Errorf("a cancelled command: %v", err)
	}
	if took := clock.Real().Now().Sub(cancelled); took > 20*time.Second {
		t.Errorf("it was waited for %s", took)
	}
	for range 5000 {
		if syscall.Kill(pid, 0) != nil {
			return
		}
		_ = clock.Sleep(context.Background(), clock.Real(), time.Millisecond)
	}
	t.Error("what the command had started still runs")
}

// What a command leaves running, with its output open, does not hold it up and is
// no failure of it.
//
//gate:slow it waits out the time for which that output is read
func TestACommandThatLeavesItsOutputOpenSucceeds(t *testing.T) {
	t.Parallel()
	began := clock.Real().Now()
	out, err := RealRunner(context.Background(), "sh", "-c", "sleep 40 & echo $!")
	if took := clock.Real().Now().Sub(began); took > 20*time.Second {
		t.Errorf("it took %s", took)
	}
	pid, perr := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil || perr != nil || pid <= 1 {
		t.Fatalf("%q, %v", out, err)
	}
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		t.Errorf("what it left running was ended: %v", err)
	}
}
