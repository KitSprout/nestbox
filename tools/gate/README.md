# Gate

The gate runs nestbox's development checks and is the judge of a change: every step runs to the end, and the exit
code is 0 only when every step passed. It is a Go program in its own module; run it from anywhere in the repository:

```
cd tools/gate
go run . all             # every step on the whole tree
go run . all --linux     # the same, then every step again in a golang:1.27.5 container
go run . all --no-race   # every step without the tests with race, which GitHub Actions runs for each pull request
go run . auto [<base>]   # every step, with only the tests the change since the merge base with <base> (default main, else origin/main) selects
go run . <step>          # one step on the whole tree: build, imports, time, definitions, logging, text, tests
go run . fixed           # no check: prints the program's fixed values, one a line
go run . goargs <run>    # no check: prints the arguments of go test for a run, race or integration; GitHub Actions uses them
```

Exit codes: 0 every step passed; 1 a step failed; 2 usage or setup error; 3 nothing failed but time budgets; 4 only the
tests failed, and the host was short of free disk (under 2 GB) or memory (under 1 GB) while they ran. For 3, 4 and
`--no-race` the last line says so too. `go run` itself ends with 1 whatever the program's code is, so a script that asks
for the code builds the gate first: `go build -o ../../build/gate/gate . && ../../build/gate/gate all`.

## Steps

- **build**: `gofmt -l` over the program (`go/`) and the gate; `go vet` for darwin and linux; `go build` for darwin
  and linux on arm64 and amd64.
