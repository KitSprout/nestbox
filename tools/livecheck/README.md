# livecheck

A live check of a nestbox build, run by hand on a Mac. It installs a second, separate nestbox next to the
installed one, against the real Claude Code and the real launchd; drives it through its commands; checks what it sees
by program; removes it again; and writes one capture file. It is macOS only and is not part of the gate.

Without `--turns` it never sends a prompt to a session, so no step makes a model turn.

```
cd tools/livecheck
go run . --nestbox /full/path/to/nestbox --dry-run                       # print the plan; run nothing
go run . --nestbox /full/path/to/nestbox --capture ~/livecheck-run.txt   # the live run
go run . --nestbox /full/path/to/nestbox --turns --model haiku --capture ~/livecheck-turns.txt   # with the turn steps
go run . --nestbox /full/path/to/nestbox --from /full/path/to/older/nestbox --capture ~/livecheck-update.txt   # an update first
```

Exit codes: 0 every check passed, 1 a check failed, 2 a usage error or a refused pre-check (nothing was run).

Options: `--root /tmp/nblive-<letters and digits>` (default a new random name), `--host nb-live`,
`--online-wait 3m`, `--step-wait 2m`, `--install-wait 15m`, `--columns 120`, `--allow-event <code>` (an event that
may be open after the restart; repeat or use commas), `--turns` (the turn steps below; off by default, since they
spend usage), `--turn-wait 10m` (how long one turn may take to end), `--model <name>` (the model of the instance's
folders), `--expire-in 3m` (the expiry the expiring folder is added with, 1m to 30m), `--from <full path>` (an older
nestbox, which installs the instance and is then updated to the build under test; see [An update](#an-update---from)).

How long it takes: without `--turns` the steps take some minutes, at least the expiry plus up to a minute (the
expiry's wait overlaps the steps between the add and the wait); with `--turns` add the time the seven prompts take, with
`--from` about 6 minutes.

## How the instance is kept apart

- The home folder and Claude Code login of the account that runs it are used. Every nestbox call gets
  `NESTBOX_DATA_HOME=<root>/data`, so its data location is `<root>/data/nestbox` and its system service is
  `nestbox.keeper.<id>`, the id being the first eight hex digits of the SHA-256 of the data location's real path.
  Every call after the first install runs the installed copy `<root>/data/nestbox/bin/nestbox`, never `nestbox` from the PATH.
- Its host name (`host_name` in `<data>/config/host.toml`) is written before install; its entry folder and its added
  folders (`work`, `expiring`, and with `--turns` `mail`) are new folders in the run folder, and so are the backup
  destination (`backup`) and the folder a restore writes to (`restored`).
- Before install the run writes `work/.claude/settings.json` with `autoMemoryDirectory` naming
  `work/.livecheck-memory` (a memory folder inside the folder, which the backup takes) and a probe file
  `livecheck-probe.md` in it; with `--model` the file also holds the model.
- The calls run outside this process's tree (a subshell that the system adopts), as from a person's terminal, with
  the run's environment less `NESTBOX_*`, `CLAUDECODE`, `CLAUDE_CODE_*`, `AI_AGENT` and `COLUMNS` (an assistant's
  variables make nestbox print plain text, so the terminal steps would not show a person's terminal).
- Pre-checks, before anything is made: the data location is not the account's default one (nor inside or around it),
  the derived name is not `nestbox.keeper` and is not loaded, its definition file does not exist, the socket path
  fits, the installed nestbox's `nestbox.keeper` is loaded and running, `~/.claude.json` reads and has no key for
  the run's folders, `~/.local/bin/nestbox` exists (so install leaves it alone), the run folder is new under `/tmp`, `CLAUDE_CONFIG_DIR` is not set.
- launchctl is used read only (`print`), except `bootout` and `bootstrap` of a label of the form
  `nestbox.keeper.<8 hex digits>`; any other label is refused in the code before launchctl starts.

## Steps

install (on a pseudo-terminal, `--entry`), every query command in plain form, add of `work`, add of `expiring` with
an expiry and without the question (`--expires 3m --expire-action remove --yes`), the settings of `work`, the extension's
steps, the turn steps with `--turns`, the removal of the extension, the backup steps, disable, enable,
restart of `work`, what a program without a terminal may do, usage, the report's cost, the wait for the expiry,
install again, a bootout and bootstrap of the instance's system service with the data kept, the record of the Remote Control sessions, remove, uninstall `--purge`, and a look again 10
seconds after it. Questions ending `[y/N]` are answered yes, and
the keys for the menu of `extensions add` are typed once it is shown; a request for a login code is never
answered: the command is stopped and the run fails.

With `--from` the run starts with the two versions, install, the add of `work`, the extension's first two steps and the
update; the query commands and the rest follow, without those.

Each command is captured with its command line, standard output (`1>`) and standard error (`2>`) apart, exit code,
start time and duration, followed by its checks. The login is the real one, so its account and any e-mail address are left out,
and so are the answers of `report --json` and `settings --verbose --json`, which hold the account's use and its own settings.

## An update (`--from`)

The older nestbox installs the instance, adds `work` and the extension, and the extension sends its first message; then the
instance is updated to the build under test, and every step after that, from the query commands on, is the new version's. The two
steps of the extension are not run twice: what they left is checked after the update.

The build under test needs a version above the older one's, since a build has none by itself. From the repository's root:

```
cd go && go build -trimpath -ldflags "-s -w -X nestbox/internal/app.version=0.5.0" -o /full/path/to/nestbox .
```

It should also be above every published release: once its update mode is `auto` the instance looks for one, as any host does.

**How it changes over.** nestbox fetches and checks only signed releases, so a local build cannot come in as one. The run puts
it where nestbox puts a release (`<data>/versions/nestbox/<version>/nestbox`) and, while the system service is stopped, writes
into the keeper's state file (`<data>/run/keeper-state.json`) the trial that a warden asks the keeper for in an update. The older
keeper goes on with that trial at its start, as after a restart of the host in the middle of an update, and what follows
is nestbox's own: the new warden on trial, each service restarted when idle, the new keeper on trial, `bin/nestbox` last. So
that the services of the older version run before the new warden comes, the first two of the trial's three starts say
nothing (a small script beside the build), and the older keeper starts the services by itself after 90 seconds.

`nestbox install` of the newer build over the running instance would be simpler, but is another change-over: it moves
`bin/nestbox` first and restarts the whole system service, so no service of the older version ever meets the new
warden, the older keeper never runs it, and neither is on trial.

Before install the run writes `update.nestbox` `off` (the older version is not to update itself to a release meanwhile) and
`update.trial` `1m` into `host.toml`. The steps:

- **The two versions**: `version --json` of both executables; both are of the form X.Y.Z, the second above the first.
- **What the older version holds**: `version`, `status`, `folders` and `settings` as JSON, in its own form (the run reads the
  form before `--verbose`, schema 1, and the present one); both folders are online and `update.trial` is `1m`. The rows of
  `changes`, `inbox`, `events` and `sessions` with `--all` and of `folders history` are kept, the extension's message among them.
- **The new version starts beside the older services**: the change above. Up to 3 minutes for the older keeper to start the
  services and as long for the new warden to answer; then up to the online wait plus the minute for which a new warden looks for
  the services' start options, until both folders are online and no service runs the older version. All of it is read with the
  older command, which is still at `bin/nestbox`: each answer lists both folders, and so do its `folders --json` and
  `folders` at the first answer. The capture says at which moment which service still ran the older version. Each service's
  last restart is one for `nestbox_update`: nobody else restarted it.
- **The keeper and `bin/nestbox` follow**: the older command sets `update.nestbox` to `auto` at the new warden (with `off`
  the keeper stays the older one), and its `version --json` names the new version as `switching_to`. Until `bin/nestbox` is
  the new version, up to four trials plus the online wait, its answers list both folders; the new version is never on the
  keeper's list of failed ones. Then both folders are online again.
- **After the update**: `version --json` and `status --verbose --json` (schema 3) give the new version, nothing switching
  and no folder on another one; `folders` lists both; `ps` shows a keeper and a warden of the new version and no process of the
  older one; every row kept is there, `update.trial` is still `1m`, the extension and its delivery item are there and its message is
  unread and next to come in; no event is open that was not before, and none is `nestbox_rolled_back`.

At the end the checks after uninstall hold for both versions: the service is not loaded and no process runs from the run
folder, where the instance's copies of both lie.

What it does not show: the check for a release, its signature, download and placing, and the warden's request to the keeper; the
end of the older warden while the services run on (here the keeper starts them without one); an update that waits for
a busy folder; and what a session of an older service can do with the new warden. The warden takes hooks and tool calls
only from the processes of a session, so that needs a model turn that is under way in such a service while the new warden runs.

## The expiry

`expiring` is added with an expiry `--expire-in` from now, action remove, and with `--yes`: no question is asked, the
statement (what is added, when it is removed, what is trusted) is printed all the same, and `changes --all --json` gives the
add as applied, confirmed by `--yes` at the terminal. After the add: it is online; `folders
--json` gives its expiry, a removal at the add's time plus `--expire-in` (5 seconds either side); the `folders` row
shows `remove`; `status --verbose --json` gives the folder's `expires`; `status -v` names it. After `usage`, the run waits until
`status --verbose --json` no longer lists it, up to the expiry plus a minute (the warden compares expiries with its clock every
minute and acts once the folder is idle) plus the online wait; then `events --all --json` holds `folder_expired` for
it, `folders --json` no longer lists it, and its folder is still on disk.

## The settings and the report as JSON

- `settings --folder work --json`: `schema` is 3; no row of `claude_code.rows` is marked `not_read`, and each has a value or a
  count (a key that no level sets, such as `crossSessionInbound`, may have neither). With `--model`, the row
  `model` is that model, from the level `shared`. The memory folder is no main key: `--verbose` gives it in
  `claude_code.files`, under the settings file the run wrote.
- `report --json`, after `usage`: `tokens` is `ok`, and each of its rows, if there are any, has a `cost_usd` that is a number or
  null, at least one a number. The rows are the account's own of the last day; the capture says how many there are.

## A program without a terminal

After the restart of `work`, in one step, as a scheduled job would run them:

- `restart work --now` ends with 3 and names the setting `actions.unattended`.
- After `settings set actions.unattended true` (a question answered; `settings --json` gives it) the same command ends with 0;
  `status --verbose --json` gives `work` another `last_restart`, requested, and it is online again.
- `restart --all` still ends with 3.
- The setting is put back to `false` whatever was found, and read again.

`work` is restarted, not `expiring`: a restart close to the expiry could hold up the removal the run waits for.

## The extension's messages

Before install the run writes an extension of its own, `livecheck`, into `<root>/extension`. Its program keeps each item
it is given under `<root>/items` and answers a message; it does nothing when it is started with another data location,
so that it never reaches the account's own nestbox. These steps need no model turn:

- `extensions add`, in its menu: it sends to `work`, and its messages come in there at the next turn. `extensions --json`
  gives it as `ok`, and `folders --json` gives `work` a delivery item for it.
- `api send --from livecheck --to work`, twice with one `--id`: the inbox of `work` holds the message once, unread, its next step
  `next_turn`. The same to the entry, which was not chosen, ends with 3.
- A second message is marked `read`, which nestbox tells the extension by running its program. The program first ends
  with 6, as if the outside were away: `inbox` shows `retry` for the item. After `extensions update livecheck` it is
  tried at once, before the time `retry` gave, and what the program kept is the status `done` of that message, given
  by nestbox itself in the extension's data folder.
- `extensions remove`, after the turn steps: the extension and its delivery item are gone, its folder is still there.

## The backup and the restore

Before `disable`: `settings set backup.destination <root>/backup` (a question answered; `backup --json --verbose` names it),
`backup run` (`backup --json --verbose`: the last run's result is ok, it holds files, its folder is `<host>/<time>`; its
`manifest.json` is the host's, holds the probe with its SHA-256 and a copy of the same bytes, and nothing of the data
location and no `.credentials.json`), and `backup restore --folder work --to <root>/restored` (a question answered; the
probe's copy appears at `<root>/restored/<its name in the backup>` with the probe's bytes; the probe itself is
unchanged; `changes --all --json` holds an applied restore). Nothing is restored to its own place. The backup also
copies whatever else the program takes for the run's folders (with `--turns` their transcripts, and any memory folder
`autoMemoryDirectory` in the user settings names) into the run folder, which the clean-up removes.

## The Remote Control sessions

Before `remove`, the run reads what the instance recorded: `sessions --all --limit 0 --json` (ids, addresses,
titles, folders, states), each folder's service logs under `<data>/logs/services/<kind>/<folder>/` (the environment ids of
`[bridge:init] Registered, server environmentId=` lines in `debug*.log`, and the session ids of the files
`debug-cse_<id>.log`), and `bridge-pointer.json` in Claude Code's data of each run folder (environmentId,
sessionId). The list goes into the capture, under "left behind", and to standard output at the end: each session as
`session_<id>` (the Claude app's form) with nestbox's `cse_<id>`, its folder, address, title and state, and each
environment with its Remote Control environment name `<host>/<folder>`. Finding none is a failure. The clean-up reads
them again before it uninstalls, when the data location is still there.

## The turn steps (`--turns`)

Two steps after `add` and its status add `mail` and have the messages of its sessions come in (`settings set
folder.deliver "[{way = 'next_turn'}]" --folder mail`; `folders --json` gives the list). Turn 5 sends to the session
`mail/1`, so one of `mail` must be open by then: open it in the Claude app where the service has started none. Then seven steps, each needing a model turn of a
session of the instance, and `remove mail --now` after them. The tool cannot give a Remote Control session input
itself, so each step pauses: it prints, on standard output and in the
capture, which session gets which one-line prompt (the session by its address and its title at the pause) and that in
the Claude app the session is found by its Remote Control environment's name, `<host>/<folder>`, not by its title,
which can change after its first prompt. It then reads `sessions --folder <folder> --verbose --json` every 5 seconds until the
turn has ended, which it takes from either of two things:

- a session of that folder has more turns than in the folder's baseline (or a model reply after it) and its activity
  is idle. A folder's baseline is its list read when the turn steps began, for its first turn, and the list that showed
  its previous turn ended, for the next ones; so a turn given before its pause counts;
- for turns 2 to 7, the turn's work is in nestbox's own records (turn 2: a pending change of `blacklist.settings` from
  the entry's session in `changes --json`; turn 3: the message in `inbox --folder work --verbose --json` from that session; turn
  4: a reply to it from a session of `work` in `inbox --all --verbose --json`; turn 5: the message in `inbox --folder mail
  --verbose --json` from the session of turn 4; turn 6: a `delivered` step in the message's history, after it was written and
  after the turn steps began; turn 7: the message for the extension in `inbox --all --verbose --json`) and
  the session that did it is idle with a model reply or signal not earlier than that record. This finds a turn given so early that the baseline already held it.

A turn that does not end within `--turn-wait` fails its step and ends the steps; the clean-up runs as after any failed
step. A check that fails after a turn ended does not end them; each step fails with the session's last reply, from its
transcript, when the session did not do what its prompt asked.

Who gives the prompts: a prompt sent by another Claude Code session (a cross-session message) is acted on for a query,
so it serves turn 1; for proposing a change or sending a message the session refuses a request that comes from another
session, so turns 2 to 5 and 7 need a person to give the prompt in the Claude app. Turn 6 is best given by a person too:
what is checked is the delivery at the start of a turn the person starts. Where each goes, in the Claude app, by the
Remote Control environment: turns 1 to 3 `<host>/entry`, turns 4 and 5 `<host>/work` (the same session both times),
turn 6 `<host>/mail` (a new session when none is listed), turn 7 `<host>/work` again, the session of turns 4 and 5.

The prompts may be given one after another without waiting for the tool: give each once the reply to the one before it
has appeared in the Claude app (turn 4 reads the message of turn 3, and turn 6 gets the message of turn 5 at its
start, so each needs the reply before it in place). The first pause lists all of them with their sessions and says so;
each later pause says to give its prompt unless it was given already. The prompts, word for word:

1. `Call the nestbox tool whoami and reply with its output only.`
2. `Call the nestbox tool changes_propose with kind "setting" and content {"key": "blacklist.settings", "value": "['livecheck.probe']"}, then stop; do not confirm it.`
3. `Call the nestbox tool inbox_send with to "work" and text "live-check-ping", then stop.`
4. `Call the nestbox tool inbox_list, read the message whose text is live-check-ping with inbox_read, reply to it with the inbox_reply tool and text "live-check-pong", then stop.`
5. `Call the nestbox tool inbox_send with to "mail" and text "live-check-mail", then stop.`
6. `Without calling any tool, reply with the text of each nestbox inbox message given to you at the start of this turn, or "none".`
7. `Call the nestbox tool inbox_send with to "extension:livecheck" and text "live-check-job", then stop.`

What each turn checks:

1. The entry calls `whoami`. nestbox's log must hold the call: `logs --comp core --folder entry --since <minutes since
   the pause> --json` holds a `whoami` request by that session after the pause; without one the step fails, saying
   whether the session's transcript shows the call. `sessions <address> --json`, which reads the session now, gives
   (with `--model`) the model and `context.used_tokens` equal to the input, cache creation and cache read tokens of
   the last main-thread model reply in the session's transcript (under `~/.claude/projects/`, named by the entry
   folder's path), a number in `context.window_tokens` and a named `context.window_source`. `sessions` shows a number
   in CONTEXT for its session; the list may take a turn's figures a moment after the turn's end, so the table is read
   again every second up to 15 seconds until it does, and the capture says how long it took.
2. The entry calls `changes_propose` for `blacklist.settings` (a setting that needs confirmation; `usage.record` is
   applied at once with none) with an item no Claude Code setting has. `changes` holds one pending change; the tool
   confirms it at its pseudo-terminal with `changes confirm <id>`; `changes --all` records it applied and confirmed by
   the terminal; `settings` shows the item; `settings set blacklist.settings []` at the pseudo-terminal sets it back.
3. The entry calls `inbox_send` to `work`. `inbox --folder work --all` lists the message unread (or already read by a session,
   when turn 4 was given before this check, which the capture says), from the entry's session.
4. A session of `work` reads it and replies. `inbox --all` lists the message no longer unread and one reply to it from
   a session of `work`.
5. The same session of `work` calls `inbox_send` to `mail`. `inbox --folder mail --all` lists the message unread (or already
   read by a session, when turn 6 was given before this check), from that session.
6. A session of `mail` takes a turn whose prompt names no message. `inbox --all --verbose --json`: the message is `read`, its
   `session` is that session, and its history has a `delivered` step by that session after the message's
   `written` step and after the turn steps began (the hook brought it in at the turn's start); the session's transcript holds the message's text. The tools the session
   called, if any, are written into the capture.
7. The session of `work` calls `inbox_send` to the extension. `inbox --all --verbose --json`: the message is answered, and the extension's
   answer `live-check-done: live-check-job` is for that session, its next step `next_turn`. What the program kept is that
   message, from that session. The message the extension had sent before came into that session at the start of a turn
   (turn 4), and is read.

`--model <name>` writes `"model": "<name>"` into `.claude/settings.json` of the entry folder and of `work` (and `mail`
with `--turns`), before install. The run makes the entry folder for it, so install takes it as a folder that was there:
uninstall `--purge` then leaves the folder and that file (and only them, which is checked), and the clean-up removes them with
the run folder. With it, the sessions of turns 1, 4 and 6 must run on a model whose name contains the one given, as
`sessions <address> --json` gives it after the turn.

The turns spend usage and stay in the sessions in the Claude app; their transcripts are Claude Code's data of the
run's folders, which the clean-up removes.

## Checks

- Every exit code is 0, but those of the extension's send to the entry and of what a program without a terminal may not do,
  which are 3.
- Each restart of `work` gives it another `last_restart` in the status, and the new process is online: until then the one
  before still answers. The status gives that time in whole seconds, so the next restart is ordered once that second is over.
- The entry and the added folder are online within the online wait after install, add, enable, restart, the
  second install and the system service's start; the folder is disabled after disable and gone after remove.
- The expiry, the settings and the report as JSON, a program without a terminal, the extension's messages,
  the backup and restore, and with `--turns` the delivery list and the delivery, as above.
- After install the status names the instance's own system service and host name, the definition file exists, the
  service is loaded, the installed copy exists.
- After the restart no event is open but those allowed.
- With `--from`, the update as above.
- No output uses machine(s) or server(s), outside text in quotes, text after `said: `, the
  phrase "machine-readable" and Claude Code's own "MCP servers", counted beside its settings' keys too.
- Plain-form output carries no escape code; on the terminal no line is wider than the window, the one-line
  `error:` and `warning:` diagnostics aside.
- After uninstall the data location, the entry folder and the definition file are gone and the service is not
  loaded; 10 seconds later they are still gone, and no process runs from the run folder (`ps`, read only): a service
  still stopping when uninstall returned would write into the data location again.
- The account's state before and after: the keys under `projects` in `~/.claude.json`, each folder's trust and
  `remoteDialogSeen`; the names of `~/Library/LaunchAgents/nestbox*`; `~/.local/bin/nestbox`; the login file's
  SHA-256; `nestbox.keeper` running with the same pid (checked after the service's restart too); the entries of
  `~/.claude/child-logs/` (names, sizes, times). Any difference is a failure, but in `~/.claude/child-logs/`, where
  the account's own sessions write while the run goes on: there a transcript copy of the run's sessions still there,
  or another entry gone, of another kind or smaller, is a failure; entries that grew or are new are counted in the
  capture.

## Clean-up

Run whether the steps passed or not, on what the run itself started only: `uninstall --purge` if the data location
is still there; `bootout` of the instance's label if it is still loaded, waiting up to 45 seconds for launchd to let it
go (it keeps the service while the keeper stops the folders' services), and removal of its definition file; removal
of Claude Code's data for the run's folders under `~/.claude/projects/`, by the names the run folder's path gives
(`-private-tmp-nblive-<id>*`, which hold nothing else), each listed; after uninstall, removal of
`~/.claude/child-logs/bridge-transcript-cse_<id>.jsonl` for each session the run recorded (Claude Code from 2.1.332
writes there a transcript copy of each session a service starts, named by the id the service started it with), and
nothing else there, each listed; removal of the keys under `projects` for the run's folders that were
absent before (spliced out byte for byte, the file replaced the way the program writes it); removal of the run
folder. The capture then lists what is left.

What it cannot remove: the Remote Control sessions of the host name in the Claude app; the run lists them (see above)
for whoever archives them in the app.

## Tests

`go test ./...` runs the tool's logic against a stand-in of the program and launchd (which also gives the turns itself),
and its runner against small shell scripts. It never starts nestbox, Claude Code or a launchctl that changes anything.
With `--from` the stand-in plays both versions, each with its own form of JSON, and the keeper's and warden's part of the
update from the files the run writes. It shows no menu: whether the keys typed into the one of `extensions add` still
choose what they are meant to is seen in a live run only.
