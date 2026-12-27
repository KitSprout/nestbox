package app

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"nestbox/internal/api"
	"nestbox/internal/cli"
	"nestbox/internal/layout"
	"nestbox/internal/plugin"
	"nestbox/internal/setup"
	"nestbox/internal/switching"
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

// Where a switch to another version keeps install or uninstall from going on
// the exit code is the one of a warden that is not there.
func TestInstallAndUninstallEndWithTheWardensExitCodeWhereASwitchStands(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	cfg, err := installConfig(strings.NewReader("y\n"), io.Discard, io.Discard, cli.SetupOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Terminal, cfg.SettleWait = true, time.Millisecond
	cfg.Platform, err = sysservice.New(sysservice.Config{Layout: cfg.Layout, Env: layout.Linux,
		Run: func(context.Context, string, ...string) ([]byte, error) { return nil, nil }})
	if err != nil {
		t.Fatal(err)
	}
	stands := func(driver *switching.Driver) {
		t.Helper()
		j := &switching.Journal{ID: "sw-1", Caller: switching.CallerUpdate, Kind: switching.KindConversion, From: "0.4.1", To: "0.5.0",
			Stage: switching.StageConvert, Driver: driver}
		if err := errors.Join(os.MkdirAll(filepath.Dir(cfg.Layout.SwitchJournal()), 0o700), switching.Write(cfg.Layout.SwitchJournal(), j)); err != nil {
			t.Fatal(err)
		}
	}
	stands(&switching.Driver{PID: os.Getpid()})
	if code, _, err := setupFor(nil, io.Discard, io.Discard)("install", cli.SetupOptions{}); code != api.ExitWardenDown || err == nil {
		t.Errorf("install beside a driver: exit %d, %v", code, err)
	}
	if code, err := runSetupStep(t.Context(), cfg, "uninstall", cli.SetupOptions{}); code != api.ExitWardenDown || err == nil {
		t.Errorf("uninstall beside a driver: exit %d, %v", code, err)
	}
	stands(nil)
	if code, err := runSetupStep(t.Context(), cfg, "uninstall", cli.SetupOptions{}); code != api.ExitWardenDown || !errors.Is(err, setup.ErrNotSettled) {
		t.Errorf("uninstall that no keeper answers: exit %d, %v", code, err)
	}
	if code := setupExit(errors.New("another")); code != api.ExitError {
		t.Errorf("another error: exit %d", code)
	}
}
