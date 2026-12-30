package layout

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

func TestDataLocationPerEnvironment(t *testing.T) {
	home := "/home/u"
	cases := []struct {
		name               string
		env                Env
		vars               map[string]string
		data, entry, cfg   string
		globalConfig       string
		configDirFromEnvOK bool
	}{
		{"macOS", MacOS, nil,
			"/home/u/Library/Application Support/nestbox", "/home/u/Library/Application Support/nestbox-entry",
			"/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux default", Linux, nil,
			"/home/u/.local/share/nestbox", "/home/u/.local/share/nestbox-entry",
			"/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux with XDG_DATA_HOME", Linux, map[string]string{"XDG_DATA_HOME": "/srv/xdg"},
			"/srv/xdg/nestbox", "/srv/xdg/nestbox-entry", "/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux ignores a relative XDG_DATA_HOME", Linux, map[string]string{"XDG_DATA_HOME": "rel/xdg"},
			"/home/u/.local/share/nestbox", "/home/u/.local/share/nestbox-entry", "/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux with CLAUDE_CONFIG_DIR set at install", Linux, map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/claude/"},
			"/home/u/.local/share/nestbox", "/home/u/.local/share/nestbox-entry", "/cfg/claude", "/cfg/claude/.claude.json", true},
		{"Home Assistant add-on", HAAddon, nil,
			"/data/nestbox", "/data/nestbox-entry", "/data/claude-config", "/data/claude-config/.claude.json", true},
		{"Unraid with its data home", Unraid, map[string]string{"XDG_DATA_HOME": "/mnt/user/nb", "CLAUDE_CONFIG_DIR": "/mnt/user/nb-claude"},
			"/mnt/user/nb/nestbox", "/mnt/user/nb/nestbox-entry", "/mnt/user/nb-claude", "/mnt/user/nb-claude/.claude.json", true},
		{"macOS with NESTBOX_DATA_HOME", MacOS, map[string]string{"NESTBOX_DATA_HOME": "/srv/nb/"},
			"/srv/nb/nestbox", "/srv/nb/nestbox-entry", "/home/u/.claude", "/home/u/.claude.json", false},
		{"macOS ignores a relative NESTBOX_DATA_HOME", MacOS, map[string]string{"NESTBOX_DATA_HOME": "rel/nb"},
			"/home/u/Library/Application Support/nestbox", "/home/u/Library/Application Support/nestbox-entry",
			"/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux: NESTBOX_DATA_HOME before XDG_DATA_HOME", Linux, map[string]string{"NESTBOX_DATA_HOME": "/srv/nb", "XDG_DATA_HOME": "/srv/xdg"},
			"/srv/nb/nestbox", "/srv/nb/nestbox-entry", "/home/u/.claude", "/home/u/.claude.json", false},
		{"Linux: a relative NESTBOX_DATA_HOME leaves XDG_DATA_HOME", Linux, map[string]string{"NESTBOX_DATA_HOME": "nb", "XDG_DATA_HOME": "/srv/xdg"},
			"/srv/xdg/nestbox", "/srv/xdg/nestbox-entry", "/home/u/.claude", "/home/u/.claude.json", false},
		{"the add-on keeps its fixed place", HAAddon, map[string]string{"NESTBOX_DATA_HOME": "/srv/nb"},
			"/data/nestbox", "/data/nestbox-entry", "/data/claude-config", "/data/claude-config/.claude.json", true},
		{"Unraid with NESTBOX_DATA_HOME", Unraid, map[string]string{"NESTBOX_DATA_HOME": "/mnt/user/own", "XDG_DATA_HOME": "/mnt/user/nb"},
			"/mnt/user/own/nestbox", "/mnt/user/own/nestbox-entry", "/mnt/cache/nestbox-claude",
			"/mnt/cache/nestbox-claude/.claude.json", true},
		{"Unraid defaults", Unraid, nil,
			"/mnt/cache/nestbox/nestbox", "/mnt/cache/nestbox/nestbox-entry", "/mnt/cache/nestbox-claude",
			"/mnt/cache/nestbox-claude/.claude.json", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l, err := New(c.env, home, env(c.vars))
			if err != nil {
				t.Fatal(err)
			}
			if l.Data != c.data || l.Entry != c.entry || l.ConfigDir != c.cfg {
				t.Fatalf("got data %q entry %q config %q; want %q %q %q", l.Data, l.Entry, l.ConfigDir, c.data, c.entry, c.cfg)
			}
			if got := l.GlobalConfig(); got != c.globalConfig {
				t.Errorf("GlobalConfig = %q, want %q", got, c.globalConfig)
			}
			if l.ConfigDirFromEnv != c.configDirFromEnvOK {
				t.Errorf("ConfigDirFromEnv = %v", l.ConfigDirFromEnv)
			}
			// The entry's working folder sits beside the data location, never inside it.
			if filepath.Dir(l.Entry) != filepath.Dir(l.Data) || inside(l.Entry, l.Data) || inside(l.Data, l.Entry) {
				t.Errorf("entry %q is not beside data %q", l.Entry, l.Data)
			}
			// The default stays known when the place install recorded replaces it.
			moved := l
			moved.Entry = "/elsewhere/entry"
			if moved.DefaultEntry() != c.entry {
				t.Errorf("DefaultEntry = %q, want %q", moved.DefaultEntry(), c.entry)
			}
		})
	}
}

