// Package layout names every place nestbox uses: its data location and each
// file and folder in it, the host entry's working folder (by default beside
// it; install may record another place, which the program then puts in
// Entry), and the
// files of Claude Code's config folder nestbox reads or writes. It only
// computes paths; it touches no file.
package layout

import (
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"time"
)

// Modes of the data location: directories 0700, files 0600.
const (
	DirMode  = 0o700
	FileMode = 0o600
)

// Env is the kind of installation, which decides the data location.
type Env int

const (
	MacOS   Env = iota + 1 // a macOS user account
	Linux                  // a Linux host or WSL
	HAAddon                // the Home Assistant add-on
	Unraid                 // the Unraid plugin
)

func (e Env) String() string {
	switch e {
	case MacOS:
		return "macos"
	case Linux:
		return "linux"
	case HAAddon:
		return "ha-addon"
	case Unraid:
		return "unraid"
	}
	return fmt.Sprintf("Env(%d)", int(e))
}

// ForGOOS returns the plain installation of a platform: MacOS on darwin and
// Linux on linux. The add-on and plugin installations are chosen by the code
// that recognises them.
func ForGOOS(goos string) (Env, error) {
	switch goos {
	case "darwin":
		return MacOS, nil
	case "linux":
		return Linux, nil
	}
	return 0, fmt.Errorf("platform %q is not supported", goos)
}

// Names that tell the add-on and plugin installations from a plain Linux host.
const (
	// ServiceEnvVar is set by the add-on ("s6") and the plugin ("unraid") in
	// the environment nestbox runs with, where the system cannot be told from
	// the host.
	SystemServiceEnvVar = "NESTBOX_SYSTEM_SERVICE"
	// UnraidPluginEnv names the Unraid plugin whose files nestbox writes.
	UnraidPluginEnv = "NESTBOX_UNRAID_PLUGIN"
	// UnraidVersionFile exists on every Unraid system.
	UnraidVersionFile = "/etc/unraid-version"
)

// Detect returns the installation a process runs in: the one ServiceEnvVar
// names ("s6" the add-on, "unraid" the plugin); else Unraid on a Linux system
// that has UnraidVersionFile; else the plain installation of goos. exists
// says whether a path exists.
func Detect(goos string, getenv func(string) string, exists func(string) bool) (Env, error) {
	switch getenv(SystemServiceEnvVar) {
	case "s6":
		return HAAddon, nil
	case "unraid":
		return Unraid, nil
	}
	if goos == "linux" && exists(UnraidVersionFile) {
		return Unraid, nil
	}
	return ForGOOS(goos)
}

// Fixed places of the add-on and plugin installations.
const (
	haData             = "/data"
	haConfigDir        = "/data/claude-config"
	unraidDataHome     = "/mnt/cache/nestbox"
	unraidConfigDir    = "/mnt/cache/nestbox-claude"
	dataName           = "nestbox"
	entryName          = "nestbox-entry"
	socketPathMax      = 103 // usable bytes of a macOS socket path, the shortest limit of the platforms
	traceDayFormat     = "20060102"
	claudeConfigDirEnv = "CLAUDE_CONFIG_DIR"
)

// Layout is the set of places of one host.
type Layout struct {
	Data string // the data location
	// Entry is the host entry's working folder: New gives the default,
	// beside Data; the program replaces it with the place install recorded.
	Entry     string
	ConfigDir string // Claude Code's config folder
	Home      string // the home directory of the account running nestbox
	// ConfigDirFromEnv is true when CLAUDE_CONFIG_DIR chose ConfigDir; Claude
	// Code then keeps .claude.json inside it instead of in the home directory.
	ConfigDirFromEnv bool
	// DataVar names the variable that chose the data location (DataHomeEnv
	// or XDG_DATA_HOME), "" when none did; every nestbox process must then be
	// given the same variable to find it.
	DataVar string
}

// DataHomeEnv names the folder the data location is put in, on every system
// but the add-on; it comes before XDG_DATA_HOME.
const DataHomeEnv = "NESTBOX_DATA_HOME"

// xdgDataHome is the XDG variable the data location follows on Linux and
// Unraid.
const xdgDataHome = "XDG_DATA_HOME"

