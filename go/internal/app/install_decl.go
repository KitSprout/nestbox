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
		Kind:     decl.CommandQuery, Group: "version", NoFields: true,
		Help: "Print this program's version, and a switch to another version that is under way; as text also one " +
			"that was the last and failed, with --json also whether this is the tests' own build."})
	d.Command(decl.Command{Name: "install", Brief: "set up nestbox on this host",
		Examples: []decl.Example{
			{Line: "nestbox install", Doc: "Set up nestbox on this host.", Output: "install"},
			{Line: "nestbox install --entry /work/nestbox-entry", Doc: "Use a folder of your own for the entry and keep the CLAUDE.md it has.", Output: "install-entry"},
		},
		Details: "The entry is nestbox's own folder: in its sessions in the Claude app you ask for folders and settings to be " +
			"changed. If the folder of the " +
			"`nestbox` command is not on your PATH, install says whether a new terminal (on Linux, a new log-in) finds it, " +
			"or which line to add to which startup file.\n\n" +
			"After an update that was cut off and that nothing drives any more, install first starts the system service, which " +
			"settles it: the earlier version's data comes back, or the update is finished. When a newer nestbox runs then, install " +
			"says so and does nothing else.",
		Synopsis: "nestbox install [--entry <path>]", Kind: decl.CommandInstall, Group: "install", NoFields: true,
		Flags: []decl.Flag{{Name: "entry", Value: "path", Doc: "the absolute path of the entry's working folder, " +
			"instead of nestbox-entry beside the data location; given only at install"}},
		Help: "Set up nestbox on this host: place the program, download and verify Claude Code, check the login and " +
			"register the system service. It asks nothing but the login, and, when the folder given by --entry already has a CLAUDE.md, " +
			"whether to overwrite it with the entry's own text (default no). The entry's place changes only by nestbox " +
			"uninstall and a new install. Steps already done are skipped, so it can be run again. " +
			"Optional afterwards: nestbox autostart on (start at boot on macOS) and " +
			"nestbox settings claude-set autoUpdatesChannel stable --user (Claude Code's stable channel)."})
	d.Command(decl.Command{Name: "autostart on", Brief: "start nestbox at boot",
		Examples: []decl.Example{
			{Line: "nestbox autostart on", Doc: "Start the folders after a reboot before anyone logs in."},
		},
		Details: "On a Mac with an encrypted disk and no automatic login, someone must still unlock it after a reboot " +
			"before nestbox can run.",
		Synopsis: "nestbox autostart on",
		Kind:     decl.CommandInstall, Group: "install", NoFields: true,
		Help: "Start nestbox at boot on macOS: install the system service that starts it before anyone logs in; it asks for the " +
			"administrator password. Elsewhere start at boot comes with the system service and nothing changes."})
	d.Command(decl.Command{Name: "autostart off", Brief: "stop starting nestbox at boot",
		Examples: []decl.Example{
			{Line: "nestbox autostart off", Doc: "Stop starting nestbox at boot."},
		},
		Synopsis: "nestbox autostart off",
		Kind:     decl.CommandInstall, Group: "install", NoFields: true,
		Help: "Stop starting nestbox at boot on macOS: remove the system service; it asks for the administrator password."})
	d.Command(decl.Command{Name: "uninstall", Brief: "remove nestbox from this host",
		Examples: []decl.Example{
			{Line: "nestbox uninstall", Doc: "Remove nestbox and keep its data.", Output: "uninstall"},
			{Line: "nestbox uninstall --purge", Doc: "Remove nestbox together with its data and the entry's folder."},
		},
		Details: "Your folders, their trust and your Claude Code settings stay in both cases.\n\n" +
			"After an update that was cut off and that nothing drives any more, uninstall has nestbox settle it once you said yes, " +
			"as install does, since the records it goes by may be converted. When that does not work it removes nothing, and " +
			"nestbox's system service, which it started for that, runs on. While a switch to a version that needs all " +
			"services stopped is under way uninstall is refused. " +
			"With --purge neither keeps it: it waits up to 2 minutes for the update to end, then stops everything and deletes the data. " +
			"Where the update ends meanwhile and another version runs then, uninstall removes nothing, with --purge too, and says to run it again.",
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