func inside(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, dir+string(filepath.Separator))
}

func TestNewRefusesBadInput(t *testing.T) {
	if _, err := New(Linux, "relative/home", env(nil)); err == nil {
		t.Error("a relative home was accepted")
	}
	if _, err := New(Linux, "/home/u", env(map[string]string{"CLAUDE_CONFIG_DIR": "rel"})); err == nil {
		t.Error("a relative CLAUDE_CONFIG_DIR was accepted")
	}
	if _, err := New(Env(99), "/home/u", env(nil)); err == nil {
		t.Error("an unknown environment was accepted")
	}
}

func TestEnvForPlatform(t *testing.T) {
	if e, err := ForGOOS("darwin"); err != nil || e != MacOS {
		t.Errorf("darwin: %v %v", e, err)
	}
	if e, err := ForGOOS("linux"); err != nil || e != Linux {
		t.Errorf("linux: %v %v", e, err)
	}
	if _, err := ForGOOS("windows"); err == nil {
		t.Error("windows accepted")
	}
	for _, e := range []Env{MacOS, Linux, HAAddon, Unraid} {
		if e.String() == "" || strings.HasPrefix(e.String(), "Env(") {
			t.Errorf("Env %d has no name", e)
		}
	}
}

func TestPathsOfTheDataLocation(t *testing.T) {
	l := Layout{Data: "/d", Entry: "/e", ConfigDir: "/home/u/.claude", Home: "/home/u"}
	day := time.Date(2026, 12, 12, 23, 30, 0, 0, time.FixedZone("x", 2*3600)) // 21:30 UTC
	want := map[string]string{
		l.Bin():                                "/d/bin/nestbox",
		l.HostSettings():                       "/d/config/host.toml",
		l.FolderSettings():                     "/d/config/folders.toml",
		l.RulesSettings():                      "/d/config/rules.toml",
		l.Rejected():                           "/d/config/rejected",
		l.Removed():                            "/d/config/removed",
		l.DB():                                 "/d/state/nestbox.db",
		l.DBBackups():                          "/d/state/backups",
		l.Confirmed():                          "/d/state/confirmed",
		l.ClaudeLinks():                        "/d/state/claude-links",
		l.ClaudeLink("2.1.5"):                  "/d/state/claude-links/2.1.5",
		l.Secrets():                            "/d/secrets",
		l.SecretsBlocked():                     "/d/secrets/blocked",
		l.SecretsSources():                     "/d/secrets/sources",
		l.Socket():                             "/d/run/warden.sock",
		l.KeeperFile():                         "/d/run/keeper.json",
		l.KeeperState():                        "/d/run/keeper-state.json",
		l.KeeperStarted():                      "/d/run/keeper-started.json",
		l.KeeperLock():                         "/d/run/keeper.lock",
		l.RenewLock():                          "/d/run/renew.lock",
		l.ServiceFiles("folder", "web"):        "/d/run/services/folder/web",
		l.ServiceSettings("folder", "web"):     "/d/run/services/folder/web/settings.json",
		l.ServiceSettingsNext("folder", "web"): "/d/run/services/folder/web/settings.next.json",
		l.ServiceSettingsPrev("folder", "web"): "/d/run/services/folder/web/settings.prev.json",
		l.OlderServiceFiles():                  "/d/run/nests",
		l.Spool():                              "/d/run/spool",
		l.StatusJSON():                         "/d/run/status.json",
		l.UsageDir():                           "/d/run/usage",
		l.Tmp():                                "/d/run/tmp",
		l.LogDebug():                           "/d/run/logdebug.json",
		l.ClaudeVersions():                     "/d/versions/claude",
		l.ClaudeExe("2.1.5"):                   "/d/versions/claude/2.1.5/claude",
		l.NestboxVersions():                    "/d/versions/nestbox",
		l.NestboxDir("1.0.0"):                  "/d/versions/nestbox/1.0.0",
		l.NestboxExe("1.0.0"):                  "/d/versions/nestbox/1.0.0/nestbox",
		l.NestboxPlugin("1.0.0"):               "/d/versions/nestbox/1.0.0/plugin",
		l.NestboxInstalledSum("1.0.0"):         "/d/versions/nestbox/1.0.0/installed.sha256",
		l.Logs():                               "/d/logs",
		l.WardenLog():                          "/d/logs/warden.jsonl",
		l.KeeperLog():                          "/d/logs/keeper.jsonl",
		l.InstallLog():                         "/d/logs/install.jsonl",
		l.ServiceLogs("folder", "web"):         "/d/logs/services/folder/web",
		l.ServiceDebugLog("folder", "web"):     "/d/logs/services/folder/web/debug.log",
		l.ServiceLog("folder", "web"):          "/d/logs/services/folder/web/service.log",
		l.OlderServiceLogs("web"):              "/d/logs/nests/web",
		l.HookLogs():                           "/d/logs/hooks",
		l.HookTrace(day):                       "/d/logs/hooks/hooks-20261212.jsonl",
		l.ToolTrace(day):                       "/d/logs/hooks/tools-20261212.jsonl",
		l.UserSettings():                       "/home/u/.claude/settings.json",
		l.GlobalConfig():                       "/home/u/.claude.json",
		l.ClaudeBridgeSpawn():                  "/home/u/.claude/bridge-spawn",
		l.ClaudeChildLogs():                    "/home/u/.claude/child-logs",
		l.Shortcut():                           "/home/u/.local/bin/nestbox",
		l.EntryProjectSettings():               "/e/.claude/settings.json",
		l.ClaudeProjectDir("/a/b.c d"):         "/home/u/.claude/projects/-a-b-c-d",
		l.BridgePointers("/srv/web_app")[0]:    "/home/u/.claude/projects/-srv-web-app/bridge-pointer.json",
		l.BridgePointers("/srv/web_app")[1]:    "/home/u/.claude/projects/-srv-web-app/bridge-pointer.host.json",
	}
	for got, w := range want {
		if got != w {
			t.Errorf("got %q, want %q", got, w)
		}
	}
}