// New computes the layout of an installation from the home directory and the
// process environment (getenv). DataHomeEnv moves the data location on every
// system but the add-on; else XDG_DATA_HOME moves it on Linux and Unraid (the
// Unraid plugin passes its data home in it). A relative value of either is
// ignored, as the XDG rules say. CLAUDE_CONFIG_DIR, when set (at
// install), names the config folder and must be absolute.
func New(env Env, home string, getenv func(string) string) (Layout, error) {
	if !filepath.IsAbs(home) {
		return Layout{}, fmt.Errorf("home directory %q is not absolute", home)
	}
	abs := func(name string) string {
		if v := getenv(name); filepath.IsAbs(v) {
			return v
		}
		return ""
	}
	var base, configDir string
	var l Layout
	switch env {
	case MacOS:
		base = filepath.Join(home, "Library", "Application Support")
	case Linux:
		base = filepath.Join(home, ".local", "share")
		if xdg := abs(xdgDataHome); xdg != "" {
			base, l.DataVar = xdg, xdgDataHome
		}
	case HAAddon:
		// The add-on's run script finds the keeper's file at the fixed place.
		base, configDir = haData, haConfigDir
	case Unraid:
		base, configDir = unraidDataHome, unraidConfigDir
		if xdg := abs(xdgDataHome); xdg != "" {
			base, l.DataVar = xdg, xdgDataHome
		}
	default:
		return Layout{}, fmt.Errorf("unknown installation %v", env)
	}
	if own := abs(DataHomeEnv); own != "" && env != HAAddon {
		base, l.DataVar = own, DataHomeEnv
	}
	l.Data = filepath.Join(filepath.Clean(base), dataName)
	l.Entry = l.DefaultEntry()
	l.ConfigDir = filepath.Join(home, ".claude")
	l.Home = home
	if configDir != "" {
		l.ConfigDir, l.ConfigDirFromEnv = configDir, true
	}
	if c := getenv(claudeConfigDirEnv); c != "" {
		if !filepath.IsAbs(c) {
			return Layout{}, fmt.Errorf("%s %q is not an absolute path", claudeConfigDirEnv, c)
		}
		l.ConfigDir, l.ConfigDirFromEnv = filepath.Clean(c), true
	}
	return l, nil
}

// DefaultData is the data location of an account whose home is home when no
// variable moves it: the place every install of that account shares unless
// one is set. The add-on and the plugin have their fixed places.
func DefaultData(env Env, home string) (string, error) {
	l, err := New(env, home, func(string) string { return "" })
	return l.Data, err
}

// DefaultEntry is the entry's working folder when install was given no other
// place: nestbox-entry beside the data location.
func (l Layout) DefaultEntry() string { return filepath.Join(filepath.Dir(l.Data), entryName) }

// CheckSocket refuses a data location whose socket path would be too long
// for the platform's local socket address.
func (l Layout) CheckSocket() error {
	if n := len(l.Socket()); n > socketPathMax {
		return errors.New("the data location path is too long: the local socket path is " + fmt.Sprint(n) +
			" bytes, and the limit is 103 bytes")
	}
	return nil
}

func (l Layout) data(elem ...string) string {
	return filepath.Join(append([]string{l.Data}, elem...)...)
}

// Dirs lists the fixed directories of the data location, parents first, the
// data location itself included. Directories named after a folder or a
// version are made by the code that fills them.
func (l Layout) Dirs() []string {
	return []string{
		l.Data,
		l.data("bin"),
		l.data("config"), l.Rejected(), l.Removed(),
		l.data("state"), l.DBBackups(), l.Confirmed(), l.ClaudeLinks(),
		l.Secrets(), l.Extensions(),
		l.data("run"), l.data("run", "services"), l.Spool(), l.UsageDir(), l.Tmp(),
		l.data("versions"), l.ClaudeVersions(), l.NestboxVersions(),
		l.Logs(), l.data("logs", "services"), l.HookLogs(),
	}
}

// Bin is the link to the known-good nestbox; the system service starts it.
func (l Layout) Bin() string { return l.data("bin", "nestbox") }

// nestbox's settings files, which the user may edit.
func (l Layout) HostSettings() string   { return l.data("config", "host.toml") }
func (l Layout) FolderSettings() string { return l.data("config", "folders.toml") }
func (l Layout) RulesSettings() string  { return l.data("config", "rules.toml") }

