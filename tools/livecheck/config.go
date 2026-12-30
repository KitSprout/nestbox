package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The names the program gives the install at the account's default data
// location. The live instance must never carry them.
const (
	defaultKeeperLabel = "nestbox.keeper"
	defaultBootLabel   = "nestbox.boot"
	// dataHomeVar moves the program's data location; it is set on every call
	// of the instance.
	dataHomeVar = "NESTBOX_DATA_HOME"
	// socketMax is the longest local socket path the program accepts.
	socketMax = 103
	// idLength is how many hex digits of the place's SHA-256 a name carries.
	idLength = 8
)

// Config is one run: what the person gave and what follows from it.
type Config struct {
	// Exe is the nestbox executable under test, an absolute path.
	Exe string
	// From, when set, is an older nestbox executable, an absolute path: the
	// instance is installed with it and then updated to Exe.
	From string
	// Root is the run's own new folder under /tmp; everything the instance
	// keeps of its own is inside it.
	Root string
	// HostName is the instance's host name, written before install.
	HostName string
	// Capture is the file the run writes; it is outside Root.
	Capture string
	// Home is the home directory (HOME); AccountHome the account's home from
	// the user database. They must be the same folder.
	Home, AccountHome string
	// UID is the account's user id, for the launchd domain.
	UID int
	// OnlineWait is how long a folder may take to come online; StepWait how
	// long one command may run; InstallWait how long install may run (it
	// downloads Claude Code).
	OnlineWait, StepWait, InstallWait time.Duration
	// AllowEvents are the event codes that may be open after the restart.
	AllowEvents []string
	// Columns is the width of the pseudo-terminal.
	Columns int
	// Turns adds the steps that give sessions of the instance a model turn
	// each (they spend usage); TurnWait is how long one turn may take to end.
	Turns    bool
	TurnWait time.Duration
	// Model, when set, is written as Claude Code's model setting into the
	// entry's and the added folders' own settings file before install.
	Model string
	// ExpireIn is the expiry the expiring folder is added with.
	ExpireIn time.Duration
}

// Paths are the places of one run, worked out from the config.
type Paths struct {
	Root     string // the run's folder
	DataHome string // the value of NESTBOX_DATA_HOME
	Data     string // the data location
	Entry    string // the entry's working folder (install creates it)
	Work     string // the folder the run adds
	Mail     string // the folder with a delivery list the turn steps add
	Expire   string // the folder the run adds with an expiry
	Backup   string // the backup destination
	Restored string // where the restore writes
	Ext      string // the run's own extension, added from there
	Items    string // where its program keeps what it is given
	Away     string // while this file is there its program says that the outside is away
	// Memory is the memory folder the work folder's own settings name, and
	// Probe the file the run writes into it before the backup.
	Memory, Probe string
	IO            string // the run's own files for command output
	HostTOML      string // the host settings file written before install
	Bin           string // the installed copy of nestbox
	Socket        string // the warden's socket
	Versions      string // the folder with a folder for each version of nestbox
	KeeperFile    string // the keeper's state file
	KeeperState   string // the same as versions before 0.5.0 write it

	Label     string // the launchd label of the instance's system service
	BootLabel string // the label of its start-at-boot service (never installed)
	Plist     string // the definition file install writes

	// DefaultData is the account's default data location (the owner's).
	DefaultData string

	ClaudeJSON  string // Claude Code's global file
	Credentials string // Claude Code's login file
	Shortcut    string // the command link
	Agents      string // the folder of LaunchAgents
	ProjectsDir string // Claude Code's per-folder data
	// ChildLogs is where Claude Code (from 2.1.332) writes the transcript
	// copy of each session a service starts, bridge-transcript-<id>.jsonl.
	ChildLogs string
}

// workName is the short name of the folder the run adds.
const workName = "work"

// mailName is the short name of the folder whose sessions get their messages
// (with the turn steps); expireName the one added with an expiry.
const (
	mailName   = "mail"
	expireName = "expiring"
)

// entryName is the short name the program gives the entry.
const entryName = "entry"

// PathsOf works out the places of a run.
func PathsOf(c Config) Paths {
	p := Paths{Root: c.Root}
	p.DataHome = filepath.Join(c.Root, "data")
	p.Data = filepath.Join(p.DataHome, "nestbox")
	p.Entry = filepath.Join(c.Root, "entry")
	p.Work = filepath.Join(c.Root, workName)
	p.IO = filepath.Join(c.Root, "io")
	p.Mail = filepath.Join(c.Root, mailName)
	p.Expire = filepath.Join(c.Root, expireName)
	p.Backup = filepath.Join(c.Root, "backup")
	p.Restored = filepath.Join(c.Root, "restored")
	p.Ext = filepath.Join(c.Root, "extension")
	p.Items = filepath.Join(c.Root, "items")
	p.Away = filepath.Join(p.Items, "away")
	p.Memory = filepath.Join(p.Work, ".livecheck-memory")
	p.Probe = filepath.Join(p.Memory, "livecheck-probe.md")
	p.HostTOML = filepath.Join(p.Data, "config", "host.toml")
	p.Bin = filepath.Join(p.Data, "bin", "nestbox")
	p.Socket = filepath.Join(p.Data, "run", "warden.sock")
	p.Versions = filepath.Join(p.Data, "versions", "nestbox")
	p.KeeperFile = filepath.Join(p.Data, "run", "keeper.json")
	p.KeeperState = filepath.Join(p.Data, "run", "keeper-state.json")
	p.DefaultData = filepath.Join(c.AccountHome, "Library", "Application Support", "nestbox")
	keeper, boot := namesFor(p.Data, p.DefaultData)
	p.Label, p.BootLabel = keeper, boot
	p.Agents = filepath.Join(c.Home, "Library", "LaunchAgents")
	p.Plist = filepath.Join(p.Agents, p.Label+".plist")
	p.ClaudeJSON = filepath.Join(c.Home, ".claude.json")
	p.Credentials = filepath.Join(c.Home, ".claude", ".credentials.json")
	p.Shortcut = filepath.Join(c.Home, ".local", "bin", "nestbox")
	p.ProjectsDir = filepath.Join(c.Home, ".claude", "projects")
	p.ChildLogs = filepath.Join(c.Home, ".claude", "child-logs")
	return p
}

