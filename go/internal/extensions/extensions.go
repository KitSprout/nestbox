// Package extensions is the feature module of nestbox's extensions: programs
// of their own that add commands. It declares the commands that manage them,
// which the command line runs itself, says what is installed, and gives whoever
// starts a command of an extension its run, or the reason why there is none. What an
// extension is to all others is in the foundation package extform, and its program's run
// in extrun.
package extensions

import (
	"fmt"

	"nestbox/internal/core"
	"nestbox/internal/core/change"
	"nestbox/internal/decl"
	"nestbox/internal/extensions/changes"
	"nestbox/internal/extensions/channel"
	"nestbox/internal/extensions/fetching"
	"nestbox/internal/extensions/requests"
	"nestbox/internal/extensions/tables"
	"nestbox/internal/extform"
	"nestbox/internal/extrun"
	"nestbox/internal/logx"
	"nestbox/internal/manifest"
	"nestbox/internal/manifest/envelope"
	"nestbox/internal/textfmt"
)

// Name is the module's name.
const Name = "extensions"

// Module declares the extensions' commands.
type Module struct {
	book     *book
	services *services
}

// New makes the module.
func New() *Module { return &Module{} }

func (*Module) Name() string { return Name }

func (*Module) Declare(d *decl.Decl) {
	d.Noun("extensions", "Extensions: programs of their own that add commands to nestbox.")
	d.ServiceKind(KindOfService)
	d.Code(codeNameClash)
	tables.Declare(d)
	requests.Declare(d)
	changes.Declare(d)
	d.ExtensionCapability(manifest.MessagesCapability, manifest.InboxCapability, manifest.FetchCapability, manifest.ReportCapability,
		manifest.ServiceCapability, manifest.HealthCapability, manifest.PageCapability)
	d.ProtocolType(envelope.TypeHello, envelope.TypeItem, envelope.TypeReport, envelope.TypeNotice, envelope.TypeAnswer, envelope.TypeAck,
		envelope.TypeHealth, envelope.TypePage, envelope.TypeSend, envelope.TypeTargets, envelope.TypeProgress, envelope.TypeConfig,
		envelope.TypePoll, envelope.TypeStatusOf, envelope.TypeInboxList, envelope.TypeInboxRead, envelope.TypeInboxClaim, envelope.TypeInboxMark,
		envelope.TypeInboxReassign, envelope.TypeInboxReply)
	d.ItemKind(envelope.KindMessage, envelope.KindReply, envelope.KindState, envelope.KindEvent)
	d.ProtocolError(envelope.ErrBadArguments, envelope.ErrUnknownOperation, envelope.ErrNotAllowed, envelope.ErrNotFound, envelope.ErrTargetUnknown,
		envelope.ErrTargetAmbiguous, envelope.ErrTooLarge, envelope.ErrTooMany, envelope.ErrFull, envelope.ErrInternal)
	d.Op(decl.Op{Name: extrun.OpRun, Kind: decl.ToolCall, AnyCommand: true, Args: extrun.RunArgs{}, Reply: extrun.RunReply{},
		Doc: "Give the tool process, or the command line, the run of an extension's command, which it then starts: refused where the caller may not run it, or the extension cannot be used."},
		decl.Op{Name: extform.OpList, Kind: decl.Query, Args: extform.ListArgs{}, Reply: extform.Listing{},
			Doc: "List the installed extensions as they are kept and as their folders say now, with what the user chose for each and how each stands."},
		decl.Op{Name: extform.OpToolsList, Kind: decl.ToolCall, Args: extform.ToolsListArgs{}, Reply: extform.ToolsListReply{},
			Doc: "Give the tool process the list of tools its session is offered; with the mark of the list it has, once the list is another."},
		decl.Op{Name: extrun.OpRunEnded, Kind: decl.ToolCall, Args: extrun.RunEndedArgs{}, Reply: struct{}{},
			Doc: "Take note that a run which the tool process started is over; an update of the extension waits for it."},
		decl.Op{Name: extform.OpServiceLines, Kind: decl.Query, Args: extform.ServiceArgs{}, Reply: extform.ServiceLines{},
			Doc: "Answer the last lines an extension's background service printed: those of the run under way, or of the last one that ended by itself."})
	d.Command(decl.Command{Name: "extensions", Brief: "list the installed extensions",
		Examples: []decl.Example{
			{Line: "nestbox extensions", Doc: "List the installed extensions and whether each can be used."},
			{Line: "nestbox extensions -v", Doc: "Add what each extension said of how it stands, and for each background service since when it runs and its last lines, how it last ended, or that it is off."},
		},
		Synopsis: "nestbox extensions [-v]",
		Flags:    []decl.Flag{{Name: "v", Short: true, Doc: "add what each extension said of how it stands, and each background service's last lines, how it last ended, or that it is off"}},
		Kind:     decl.CommandQuery, Op: extform.OpList, Group: "extensions", JSON: extform.Listing{}, Schema: 3,
		Verbose: []string{"rows.previous_version", "rows.docs", "rows.skipped", "rows.inbox", "rows.commands.help", "rows.commands.examples", "rows.report.next_at", "rows.fetch.next_at",
			"rows.service.reason", "rows.service.since", "rows.service.restarts", "rows.service.last_end", "rows.service.memory_mb", "rows.service.logs_mb", "rows.service.log"},
		JSONNote: "The commands are given with their arguments, options and columns, so that another program can offer " +
			"their queries and lay out the rows: `nestbox <name> <command> --json` answers with `rows`, each row holding " +
			"the columns, or, for a command without `output`, with `text`.",
		Help: "List the installed extensions: programs of their own that add commands, run as nestbox <name> <command>. " +
			"nestbox help <name> shows the commands of one.",
		Details: "The state is `problem` when none of its commands can run (it is written for an interface that this nestbox does not serve, its folder or a program it needs is missing, its " +
			"manifest cannot be read, a setting has no value), when its background service ended 3 times in a row within 10 " +
			"minutes of its start or does not answer nestbox or writes to it without a pause, when the extension itself says that it does not work, when a " +
			"message or a report was not taken, or when a command is turned off because it needs a newer nestbox. All but the " +
			"first hold up nothing else. The reason is the first of these that holds.\n\n" +
			"The service column is `running`, `starting`, `exited` or `backoff` (it ended by itself and is started again), " +
			"`stopped`, `off` (you turned it off or refused it, or it is off at first), `held` (the folder it runs in gained it, and `nestbox extensions " +
			"update` asks you about it), or `-` for an extension without a background service. A background service starts " +
			"with nestbox and is started again whenever it ends.\n\n" +
			"An extension with a health check is asked first how it stands, at most once a minute, unless you chose an interval for that. " +
			"This waits at most 5 seconds, then the last answer is shown.",
		List: &decl.List{Rows: "rows", Empty: "No extensions installed.", Columns: []decl.Column{
			{Head: "NAME", Field: "name"}, {Head: "VERSION", Field: "version"}, {Head: "STATE", Field: "state"},
			{Head: "SERVICE", Field: "service.state"},
			{Head: "REASON", Field: "reason", Sentence: true, Else: "service.reason", Words: textfmt.StateReasons}, {Head: "DESCRIPTION", Field: "description", Text: true}}}})
	d.Command(decl.Command{Name: "extensions add", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "add an extension", Cancelled: "Not added.",
		Examples: []decl.Example{
			{Line: "nestbox extensions add ./notes", Doc: "Add the extension in the folder notes."},
			{Line: "nestbox extensions add ./notes --as work-notes", Doc: "Add it under another name, beside the first one."},
			{Line: "nestbox extensions add https://github.com/someone/nestbox-weather", Doc: "Add the latest version of an extension from its repository."},
		},
		Synopsis: "nestbox extensions add <source> [--as <name>]",
		Kind:     decl.CommandChange, Op: extform.KindAdd, Group: "extensions", NoFields: true,
		Flags: []decl.Flag{{Name: "as", Value: "name", Doc: "the name its commands start with, instead of its own"}},
		Help: "Add an extension: show what it is, what it runs and what it needs, then a menu of its settings and of what " +
			"Claude may run, with their defaults; Enter on its Add row adds it as shown. Nothing is written before. One added from " +
			"a folder runs there, so a change takes effect at once; one added from an address is fetched with git at its " +
			"highest version tag (v1.2.0); a name alone is one that nestbox extensions available lists.",
		Details: "An extension runs as your user and is not checked by nestbox beyond its manifest: add only what you trust. " +
			"Claude can always run its queries, and its actions in every conversation unless you choose no, or only some " +
			"folders, in the menu. It needs a terminal of your own; one that cannot show the menu asks one yes or no with " +
			"the defaults.\n\n" +
			"Its background service, where it has one, runs from then on, unless it is off at first: that is shown before, and the answer " +
			"says how to turn it on.\n\n" +
			"An extension that prepares an environment does so after your yes, and what that prints is shown as it comes; it is also in " +
			"the file that `nestbox changes show` names. Ctrl+C ends the preparation and adds nothing; a terminal that is closed leaves it " +
			"to nestbox. In an entry session Claude can propose an extension too, and asks you before anything of it is run."})
	d.Command(decl.Command{Name: "extensions available", Brief: "list the extensions that can be added by name",
		Examples: []decl.Example{
			{Line: "nestbox extensions available", Doc: "List the extensions that nestbox extensions add takes by name."},
		},
		Synopsis: "nestbox extensions available",
		Kind:     decl.CommandQuery, Group: "extensions", JSON: extform.Available{}, Schema: 3,
		Help: "List the extensions this version of nestbox adds by name, each with what it is for. The list only points to " +
			"each one's own repository; any other extension is added by its address or its folder.",
		List: &decl.List{Rows: "extensions", Empty: "No extensions listed.", Columns: []decl.Column{
			{Head: "NAME", Field: "name"}, {Head: "DESCRIPTION", Field: "description", Text: true}}}})
	d.Command(decl.Command{Name: "extensions update", Brief: "update extensions to their latest version, or take one back",
		Cancelled: "Not updated.",
		Examples: []decl.Example{
			{Line: "nestbox extensions update", Doc: "Update every extension added from an address."},
			{Line: "nestbox extensions update notes --back", Doc: "Take notes back to its version before the last update."},
		},
		Synopsis: "nestbox extensions update [<name>] [--back]",
		Kind:     decl.CommandChange, Op: extform.KindUpdate, Group: "extensions", NoFields: true,
		Flags: []decl.Flag{{Name: "back", Doc: "with an extension's name: go back to the version before the last update, with its data as it was then"}},
		Help: "Fetch the highest version tag of an extension added from an address and switch to it when it passes the " +
			"check; settings and what Claude may run carry over, and the menu asks only for what is new. " +
			"The data is copied first, so --back returns the previous version with its data as it was; the newer " +
			"version's data is then the copy, which the next update replaces. One added from a folder runs in place: what is new " +
			"in its folder is asked about, and its environment is prepared again. It needs a terminal of your own.",
		Details: "The background service is stopped before the data is copied or swapped, and started again after. A command of the extension " +
			"waits for that some seconds at most; when the service, or a command that runs, does not end, the version in use stays.\n\n" +
			"An update is a change, listed by `nestbox changes --all`, and `nestbox changes revert` takes it back while the version before " +
			"is kept. In an entry session Claude can propose one too, and asks you."})
	d.Command(decl.Command{Name: "extensions set", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "change an extension's settings and what Claude may run",
		Examples: []decl.Example{
			{Line: "nestbox extensions set notes", Doc: "Change the settings of notes in a menu."},
		},
		Synopsis: "nestbox extensions set <name>",
		Kind:     decl.CommandChange, Op: extform.KindSet, Group: "extensions", NoFields: true,
		Help: "Show the menu of an extension's settings and of what Claude may run, with their present values; Enter on its " +
			"Save row keeps the changes. A folder changed there does not move the files already in the old one. It needs a " +
			"terminal of your own.",
		Details: "For an extension with a background service the menu has the row `Runs its background service`: `no` stops " +
			"it and keeps it stopped, across restarts and updates, until `yes`. Saving the menu restarts a service that runs, but for one that takes the change while it runs.\n\n" +
			"What is saved is one change, listed by `nestbox changes --all`; `nestbox changes revert` puts the choices before back, but for a " +
			"secret setting, of which no former value is kept. In an entry session Claude can propose such a change too, and asks you; " +
			"a secret setting is given here alone."})
	d.Command(decl.Command{Name: "extensions start", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "start an extension's background service",
		Examples: []decl.Example{
			{Line: "nestbox extensions start dashboard", Doc: "Have the background service of dashboard run from now on."},
		},
		Synopsis: "nestbox extensions start <name>",
		Kind:     decl.CommandChange, Op: extform.KindSet, Group: "extensions", NoFields: true,
		Help: "Turn an extension's background service on: it runs whenever nestbox does, also after a crash and a restart of the " +
			"computer, until 'nestbox extensions stop'. It needs a terminal of your own.",
		Details: "It is the row `Runs its background service` of `nestbox extensions set` without the menu, and asks nothing more. " +
			"A service that the folder of an extension gained and that you have not been asked about yet is allowed with " +
			"`nestbox extensions update`, which shows what it may do.\n\n" +
			"It is a change, listed by `nestbox changes --all`, and `nestbox changes revert` takes it back."})
	d.Command(decl.Command{Name: "extensions stop", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "stop an extension's background service",
		Examples: []decl.Example{
			{Line: "nestbox extensions stop dashboard", Doc: "Stop the background service of dashboard and keep it stopped."},
		},
		Synopsis: "nestbox extensions stop <name>",
		Kind:     decl.CommandChange, Op: extform.KindSet, Group: "extensions", NoFields: true,
		Help: "Turn an extension's background service off: it is stopped at once and stays stopped, across restarts and " +
			"updates, until 'nestbox extensions start'. It needs a terminal of your own.",
		Details: "The answer says what does not work without it, where the extension says so. Its commands go on working.\n\n" +
			"It is a change, listed by `nestbox changes --all`, and `nestbox changes revert` takes it back."})
	d.Command(decl.Command{Name: "extensions remove", JSON: change.Changed{}, Schema: 2, Answer: change.AnswerChanged, TextOfReply: true, Brief: "remove an extension and keep its data", Cancelled: "Not removed.",
		Examples: []decl.Example{
			{Line: "nestbox extensions remove notes", Doc: "Remove notes."},
		},
		Synopsis: "nestbox extensions remove <name>",
		Kind:     decl.CommandChange, Op: extform.KindRemove, Group: "extensions", NoFields: true,
		Help: "Remove an extension after a yes or no: its commands, settings and what Claude may run go. The data nestbox " +
			"keeps for it stays and is used again when it is added under the same name, but not the copy of it from before " +
			"its last update; a folder it runs in is not touched. Its background service is stopped.",
		Details: "The removal is listed by `nestbox changes --all`. In an entry session Claude can propose one too, and asks you."})
	d.Command(decl.Command{Name: "extensions check", Brief: "check an extension you are writing",
		Examples: []decl.Example{
			{Line: "nestbox extensions check ./notes", Doc: "Check the extension in the folder notes."},
		},
		Synopsis: "nestbox extensions check <path>",
		Kind:     decl.CommandQuery, Group: "extensions", NoFields: true,
		Help: "Check the extension in a folder: its nestbox-extension.json, the files its commands run and what it needs of " +
			"this host. Nothing of it is run or installed. The exit code is 1 when it cannot be installed.",
		Details: "A command that uses something this version of nestbox does not know is turned off with a warning, and the " +
			"rest can be installed. An unknown field anywhere else is a problem, but in a capability that the manifest " +
			"names in `optional`: that capability is passed over, and named. With --json the answer has `ok`, `problems`, " +
			"`warnings` and `skipped`, the capabilities passed over."})
}