- **imports**: first, that no code is hidden from `go list`: under `go/` (testdata and hidden folders aside) a build
  constraint may use only operating systems, architectures and `unix`, since the program has one build variant
  (test-only behaviour is switched by a link-time variable, not a tag; a test binary, known by `testing.Testing()`,
  does not wait for the disk, and gives a new database the tables of the first one it made of the same modules; a test
  about the migrations sets `store.Options.OwnTables`), and `go/go.mod` is the only `go.mod`. Then
  each import of the program's packages, for both platforms and for test files, against the layer table in
  `table.go`, which is the table below. A package imports only what its row allows; foundation packages import only
  lower levels. "Foundation" in another row takes in every foundation package. `fakeclaude` holds the
  stand-in Claude Code's logic, so a test binary can run itself as the stand-in instead of building `cmd/fakeclaude`,
  its thin executable.

  <!-- package table -->
  | Layer | Packages | May import | Until or planned |
  | --- | --- | --- | --- |
  | foundation 1 | `clock`, `layout`, `decl`, `ipc`, `api`, `schedule` | none of the module | |
  | foundation 2 | `logx`, `docgen`, `claudetext` | foundation 1 | |
  | foundation 3 | `fsx`, `proc` | foundation 1-2 | |
  | foundation 4 | `settings`, `store`, `ccsettings`, `sysservice`, `sysinfo`, `claudecli`, `textfmt`, `releases`, `download`, `switchlog` | foundation 1-3 | |
  | foundation 5 | `events`, `claudecheck`, `manifest`, `placing` | foundation 1-4 | |
  | foundation 6 | `extform`, `extrun` | foundation 1-5 | |
  | core | `core` | foundation; a sub-package of `core` never imports `core` itself | |
  | features | `folders`, `online`, `launch`, `changes`, `sessions`, `plugin`, `status`, `bootfile`, `capabilities`, `versions`, `login`, `usage`, `resources`, `backup`, `inbox`, `claudeway`, `blocked`, `extensions`, `reports`, `runs`, `triggers`, `summaries` | core, foundation, their own sub-packages | `claude` and `nestbox` of `versions` never import each other; `runs`: planned; `triggers`: planned; `summaries`: planned |
  | front ends | `cli`, `hook`, `mcp`, `setup` | foundation | |
  | keeper | `keeper` | foundation without `store` and `events` | |
  | wiring | `app` | everything above except test support; `main`, the module's root, imports `app` alone | |
  | release tool | `cmd/nestbox-release` | foundation | |
  | test support | `coretest`, `clitest`, `clocktest`, `logtest`, `fakerelease`, `fakeclaude`, `cmd/fakeclaude` | anything; imported by tests only | |
  <!-- end package table -->

  A row or package that stands only for now says what ends it; a planned package is listed by the architecture and
  not there yet. A package that is listed, neither planned nor there, fails as a stale row; a planned one that exists
  fails until its mark is taken off. A test compares this table with the one in the code, in both directions.

  A package missing from the table fails, so a new package is placed in it on purpose. Each package's non-test lines,
  for every platform, are counted: over 3000 warns, over 5000 fails.

  Then who starts programs. A program that nestbox runs and waits for is started with `proc.Run` alone, so its limit,
  the signals it gets, the end of its process group and its output are treated in one way. A production file that
  imports `os/exec` or `golang.org/x/sys/execabs`, or uses `os.StartProcess`, `syscall.Exec`, `syscall.ForkExec`,
  `syscall.StartProcess`, `unix.Exec`, or `SYS_EXECVE`, `SYS_EXECVEAT` or `SYS_POSIX_SPAWN` of `syscall` or `unix`, must
  be in the table of `starts.go`, which is the table below. A file that is not listed fails, and so does a listed one
  that has none of these any more: its line is taken out of both tables, which a test compares. A program is
  looked for in PATH with `proc.LookPath`.

  <!-- starts table -->
  | File under `go/` | What it starts |
  | --- | --- |
  | `internal/proc/run.go` | the runner itself |
  | `internal/proc/pty.go` | a program on a pseudo-terminal, for the keeper's services |
  | `internal/keeper/supervisor.go` | the services, which run on for days and which the keeper watches itself |
  | `internal/keeper/keeper.go` | the warden, which runs beside the keeper |
  | `internal/keeper/switch.go` | the keeper's next version, which takes its place in the same process |
  | `internal/app/cli.go` | Claude Code for `nestbox claude`, and the program of another version whose install goes on for this one; each takes the command's place in the same process |
  | `internal/claudecli/login.go` | `claude auth login`, a dialogue on a terminal of its own |
  | `internal/sysservice/service.go` | a system command at the user's terminal, and a restart that ends its caller |
  <!-- end starts table -->

  Test files and the test support are free to start programs. The step cannot see a program that a file starts with a
  function it was given; the file that names the function is the one listed.

  Last, no production file uses `filepath.Glob`, which reads the folder's own path as a part of the pattern, so that
  one with a bracket in its name counts as empty: files are looked for by a pattern with `fsx.Match`.

  And what belongs to Claude Code stands apart, since nestbox may serve another tool of its kind later. A package goes
  by Claude Code where a production file of it imports `claudetext`, `claudecli` or `claudecheck`, uses the constant of
  one of its hook events (`decl.HookStop`, ...), or has one of its own words in a text (the list `claudeWords` of
  `toolwords.go`: names of events, modes, tools, settings and fields that mean nothing else). Those that do are listed
  here and in `toolwords.go`, which a test compares:

  <!-- claude table -->
  `app`, `capabilities`, `ccsettings`, `changes`, `changes/view`, `claudecheck`, `claudecli`, `claudetext`, `claudeway`, `claudeway/asking`, `cli/claudecmd`, `core`, `core/change`, `core/coredecl`, `core/hooktext`, `core/question`, `core/records`, `core/services`, `core/turns`, `decl`, `docgen`, `folders`, `hook`, `launch`, `launch/background`, `login`, `online`, `plugin`, `proc`, `sessions`, `sessions/activity`, `sessions/files`, `sessions/history`, `sessions/scan`, `sessions/tokens`, `setup`, `setup/answers`, `setup/config`, `setup/firstlogin`, `setup/handtools`, `setup/hostswitch`, `usage`, `versions`, `versions/claude`, `versions/claude/repair`
  <!-- end claude table -->

  One that is not listed fails, and so does a listed one that goes by Claude Code no more: its name is taken out of
  both. The list is not there to be added to: whatever is new asks for what it needs in words that name no tool, as
  `core/reach` has them for the inbox, and has Claude Code's part done by a package that is listed.