// namesFor gives the launchd labels the program derives for a data
// location: the plain ones at the account's default place, else the ones
// carrying the first hex digits of the SHA-256 of the place's real path.
func namesFor(data, defaultData string) (keeper, boot string) {
	real := realPath(data)
	if real == realPath(defaultData) {
		return defaultKeeperLabel, defaultBootLabel
	}
	sum := sha256.Sum256([]byte(real))
	id := hex.EncodeToString(sum[:])[:idLength]
	return defaultKeeperLabel + "." + id, defaultBootLabel + "." + id
}

// realPath is p made absolute and clean with every symbolic link resolved on
// the longest part that exists; the rest is kept as written. It spells one
// place one way, as the program does (on macOS /tmp is /private/tmp).
func realPath(p string) string {
	p, err := filepath.Abs(p)
	if err != nil {
		return filepath.Clean(p)
	}
	var rest []string
	for {
		if r, err := evalSymlinks(p); err == nil {
			return filepath.Join(append([]string{r}, rest...)...)
		}
		parent := filepath.Dir(p)
		if parent == p {
			return filepath.Join(append([]string{p}, rest...)...)
		}
		rest = append([]string{filepath.Base(p)}, rest...)
		p = parent
	}
}

// evalSymlinks is filepath.EvalSymlinks; a test replaces it.
var evalSymlinks = filepath.EvalSymlinks

// within says whether child is inside parent (not the same).
func within(child, parent string) bool {
	parent = strings.TrimSuffix(parent, "/")
	return child != parent && strings.HasPrefix(child, parent+"/")
}

// spellings are the ways a path under /tmp is written on macOS: as given and
// with or without the /private in front, real path first.
func spellings(p string) []string {
	out := []string{realPath(p)}
	add := func(s string) {
		for _, o := range out {
			if o == s {
				return
			}
		}
		out = append(out, s)
	}
	add(filepath.Clean(p))
	if s, ok := strings.CutPrefix(p, "/private/"); ok {
		add("/" + s)
	} else if strings.HasPrefix(p, "/tmp/") || strings.HasPrefix(p, "/var/") {
		add("/private" + p)
	}
	return out
}

// domain is the launchd domain the program uses.
func (c Config) domain() string { return "user/" + strconv.Itoa(c.UID) }

// target is a label in that domain.
func (c Config) target(label string) string { return c.domain() + "/" + label }

// describe is the run's head, for the plan and the capture.
func (c Config) describe(p Paths) []string {
	return []string{
		"executable under test: " + c.Exe,
		"installed first:       " + c.fromText(),
		"run folder:            " + p.Root,
		dataHomeVar + ":     " + p.DataHome,
		"data location:         " + p.Data,
		"installed copy:        " + p.Bin,
		"entry folder:          " + p.Entry,
		"added folder:          " + p.Work + " (short name " + workName + ")",
		"expiring folder:       " + p.Expire + fmt.Sprintf(" (short name %s, added with an expiry of %s, action remove)", expireName, spanArg(c.ExpireIn)),
		"extension:             " + p.Ext + " (added as " + extName + "; its program keeps what it is given in " + p.Items + ")",
		"backup destination:    " + p.Backup + "; a folder's restore goes to " + p.Restored,
		"host name:             " + c.HostName,
		"system service:        " + p.Label + " in " + c.domain(),
		"its definition file:   " + p.Plist,
		fmt.Sprintf("waits:                 online %s, a command %s, install %s", c.OnlineWait, c.StepWait, c.InstallWait),
		"turn steps:            " + c.turnsText(),
		"model of the folders:  " + c.modelText(),
	}
}

func (c Config) fromText() string {
	if c.From == "" {
		return "the same (--from installs an older one first and updates it)"
	}
	return c.From + ", an older nestbox, which is then updated"
}

func (c Config) turnsText() string {
	if !c.Turns {
		return "off (--turns adds them; they spend usage)"
	}
	return fmt.Sprintf("on, %d turns, each may take %s; the folder %s (%s) is added for them", len(turnPrompts), c.TurnWait,
		mailName, "whose sessions get their messages at their next turn")
}

func (c Config) modelText() string {
	if c.Model == "" {
		return "as Claude Code's settings give it (--model sets it)"
	}
	return c.Model + ", written into each folder's .claude/settings.json before install"
}