// Rejected holds rejected direct edits; Removed the start options of removed
// folders.
func (l Layout) Rejected() string { return l.data("config", "rejected") }
func (l Layout) Removed() string  { return l.data("config", "removed") }

// S6KeeperEnv is the file the Home Assistant add-on's run script sources to
// start the keeper: written by install, kept in the data location so a rebuilt
// container starts the keeper again by itself.
func (l Layout) S6KeeperEnv() string { return l.data("state", "s6-keeper.env") }

// DB is the database; DBBackups its daily copies; Confirmed the last
// confirmed copy of each nestbox settings file.
func (l Layout) DB() string        { return l.data("state", "nestbox.db") }
func (l Layout) DBBackups() string { return l.data("state", "backups") }
func (l Layout) Confirmed() string { return l.data("state", "confirmed") }

// BackupSet is the folder of the copy made before a conversion, by its name.
func (l Layout) BackupSet(name string) string { return l.data("state", "backups", name) }

// SwitchJournal records the last switch of versions; SwitchLock is held by
// whoever saves or converts the stored data, or puts it back; SwitchLog holds
// what a conversion did.
func (l Layout) SwitchJournal() string { return l.data("state", "switch.json") }
func (l Layout) SwitchLock() string    { return l.data("state", "switch.lock") }
func (l Layout) SwitchLog() string     { return l.data("logs", "switch.jsonl") }

// ClaudeLinks holds hard links to the in-use and previous Claude Code
// executables, outside versions/ so deleting a version folder leaves them.
func (l Layout) ClaudeLinks() string              { return l.data("state", "claude-links") }
func (l Layout) ClaudeLink(version string) string { return l.data("state", "claude-links", version) }

// Secrets holds the login backup during a renewal; SecretsBlocked the kept
// blocked content; SecretsSources the folder reserved for outside
// sources' credentials, which nestbox does not use.
func (l Layout) Secrets() string        { return l.data("secrets") }
func (l Layout) SecretsBlocked() string { return l.data("secrets", "blocked") }
func (l Layout) SecretsSources() string { return l.data("secrets", "sources") }

// Extensions holds the installed extensions, a folder each, named as it is
// installed: its lock while it is prepared, the code of each
// version kept (none for one that runs from a folder of the user's), its
// data, and its data as it was before the last update. Its secret settings
// are apart, under Secrets.
func (l Layout) Extensions() string               { return l.data("extensions") }
func (l Layout) ExtensionsLock() string           { return l.data("extensions", ".lock") }
func (l Layout) Extension(name string) string     { return l.data("extensions", name) }
func (l Layout) ExtensionLock(name string) string { return l.data("extensions", name, "lock") }

// ExtensionRecord is where an earlier version kept what is in the database now. It stays
// where it could not be read.
func (l Layout) ExtensionRecord(name string) string { return l.data("extensions", name, "record.json") }

func (l Layout) ExtensionVersion(name, version string) string {
	return l.data("extensions", name, "versions", version)
}
func (l Layout) ExtensionData(name string) string     { return l.data("extensions", name, "data") }
func (l Layout) ExtensionDataPrev(name string) string { return l.data("extensions", name, "data.prev") }
func (l Layout) ExtensionSecrets(name string) string  { return l.data("secrets", "extensions", name) }

// ExtensionsShared holds what the tools that prepare extensions'
// environments download, for all extensions, in its cache and data folders.
func (l Layout) ExtensionsShared() string { return l.data("extensions", ".shared") }

// Run-time files.
func (l Layout) Socket() string { return l.data("run", "warden.sock") }

// KeeperFile is the keeper's state; KeeperState the same as versions before
// 0.5.0 wrote it, which is read and never written.
func (l Layout) KeeperFile() string  { return l.data("run", "keeper.json") }
func (l Layout) KeeperState() string { return l.data("run", "keeper-state.json") }

// KeeperStarted holds the services' processes as they start, before KeeperFile has them.
func (l Layout) KeeperStarted() string { return l.data("run", "keeper-started.json") }

func (l Layout) KeeperLock() string { return l.data("run", "keeper.lock") }
func (l Layout) RenewLock() string  { return l.data("run", "renew.lock") }
func (l Layout) Spool() string      { return l.data("run", "spool") }
func (l Layout) StatusJSON() string { return l.data("run", "status.json") }
func (l Layout) UsageDir() string   { return l.data("run", "usage") }
func (l Layout) Tmp() string        { return l.data("run", "tmp") }
func (l Layout) LogDebug() string   { return l.data("run", "logdebug.json") }

