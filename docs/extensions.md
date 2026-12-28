# Writing an extension

An extension is a program of your own that adds commands to Nestbox, `nestbox <name> <command>`, exchanges [messages](#messages) with its sessions, or both. Nestbox shows its commands in `nestbox help`, checks their arguments, lays out their rows as a table or as JSON, and offers them to Claude Code sessions as MCP tools. It needs a manifest, `nestbox-extension.json`, and the program the manifest names: a shell script, or any other program that can run on its own.

[`examples/extensions/notes`](../examples/extensions/notes) is a complete one, a start for your own: a manifest and a POSIX shell script that keeps short notes. [`examples/extensions/sample`](../examples/extensions/sample) is one in Python with a package, which Nestbox prepares with uv or pip. [`examples/extensions/post-report`](../examples/extensions/post-report) sends the [report of this computer](#the-report-of-this-computer) to an address. [`examples/extensions/jobs`](../examples/extensions/jobs) runs a script when a session sends it a message, and answers with the result. [Designing an extension](extension-design.md) covers the choices around the fields: kinds, output, and calls from Claude Code.

## Extension or MCP server

An extension adds commands to Nestbox, run as `nestbox <name> <command>` and listed in `nestbox help`. In the sessions of Nestbox's services its queries and actions are tools. Claude may always run its queries, and its actions only where you allow; `nestbox extensions set` changes that. It needs Nestbox on the host.

To give every Claude Code session a tool, with or without Nestbox, add an [MCP server](https://code.claude.com/docs/en/mcp) to Claude Code, or a [plugin](https://code.claude.com/docs/en/plugins) that bundles one. Nestbox's sessions load them like any other session. An extension is for working with Nestbox; it does not replace them.

## Try it

```console
$ nestbox extensions check examples/extensions/notes   # is the manifest right, are its files there
$ nestbox extensions add examples/extensions/notes     # shows what it is and asks for its settings
$ nestbox notes list
$ nestbox help notes
```

An extension added from a folder runs in place: Nestbox reads its manifest at every call, so a change you make there takes effect at once; open sessions get a new or changed command as a tool with the next `nestbox extensions update <name>` or `set <name>`; and what it takes in `messages` counts from then too, and a new `messages` or `report` from the next `set`. `nestbox extensions remove <name>` removes it again and never touches the folder.

## The manifest

```json
{
  "interface": 1,
  "name": "notes",
  "version": "1.0.0",
  "brief": "keep short notes",
  "docs": "./docs/commands.md",
  "needs": { "nestbox": "0.3.0", "platforms": ["linux", "macos"] },
  "settings": [
    { "key": "dir", "ask": "Where to keep the notes", "type": "path", "default": "~/notes" }
  ],
  "commands": [
    {
      "name": "list",
      "kind": "query",
      "brief": "list notes",
      "run": ["./src/notes.sh", "list"],
      "output": { "format": "tab", "columns": ["name", { "field": "size", "as": "bytes" }, { "field": "modified", "as": "time" }] }
    }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `interface` | `1`, the form of this manifest |
| `name` | the name its commands start with, unless the user installs it under another one (`--as`) |
| `version` | its version, as `1.0.0` |
| `brief` | what it is for, in one line |
| `docs` | optional: where its documentation is, such as a Markdown or an HTML page: an address (`https://…` or `http://…`, without a name or a password in it), or a file of the extension, starting with `./` (`./docs/commands.md`). Any other form refuses the install; a file that is not there is only a warning of `nestbox extensions check` |
| `needs` | optional: `nestbox`, the lowest version; `programs`, names that must be found in PATH; `platforms`, of `linux` and `macos`, left out for every one |
| `settings` | optional: what the user is asked at install (below) |
| `commands` | its commands (below); one that has `messages`, a `report` or a `service` needs none |
| `messages` | optional: it sends messages to sessions, takes messages from them, or both ([Messages](#messages)) |
| `report` | optional: it is given the report of this computer again and again ([The report](#the-report-of-this-computer)) |
| `service` | optional: a program that runs all the time in the background ([Background service](#background-service)) |
| `environment` | optional: how to prepare what its commands need, such as packages ([Environment](#environment)) |

A field whose name starts with `x-` is your own note, and Nestbox ignores it. Any other field it does not know refuses the install; in a command, it disables only that command, with a message that a newer Nestbox may know it. Fields are only added within one `interface` number, so a manifest written for this version keeps working.

**Names** are lower-case letters, digits and hyphens, a letter first: an extension's name 2 to 12 characters; a command's name one or two words, together at most 18 characters; setting keys, arguments and options up to 30. Words Nestbox uses itself cannot be an extension's name; `nestbox extensions check` says when one is taken. `help` is not a command name, and `json`, `fields`, `limit`, `plain`, `help`, `h` and `q` are not option names.

### Settings

Each `{key, ask, type?, default?, optional?, choices?, secret?}`:

- `ask` is the question shown in the menu of `nestbox extensions add` and `set`.
- `type` is `text` (the default), `number`, `path` or `switch` (yes or no; off unless `default` is `true`). A path is kept absolute: `~` and a relative path are resolved when it is set.
- A setting without a `default` must be answered at install, unless it is `optional` or a switch.
- `secret: true` keeps the value apart, in a file only the user can read, and never shows it: not in the menu, the logs, `--json` or backups. Use it for passwords and tokens. A secret setting is `text`, with no `default` and no `choices`.

### Commands

Each `{name, kind, brief, help?, args?, flags?, examples?, output?, run, timeout?}`:

| Kind | What it is | In a Claude Code session |
| --- | --- | --- |
| `query` | reads, changes nothing | a tool every session may use |
| `action` | does something | a tool, used only where the user allows it |
| `change` | changes the extension itself | no tool; the terminal only |

- `args`: its arguments in order, each `{name, brief, type?, choices?, optional?, many?}`; `type` is `text`, `number` or `path`. Optional ones come last, and only the last may be `many` (every word that is left).
- `flags`: its options, each `{name, brief, type?, choices?}`; `type` may also be `switch`. An option may always be left out; what a command cannot do without is an argument.
- `examples`: written without `nestbox <name>`, which Nestbox puts before them in its help.
- `timeout`: for a query only, as `30s`; without one a query is ended after two minutes. An action has no limit of Nestbox's.

A script of the user's, cron included, can run a query only: outside a session an action and a change need a terminal and are refused with 3 without one. A script tells Nestbox something with [`nestbox api send`](#sending).

At install the user chooses, for each action, whether Claude may run it: in every session, only in some folders' sessions, or not at all; `nestbox extensions set <name>` changes it later. An action that an extension run in place gains later starts as not allowed.

## Running

`run` is the program and its first words, started without a shell. `./` at the start of an item names the extension's folder; a first item without a path is looked up in PATH. Nestbox appends the options given, as `--<name> <value>` or, for a switch that is on, `--<name>` alone; then, when there are arguments, `--` and the arguments, a path made absolute. The working folder is the caller's; for a message or a report, which Nestbox hands over by itself, it is the extension's data folder. In a tool call the program gets no input; at a terminal it reads the terminal, so an action can ask a question.

It also gets the arguments and options in variables, all but a `many` argument, and the settings, which are in variables only. So a script that only Nestbox runs need not read its command line, unless it has a `many` argument:

| Variable | Holds |
| --- | --- |
| `NESTBOX_EXT_NAME` | the name it is installed under |
| `NESTBOX_EXT_DIR` | its folder |
| `NESTBOX_EXT_DATA` | a folder for its data, kept across updates |
| `NESTBOX_EXT_SET_<KEY>` | each setting with a value; a switch as `1` or `0` |
| `NESTBOX_EXT_SECRET_<KEY>` | for each secret setting, the path of the file that holds it; a program may write a token it obtains there |
| `NESTBOX_EXT_ARG_<NAME>` | each argument and option given (not a `many` argument); a switch as `1` |
| `NESTBOX_EXT_CALLER` | `user` or `session`; `nestbox` when Nestbox runs it by itself |
| `NESTBOX_EXT_FOLDER`, `NESTBOX_EXT_SESSION` | in a tool call, the folder's short name and the session's address |

Names are in capitals, hyphens as `_`: the setting `api-key` is `NESTBOX_EXT_SET_API_KEY`.

**Exit codes**: 0 done; 1 error; 2 a wrong argument or value; 3 not allowed here; 6 the outside could not be reached; 7 try later. Any other code, or an end by a signal, counts as 1. For a message or a report 0 says that it was taken, and what follows another code is said [there](#messages). Write the reason to standard error, which Nestbox passes on. After a code other than 0 no rows are shown.

## Environment

A program that needs packages, or a build, says how to prepare them in `environment`: a list of ways, in the order you prefer.

```json
"environment": [
  { "name": "uv",  "needs": ["uv"],      "setup": ["uv", "sync", "--locked", "--no-dev", "--inexact", "--compile-bytecode"], "path": [".venv/bin"] },
  { "name": "pip", "needs": ["python3"], "setup": ["sh", "-c", "test -d .venv || python3 -m venv .venv; .venv/bin/python -m pip install --cache-dir \"$XDG_CACHE_HOME/pip\" -r requirements.txt"], "path": [".venv/bin"] }
]
```

| Field | Meaning |
| --- | --- |
| `name` | its name, shown when it is added and kept with the extension; written as a setting's key |
| `needs` | optional: programs it needs in PATH, a list of names |
| `setup` | optional: the command that prepares it, started without a shell (write `sh -c` for one), in the extension's folder |
| `path` | optional: folders of the extension's, put first in PATH when a command runs |

When the extension is added, and at every update, Nestbox tries the ways in order: one whose programs are not in PATH is passed over; its `setup` runs, and if it fails the next is tried; then every command's program must be found, first in its `path`, then in PATH. The first that passes is used. If none does, nothing is added, or an update keeps the version in use, and every way's reason is shown with the last lines its setup printed. Nestbox knows no tool; it only runs what is written here.

- `setup` runs in the version's own folder, or in your folder for an extension added from one, so `.venv`, `node_modules` and the like stay with the version. Its output goes to standard error, and it has no time limit; Ctrl+C stops the add or the update.
- `XDG_CACHE_HOME` and `XDG_DATA_HOME` point to folders shared by all extensions, where tools that follow them keep what they download: uv's cache and the Python it fetches, pip's cache on Linux. Give another tool those places on its own command line, as the pip line above does.
- A way with only a name, as `{ "name": "plain" }`, prepares nothing: it passes whenever the programs are found, the system's `python` included, so an extension that needs packages does not end with it.
- An extension whose environment is gone (`.venv` deleted, the way renamed) does not run, and `nestbox extensions` shows the problem until `nestbox extensions update <name>` prepares it again. In your own folder, `update` prepares it again each time; a change of code takes effect at once, a change of packages at the next `update`.
- `--back` prepares nothing: the previous version kept its environment.

Other languages, as examples:

| For | `needs` | `setup` | `path` |
| --- | --- | --- | --- |
| Node.js | `["npm", "node"]` | `["sh", "-c", "npm ci --omit=dev --cache \"$XDG_CACHE_HOME/npm\""]` | none; `run` is `["node", "./src/main.js"]` |
| Rust, built at install | `["cargo"]` | `["sh", "-c", "CARGO_HOME=\"$XDG_DATA_HOME/cargo\" cargo build --release --locked"]` | `["target/release"]` |

## Output

A command with `output` gives rows, and Nestbox lays them out:

- `format` is `json` (the default): an array of objects, or an object whose member `rows` holds the array. Or `tab`: one line per row, the columns in their order with a tab between, no header line.
- `columns` lists the fields to show, each a name or `{field, head?, as?}`. `as` is `text` (the default), `number`, `bytes`, `seconds` or `time` (RFC 3339). The heading is the field in capitals unless `head` says otherwise.
- A missing or null value, or an empty tab value in a column that is not text, shows as `-`.
- `nestbox <name> <command> --json` gives `{schema, rows}` with numbers as numbers; `-q` prints only the first column.

A command without `output` prints as it likes; with `--json` the output of a query or an action comes as `{schema, text}`. Output that does not fit its declaration is an error naming what is wrong.

## Messages

An extension can send messages to the sessions of Nestbox's services and take messages from them. Both go through the inbox, so nothing is lost while the other side is away, and `nestbox inbox` shows what waits.

```json
"messages": {
  "send": "how a job ended",
  "subscribe": [
    { "kind": "message", "run": ["./src/jobs.sh"], "timeout": "30m" }
  ]
}
```

| Field | Meaning |
| --- | --- |
| `send` | what it sends, in a few words, shown before it is added. Without it the extension can only answer messages and write to a session that called one of its tools and is still open |
| `subscribe` | what it takes: a list of entries, each with the program that is run for it (below) |

One of the two is enough. `add`, `set`, `update` and `remove` of an extension with `messages` need Nestbox running; without it they change nothing and say so. In the menu the user chooses, the first three only where the manifest has `send`:

- which folders it sends to; there is no default, so one has to be ticked. The entry is one of them;
- how its messages come into the conversations there (`Message delivery`): `Manual`, the default, where they wait until they are asked for; `Next turn`, which adds the extension to those folders' subscriptions; or `Automatic` and `Ask first`, which add it with `when` `auto` or `ask`, so that an idle conversation there gets them in a turn of its own, or asks first (see `folder.subscribe`). A folder that takes the host's default subscription gets a copy of it first. For those two, `Delivery timing` is `Immediately` or every 15 minutes, 30 minutes or hour; `Automatic` starts at every 30 minutes, `Ask first` at immediately. Each delivery spends one turn of usage, and the menu says where a folder's permission mode stops such a turn at a permission question (`default`) or denies the question (`dontAsk`);
- how Claude takes them: as information only, the default; with words the user writes, such as "find out why and tell me"; or as requests to act on. This counts for the messages it sends with `--to` or without a receiver; a reply to a session's message, sent with `--reply-to`, always comes in as information, so that words such as "run build" do not run it again at each result. One message can be lowered to information only with `--handling data`, as an answer to someone else that should not be taken as a request; never raised above the user's choice;
- which folders' sessions may send it messages: all, unless changed.

So give an extension that answers messages a `send` too. Without one nobody is asked where its messages come in, and an answer waits in the inbox unless the user subscribes that folder to it or to all messages.

### Sending

```console
$ nestbox api send --from jobs --text "The backup failed: the disk is full"
$ nestbox api send --from jobs --to website --id backup-2026-12-24 --expires 2d --text - < summary.txt
```

It needs no terminal and no secret of yours: Nestbox keeps the extension's credential, so a script, cron or the extension's program can run it as the user. `--from` can be left out in a program Nestbox runs for the extension, and `--to` where one folder was chosen. `--to` also takes the address or id of a session in a chosen folder. [`nestbox api send`](commands.md#extensions) lists every option.

- **When it is read.** By itself a message starts no turn, unless the folder's subscription to it is `Automatic` or `Ask first`. Where the folder subscribes to it, it comes in when the user next speaks in a conversation there; with `inbox.waiting_notice_after` set, an open conversation also asks the user about it once they have been silent for that long. Where no open conversation there subscribes to it, it waits until it is asked for, or until one that does is open again. The command's answer says which it is.
- **How much.** Up to 1,500 characters of a message come into a conversation, and Claude can read the rest; put what matters first. A message holds 64 KB unless `messaging.max_body_kb` is changed; for more, name a file.
- **Exit codes.** 0: it was taken. 2: something is missing or wrong, such as the text, or `--to` where several folders were chosen. 3: it was refused, for example because the folder was not chosen; sending it again changes nothing. 7: try later, since Nestbox did not answer for a minute, the extension sent too many in a minute, or the inbox is full. Nothing is kept for later, so a message that matters is sent again by your script.
- `--id` is an id of your own: a message with the same one is taken once, so sending it again is safe.
- `--expires` ends a message that is out of date by then, such as a backup that went well. Without it a message waits until it is handled.

### Taking messages

Each entry of `subscribe` is `{kind, run, from?, label?, timeout?}`. Nestbox runs `run` once for each item, by the first entry that matches it:

| `kind` | The item |
| --- | --- |
| `message` | a message a session sent to it, with Nestbox's tool `inbox_send` and the address `extension:<name>`. The tool shows Claude the extension's `brief`, so say there what a message to it should hold |
| `reply` | a session's reply to a message of its own |
| `status` | how a message of its own ended: `skipped`, `expired`, or `done` without a reply |
| `state` | for an [inbox extension](#inbox-extensions), a change of state of a message it brought in |

`from` (a folder's short name or a session's address) and `label` narrow an entry, each a value or a list. A message no entry takes is refused when it is sent, and the sender is told what the extension takes; a reply or a status no entry takes is not handed over.

The program gets the item as one JSON object on standard input, and its main fields as variables, beside [the usual ones](#running):

```json
{"schema": 1, "id": "msg-01KDAZ5V3Q8T6W2X9Y4B7C1E0F", "kind": "message", "at": "2026-12-24T08:15:00Z", "text": "build",
 "from": "mac/website/3", "to": "extension:jobs"}
```

| Field | Variable | Holds |
| --- | --- | --- |
| `id` | `NESTBOX_EXT_ITEM_ID` | the item's id; the same when it is handed over again |
| `kind` | `NESTBOX_EXT_ITEM_KIND` | `message`, `reply` or `status` |
| `text` | `NESTBOX_EXT_ITEM_TEXT` | the text; a very long one stands on standard input only |
| `from` | `NESTBOX_EXT_ITEM_FROM` | who sent it |
| `state` | `NESTBOX_EXT_ITEM_STATE` | for a `status`: `done`, `skipped` or `expired`, with `reason` beside it |
| `at`, `to`, `labels`, `reply_to`, `source_msg_id` | | when it was written, whom it is for, its labels, the message a reply or a status is about, and the id you gave that message with `--id` |

Fields are only added. The environment is that of your login shell, with its PATH, and `NESTBOX_EXT_CALLER` is `nestbox`. The program answers with `nestbox api send --reply-to "$NESTBOX_EXT_ITEM_ID" --text ...`; it names `nestbox` in `needs.programs`, so that a missing one is shown. The answer goes to the session that asked and comes in there when any message of the extension does, where its folder subscribes, and always as information. When that session has ended, the answer waits in the inbox.

- **0**: it was taken, and is done.
- **6 or 7**: not now. It is run again after 1, 5, 15 and 60 minutes, then every hour; what came after it waits, so the order stays.
- **Any other code, or its time is over** (two minutes without a `timeout`): it is run once more after a minute. When that fails too, the item is `failed`, and the next one follows. `nestbox extensions` shows the reason, which is the first line of standard error.
- What was not taken within seven days expires.
- One item is run at a time for an extension, and four for all of them together. A long run holds up the items behind it.

At the end of its time the program and all it started get SIGTERM, and SIGKILL as soon as the program has ended, at the latest five seconds later.

**An item can be handed over twice**, after an error, at the end of its time or when Nestbox was restarted during the run; after a restart the first run may still be going on. When a second run would do harm, note the `id` before you begin; `jobs` shows how: it notes the item, keeps the answer, and a second time only sends the answer again.

## Inbox extensions

An inbox extension carries the inbox's messages to people elsewhere and brings theirs back, through a service of its own. Sessions do all their message work with the inbox's tools: they write to `person:<name>` with `inbox_send`, list whom they can write to with `inbox_targets`, read and answer a person's message as any other. The extension only relays. Without one installed none of this runs and `person:` is named nowhere. [`examples/extensions/relay`](../examples/extensions/relay) is one, with a shared folder standing in for the server.

Its manifest has `inbox` beside `messages`, whose `subscribe` holds an entry of `kind` `message` (what is sent through it) and one of `kind` `reply` (a session's answer to a person); `state` is optional:

```json
"messages": {
  "subscribe": [
    { "kind": "message", "run": ["python3", "./src/relay.py", "take"] },
    { "kind": "reply", "run": ["python3", "./src/relay.py", "take"] },
    { "kind": "state", "run": ["python3", "./src/relay.py", "take"] }
  ]
},
"inbox": { "kinds": ["person"], "max_text_kb": 32, "sender": ["title", "device"] }
```

| Field | Holds |
| --- | --- |
| `kinds` | the kinds of target it carries to; `person` |
| `max_text_kb` | its own limit of a message's text, at most the host's `messaging.max_body_kb`; a longer message is refused when it is sent |
| `sender` | the fields of a person it fills in, of `account_id`, `title`, `mail`, `device`, `host`, `sent_at`; `name` is always given and is not listed; shown at `add` and by `nestbox extensions -v` |

**People.** It registers whom it reaches with `nestbox api people`, the whole list on standard input, `{"people": [{"name": "amy", "title": "Amy", "folders": ["docs"]}]}`, at its start and whenever the list changes. A name has letters, digits, `.`, `_` and `-`, at most 64 characters. A session writes to `person:amy`, or `person:amy/docs` for one of their folders, which is passed on as written. A name two inbox extensions register is refused as ambiguous. Who may write to people is its row `Claude can send it messages` in the menu.

**A message to a person** is handed over as an item of `kind` `message` with `to` `person:<name>[/<folder>]`; a session's answer to a person's message as one of `kind` `reply`, with the person's own id of the message in `source_msg_id`. The send does not wait for it. The extension says how far a message has come with `nestbox api progress --id <id> --state <state> [--note <text>]`, the state one of `held`, `delivered`, `read`, `done`, `answered` and `failed`, in any order, the last kept; until then it is `held`. The sending session sees it with `inbox_sent_status`; it is never brought into a conversation.

**A person's message** is written with `nestbox api send --person '{"name": "amy", "title": "Amy", "device": "laptop"}'`, or the field `person` of the JSON on standard input, `name` required and registered or not; `--id` takes the other side's id. `--to` names the folder the person chose; without it the inbox's rules choose one. Lists show it from `person:amy` with the title "Amy (via relay, laptop)"; how it comes in is what the user chose for the extension's messages. The person's answer to a message sent to them is written with `--reply-to <id>`, the id of that message on this host.

**State changes.** With an entry of `kind` `state`, each change of a message it brought in, to `read`, `in_progress`, `done`, `skipped`, `expired` or `deleted`, is handed over as an item with `reply_to` the message, its `source_msg_id` and the new `state`. Such a message never gets a `status` item.

What it has to do:

- Take an item at once into a queue of its own and exit 0; 7 only when it cannot keep it, since a waiting item holds back those behind it.
- Lose no message: what the inbox refuses, such as a folder that is not there, is written again without `--to`, with a line saying so.
- Relay and nothing more: delivery into sessions, names and states are the inbox's; commands of its own are for the terminal (`change`). Groups, members and accounts stay on its side.

When it is removed its people go, its items not yet taken are skipped, the messages it brought in stay, and an answer to one of them is refused.

## The report of this computer

An extension can be given a report of the computer again and again, to send it wherever it likes: your own page, a database, a chat. Nestbox decides when, gathers what is in it and tries again when it was not taken; where it goes, and in what form, is the extension's own.

```json
"report": { "every": "1h", "run": ["./src/send.sh"], "timeout": "5m" }
```

| Field | Meaning |
| --- | --- |
| `every` | what is proposed to the user, who can change it or turn the report off: `live`, with each reading of the usage, or a fixed interval of `5m` or longer, such as `1h` or `1d` |
| `run` | the program and its first words, as for a command |
| `timeout` | optional: how long one run may take; two minutes without it |

A **live** report comes as soon as Nestbox has read the usage, every ten minutes unless the user changed `usage.interval`, sooner when somebody asks for the usage but five minutes after the last one at the earliest, and after an hour without a reading. It has the tokens of the hour under way up to that moment; the next one has the same hour again with more, so a receiver that adds rows up counts it several times. One at an interval has only whole hours, each once.

Before the extension is added, the user sees everything a report holds. Nestbox then runs the program with the report as one JSON object on standard input, in the extension's data folder and with the variables above. **Exit 0 only once the receiver has it**, over HTTP an answer of 2xx: a redirect has delivered nothing, and `curl --fail` lets it pass. After any other code, or when the time is over, Nestbox tries again after 1, 5, 15 and 60 minutes, then every hour, a live one also with each reading; nothing is queued, and the next report covers all since the last one taken. The reason you write to standard error shows in `nestbox extensions`. The program can run at the same time as a command of the extension.

A report has `schema`, `kind` (`report`), `since` and `until`, `every`, `time_zone`, `host`, and four parts, each `{state, reason, rows}`:

| Part | Its rows | Key |
| --- | --- | --- |
| `logins` | whose each account is: e-mail address, organisation, plan | `login` |
| `usage` | readings of the accounts' limits: the newest one before the period, each that differs from the one before it, and the newest | `login`, `read_at` |
| `tokens` | the calls, the tokens and an estimate of their cost by hour, account and model | `hour`, all its rows together |
| `folder_days` | each folder's restarts, time offline and time unobserved, by day | `folder`, `day` |

[JSON](json.md#nestbox-report---json) lists every field. What a receiver has to know:

- **One rule keeps it right: what a report has under a key replaces all you kept of the same `host.id` under that key.** The same report can come twice, when the computer stopped before it was noted as taken, a live report has the hour under way each time, and the user can have a period given again. An hour given again is counted from the transcripts that are still there, so a period older than about a month can come back smaller. `host.id` stays when the computer is renamed.
- `state` is `ok`, `off` (the user turned that record off) or `unavailable` (it could not be read, `reason` says why). In the last two `rows` is empty, which does not mean that nothing was used. An hour of tokens that could not be read comes with a later report, so rows can be older than `since`.
- An hour of tokens is whole once it has been over for ten minutes. The tokens are somewhat too low: what Claude Code asks beside a conversation, such as reading a page, stands in no transcript. Uncached `input` misses most. Compare computers and accounts by cost, over weeks.
- `cost_usd` of a row of tokens is an estimate of what its calls would cost at the API's present prices, in US dollars. It is no bill, least of all for a subscription. The prices are those Claude Code keeps on that computer when the report is made, so an hour given again can come back with another cost. It is `null` when a price is not known: count such a row's tokens, and do not take its cost for nothing. A later report does not make it up; `nestbox report send <name>` gives a period again, at the prices known then. The surcharge for data kept in the US is not in it.
- A `plan` is what Claude Code on that computer calls it, and two computers on one account can differ for a while after a change. Take the newest of each computer, and show both where they differ; `null` means that it did not say.
- The first report covers seven days. On one busy computer that was 67 KB, and thirty days 311 KB.
- Not in it: anything of a conversation, a folder's path, events.

The form may still change in this version of Nestbox; `schema` then goes up, so check it.

`nestbox report --json` prints a report without sending anything, so `nestbox report --json | NESTBOX_EXT_SET_URL=http://127.0.0.1:8765/report ./src/send.sh` tries the example by hand; the variable is its setting, which Nestbox gives it otherwise. `nestbox report send <name> --since 7d` has Nestbox run it once with that period.

## Background service

A program that has to run all the time, such as one that keeps a connection open and passes on what comes in, is a background service. Nestbox runs it beside the folders' services, without a terminal of its own:

```json
"service": { "run": ["./src/serve.sh"] }
```

| Field | Meaning |
| --- | --- |
| `run` | the program and its first words, as for a command |

It starts with Nestbox and once the extension is added; no folder's service and no Claude Code is needed for it. The extension's data folder is its working folder, its environment is that of your login shell without the variables of `env.exclude` (one you add there reaches it once the extension is changed, or the computer starts again), it has the variables above with `NESTBOX_EXT_CALLER` set to `nestbox`, and the folder of the `nestbox` program comes first in PATH, so it can run [`nestbox api send`](#sending). Whatever its exit code, it is started again, at once and then after 10, 30, 60, 120 and 300 seconds, back to at once after 10 minutes of running; a program with nothing to do waits rather than ends. Saving `nestbox extensions set <name>` restarts it, an update stops it before its data is copied and starts the new version after (one that cannot be stopped, with nestbox not running, keeps the version in use), and removing the extension or uninstalling Nestbox stops it. It runs on while Nestbox updates its background process, and stops for some seconds when Nestbox updates the process that runs the services. On macOS a connection to another computer of the local network may need the user's permission.

When it is added the user sees: `A background service runs all the time and starts with nestbox.` An update that brings one asks the same, and so does `nestbox extensions set <name>` for one that the folder of an extension added from a folder gains later; until the user allows it there, it does not run. `nestbox extensions` shows it in the column SERVICE: `running`, `starting` (with what it waits for in the column REASON: your login shell's environment, or the extension's preparation, as when its program is not found; Nestbox looks again every 30 seconds, and reads your login shell again for it after a while, at the latest every 5 minutes), `restarting` between a run that ended and the next, `off` when the user turned it off with `nestbox extensions set <name>`, which keeps it stopped until it is turned on again, or `held` while it waits to be allowed, with the state `problem` saying so. Write a line when its state changes, such as `connected to example.com`; `nestbox extensions -v` shows since when it runs and its last 5 lines (of standard error, or of standard output when it wrote nothing there), or, once it has ended, when and with which exit code and the last lines it printed, kept across a restart of the computer. After 3 ends in a row within 10 minutes of their start the extension's state is `problem`, with the last line as the reason (or that its program could not be started), until a run lasts 10 minutes or the extension is changed, as by `nestbox extensions set <name>` or an update. What each run that ended by itself printed is kept in `logs/services/extension/<name>/service.log` in Nestbox's data location, at most its last 256 KB of each output, and deleted with the other logs (`limits.log_retention`, `limits.log_total_mb`); so print no secret. `nestbox status -v` shows each background service with its state, how often it was started again, its memory and the size of its log. Changes in the folder of an extension added from a folder take effect at its next start, not at once.

## Publishing

Put the extension in a Git repository of its own, with the manifest at its root and the program in `src/` ([Files](extension-design.md#files)), and tag each version `vX.Y.Z`, equal to the manifest's `version`. Then anyone can add it by its address:

```console
$ nestbox extensions add https://github.com/someone/nestbox-weather
$ nestbox extensions update weather          # to the highest tag
$ nestbox extensions update weather --back   # back to the version before, with its data
```

Nestbox fetches it with the `git` program, so a private repository works with the user's own access. An update keeps the settings and choices, and asks only for what is new; one that fails the check leaves the old version in use.

### The list of extensions

Nestbox carries a list of extensions that are added by name, without their address:

```console
$ nestbox extensions available       # the names, each with what it is for
$ nestbox extensions add weather     # a name from the list
```

The list is [`go/internal/extension/available.json`](../go/internal/extension/available.json). It is kept by hand and only points, with no version and no code: a name is fetched from its repository at its highest tag like any address. To have an extension listed, open a pull request that adds its entry, in the order of the names:

```json
{
  "name": "weather",
  "repository": "https://github.com/someone/nestbox-weather",
  "homepage": "https://weather.example.com/",
  "brief": "the forecast for a place"
}
```

| Field | Meaning |
| --- | --- |
| `name` | the name in its manifest |
| `repository` | the https address of its public repository |
| `homepage` | optional: the https address of its own page |
| `brief` | what it is for, in one line of English |

The [website](https://kitsprout.github.io/nestbox/extensions/) shows the list, and each name leads to the extension's `homepage`, or without one to its `repository`. The list is part of the program, so an entry takes effect with the next release of Nestbox. An extension that is not listed is added by its address.

## Where it shows

- `nestbox help` lists every extension in a section of its own; `nestbox help <name>` its commands and where its documentation is (`docs`), which is also shown before it is added.
- `nestbox extensions` lists them with their state, and `nestbox extensions --json` gives everything, as [JSON](json.md#nestbox-extensions---json) describes.
- In the services' Claude Code sessions each query and action is an MCP tool, `ext_<name>_<command>`; open sessions see a new extension without a restart.

An extension's data folder is not in Nestbox's backups. `nestbox uninstall` keeps it; `--purge` deletes it with the rest of Nestbox's data.
