package sysservice

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func newPlatform(t *testing.T, env layout.Env, plugin string) (*Manager, *fakeRun, layout.Layout, string) {
	t.Helper()
	root := t.TempDir()
	l, err := layout.New(env, filepath.Join(root, "home"), func(string) string { return "" })
	if err != nil {
		t.Fatal(err)
	}
	// Move the data location under the temporary root so the test writes
	// nowhere else.
	l.Data = filepath.Join(root, "data", "nestbox")
	run := &fakeRun{reply: map[string]error{}, out: map[string]string{}}
	m, err := New(Config{Layout: l, Env: env, Run: run.run, Root: root, Plugin: plugin, S6Dir: "/run/service/nestbox"})
	if err != nil {
		t.Fatal(err)
	}
	return m, run, l, root
}

func TestS6InstallWritesTheKeeperFileAndBringsTheLongrunUp(t *testing.T) {
	m, run, l, _ := newPlatform(t, layout.HAAddon, "")
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(l.S6KeeperEnv())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"export A='100%'\n", "export CLAUDE_CONFIG_DIR='/c d/&x'\n", "NESTBOX_KEEPER_EXE='/data/bin/nestbox'\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("keeper file lacks %q:\n%s", want, b)
		}
	}
	if !run.has("s6-svc -u /run/service/nestbox") {
		t.Errorf("calls %v", run.calls)
	}
	fi, _ := os.Stat(l.S6KeeperEnv())
	if fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode().Perm())
	}
}

func TestS6QuotesAnApostropheForTheShell(t *testing.T) {
	if got := shQuote(`a'b`); got != `'a'\''b'` {
		t.Errorf("got %s", got)
	}
}

func TestS6RefusesAnEnvironmentNameTheShellCannotExport(t *testing.T) {
	m, _, _, _ := newPlatform(t, layout.HAAddon, "")
	bad := Spec{Exe: "/x", Env: map[string]string{"A B": "1"}}
	if err := m.Install(context.Background(), bad); err == nil {
		t.Fatal("a name with a space cannot be exported")
	}
}

func TestS6RunningRestartAndRemove(t *testing.T) {
	m, run, l, _ := newPlatform(t, layout.HAAddon, "")
	ctx := context.Background()
	run.reply["s6-svstat"], run.out["s6-svstat"] = nil, "true true\n"
	if ok, err := m.Running(ctx); !ok || err != nil {
		t.Fatalf("up and wanted up: %v %v", ok, err)
	}
	run.out["s6-svstat"] = "false true\n"
	if ok, _ := m.Running(ctx); ok {
		t.Error("down is not running")
	}
	run.reply["s6-svstat"] = &ExitError{Code: 1}
	if ok, err := m.Running(ctx); ok || err != nil {
		t.Errorf("no supervised service: %v %v", ok, err)
	}
	run.reply["s6-svstat"] = errors.New("not installed")
	if _, err := m.Running(ctx); err == nil {
		t.Error("a command that cannot start is an error")
	}
	if err := m.Restart(ctx); err != nil || !run.has("s6-svc -r /run/service/nestbox") {
		t.Fatalf("%v %v", err, run.calls)
	}
	_ = m.Install(ctx, spec)
	if err := m.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	if !run.has("s6-svc -d /run/service/nestbox") {
		t.Error("longrun not taken down")
	}
	if _, err := os.Stat(l.S6KeeperEnv()); !os.IsNotExist(err) {
		t.Error("keeper file left")
	}
	if err := m.Remove(ctx); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestS6KeeperFileIsCheckedAndPutBack(t *testing.T) {
	m, _, l, _ := newPlatform(t, layout.HAAddon, "")
	files := m.Files(spec)
	if len(files) != 1 || files[0].Path != l.S6KeeperEnv() || !files[0].Restorable {
		t.Fatalf("files %+v", files)
	}
	rec := Recorded{files[0].Path: Hash(files[0].Content)}
	got, err := m.Check(spec, rec)
	if err != nil || len(got) != 1 || got[0].State != Missing {
		t.Fatalf("%v %v", got, err)
	}
	if err := m.Restore(context.Background(), got[0]); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(files[0].Path)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("restored file %v %v", fi, err)
	}
}

func unraidCtl(root, plugin string) string {
	return filepath.Join(root, "usr", "local", "emhttp", "plugins", plugin, "scripts", "nestboxctl")
}

func unraidFiles(root, plugin string) (env, enabled string) {
	dir := filepath.Join(root, "boot", "config", "plugins", plugin)
	return filepath.Join(dir, "service.env"), filepath.Join(dir, "enabled")
}

