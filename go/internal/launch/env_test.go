package launch

import (
	"slices"
	"strings"
	"testing"

	"nestbox/internal/layout"
)

func lay(t *testing.T, env layout.Env, vars map[string]string) layout.Layout {
	t.Helper()
	l, err := layout.New(env, "/home/u", func(k string) string { return vars[k] })
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func envMap(env []string) map[string]string {
	m := map[string]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		m[k] = v
	}
	return m
}

func TestAServiceGetsTheLoginShellsEnvironmentMinusTheExcludedAndNestboxsOwnVariables(t *testing.T) {
	t.Parallel()
	got := buildServiceEnv(envInput{
		login: []string{"PATH=/usr/bin:/opt/bin", "SSH_AUTH_SOCK=/tmp/agent", "SECRET_TOKEN=x", "NESTBOX_ROLE=entry",
			"DISABLE_UPDATES=0", "CLAUDE_CODE_PLUGIN_DIRS=/elsewhere", "CLAUDE_REMOTE_CONTROL_SESSION_NAME_PREFIX=p"},
		exclude: []string{"SECRET_TOKEN"}, lay: lay(t, layout.Linux, nil), environment: "linux", version: "1.2.3", role: "folder"})
	m := envMap(got.Process)
	if m["PATH"] != "/usr/bin:/opt/bin" || m["SSH_AUTH_SOCK"] != "/tmp/agent" {
		t.Errorf("profile variables: %v", m)
	}
	if _, ok := m["SECRET_TOKEN"]; ok {
		t.Error("an excluded variable is passed on")
	}
	if m["CLAUDE_REMOTE_CONTROL_SESSION_NAME_PREFIX"] != "p" {
		t.Error("a variable that can stop Remote Control is passed like the rest")
	}
	want := map[string]string{"NESTBOX_ROLE": "folder", "DISABLE_UPDATES": "1", "DISABLE_AUTOUPDATER": "1",
		"FORCE_AUTOUPDATE_PLUGINS": "1", "CLAUDE_CODE_PLUGIN_DIRS": "/home/u/.local/share/nestbox/versions/nestbox/1.2.3/plugin"}
	for k, v := range want {
		if m[k] != v || got.Block[k] != v {
			t.Errorf("%s = %q in the process, %q in the block; want %q in both", k, m[k], got.Block[k], v)
		}
	}
	if !slices.IsSorted(got.Process) {
		t.Error("the environment is sorted, so the same inputs give the same spec")
	}
}

func TestTheConfigFolderAndTheDataLocationAreGivenAsInstallHadThem(t *testing.T) {
	t.Parallel()
	l := lay(t, layout.Linux, map[string]string{"XDG_DATA_HOME": "/srv/data", "CLAUDE_CONFIG_DIR": "/srv/claude"})
	got := buildServiceEnv(envInput{login: []string{"XDG_DATA_HOME=/other", "CLAUDE_CONFIG_DIR=/other"}, lay: l,
		environment: "linux", version: "1", role: "entry"})
	m := envMap(got.Process)
	if m["XDG_DATA_HOME"] != "/srv/data" || m["CLAUDE_CONFIG_DIR"] != "/srv/claude" {
		t.Errorf("variables %v", m)
	}
	if got.Block["XDG_DATA_HOME"] != "/srv/data" {
		t.Errorf("the data location is in the block: %v", got.Block)
	}
	if _, ok := got.Block["CLAUDE_CONFIG_DIR"]; ok {
		t.Error("the config folder stays in the process environment only")
	}
}

func TestNestboxsOwnDataHomeReachesEveryServiceAndLeavesTheUsersXDGDataHome(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		env  layout.Env
		name string
	}{{layout.MacOS, "macos"}, {layout.Linux, "linux"}} {
		l := lay(t, c.env, map[string]string{"NESTBOX_DATA_HOME": "/srv/nb"})
		got := buildServiceEnv(envInput{login: []string{"NESTBOX_DATA_HOME=/other", "XDG_DATA_HOME=/mine"}, lay: l,
			environment: c.name, version: "1", role: "folder"})
		m := envMap(got.Process)
		if m["NESTBOX_DATA_HOME"] != "/srv/nb" || got.Block["NESTBOX_DATA_HOME"] != "/srv/nb" {
			t.Errorf("%s: the data home is %q in the process, %q in the block", c.name, m["NESTBOX_DATA_HOME"], got.Block["NESTBOX_DATA_HOME"])
		}
		if m["XDG_DATA_HOME"] != "/mine" {
			t.Errorf("%s: the data location did not follow XDG_DATA_HOME, so the user's value stays: %v", c.name, m)
		}
		if _, ok := got.Block["XDG_DATA_HOME"]; ok {
			t.Errorf("%s: XDG_DATA_HOME is not nestbox's here", c.name)
		}
	}
}

