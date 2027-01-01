package app

import (
	"context"
	"errors"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/claudecheck"
	"nestbox/internal/cli"
	"nestbox/internal/clock"
	"nestbox/internal/clocktest"
	"nestbox/internal/layout"
	"nestbox/internal/plugin"
	"nestbox/internal/setup"
	"nestbox/internal/setup/config"
	"nestbox/internal/setup/hostswitch"
	"nestbox/internal/switchlog"
	"nestbox/internal/sysservice"
	"nestbox/internal/textfmt"
)

func TestInstallLeavesThePluginOfTheVersionInPlace(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	cfg, err := installConfig(nil, io.Discard, io.Discard, cli.SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(cfg.Needs, func(n claudecheck.Need) bool { return n.Key == "entry.create_session" }) {
		t.Errorf("what the settings need of Claude Code is not given: %+v", cfg.Needs)
	}
	if cfg.WritePlugin == nil {
		t.Fatal("install writes no plugin")
	}
	dir, exe := cfg.Layout.NestboxPlugin(cfg.Version), cfg.Layout.NestboxExe(cfg.Version)
	// The copy step calls it with these arguments.
	if err := cfg.WritePlugin(dir, exe, cfg.Version); err != nil {
		t.Fatal(err)
	}
	if !plugin.InPlace(dir, exe, cfg.Version) {
		t.Fatal("the plugin is not in place")
	}
}

// With --json the steps' lines go on to standard error but for the result,
// the last line, which is held back for the JSON object; a question is
// passed on before its answer is read.
func TestAJSONRunPassesOnEveryLineButTheResult(t *testing.T) {
	var errOut strings.Builder
	l := &lastLine{w: &errOut}
	io.WriteString(l, "Uninstall nestbox: stops 1 service.\nKept: your data.\n")
	io.WriteString(l, "Continue? [y/N] ")
	if errOut.String() != "Uninstall nestbox: stops 1 service.\nKept: your data.\nContinue? [y/N] " {
		t.Errorf("before the answer: %q", errOut.String())
	}
	io.WriteString(l, "nestbox is uninstalled.\n")
	if l.last != "nestbox is uninstalled." || strings.Contains(errOut.String(), "uninstalled.") {
		t.Errorf("the result %q, standard error %q", l.last, errOut.String())
	}
}

// On a styled terminal what install and uninstall print is wrapped as every
// command's text; elsewhere it goes through as it is.
func TestTheStepsLinesAreLaidOutOnAStyledTerminal(t *testing.T) {
	long := "Uninstall nestbox and delete its data: stops 1 service, removes its system service, and deletes " +
		"/tmp/nblive-r1/data/nestbox and the entry folder /tmp/nblive-r1/entry.\n"
	var styled, plain strings.Builder
	io.WriteString(setupStream(&styled, textfmt.Stream{Mode: textfmt.Styled, Width: 120}), long)
	io.WriteString(setupStream(&plain, textfmt.Stream{}), long)
	for _, l := range strings.Split(strings.TrimRight(styled.String(), "\n"), "\n") {
		if len(l) > 100 {
			t.Errorf("a styled line of %d columns: %q", len(l), l)
		}
	}
	if plain.String() != long {
		t.Errorf("plain text changed: %q", plain.String())
	}
}

// Where a switch to another version keeps uninstall from going on the exit code
// is the one of a warden that is not there. An install is refused beside one that
// runs: its version is not in place.
func TestInstallAndUninstallEndWithAnExitCodeOfTheirOwnWhereASwitchStands(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "nbexit") // the path of the socket has a limit
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	cfg, err := installConfig(strings.NewReader("y\n"), io.Discard, io.Discard, cli.SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	clk := clocktest.New(time.Date(2026, 12, 12, 9, 0, 0, 0, time.UTC))
	cfg.Terminal, cfg.Clock = true, clk
	cfg.Platform, err = sysservice.New(sysservice.Config{Layout: cfg.Layout, Env: layout.Linux,
		Run: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	j := &switchlog.Journal{ID: "sw-1", Caller: switchlog.CallerUpdate, Kind: switchlog.KindConversion, From: "0.5.0", To: "0.6.0",
		Driver: &switchlog.Driver{PID: os.Getppid()}}
	j.Begin(switchlog.StageConvert, clk.Now())
	if err := errors.Join(os.MkdirAll(filepath.Dir(cfg.Layout.SwitchJournal()), 0o700), switchlog.Write(cfg.Layout.SwitchJournal(), j)); err != nil {
		t.Fatal(err)
	}
	if code, err := runSetupStep(t.Context(), cfg, "install", cli.SetupOptions{}); code != api.ExitError || err == nil ||
		!strings.Contains(err.Error(), "a switch to nestbox 0.6.0 is under way (convert)") {
		t.Errorf("install beside a driver: exit %d, %v", code, err)
	}
	type result struct {
		code int
		err  error
	}
	ended := make(chan result, 1)
	go func() {
		code, err := runSetupStep(t.Context(), cfg, "uninstall", cli.SetupOptions{})
		ended <- result{code, err}
	}()
	for {
		select {
		case r := <-ended:
			if r.code != api.ExitWardenDown || !errors.Is(r.err, hostswitch.ErrNotSettled) {
				t.Errorf("uninstall beside a driver that does not get on: exit %d, %v", r.code, r.err)
			}
			for err, want := range map[error]int{nil: api.ExitOK, setup.ErrNoTerminal: api.ExitNotAllowed, errors.New("another"): api.ExitError} {
				if code := setupExit(err); code != want {
					t.Errorf("%v: exit %d, want %d", err, code, want)
				}
			}
			return
		default:
			if clk.Waiters() > 0 {
				clk.Advance(10 * time.Second)
			}
		}
	}
}

// What was ignored when a run began, as Ctrl+C is for one that a script put into
// the background, stays ignored.
func TestAnIgnoredCtrlCIsNotListenedTo(t *testing.T) {
	signal.Ignore(syscall.SIGINT)
	defer func() { // listening to it is what ends the ignoring
		c := make(chan os.Signal, 1)
		signal.Notify(c, syscall.SIGINT)
		signal.Stop(c)
	}()
	for _, name := range []string{"install", "uninstall"} {
		var cfg config.Config
		_, stop := stepSignals(name, &cfg)
		if !signal.Ignored(syscall.SIGINT) || cfg.CtrlC != nil {
			t.Errorf("%s listens to it", name)
		}
		stop()
	}
}

// Ctrl+C goes to an install by itself, which says what it ends; it ends the other
// steps, as the other signals do an install.
func TestCtrlCIsGivenToAnInstallAndEndsTheOtherSteps(t *testing.T) {
	limit, stopLimit := clock.WithTimeout(t.Context(), clock.Real(), 5*time.Second)
	defer stopLimit()
	send := func(sig syscall.Signal) {
		t.Helper()
		if err := syscall.Kill(os.Getpid(), sig); err != nil {
			t.Fatal(err)
		}
	}
	var cfg config.Config
	ctx, stop := stepSignals("install", &cfg)
	send(syscall.SIGINT)
	select {
	case <-cfg.CtrlC:
	case <-ctx.Done():
		t.Error("Ctrl+C ended the install")
	case <-limit.Done():
		t.Error("Ctrl+C did not reach the install")
	}
	send(syscall.SIGTERM)
	select {
	case <-ctx.Done():
	case <-limit.Done():
		t.Error("SIGTERM did not end the install")
	}
	stop()

	cfg = config.Config{}
	ctx, stop = stepSignals("uninstall", &cfg)
	defer stop()
	send(syscall.SIGINT)
	select {
	case <-ctx.Done():
	case <-limit.Done():
		t.Error("Ctrl+C did not end the uninstall")
	}
	if cfg.CtrlC != nil {
		t.Error("an uninstall is given Ctrl+C")
	}
}