- **time**: no real-time call outside `go/internal/clock`, in production and test files: `time.Now`, `Sleep`,
  `After`, `AfterFunc`, `NewTimer`, `NewTicker`, `Tick`, `Since`, `Until`, and `context.WithTimeout`, `WithDeadline`
  and their `Cause` forms. Everything else is given a clock, so tests move time instead of waiting.
- **definitions**: the program's declarations, read from its type-checked production files for darwin and for
  linux (test files do not count), one kind after the other as the table of `registries.go` lists them. The step's
  note counts what it saw of each kind. Each name must be a constant, well formed, and declared once in the program;
  each member must be given to the program with the method of `Decl` for its kind (as a value there, a package-level
  variable, a list of these, or what a function writes and returns); and where a kind has a use beside being listed,
  each member must be used outside the tests. Only a settings key or a kind of change can be marked reserved instead. A value without any
  field, as a lookup returns that finds nothing, declares nothing, and a member held by a local variable, or by a
  variable that a function returns, counts as not given:
  - settings keys (any constructor of the settings package returning a key): bound to a package-level variable, a
    dotted lowercase name, a non-empty `Doc`, given to `Decl.Key` (or put in a list of keys), and read with `Get` or
    `For` somewhere (the settings package may read its own key through its other methods); only
    `folder.config_dir`, `provider.start_at_boot`, the `runs.*` and `summaries.*` keys and `rules.schedule` may be
    marked reserved, which exempts them from being read;
  - event codes (`events.Define`): bound to a package-level variable, a lowercase name, a constant kind, a non-empty
    `Doc`, given to `Decl.Code` (or put in a list of codes), and passed to an `Emit` or `EmitTx` of the events
    package or of the core's packages (`internal/core` and its sub-packages) somewhere; a function of that name
    elsewhere does not count, so
    a module emits through the events store or the core; a code marked shared is defined in the events package, and
    a code the events package defines is marked shared;
  - operations, tools and commands (`decl.Op`, `decl.Tool`, `decl.Command` values): operation and tool names are
    lowercase names, command names lowercase words; an operation's kind is a constant equal to one of the kinds the
    decl package declares (not 0); a tool's description is one sentence starting with a capital letter; a tool, and
    a command that names one, calls a declared operation; an operation has a handler (`Handle` of the core, or the kind of change it belongs to), and
    what is handled is declared;
  - limits and long-kept formats (`decl.Limit`, `decl.Format` values): lowercase names;
  - kinds of change (`decl.ChangeKind` values): a lowercase name and a non-empty `Doc`; each brings the operation of its
    name and is registered with the core (`Changes().Register` with a `change.Kind` that names it), and what is registered
    is declared; only `run` and `schedule` may be marked reserved, and are neither;
  - kinds of service (`decl.ServiceKind` values): a lowercase name and a non-empty `Doc`;
  - kinds of version (`decl.VersionKind` values): a lowercase name, a non-empty `Doc`, a `Program` and a `Back`;
  - delivery ways (`decl.DeliveryWay` values): a lowercase name, a non-empty `Doc`, a `Label` and a `Statement`;
  - what an extension can ask for (`decl.ExtensionCapability` values): a lowercase name and a non-empty `Doc`;
  - the contract with extensions (`decl.ProtocolType`, `decl.ItemKind` and `decl.ProtocolError` values): a lowercase
    name and a non-empty `Doc`;
  - what of Claude Code nestbox relies on (`decl.Capability` and `decl.Pattern` values): a lowercase name and a
    non-empty `Doc`; the texts of a pattern are constants, and no package but `claudetext` holds one: neither a text
    with one of the pattern's `Texts` in it, nor the greater part of such a text (at least half of it, more than one
    word, from 12 characters on), nor one of its `Words` as a whole text, in quotes in a longer one or as the name of
    a JSON field; a regular expression counts without its backslashes. A pattern that stands in another package
    names it in `In`. The message of a debug log's line (`claudetext.DebugLine.Msg`) is read in `claudetext` alone, so
    that a line that is registered nowhere is not matched elsewhere either. The test support is free;
  - hook events (`decl.HookEvent` values): a name as Claude Code writes it, a non-empty `Doc`, and a subscription to it
    (`OnSignal` or `OnHandSignal` of the core) somewhere, and what is subscribed to is declared; a subscription
    to every declared one, and one in the test support, is no use;
  - the name of an operation that is handled or a hook event that is subscribed to is a constant, one of a list or map
    of constants that a range runs over, or the `Name` of a declared value; or it is the parameter of a function, and
    then so is what each call of that function gives, through any number of functions. Anything else fails;
  - tables (`Decl.Table`) and the tables the migrations create (`CREATE TABLE`, also `TEMP`, `TEMPORARY`, `VIRTUAL`
    or with a schema name, and `ALTER TABLE ... RENAME TO`, in a `decl.Migration`'s SQL): every table created is
    declared by the same package, every declared table is created by one of its package's migrations, and no table
    is created by two packages. A table that a migration makes and then renames itself, as a table is rebuilt, does
    not count under its first name, and one that a later migration of the package drops does not count at all.

  And the fixed values: limits, waits, lists and tables that are no settings and have a name of their own. Some stand
  in packages that import nothing of the program, so one is declared by a comment line at the constant that holds it,
  whose own comment is its meaning:

  ```go
  // StopGrace is how long a service has to end before its group is killed.
  //
  //nestbox:fixed stop_grace
  const StopGrace = 30 * time.Second
  ```

  A list or a table has the line at its package-level variable. Constants that make one value together stand in a
  `const` block of their own, which has the line and the comment. The name is a lowercase name marked once in the
  program, there is a comment beside the line, and each constant is used outside the tests and the test support. One
  value has one home, and other places use that constant: `api` where a front end and the warden share it, `ipc` where
  the keeper does, a sub-package of `core` (`coredecl` for most) where only features do, and a package's own files
  otherwise. So an unmarked package-level constant, or variable, with the name (in capitals or not) and the value of a
  marked one fails, but for those of the table of `fixed.go`, which is the table below; a line there that nothing
  needs any more fails too, and a test compares the two tables. Another line that begins with `//nestbox:` or, after a
  space, with `nestbox:fix`, and marks nothing, fails.

  <!-- twice table -->
  | Fixed value | Also in | Why |
  | --- | --- | --- |
  <!-- end twice table -->

  `go run . fixed` prints each one's name, value and place, with tabs between them, sorted by the name: a duration as
  `1m30s`, a list as `[0s, 10s]`, the constants of a block each with its own name.

  It also holds the contributors: what a module can add to an answer or a decision that another part of the program
  makes. Each is an exported function of the core that returns a `core.Part`, and stands in the table of
  `contributors.go`, which is the table below. One that is not listed fails, and so does a line without its function; a
  test compares the two tables. A new one is added only where no fact, notification or kind that is here serves.

  <!-- contributors table -->
  | Function of `core` | Kind | Provides |
  | --- | --- | --- |
  | `StatusPart` | status part | a module's fields in the status |
  | `TextPart` | text part | what a session is told at its start, at a turn and after an answer |
  | `ReportPart` | report part | a module's part of the host's report |
  | `ReportAccounts` | report part | whose logins there are, for the report |
  | `TokenCounter` | report part | the count of the tokens used in a time, for the report |
  | `SpecPart` | spec part | options, environment and settings of the launch spec of a folder's service |
  | `SpecPartOf` | spec part | the same of the kinds of service that a module names |
  | `ServicesBeside` | spec part | which services a module has beside the folders' |
  | `StartInput` | spec part | whether what the launch specs were made from is read again before a service starts |
  | `ImpactPart` | impact part | what disabling or removing a folder interrupts |
  | `SettingPart` | setting part | what a changed setting means now |
  | `SessionReader` | reader | the recorded sessions |
  | `HandReader` | reader | the recorded id of a session opened by hand |
  | `TalkReader` | reader | a folder's sessions as conversations with the user |
  | `FolderReader` | reader | the folders' short names and paths, and the names the host has had |
  | `SessionBook` | reader | the name of the next session of a folder, and the record of one that nestbox opened |
  | `SessionOpener` | reader | a session of a folder, opened in Claude Code's background |
  | `OnlineReader` | reader | the folders that were online when an earlier warden recorded them |
  | `AccountReader` | reader | the accounts the login was read as |
  | `LoginReader` | reader | the login, read again before a query that goes by the account in use |
  | `BootReader` | reader | whether nestbox starts with the host, read for the settings query |
  | `ModeReader` | reader | the permission mode a folder's sessions start in |
  | `LineTaker` | reader | whether a session in a permission mode takes a line from outside |
  | `CapabilityReader` | reader | what is known of a capability of a Claude Code version |
  | `UnshownPart` | setting part | which folders must restart before the user is shown the messages that come in there |
  | `SettingCheck` | setting part | why a value that somebody sets cannot be taken |
  | `ListKeeper` | setting part | where an item goes in a list whose order counts, and a change of it in words |
  | `NextSettings` | setting part | why settings cannot stand together as a change leaves them, and what they cost |
  | `DeliveryReader` | reader | what is set to come into a folder's sessions |
  | `UsageLimitReader` | reader | the usage limit of the account that the readings tell of |
  | `BetweenRuns` | spec part | whether something is to be done for a folder between the end of its service and the next start, and what is done before a start |
  | `FirstChooser` | reader | which session of a folder is to be open first after its service starts |
  | `FirstNamer` | reader | which sessions Claude Code was told to take up first, and by when each is open |
  | `TurnTeller` | reader | whether the user may be shown something at the end of a turn in a folder |
  | `PromptReader` | reader | whether the turn that a session is in began with the user's own prompt |
  | `ExtensionReader` | reader | the installed extensions, and the hand-over of an item or a report to one's program |
  | `WayPart` | way | a way into the sessions of a tool, by which the inbox reaches them |
  | `InboxPart` | way | the inbox, to which the ways tell what happens in the sessions |
  | `JobsUnderWay` | jobs under way | which jobs of a module are under way that may not be cut short |
  | `RestartsAfterJobs` | jobs under way | that a module's restarts for an idle service wait for the others' jobs |
  | `KeepPart` | refused content | the place where the content of a refused input is kept |
  | `BeforeHello` | hello check | a check that a new warden passes before it answers the keeper |
  <!-- end contributors table -->

  And it holds who asks the keeper itself. The server of a folder, the entry's among them, is asked about and ordered
  through `core/serverholder` (`Core.Servers`), whoever holds it, so what a package asks of the keeper by another way
  belongs to the keeper alone. What it asks is read from what it uses: the types of the messages to the keeper (the
  constants of `ipc`; a message whose type is none of them fails, and so does a type that is in neither list of
  `keeperasks.go`), the facts about the process and the launch spec of a service of any kind,
  the choice of the service that starts first after a switch, the keeper's own messages, and its file. The packages that
  do stand in the table of `keeperasks.go`, which is the table below; one that is not listed fails, an ask that its row
  lacks too, and so does one that nothing needs any more. A test compares the two tables.

  <!-- keeper table -->
  | Package under `go/internal/` | Asks for | Why the keeper itself |
  | --- | --- | --- |
  | `app` | its file | `nestbox claude` without a warden, and what an install and an uninstall stop |
  | `cli/bundle` | its file | the state of the keeper, for a report of a fault |
  | `core` | first service, health, service facts, set_state, switch, switch_canary, warden_ending | the connection: the desired state, the health check, the end of the warden |
  | `core/holds` | service facts | whether a service that is held, or is to be restarted, runs |
  | `core/serverholder` | get_output, restart, service facts, start, stop | the keeper as the holder of the folders' servers |
  | `extensions` | get_output, restart, service facts, start, stop | the services of extensions, which the keeper alone holds |
  | `extensions/channel` | channel_in, channel_taken, its messages, service facts | the channels of the extensions' services, whose lines the keeper passes on |
  | `resources` | its messages, log_debug, service facts | the keeper's own log; the figures of every kind of service |
  | `versions/claude` | service facts | the Claude Code of each kind of service that runs it |
  | `versions/nestbox` | first service, its messages, switch, switch_canary, switch_proceed | a switch of versions |
  <!-- end keeper table -->

  Of the keeper it does not count what is said to everybody, whoever holds a service: a subscription to the facts about
  services (`core.OnService`), and what is known of the keeper itself (its version, a trial). It takes an answer that is
  passed on for a message without a readable type.

  And it holds who goes to the files of the extensions. The module `extensions` alone keeps their rows and reads their
  manifests, with the packages `extform` and `manifest` below it; the other modules ask it (`core.Extensions`), the
  front ends by an operation. What a package uses counts: a function or a struct of `extform` and of the packages
  below `extensions` that takes the layout, what of `manifest` reads a manifest's file, the places of the extensions
  in `layout`, and a text that ends in the name of the record's or the manifest's file. The packages that do so all
  the same stand in the table of `extreaders.go`, which is the table below; one that is not listed fails, a use that
  its row lacks too, and so does one that nothing needs any more. A test compares the two tables.

  <!-- extension readers table -->
  | Package under `go/internal/` | Uses | Why itself |
  | --- | --- | --- |
  | `app` | `Layout.ExtensionRecord`, `Layout.Extensions`, `Layout.ExtensionsLock`, `disk.FormerNames`, `disk.LockExtension`, `disk.Look`, `record.json` | a switch of versions, which keeps every change of an extension out and copies the records of an earlier version, and an install, which has the version it brings check every extension, both with no warden there |
  | `cli/apicmd` | `extform.Credential`, `manifest.File` | `nestbox api` proves with the extension's credential whose request it is, and goes by the manifest of the program that runs it where nothing else says of which interface that is, also with no warden there |
  | `cli/extcmd` | `extform.Credential`, `manifest.Check` | `nestbox api send` signs with the credential of the extension that runs it; `extensions check` reads a folder that is not installed |
  | `inbox/convert` | `record.json` | the conversion of the lists of an earlier version, where a sender's name can be an extension's, with no warden there |
  | `setup/purging` | `Layout.ExtensionSecrets`, `Layout.Extensions` | an uninstall that deletes the data |
  <!-- end extension readers table -->

  And it holds the parts of nestbox that Claude Code may come to do itself. Who does one is said by one function, which
  everything that depends on the part asks. What the part is made of (the reminder's event, the texts of the
  start-at-boot files) is used in the files of that place alone, so that a new file that does the part by itself with one of them fails; one that puts such a text together, or a new
  use within the place, is not seen.
  They stand in the table of `switchpoints.go`, which is the table below; what is used nowhere any more fails too, and a
  test compares the two tables. The third such part is a folder's server, which the table above holds.

  <!-- switch points table -->
  | Part | Who does it is said by | Files under `go/internal/` | Only they use |
  | --- | --- | --- | --- |
  | start at boot | `sysservice.starterOf` | `sysservice/` | `layout.Layout.S6KeeperEnv`, `LaunchAgents`, `LaunchDaemons`, `launchctl`, `loginctl`, `s6-svc`, `service.env`, `systemctl`, `/systemd/user` |
  | the reminder of the login's end | `login.Module.remindedBy` | `login/decls.go`, `login/reminder.go` | `login.codeExpiring`, `login.keyRemindDays` |
  <!-- end switch points table -->

  It cannot see: a text of Claude Code that is registered nowhere, but in a debug log's line, or one that is put
  together at run time or written in other letters, a smaller part or a single word of one, a word inside a path of
  keys, or a struct's field without a tag that takes a JSON field by its own name; a name built at run time (such a declaration fails, so names stay constants; the commands of an
  installed extension, which `cli` makes while the program runs, are none of its declarations); whether an operation
  has more than one handler (the warden refuses a second one when it starts); whether the declared names match the
  reference documents (the generated reference is compared with them); a fixed value written a second time under
  another name (`const again = StopGrace` too), inside a function or as a bare number; a marked constant that only
  another one uses, which nothing uses; a value that a variable is given later, which the tests do; a limit that ought
  to be marked and is not; a key read or a code emitted only through another variable or a slice; a hook event
  compared with a text of its own in a handler; an operation or a hook event named where a function is called through
  a variable or an interface; a parameter or a package-level list that is changed after it was given; whether a list
  of keys or codes reaches `Decl.Key` or `Decl.Code` (the registry test of `app` checks that); a table created by SQL
  built at run time or outside a migration; files for platforms other than darwin and linux.