func TestAVariableInstallDidNotSetIsNotTheUsers(t *testing.T) {
	t.Parallel()
	got := buildServiceEnv(envInput{login: []string{"XDG_DATA_HOME=/other", "CLAUDE_CONFIG_DIR=/other", "HOME=/home/u"},
		lay: lay(t, layout.Linux, nil), environment: "linux", version: "1", role: "folder"})
	m := envMap(got.Process)
	if _, ok := m["XDG_DATA_HOME"]; ok {
		t.Error("an XDG_DATA_HOME the install did not use would point the hook at another data location")
	}
	if _, ok := m["CLAUDE_CONFIG_DIR"]; ok {
		t.Error("a config folder the install did not use would split Claude Code's files from nestbox's")
	}
	mac := buildServiceEnv(envInput{login: []string{"XDG_DATA_HOME=/mine"}, lay: lay(t, layout.MacOS, nil),
		environment: "macos", version: "1", role: "folder"})
	if envMap(mac.Process)["XDG_DATA_HOME"] != "/mine" {
		t.Error("on macOS the data location ignores XDG_DATA_HOME, so the user's value stays")
	}
}

func TestTheAddOnAndThePluginTellTheirProcessesWhichInstallationTheyAre(t *testing.T) {
	t.Parallel()
	for env, want := range map[layout.Env]string{layout.HAAddon: "s6", layout.Unraid: "unraid"} {
		got := buildServiceEnv(envInput{login: []string{"NESTBOX_SYSTEM_SERVICE=other"}, lay: lay(t, env, nil),
			environment: env.String(), version: "1", role: "folder"})
		if m := envMap(got.Process); m[layout.SystemServiceEnvVar] != want {
			t.Errorf("%v: %s = %q, want %q", env, layout.SystemServiceEnvVar, m[layout.SystemServiceEnvVar], want)
		}
	}
	plain := buildServiceEnv(envInput{lay: lay(t, layout.Linux, nil), environment: "linux", version: "1", role: "folder"})
	if _, ok := envMap(plain.Process)[layout.SystemServiceEnvVar]; ok {
		t.Error("a plain Linux host names no installation")
	}
}

// What services of every kind inherit has nothing that is for Claude Code alone,
// and what names the installation: a service's own environment is that and more.
func TestWhatEveryServiceInheritsNamesTheInstallationAndNothingOfClaudeCodes(t *testing.T) {
	in := envInput{login: []string{"PATH=/usr/bin", "HOME=/home/u", "TOKEN=x", "NESTBOX_ROLE=entry", "DISABLE_UPDATES=0", "CLAUDE_CONFIG_DIR=/other"},
		exclude: []string{"TOKEN"}, environment: layout.HAAddon.String(), version: "1.0.0", role: "folder",
		lay: layout.Layout{Data: "/d/nestbox", DataVar: "NESTBOX_DATA_HOME", ConfigDir: "/cfg", ConfigDirFromEnv: true}}
	got := inheritedEnv(in)
	want := []string{"CLAUDE_CONFIG_DIR=/cfg", "HOME=/home/u", "NESTBOX_DATA_HOME=/d", layout.SystemServiceEnvVar + "=s6", "PATH=/usr/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("inherited: %v, want %v", got, want)
	}
	service := buildServiceEnv(in)
	for _, kv := range append(want, "NESTBOX_ROLE=folder", "DISABLE_UPDATES=1") {
		if !slices.Contains(service.Process, kv) {
			t.Errorf("a service of Claude Code's has no %s: %v", kv, service.Process)
		}
	}
	if _, ok := service.Block["CLAUDE_CONFIG_DIR"]; ok || len(service.Block) != 7 {
		t.Errorf("the block for the settings file: %v", service.Block)
	}
	in.lay.ConfigDirFromEnv = false
	if got := inheritedEnv(in); slices.ContainsFunc(got, func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") }) {
		t.Errorf("without one of install's: %v", got)
	}
}