func TestTraceFilesFollowTheUTCDay(t *testing.T) {
	l := Layout{Data: "/d"}
	early := time.Date(2026, 12, 13, 0, 30, 0, 0, time.FixedZone("ahead", 8*3600)) // 16:30 UTC on the 12th
	if got := l.HookTrace(early); got != "/d/logs/hooks/hooks-20261212.jsonl" {
		t.Fatalf("HookTrace = %q", got)
	}
}

func TestDirsCoverEveryDirectoryOfTheLayout(t *testing.T) {
	l := Layout{Data: "/d", Entry: "/e"}
	dirs := map[string]bool{}
	for _, d := range l.Dirs() {
		if !inside(d, l.Data) {
			t.Errorf("%q lies outside the data location", d)
		}
		dirs[d] = true
	}
	// Every fixed directory holding a file of the layout is listed; a
	// directory named after a folder or a version is made by its owner, so the
	// files below take the fixed directory that holds those.
	for _, f := range []string{l.Bin(), l.HostSettings(), l.Rejected() + "/x", l.Removed() + "/x", l.DB(),
		l.DBBackups() + "/x", l.Confirmed() + "/x", l.ClaudeLink("v"), l.Secrets() + "/x", l.Socket(), l.ServiceFiles("folder", ""),
		l.Spool() + "/x", l.UsageDir() + "/x", l.Tmp() + "/x", l.ClaudeVersions() + "/v", l.NestboxDir("v"),
		l.WardenLog(), l.ServiceLogs("folder", ""), l.HookTrace(time.Time{})} {
		for parent := filepath.Dir(f); parent != l.Data; parent = filepath.Dir(parent) {
			if !dirs[parent] {
				t.Errorf("%q, holding %q, is not in Dirs", parent, f)
			}
		}
	}
	if !dirs[l.Data] {
		t.Error("Dirs does not include the data location itself")
	}
	if DirMode != 0o700 || FileMode != 0o600 {
		t.Errorf("modes %o %o, want 0700 and 0600", DirMode, FileMode)
	}
}

func TestSocketPathLengthIsChecked(t *testing.T) {
	short := Layout{Data: "/d"}
	if err := short.CheckSocket(); err != nil {
		t.Fatalf("short path refused: %v", err)
	}
	long := Layout{Data: "/" + strings.Repeat("x", 100)}
	err := long.CheckSocket()
	if err == nil || !strings.Contains(err.Error(), "103") {
		t.Fatalf("long path: %v", err)
	}
}