// ServiceFiles is the folder of the files generated for a service, which is
// named by its kind and its name; the service settings file, the next one being
// prepared and the previous one kept for a fall-back.
func (l Layout) ServiceFiles(kind, name string) string { return l.data("run", "services", kind, name) }
func (l Layout) ServiceSettings(kind, name string) string {
	return filepath.Join(l.ServiceFiles(kind, name), "settings.json")
}
func (l Layout) ServiceSettingsNext(kind, name string) string {
	return filepath.Join(l.ServiceFiles(kind, name), "settings.next.json")
}
func (l Layout) ServiceSettingsPrev(kind, name string) string {
	return filepath.Join(l.ServiceFiles(kind, name), "settings.prev.json")
}

// SessionsOpening is the folder of what claude --bg prints for each session that
// nestbox opens, and of the session's own settings file; SessionOutput and
// SessionSettings are its files, and SessionDebugLog the debug log of such a session, in
// the folder of its folder's logs.
func (l Layout) SessionsOpening() string { return l.data("run", "opening") }
func (l Layout) SessionOutput(short string, seq int) string {
	return l.data("run", "opening", short+"-"+strconv.Itoa(seq)+".txt")
}
func (l Layout) SessionSettings(short string, seq int) string {
	return l.data("run", "opening", short+"-"+strconv.Itoa(seq)+".json")
}
func (l Layout) SessionDebugLog(kind, name string, seq int) string {
	return filepath.Join(l.ServiceLogs(kind, name), "session-"+strconv.Itoa(seq)+".log")
}

// OlderServiceFiles is where the versions before 0.5.0 keep those files, each
// folder's in one of its short name. A way back to such a version uses them.
func (l Layout) OlderServiceFiles() string { return l.data("run", "nests") }

// IsServiceSettings reports whether path has the form of the settings file that an
// installation of nestbox gives a service, this one or another, of this version or of
// one before 0.5.0.
func IsServiceSettings(path string) bool {
	dir, file := filepath.Split(filepath.Clean(path))
	up := func(n int) string {
		d := filepath.Clean(dir)
		for range n {
			d = filepath.Dir(d)
		}
		return d
	}
	is := func(d, name string) bool { return filepath.Base(d) == name && filepath.Base(filepath.Dir(d)) == "run" }
	return filepath.IsAbs(path) && file == "settings.json" && (is(up(2), "services") || is(up(1), "nests"))
}

// Verified Claude Code executables and nestbox versions.
func (l Layout) ClaudeVersions() string { return l.data("versions", "claude") }
func (l Layout) ClaudeExe(version string) string {
	return l.data("versions", "claude", version, "claude")
}

// ClaudeVersionOf is the version whose executable exe is; "" for another path.
func (l Layout) ClaudeVersionOf(exe string) string {
	if dir := filepath.Dir(exe); exe != "" && filepath.Dir(dir) == l.ClaudeVersions() {
		return filepath.Base(dir)
	}
	return ""
}
func (l Layout) NestboxVersions() string { return l.data("versions", "nestbox") }

// NestboxVersionsLock is the lock under which install places a version of
// nestbox and moves bin/nestbox to it, and the warden's sweep deletes
// versions.
func (l Layout) NestboxVersionsLock() string      { return l.data("versions", "nestbox", ".lock") }
func (l Layout) NestboxDir(version string) string { return l.data("versions", "nestbox", version) }
func (l Layout) NestboxExe(version string) string {
	return l.data("versions", "nestbox", version, "nestbox")
}

// PluginMarket is the fixed path of nestbox's local Claude Code marketplace,
// a link to the folder of the version in use, which holds the marketplace's
// file and the plugin: sessions opened by hand load the plugin from it when
// the user turns that on.
func (l Layout) PluginMarket() string { return l.data("plugin-market") }

func (l Layout) NestboxPlugin(version string) string {
	return l.data("versions", "nestbox", version, "plugin")
}

// NestboxInstalledSum is the file in which install keeps the SHA-256 of the
// executable it placed as this version.
func (l Layout) NestboxInstalledSum(version string) string {
	return l.data("versions", "nestbox", version, "installed.sha256")
}