- **logging**: every log call goes through `logx`'s `Logger`, whose methods take the operation, and on `Warn` the
  reason code, as parameters. In the production files:
  - a constant operation must be a non-empty dotted lowercase name, a constant reason code (of `Warn` and of
    `logx.Code`) a non-empty lowercase name, and a constant message not empty;
  - a `logx.Record` built outside `logx` must carry an operation (well formed when constant) and a message (not
    empty when constant), and with the level `Warn` or `Error` a code;
  - outside `logx`, the standard `log` package may not be imported and `log/slog`'s own logging functions,
    loggers and handlers may not be used (its attribute helpers may).

  It cannot see: an operation or code passed in a variable (counted in the step's note and left to the code's
  tests); a call through an interface (a method named like a `Logger` method that writes a record, taking a text
  first) or through a `Logger` method taken as a value (both counted in the note, not checked); whether the error given to `WarnErr` or `Error` carries a reason code (a record without one is written
  with the code `unknown`); test files.
- **text**: `tools/check-public.sh --self-test` and `tools/check-public.sh` over every file that would be committed
  (tracked, and untracked but not ignored), `tools/check-public.sh --commits` over the messages of the commits since
  the merge base with the base (the one `auto` compares with; for `all` and a single step, main, else origin/main),
  and the program's text guard tests (`go/textguard_test.go`), which must all have run. A failing message is named by
  its commit and subject; rewrite it with `git commit --amend` or `git rebase`.