func installControlScript(t *testing.T, root, plugin string) {
	t.Helper()
	p := unraidCtl(root, plugin)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func TestUnraidInstallWritesTheEnvFileEnablesAndStarts(t *testing.T) {
	m, run, l, root := newPlatform(t, layout.Unraid, "nestbox")
	installControlScript(t, root, "nestbox")
	if err := m.Install(context.Background(), spec); err != nil {
		t.Fatal(err)
	}
	envPath, enabled := unraidFiles(root, "nestbox")
	b, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"A='100%'\n", "CLAUDE_CONFIG_DIR='/c d/&x'\n", "NESTBOX_EXE='/data/bin/nestbox'\n", "NESTBOX_DATA='" + l.Data + "'\n"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("service.env lacks %q:\n%s", want, b)
		}
	}
	if _, err := os.Stat(enabled); err != nil {
		t.Error("enabled marker missing")
	}
	if !run.has(unraidCtl(root, "nestbox") + " start") {
		t.Errorf("calls %v", run.calls)
	}
	if _, err := os.Stat(l.Logs()); err != nil {
		t.Error("logs folder not made")
	}
}

func TestUnraidInstallWithoutThePluginSaysSo(t *testing.T) {
	m, run, _, root := newPlatform(t, layout.Unraid, "nestbox")
	err := m.Install(context.Background(), spec)
	if err == nil || !strings.Contains(err.Error(), "nestboxctl") {
		t.Fatalf("got %v", err)
	}
	if len(run.calls) != 0 {
		t.Errorf("calls %v", run.calls)
	}
	_, enabled := unraidFiles(root, "nestbox")
	if _, err := os.Stat(enabled); !os.IsNotExist(err) {
		t.Error("enabled marker written without a plugin")
	}
}

func TestUnraidRunningNeedsThePluginTheMarkerTheFileAndTheKeeper(t *testing.T) {
	m, run, _, root := newPlatform(t, layout.Unraid, "nestbox")
	ctx := context.Background()
	if ok, err := m.Running(ctx); ok || err != nil {
		t.Fatalf("no plugin: %v %v", ok, err)
	}
	installControlScript(t, root, "nestbox")
	if ok, _ := m.Running(ctx); ok {
		t.Fatal("not enabled")
	}
	if err := m.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	if ok, err := m.Running(ctx); !ok || err != nil {
		t.Fatalf("running: %v %v", ok, err)
	}
	run.reply[unraidCtl(root, "nestbox")+" status"] = &ExitError{Code: 3}
	if ok, err := m.Running(ctx); ok || err != nil {
		t.Fatalf("keeper not running: %v %v", ok, err)
	}
	run.reply[unraidCtl(root, "nestbox")+" status"] = errors.New("cannot start")
	if _, err := m.Running(ctx); err == nil {
		t.Fatal("a script that cannot start is an error")
	}
}