// Logs.
func (l Layout) Logs() string       { return l.data("logs") }
func (l Layout) WardenLog() string  { return l.data("logs", "warden.jsonl") }
func (l Layout) KeeperLog() string  { return l.data("logs", "keeper.jsonl") }
func (l Layout) InstallLog() string { return l.data("logs", "install.jsonl") }
func (l Layout) HookLogs() string   { return l.data("logs", "hooks") }

// SetupLog is what the preparation of an extension printed that ran for the change.
func (l Layout) SetupLog(change string) string { return l.data("logs", "setup", change+".log") }

// ServiceLogs is the folder of a service's logs, which is named by its kind and
// its name: what its runs printed (ServiceLog) and, of one that runs Claude Code,
// its debug log (ServiceDebugLog) and those of its sessions.
func (l Layout) ServiceLogs(kind, name string) string { return l.data("logs", "services", kind, name) }
func (l Layout) ServiceLog(kind, name string) string {
	return filepath.Join(l.ServiceLogs(kind, name), "service.log")
}
func (l Layout) ServiceDebugLog(kind, name string) string {
	return filepath.Join(l.ServiceLogs(kind, name), "debug.log")
}

// OlderServiceLogs is where the versions before 0.5.0 keep those logs, each
// folder's in one of its short name. They stay there until the sweep deletes them.
func (l Layout) OlderServiceLogs(short string) string { return l.data("logs", "nests", short) }
func (l Layout) OlderServiceDebugLog(short string) string {
	return l.data("logs", "nests", short, "debug.log")
}

// HookTrace and ToolTrace are the day's trace files of the hook program and
// the tool process. The day is the UTC day, like the records' times.
func (l Layout) HookTrace(day time.Time) string {
	return l.data("logs", "hooks", "hooks-"+day.UTC().Format(traceDayFormat)+".jsonl")
}
func (l Layout) ToolTrace(day time.Time) string {
	return l.data("logs", "hooks", "tools-"+day.UTC().Format(traceDayFormat)+".jsonl")
}

// EntryProjectSettings is the entry folder's shared Claude Code settings file.
func (l Layout) EntryProjectSettings() string {
	return filepath.Join(l.Entry, ".claude", "settings.json")
}

// Shortcut is where install links the command so a terminal finds it by name.
func (l Layout) Shortcut() string { return filepath.Join(l.Home, ".local", "bin", "nestbox") }

// UserSettings is Claude Code's user settings file.
func (l Layout) UserSettings() string { return filepath.Join(l.ConfigDir, "settings.json") }

// GlobalConfig is Claude Code's global state file (trust keys, the Remote
// Control consent): in the home directory, or inside the config folder when
// CLAUDE_CONFIG_DIR chose it.
func (l Layout) GlobalConfig() string {
	if l.ConfigDirFromEnv {
		return filepath.Join(l.ConfigDir, ".claude.json")
	}
	return filepath.Join(l.Home, ".claude.json")
}

// ClaudeBridgeSpawn and ClaudeChildLogs are folders Claude Code writes for
// service sessions outside the data location; nestbox only measures them. The
// copies of sessions go under the home's .claude wherever the config folder is.
func (l Layout) ClaudeBridgeSpawn() string { return filepath.Join(l.ConfigDir, "bridge-spawn") }
func (l Layout) ClaudeChildLogs() string   { return filepath.Join(l.Home, ".claude", "child-logs") }

// ClaudeProjectDir is Claude Code's projects/ folder for a working folder:
// Claude Code names it after the path with every character other than ASCII
// letters, digits and '-' replaced by '-'.
func (l Layout) ClaudeProjectDir(folder string) string {
	b := make([]byte, 0, len(folder))
	for _, r := range folder {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
			b = append(b, byte(r))
		default:
			b = append(b, '-')
		}
	}
	return filepath.Join(l.ConfigDir, "projects", string(b))
}

// Unfinished ends the name of the file beside one of BridgePointers that takes its place.
const Unfinished = ".nestbox"

// BridgePointers are the files a service reads to register back as the same
// computer: one for a service that starts with a session, and one for a
// service that starts with none and keeps its environment.
func (l Layout) BridgePointers(folder string) []string {
	dir := l.ClaudeProjectDir(folder)
	return []string{filepath.Join(dir, "bridge-pointer.json"), filepath.Join(dir, "bridge-pointer.host.json")}
}