- **tests**: the selected tests without race, then with race, then the gate's own tests. Budgets, on the development
  Mac:
  - a unit package's tests 2 s (6 s with race); a component package's tests 10 s (40 s with race); component means
    the core, the feature modules, the keeper (its tests run real servers and wardens as processes), any
    package whose tests use `coretest`, and any package whose tests import `fakeclaude`, and `fakeclaude` itself (they start the stand-in
    Claude Code as a process, and the time that takes follows the machine's load more than the tests' own work);
    every other package keeps the unit budget;
  - `app`, which puts all modules together and converts the stored data of each release many times, has 20 s (120 s with
    race);
  - one top-level test 1.5 s without race, unless its doc comment has a line `//gate:slow <reason>`;
  - all selected tests together 120 s without race;
  - the integration layer (`go/internal/app/integration`) 300 s: its scenarios build the executables and run them
    as processes, so `gate all` alone runs it, once more after the other tests with `NESTBOX_INTEGRATION=1`, which
    its tests need to run at all (elsewhere they skip). Its time is the package's own time, as below, so the
    executables it builds before its first scenario are not counted; the wall time is shown beside it.

  A run of every test on this machine (`all` or `tests`, not `auto` or the container) leaves its counts and times in
  `build/gate/tests.json`, which git ignores, for [tools/report](../report/README.md).

  What is measured, all from the events of `go test -json`:
  - a package's time runs from the first event its test binary produces to the package's result, so neither building
    the binary nor the system's start of it (on macOS a first-launch check that grows with the machine's load) counts
    against it; when the events carry no timestamps, it is the time `go test` reports;
  - a top-level test's time is the time the test binary reports for it, and with it, where its cases run side by side,
    the time from the begin of the first to the end of the last, which that report leaves out. Cases wait for a turn beside those of other tests, and that counts too;
  - the total is the packages' times added up, so compiling and linking do not count, and packages that ran in
    parallel count in full;
  - the race run sets `GORACE=atexit_sleep_ms=0`, so the race runtime's one-second sleep before a test binary exits is
    not counted (a race found during a test fails that test before then).

  The race run leaves two packages unwatched, `modernc.org/sqlite/lib` and `modernc.org/libc` (`goargs.go`): SQLite and
  its C library, translated from C, which take most of its time. The driver above them stays watched, so a buffer that
  the program changes while a query reads it is found; a test of the gate plants such a race. What is lost is a race
  whose other side lies inside those two, and Go's pointer checks in them. The detector does not see their locks either, so a report whose stack ends in
  the driver is run again without the two flags before anybody looks for the fault:
  `cd go && go test -race -count=1 <package>`.

  The integration layer runs 12 scenarios side by side whatever the number of processors, since they mostly wait for
  processes.

  A test marked slow that took less than a third of the time every test may take is named in a warning: its mark can go.

  A package's test binary may run 180 s, with race 600 s, before `go test` ends it and shows every goroutine; that is for
  a test that hangs, and no budget.

  The random comparison in `sessions/tokens` runs 10 of its 40 seeds; before a release `NESTBOX_ALL_SEEDS=1` runs all.

  The output also shows the wall time of each run, building included.

  A shared machine can make a package slower than its budget with no test at fault. So when the step has no failed
  test and its only problems are time budgets, each over-budget package is run once more by itself, and it (and its
  single tests) is judged on that second run. If it is still over, the gate reads the machine's 1-minute load
  average (`sysctl -n vm.loadavg` on macOS, `/proc/loadavg` on Linux); at or above 0.7 times the number of CPUs the
  problem is a warning, "time not judged: the machine was loaded (load X on N CPUs); the package took Ys alone
  against a budget of Zs", and the step passes; below it, or where the load cannot be read, it fails. The step's
  summary line ends with `time problems not judged: N`. `--strict-time` (or `NESTBOX_GATE_STRICT_TIME=1`) turns
  all this off, so every time problem fails at once: use it on a quiet machine. The budgets themselves do not
  change. (In the Linux container the budgets are only reported, so the flag changes nothing there.)

  A failed test is shown with the beginning and the end of what it wrote. A test binary that goes down without a
  failed test, or at `go test`'s time limit, is shown with the first lines of its panic, which name the tests that ran
  then; all it wrote, every goroutine among it, is kept in `build/gate/<package>-<run>.txt`.

  A package that passed while a test or a case that began in it has no end fails, and those are named: its test binary did
  not end by itself, and `go test` says `ok` all the same. A test does that when it replaces its process by a program that ends
  well (`syscall.Exec`) or ends it with 0 (`syscall.Exit`); whatever had not run by then never ran.

  While the tests run, the host's free disk (where the repository, the temporary folder and Go's build cache lie) and
  memory are looked at every two seconds. When only tests failed and the least that was seen is below the limits above,
  the last line says what was short, and the run says nothing about the change: make room and run it again.

  In the Linux container the budgets are reported, not enforced.

## Selection (`gate auto`)

The changed files are those that differ from the merge base with `<base>`, committed or not, and untracked files.

- `go/go.mod` or `go/go.sum` changed: every package, with race, and the gate's own tests, since the race run names packages
  of a dependency.
- Only test files changed: their packages, with race. A file under a package's `testdata` counts as a test file of
  that package; any other file under `go/` (an embedded file, say) counts as a file of the package of the nearest
  folder above it.
- Otherwise: the changed packages and every package whose code or tests depend on them; race on the changed packages,
  and on the core's packages when the core or a foundation package changed.
- The gate's own files changed, or `.github/workflows/ci.yml`, which its tests read: the gate's own tests.

The build, imports, time, definitions, logging and text steps always cover the whole tree; they take seconds.

## The Linux run

`--linux` runs `go run . all --no-budgets` (with `--no-race` when that was given) in the `golang:1.27.5` container (git, perl and a C compiler for race are in
the image) over the repository mounted read-only (from a git worktree, the main checkout's git folder is mounted
read-only as well, at its own path, so git works inside); the volumes `nestbox-gate-gomod` and `nestbox-gate-gocache` keep the
module and build caches between runs. Docker must be running.