func TestUnraidRestartStopsAndStarts(t *testing.T) {
	m, run, _, root := newPlatform(t, layout.Unraid, "nestbox")
	installControlScript(t, root, "nestbox")
	if err := m.Restart(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctl := unraidCtl(root, "nestbox")
	if got := strings.Join(run.calls, "|"); got != ctl+" stop|"+ctl+" start" {
		t.Errorf("calls %v", run.calls)
	}
}

func TestUnraidRemoveDisablesBeforeItStops(t *testing.T) {
	m, run, _, root := newPlatform(t, layout.Unraid, "nestbox")
	installControlScript(t, root, "nestbox")
	ctx := context.Background()
	if err := m.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	run.calls = nil
	envPath, enabled := unraidFiles(root, "nestbox")
	run.reply[unraidCtl(root, "nestbox")+" stop"] = nil
	if err := m.Remove(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(enabled); !os.IsNotExist(err) {
		t.Error("marker left")
	}
	if _, err := os.Stat(envPath); !os.IsNotExist(err) {
		t.Error("service.env left")
	}
	if !run.has(unraidCtl(root, "nestbox") + " stop") {
		t.Errorf("calls %v", run.calls)
	}
	if err := m.Remove(ctx); err != nil {
		t.Fatalf("second remove: %v", err)
	}
}

func TestUnraidEnvFileIsCheckedAndPutBackPrivate(t *testing.T) {
	m, _, _, root := newPlatform(t, layout.Unraid, "nestbox")
	files := m.Files(spec)
	envPath, _ := unraidFiles(root, "nestbox")
	if len(files) != 1 || files[0].Path != envPath || !files[0].Restorable {
		t.Fatalf("files %+v", files)
	}
	f := Finding{File: files[0], State: Missing}
	if err := m.Restore(context.Background(), f); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(envPath)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", fi, err)
	}
}

func TestUnraidRefusesAValueTheEnvFileCannotHold(t *testing.T) {
	m, _, _, root := newPlatform(t, layout.Unraid, "nestbox")
	installControlScript(t, root, "nestbox")
	bad := Spec{Exe: "/x", Env: map[string]string{"A": "one\ntwo"}}
	if err := m.Install(context.Background(), bad); err == nil {
		t.Fatal("a newline cannot go into service.env")
	}
}

func TestPluginNameFromTheEnvironment(t *testing.T) {
	get := func(v string) func(string) string { return func(string) string { return v } }
	if PluginName(get("nestbox-test")) != "nestbox-test" || PluginName(get("")) != "nestbox" || PluginName(get("../x")) != "nestbox" {
		t.Error("plugin name")
	}
}

// A command that says nothing leaves no empty place in the error, and what it
// said stands there once.
func TestAFailedCommandIsToldOnce(t *testing.T) {
	m, run, _, _ := newPlatform(t, layout.Linux, "")
	for out, want := range map[string]string{
		"":             "systemctl --user stop " + SystemdUnit + ": exit status 5",
		"no bus found": "systemctl --user stop " + SystemdUnit + ": exit status 5: no bus found",
	} {
		run.reply["systemctl --user stop"], run.out["systemctl --user stop"] = &ExitError{Code: 5, Out: []byte(out)}, out
		err := m.Stop(context.Background())
		if err == nil || strings.Replace(err.Error(), m.names.Unit, SystemdUnit, 1) != want {
			t.Errorf("the error is %q, want %q", err, want)
		}
	}
}

// Stop and Start leave the definition as it is, so a stop that nothing follows
// is undone by the next start of the host or of the package; on Unraid only by
// a start (TestAStoppedUnraidServiceIsNotEnabledUntilItsStart).
func TestStopAndStartOfTheSystemServiceKeepItsDefinition(t *testing.T) {
	for _, c := range []struct {
		env         layout.Env
		stop, start string
	}{
		{layout.MacOS, "launchctl bootout user/", "launchctl bootstrap user/"},
		{layout.Linux, "systemctl --user stop nestbox", "systemctl --user start nestbox"},
		{layout.HAAddon, "s6-svc -d /run/service/nestbox", "s6-svc -u /run/service/nestbox"},
	} {
		m, run, _, _ := newPlatform(t, c.env, "")
		ctx := context.Background()
		if err := m.Install(ctx, spec); err != nil {
			t.Fatal(err)
		}
		_, file := m.b.definition()
		want, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		run.calls = nil
		if err := errors.Join(m.Stop(ctx), m.Start(ctx)); err != nil {
			t.Fatalf("%v: %v", c.env, err)
		}
		if len(run.calls) != 2 || !strings.HasPrefix(run.calls[0], c.stop) || !strings.HasPrefix(run.calls[1], c.start) {
			t.Errorf("%v: calls %v", c.env, run.calls)
		}
		if got, err := os.ReadFile(file); err != nil || string(got) != string(want) {
			t.Errorf("%v: the definition changed: %v", c.env, err)
		}
		if m.Supervised() != (c.env == layout.HAAddon) {
			t.Errorf("%v: supervised is %v", c.env, m.Supervised())
		}
	}
}

// Unraid's control script starts an enabled keeper once a minute, so a
// stopped one is not enabled until it is started again.
func TestAStoppedUnraidServiceIsNotEnabledUntilItsStart(t *testing.T) {
	m, run, _, root := newPlatform(t, layout.Unraid, "nestbox")
	ctl := unraidCtl(root, "nestbox")
	if err := os.MkdirAll(filepath.Dir(ctl), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ctl, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := m.Install(ctx, spec); err != nil {
		t.Fatal(err)
	}
	env, enabled := unraidFiles(root, "nestbox")
	if err := m.Stop(ctx); err != nil || !run.has(ctl+" stop") {
		t.Fatalf("%v, calls %v", err, run.calls)
	}
	if _, err := os.Stat(enabled); !os.IsNotExist(err) {
		t.Error("the stopped service is still enabled")
	}
	if _, err := os.Stat(env); err != nil {
		t.Errorf("the definition is gone: %v", err)
	}
	if err := m.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(enabled); err != nil {
		t.Errorf("the started service is not enabled: %v", err)
	}
	// Without the plugin a start says what is missing and changes nothing.
	if err := errors.Join(m.Stop(ctx), os.Remove(ctl)); err != nil {
		t.Fatal(err)
	}
	run.calls = nil
	if err := m.Start(ctx); err == nil || !strings.Contains(err.Error(), "install the plugin first") || len(run.calls) != 0 {
		t.Errorf("without the control script: %v, calls %v", err, run.calls)
	}
	if _, err := os.Stat(enabled); !os.IsNotExist(err) {
		t.Error("a service that cannot be started was enabled")
	}
}