func TestTheDataLocationNamesTheVariableThatChoseIt(t *testing.T) {
	for _, c := range []struct {
		name     string
		env      Env
		xdg, own string
		want     string
	}{
		{"Linux with XDG_DATA_HOME", Linux, "/srv/xdg", "", "XDG_DATA_HOME"},
		{"Linux default", Linux, "", "", ""},
		{"Linux relative value", Linux, "rel/xdg", "", ""},
		{"macOS ignores XDG_DATA_HOME", MacOS, "/srv/xdg", "", ""},
		{"Unraid with its data home", Unraid, "/mnt/user/nb", "", "XDG_DATA_HOME"},
		{"macOS with NESTBOX_DATA_HOME", MacOS, "/srv/xdg", "/srv/nb", "NESTBOX_DATA_HOME"},
		{"Linux with both", Linux, "/srv/xdg", "/srv/nb", "NESTBOX_DATA_HOME"},
		{"Linux with a relative NESTBOX_DATA_HOME", Linux, "", "nb", ""},
		{"the add-on ignores it", HAAddon, "", "/srv/nb", ""},
	} {
		l, err := New(c.env, "/home/u", env(map[string]string{"XDG_DATA_HOME": c.xdg, "NESTBOX_DATA_HOME": c.own}))
		if err != nil {
			t.Fatal(err)
		}
		if l.DataVar != c.want {
			t.Errorf("%s: DataVar = %q, want %q", c.name, l.DataVar, c.want)
		}
	}
}

func TestDetectChoosesTheInstallationFromTheSystemAndTheEnvironment(t *testing.T) {
	none := func(string) bool { return false }
	unraid := func(p string) bool { return p == UnraidVersionFile }
	cases := []struct {
		name   string
		goos   string
		vars   map[string]string
		exists func(string) bool
		want   Env
		fail   bool
	}{
		{"macOS", "darwin", nil, none, MacOS, false},
		{"Linux", "linux", nil, none, Linux, false},
		{"Linux with the Unraid version file", "linux", nil, unraid, Unraid, false},
		{"the variable names the add-on", "linux", map[string]string{SystemServiceEnvVar: "s6"}, none, HAAddon, false},
		{"the variable names Unraid without the file", "linux", map[string]string{SystemServiceEnvVar: "unraid"}, none, Unraid, false},
		{"the variable wins over the file", "linux", map[string]string{SystemServiceEnvVar: "s6"}, unraid, HAAddon, false},
		{"a value no installation knows falls back to the system", "linux", map[string]string{SystemServiceEnvVar: "other"}, none, Linux, false},
		{"an unsupported platform", "windows", nil, none, 0, true},
	}
	for _, c := range cases {
		got, err := Detect(c.goos, env(c.vars), c.exists)
		if (err != nil) != c.fail || got != c.want {
			t.Errorf("%s: %v, %v", c.name, got, err)
		}
	}
}

// Claude Code writes the copies of sessions under the home's .claude, also
// where CLAUDE_CONFIG_DIR puts its config folder elsewhere.
func TestTheSessionCopiesLieUnderTheHomeWhereverTheConfigFolderIs(t *testing.T) {
	l, err := New(Linux, "/home/u", env(map[string]string{"CLAUDE_CONFIG_DIR": "/cfg/claude"}))
	if err != nil {
		t.Fatal(err)
	}
	if got := l.ClaudeChildLogs(); got != "/home/u/.claude/child-logs" {
		t.Errorf("session copies in %s", got)
	}
	if got := l.ClaudeBridgeSpawn(); got != "/cfg/claude/bridge-spawn" {
		t.Errorf("working folders in %s", got)
	}
}

func TestTheSettingsFileOfAServiceOfAnyInstallationIsKnownByItsForm(t *testing.T) {
	l := Layout{Data: "/d"}
	for path, want := range map[string]bool{
		l.ServiceSettings("folder", "web"):                                true,
		"/home/sam/Library/nestbox/run/services/folder/web/settings.json": true,
		filepath.Join(l.OlderServiceFiles(), "web", "settings.json"):      true,
		"/d/run/services/web/settings.json":                               false,
		"/d/run/services/folder/web/settings.next.json":                   false,
		"/srv/services/folder/web/settings.json":                          false,
		"/srv/nests/web/settings.json":                                    false,
		"run/nests/web/settings.json":                                     false,
		"/home/sam/.claude/settings.json":                                 false,
		"/settings.json":                                                  false,
		"":                                                                false,
	} {
		if got := IsServiceSettings(path); got != want {
			t.Errorf("IsServiceSettings(%q) = %v", path, got)
		}
	}
}
