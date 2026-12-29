package app

import (
	"nestbox/internal/cli"
	"nestbox/internal/core"
	"nestbox/internal/decl"
	"nestbox/internal/setup"
)

// installModule declares what install owns for the rest of the program: its
// table, which the warden creates when it opens the database (a warden that
// starts before install ever ran finds the table), and the command `nestbox
// install`, which Main runs itself before the command line, so that help lists
// it. It registers nothing with the core.
type installModule struct{}

func (installModule) Name() string { return setup.Name }

func (installModule) Declare(d *decl.Decl) {
	d.Noun("install", "Setting up and removing nestbox on this host.")
	setup.Declare(d)
	d.Noun("version", "This program's version.")
	d.Command(decl.Command{Name: "version", JSON: cli.VersionForm{}, Brief: "show nestbox's version",
		Examples: []decl.Example{
			{Line: "nestbox version", Doc: "Print the version, as a bug report asks for it."},
			{Line: "nestbox version --json", Doc: "Print it for a script."},
		},
		Synopsis: "nestbox version [--json]",
		Kind:     decl.CommandQuery, Group: "version",
		Help: "Print this program's version, and a switch to another version that is under way; as text also one " +
			"that was the last and failed, with --json also whether this is the tests' own build."})
	d.Command(decl.Command{Name: "install", JSON: cli.InstallForm{},
		JSONNote: "An install that ran gives this answer also when it failed: exit code 1, 3 when a first install found no login and " +
			"ran without a terminal, or 4 when the version is in place and nestbox does not answer. An object with `error` stands for an install that did not begin: a command line that is not " +
			"one this version takes, an installed extension with the name of one of its commands, or a host whose places cannot be worked out.",
		Brief: "set up nestbox on this host",
		Examples: []decl.Example{
			{Line: "nestbox install", Doc: "Set up nestbox on this host.", Output: "install"},
			{Line: "nestbox install --entry /work/nestbox-entry", Doc: "Use a folder of your own for the entry and keep the CLAUDE.md it has.", Output: "install-entry"},
		},
		Details: "The entry is nestbox's own folder: in its sessions in the Claude app you ask for folders and settings to be " +
			"changed. If the folder of the " +
			"`nestbox` command is not on your PATH, install says whether a new terminal (on Linux, a new log-in) finds it, " +
			"or which line to add to which startup file.\n\n" +
			"Ctrl+C ends install, and the next one goes on from there. Once a change of version has begun to stop or convert something, " +
			"it goes on by itself and install says so. While install waits for the login, or for a service to come online, Ctrl+C ends " +
			"that wait alone.",
		Synopsis: "nestbox install [--entry <path>]", Kind: decl.CommandInstall, Group: "install", NoFields: true,
		Flags: []decl.Flag{{Name: "entry", Value: "path", Doc: "the absolute path of the entry's working folder, " +
			"instead of nestbox-entry beside the data location; given only at install"}},
		Help: "Set up nestbox on this host: place the program, download and verify Claude Code, check the login and " +
			"register the system service. It asks nothing but the login, and, when the folder given by --entry already has a CLAUDE.md, " +
			"whether to overwrite it with the entry's own text (default no). The entry's place changes only by nestbox " +
			"uninstall and a new install. Steps already done are skipped, so it can be run again. " +
			"Optional afterwards: nestbox autostart on (start at boot on macOS), " +
			"nestbox settings claude-set autoUpdatesChannel stable --user (Claude Code's stable channel) and " +
			"nestbox plugin full (nestbox's tools in Claude Code sessions you open yourself)."})
	d.Command(decl.Command{Name: "autostart on", Brief: "start nestbox at boot",
		Examples: []decl.Example{
			{Line: "nestbox autostart on", Doc: "Start the folders after a reboot before anyone logs in."},
		},
		Details: "On a Mac with an encrypted disk and no automatic login, someone must still unlock it after a reboot " +
			"before nestbox can run.",
		Synopsis: "nestbox autostart on",
		Kind:     decl.CommandInstall, Group: "install", NoFields: true,
		Help: "Start nestbox at boot on macOS: install the system service that starts it before anyone logs in; it asks for the " +
			"administrator password. Elsewhere start at boot comes with the system service and nothing changes; on Linux, where your account may not run services without a login, it names the command to run."})
	d.Command(decl.Command{Name: "autostart off", Brief: "stop starting nestbox at boot",
		Examples: []decl.Example{
			{Line: "nestbox autostart off", Doc: "Stop starting nestbox at boot."},
		},
		Synopsis: "nestbox autostart off",
		Kind:     decl.CommandInstall, Group: "install", NoFields: true,
		Help: "Stop starting nestbox at boot on macOS: remove the system service; it asks for the administrator password."})
	d.Noun("plugin", "nestbox's plugin in the sessions you open yourself.")
	d.Command(decl.Command{Name: "plugin", JSON: cli.PluginForm{}, Brief: "show whether sessions you open yourself load nestbox's plugin",
		Examples: []decl.Example{
			{Line: "nestbox plugin", Doc: "See whether a claude you start yourself has nestbox's tools."},
		},
		Synopsis: "nestbox plugin", Kind: decl.CommandQuery, Group: "plugin", NoFields: true,
		Help: "Show whether Claude Code sessions you open yourself load nestbox's plugin: full (its tools) or off, " +
			"the default. The value is read from your Claude Code user settings, where nestbox plugin full and off change it. " +
			"Sessions of nestbox's services always load a plugin of their own, with hooks."})
	d.Command(decl.Command{Name: "plugin full", Brief: "load nestbox's plugin in sessions you open yourself",
		Examples: []decl.Example{
			{Line: "nestbox plugin full", Doc: "Give a claude you start yourself nestbox's tools."},
		},
		Details: "Such a session has nestbox's tools and nothing else of it: no message comes in by itself, and `nestbox sessions` lists it " +
			"only when `nestbox claude` opened it. In a listed folder, or below one, it acts as that folder, by the folder it is in at the time, but it changes no " +
			"settings, the entry's folder included; what it sends comes from the folder, and an answer goes there. Outside the folders " +
			"nestbox lists it can query only: anything else, sending a message among it, is refused, saying to open it in a listed " +
			"folder or to list the folder. Claude Code loads the files of the nestbox version in use, also after an update.",
		Synopsis: "nestbox plugin full", Kind: decl.CommandInstall, Group: "plugin", NoFields: true,
		Help: "Load nestbox's plugin in the Claude Code sessions you open yourself, from their next start. It lists Claude Code's " +
			"own commands it runs (claude plugin marketplace add, then claude plugin install), which write your Claude Code user " +
			"settings, and asks yes or no (default no)."})
	d.Command(decl.Command{Name: "plugin off", Brief: "stop loading nestbox's plugin in sessions you open yourself",
		Examples: []decl.Example{
			{Line: "nestbox plugin off", Doc: "Leave nestbox out of the sessions you open yourself."},
		},
		Synopsis: "nestbox plugin off", Kind: decl.CommandInstall, Group: "plugin", NoFields: true,
		Help: "Stop loading nestbox's plugin in the Claude Code sessions you open yourself, from their next start: it runs " +
			"Claude Code's own claude plugin marketplace remove after asking yes or no (default no). nestbox uninstall asks " +
			"the same, and with --purge turns it off without asking."})
	d.Command(decl.Command{Name: "uninstall", Brief: "remove nestbox from this host",
		Examples: []decl.Example{
			{Line: "nestbox uninstall", Doc: "Remove nestbox and keep its data.", Output: "uninstall"},
			{Line: "nestbox uninstall --purge", Doc: "Remove nestbox together with its data and the entry's folder."},
		},
		Details: "Your folders, their trust and your Claude Code settings stay in both cases.\n\n" +
			"Once you said yes, uninstall waits for an update that is under way, and first settles one that was cut off, so that the data " +
			"that stays is whole. Where the update does not get on, for at least 20 minutes in one stage, uninstall removes nothing and " +
			"names the log to read; the exit code is then 4. With --purge an update never holds it up: it waits " +
			"at most 2 minutes, then stops everything and deletes the data. " +
			"Where the update ends meanwhile and another version runs then, uninstall removes nothing, with --purge too, and says to run it again.\n\n" +
			"Where the data location is a link, or a folder in it, its database or a settings file is one that leads out of it, --purge " +
			"deletes only the link: what is at the place it leads to stays, nestbox's data too, and uninstall names that place.",
		Synopsis: "nestbox uninstall [--purge]", Kind: decl.CommandInstall, Group: "install", NoFields: true,
		Flags: []decl.Flag{{Name: "purge", Doc: "also delete the data location and the entry's working folder (a folder nestbox " +
			"did not create stays, without what nestbox put in it)"}},
		Help: "Remove nestbox from this host: stop every service, remove its system service and the link to the nestbox command, and " +
			"take back the Remote Control consent and the entry folder's trust where nestbox wrote them; its records, settings, " +
			"inbox and extensions stay, and --purge also deletes them (the data location) and the entry's working folder. It " +
			"lists what it will do and asks yes or no (default no); the login is not touched."})
}

func (installModule) Start(core.Core) error { return nil }

// programModules are the modules of the warden and of the declarations: the
// feature modules and install's.
func programModules() []core.Module { return append(modules(), installModule{}) }