// Answer reads the installed extensions, which the other modules ask about.
func (m *Module) Answer(c core.Core) {
	m.book = newBook(c)
	c.Contribute(core.ExtensionReader(m.book))
}

// Start serves the questions about the extensions and the runs of their commands, and
// runs their background services under the keeper.
func (m *Module) Start(c core.Core) error {
	b := m.book
	c.Handle(extform.OpList, func(call *core.Call) {
		var a extform.ListArgs
		if err := call.Args(&a); err != nil {
			call.FailErr(err)
			return
		}
		call.Later()
		list := func() {
			b.Listed(a.Extension, func(rows []extform.Listed, err error) {
				if err != nil {
					call.FailErr(logx.Code(fmt.Errorf("the installed extensions could not be read: %w", err), "file_read"))
					return
				}
				call.Reply(extform.Listing{Rows: append([]extform.Listed{}, rows...)})
			})
		}
		if !a.Look {
			list()
			return
		}
		b.health.look(a.Extension, list)
	})
	c.Contribute(core.StatusPart(b.status))
	b.settle()
	b.proveAll()
	newToolLists(c, b)
	newNames(c, b)
	answers := requests.Start(c, asking{b})
	b.health = newHealth(c, b)
	b.channels = channel.New(c, connected{b, answers})
	// How an extension's messages come in stands in the settings, and its program is told.
	c.On(core.OnNotify(core.NotifySettings, core.Act, func(any) { b.channels.ChangedAll() }))
	m.services = newServices(c, b, b.channels)
	b.fetches = fetching.New(c, looking{b}) // after what opens an extension that was changed
	newRuns(c, b, m.services)
	b.after = changes.Start(c, changeable{b, m.services})
	return nil
}

// changeable is what the changes of an extension need of this module.
type changeable struct {
	*book
	*services
}

func (x changeable) Changed(name string) { x.book.Changed(name) }

// StopService ends a health check that runs too, since nobody waits for its answer any more,
// and a run that looks for messages, which takes place afterwards.
func (x changeable) StopService(name string, done func(error)) {
	x.health.stop(name)
	x.fetches.Stop(name)
	x.services.StopService(name, done)
}
