# Writing an extension

An extension is a program of your own that adds commands to Nestbox, `nestbox <name> <command>`, exchanges [messages](#messages) with its sessions, or both; it can also be given [Nestbox's events](#events-of-nestbox) and the [report of this computer](#the-report-of-this-computer). Nestbox shows its commands in `nestbox help`, checks their arguments, lays out their rows as a table or as JSON, and offers them to Claude Code sessions as MCP tools. It needs a manifest, `nestbox-extension.json`, and the program the manifest names: a shell script, or any other program that can run on its own.

[`examples/extensions/notes`](../examples/extensions/notes) is a complete one, a start for your own: a manifest and a POSIX shell script that keeps short notes. [`examples/extensions/sample`](../examples/extensions/sample) is one in Python with a package, which Nestbox prepares with uv or pip. [`examples/extensions/post-report`](../examples/extensions/post-report) sends the [report of this computer](#the-report-of-this-computer) to an address. [`examples/extensions/jobs`](../examples/extensions/jobs) runs a script when a session sends it a message, and answers with the result. [`examples/extensions/relay`](../examples/extensions/relay) carries messages to people and back, by a service with a channel and a shared folder. [Designing an extension](extension-design.md) covers the choices around the fields: kinds, output, and calls from Claude Code.

## Words

| Word | Means |
| --- | --- |
| folder | a folder that the user listed in Nestbox, by its short name such as `docs`. Nestbox keeps a service of Claude Code Remote Control running for it |
| entry | Nestbox's own folder on the computer, from whose sessions the others are set up; its short name is `entry` |
| session | a Claude Code conversation in a folder; its address is such as `docs/3` |
| inbox | where messages for folders, sessions and extensions wait, on the computer's disk |
| delivery list | the user's rules by which a message comes from the inbox into a session by itself: whose, into which session and when. `folder.deliver` is that of a folder, `entry.deliver` that of the entry, `defaults.deliver` the host's, for folders without one of their own and for messages of no folder |
| event | what Nestbox recorded about itself or a folder, such as a login that ends soon ([events.md](events.md)) |
| item | what Nestbox hands to an extension: a message, a reply, the state of a message of its own, or an event |
| target | whom or what sessions can write to through an extension, such as a person, `person:amy` |
| background service | a program of an extension that Nestbox keeps running; not to be confused with a folder's service |
| host, computer | the same: the one that Nestbox runs on |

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
  "interface": 2,
  "name": "notes",
  "version": "1.0.0",
  "brief": "keep short notes",
  "docs": "./docs/commands.md",
  "needs": { "nestbox": "0.5.0", "platforms": ["linux", "macos"] },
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
| `interface` | `2`, the number of the contract this manifest is written for ([The contract](#the-contract)). `1`, that of Nestbox before 0.5.0, is not served any more ([From interface 1 to 2](#from-interface-1-to-2)) |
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
| `inbox`, `fetch`, `health`, `page`, `optional` | optional: what else an extension can do ([The contract](#the-contract)) |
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

At install the user chooses, for each action, whether Claude may run it: in every session, only in some folders' sessions, or not at all; `nestbox extensions set <name>` changes it later, and so can a session of the entry after your yes. A session you open by hand counts as one of the listed folder it runs in; outside the listed folders it runs queries only. An action that an extension run in place gains later starts as not allowed.

## Running

`run` is the program and its first words, started without a shell. `./` at the start of an item names the extension's folder; a first item without a path is looked up in PATH. Nestbox appends the options given, as `--<name> <value>` or, for a switch that is on, `--<name>` alone; then, when there are arguments, `--` and the arguments, a path made absolute. The working folder is the caller's; for what Nestbox runs by itself, as for a message, a report or the background service, it is the extension's data folder. In a tool call the program gets no input; at a terminal it reads the terminal, so an action can ask a question.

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
| `NESTBOX_EXT_SINCE` | for a program that [looks for messages](#part-fetch) at set times: since when |
| `NESTBOX_EXT_FOLDER`, `NESTBOX_EXT_SESSION` | in a tool call, the folder's short name and the session's address |

`nestbox` is the Nestbox that runs the program, first in its PATH after the `path` of its [environment](#environment), also where a command is run in a terminal that has another one. A `setup` alone has the PATH as it is.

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

- `setup` runs in the version's own folder, or in your folder for an extension added from one, so `.venv`, `node_modules` and the like stay with the version. It runs without a terminal and without input, as Nestbox's background process starts it, with the variables of the terminal that asked, or of your login shell when a session of the entry asked. Its output is shown on standard error as it comes and kept in `logs/setup/<change>.log` in Nestbox's data location, which `nestbox changes show <change>` names, so print no secret. It has no time limit; Ctrl+C ends it with all it started, and nothing is added or updated.
- `XDG_CACHE_HOME` and `XDG_DATA_HOME` point to folders shared by all extensions, where tools that follow them keep what they download: uv's cache and the Python it fetches, pip's cache on Linux. Give another tool those places on its own command line, as the pip line above does.
- A way with only a name, as `{ "name": "plain" }`, prepares nothing: it passes whenever the programs are found, the system's `python` included, so an extension that needs packages does not end with it.
- An extension whose environment is gone (`.venv` deleted, the way renamed) does not run, and `nestbox extensions` shows the problem until `nestbox extensions update <name>` prepares it again. In your own folder, `update` prepares it again each time; a change of code takes effect at once, a change of packages at the next `update`.
- A `setup` leaves `nestbox-extension.json` as it is. What is taken up is the manifest that the user agreed to: where it says something else afterwards, whoever changed it, nothing is added, or an update keeps the version in use.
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

An extension can send messages to the sessions of Nestbox's services and take messages from them. Both go through the inbox, so nothing is lost while the other side is away, and `nestbox inbox` shows what waits. What an extension is given is in [Items](#items), and every request it can make in [Sending and asking](#sending-and-asking).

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
| `subscribe` | what it takes: a list of entries, each a `kind` of item, with the program that is run for it (below) |

One of the two is enough. `add`, `set`, `update` and `remove` of an extension with `messages` need Nestbox running; without it they change nothing and say so. In the menu the user chooses, all but the last only where the manifest has `send`:

- which folders it sends to; there is no default, so one has to be ticked. The entry is one of them;
- how its messages come into the sessions there (`Message delivery`). When it is added this begins with what the delivery lists of the ticked folders do with its messages already, `Manual` where no item is for them, and left alone it writes nothing:
  - `Manual`: they wait until they are asked for;
  - `Next turn`: when the user next speaks there;
  - `Automatic`: as they arrive; an idle session begins a turn with them, one at work takes them at its next step;
  - `Scheduled`: together, in a turn of their own, every 15 minutes, 30 minutes or hour, or at times of day (`Delivery timing`);
  - `Ask first`: the session asks the user whether to bring them in.

  Each turn that a message starts spends usage, and the menu says where a folder's permission mode stops such a turn at a permission question (`default`) or denies the question (`dontAsk`);
- with every way but `Manual`, the session they come into (`Session`): the one that a message is for, one of a folder it sends to, or with `Automatic` and `Scheduled` a new one. While none is named, what it sends to a folder alone waits in the inbox, and so does what it sends without `--to`;
- how Claude takes them: as information only, the default; with words the user writes, such as "find out why and tell me"; or as requests to act on. This counts for the messages it sends with `--to` or without a receiver; a reply to a session's message, sent with `--reply-to`, always comes in as information, so that words such as "run build" do not run it again at each result. One message can be lowered to information only with `--handling data`, as an answer to someone else that should not be taken as a request; never raised above the user's choice;
- which folders' sessions may send it messages: all, unless changed.

What the user picks of the delivery is kept as an item for the extension in the delivery lists of the ticked folders (`folder.deliver`) and of the host (`defaults.deliver`), where a message that it sends without `--to` is looked up:

- A folder that takes the host's list goes on doing so where the host's new item does the same there; else it gets a copy of its own. The answer names each list that was changed.
- A named session holds for the host's list and its own folder's.
- What is picked in a row is written to each of these lists that does otherwise; a row left alone changes none of the lists that the extension had already. `differs by folder` stands where they differ. When it is added, a row left alone writes nothing at all: the extension goes by the lists as they are, and as you change them later. A folder that is ticked later, beside others, gets what is shown; where the ways differ, or its list has an item for the extension already, its list stays as it is.

So give an extension that answers messages a `send` too. Without one nobody is asked where its messages come in, and an answer waits in the inbox unless an item of that folder's delivery list is for it or for every message.

### Sending

```console
$ nestbox api send --extension jobs --text "The backup failed: the disk is full"
$ nestbox api send --extension jobs --to website --source-msg-id backup-2026-12-24 --expires-at 2d --text - < summary.txt
```

It needs no terminal and no secret of yours: Nestbox keeps the extension's credential, so a script, cron or the extension's program can run it as the user. `--extension` can be left out in a program Nestbox runs for the extension, and without `--to` the message belongs to no folder. `--to` takes a chosen folder, or the address or id of a session in a chosen folder. [`nestbox api send`](commands.md#extensions) lists every option.

- **When it is read.** The delivery list of the message's folder says it: at once, at a set time, at the user's next turn in the session, or after a question to the user. Where no item is for the message, or none names a session for one that has none, it waits in the inbox until a session is asked to read it. The command's answer says which it is.
- **How much.** Of several messages that come in together each gives up to 1,500 characters, one alone up to about 9,000, and Claude can read the rest; put what matters first. A message holds 64 KB unless `messaging.max_body_kb` is changed; for more, name a file.
- **Exit codes.** 0: it was taken. 2: something is missing or wrong, such as the text. 3: it was refused, for example because the folder was not chosen; sending it again changes nothing. 7: try later, since Nestbox did not answer for a minute, the extension sent too many in a minute, or the inbox is full. Nothing is kept for later, so a message that matters is sent again by your script.
- `--source-msg-id` is an id of your own: a message with the same one is taken once, so sending it again is safe.
- `--expires-at`, a time or how long from now, ends a message that is out of date by then, such as a backup that went well. Without it a message waits until it is read.

### Taking messages

Each entry of `subscribe` names the `kind` of item it takes, and can narrow it:

| `kind` | The item |
| --- | --- |
| `message` | a message a session sent to it, with Nestbox's tool `inbox_send` and the address `extension:<name>`. The tool shows Claude the extension's `brief`, so say there what a message to it should hold |
| `reply` | a session's reply to a message of its own |
| `state` | how a message of its own stands: each new state, or those that the entry names in `state` |
| `event` | an event of Nestbox, of the codes that the entry names in `code` |

`from` (a folder's short name or a session's address) and `label` narrow an entry of `message` or `reply`, each a value or a list. A message no entry takes is refused when it is sent, and the sender is told what the extension takes; an item of another kind that no entry takes is not handed over.

With `run` in the entry Nestbox runs that program once for each item, by the first entry that matches it. Without `run` the items go to the service's [channel](#what-crosses), or wait until a program asks for them with `nestbox api poll`. The program gets the item as one JSON object on standard input, and its main fields as variables, beside [the usual ones](#running):

```json
{"protocol": 2, "type": "item", "id": "msg-01KDAZ5V3Q8T6W2X9Y4B7C1E0F", "kind": "message", "created_at": "2026-12-24T08:15:00Z",
 "text": "build", "from": "mac/website/3", "to": "extension:jobs"}
```

[Items](#items) has the fields, the variables and the states. The environment is that of your login shell, with its PATH, and `NESTBOX_EXT_CALLER` is `nestbox`. The program answers with `nestbox api send --reply-to "$NESTBOX_EXT_ITEM_ID" --text ...`; it names `nestbox` in `needs.programs`, so that a missing one is shown. The answer goes to the session that asked and comes in there as the folder's delivery list says, and always as information. When that session has ended, the answer waits in the inbox.

- **0**: it was taken, and is `read`.
- **6 or 7**: not now. It is run again after 1, 5, 15 and 60 minutes, then every hour; what came after it waits, so the order stays. It is also tried at once when Nestbox starts, and when an extension that could not be run, as while its program was missing, can be again.
- **Any other code, or its time is over** (two minutes without a `timeout`): it is run once more after a minute. When that fails too, the item is `failed`, and the next one follows. `nestbox extensions` shows the reason, which is the first line of standard error.
- What was not taken within seven days expires.
- One item is run at a time for an extension, and four for all of them together. A long run holds up the items behind it.

At the end of its time the program and all it started get SIGTERM, and SIGKILL as soon as the program has ended, at the latest five seconds later.

**An item can be handed over twice**, after an error, at the end of its time or when Nestbox was restarted during the run; after a restart the first run may still be going on. When a second run would do harm, note the `id` before you begin; `jobs` shows how: it notes the item, keeps the answer, and a second time only sends the answer again.

### Events of Nestbox

An extension can be given the events that need the user, such as a folder that stays offline, and tell a person by a way that Nestbox does not have:

```json
"messages": {
  "subscribe": [
    { "kind": "event", "code": ["folder_down", "login_expiring"], "state": ["open", "closed"], "run": ["./src/notify.sh"] }
  ]
}
```

The program is run when such an event opens and, with `closed` in `state`, again when its cause is over. `NESTBOX_EXT_ITEM_TEXT` is a sentence that stands on its own, `NESTBOX_EXT_ITEM_CODE` the code, `NESTBOX_EXT_ITEM_FOLDER` the folder where it is about one, and `NESTBOX_EXT_ITEM_STATE` is `open` or `closed`. The user sees the codes before the extension is added, and turns single ones off in the menu (`Gets these events`). [Event codes](#event-codes) lists those that can be named.

## Inbox extensions

An inbox extension carries the inbox's messages to people or computers elsewhere and brings theirs back, through a service of its own or a program that looks at set times. Sessions do all their message work with the inbox's tools: they write to `person:<name>` with `inbox_send`, list whom they can write to with `inbox_targets`, read and answer a person's message as any other. The extension only relays. Without one installed none of this runs and `person:` is named nowhere. [`examples/extensions/relay`](../examples/extensions/relay) is one, with a shared folder standing in for the server.

Its manifest has `inbox` beside `messages`, whose `subscribe` holds an entry of `kind` `message`, for what is sent through it:

```json
"messages": {
  "send": "what people elsewhere write",
  "subscribe": [{ "kind": "message" }, { "kind": "reply" }, { "kind": "state" }]
},
"inbox": { "schemes": [{ "scheme": "person", "names": ["person", "people"] }], "sender": ["title", "device"] },
"service": { "run": ["python3", "./src/relay.py"], "channel": "stdio" }
```

[Part `inbox`](#part-inbox) has the fields, [An inbox extension](#an-inbox-extension) what it has to do. Lists show a person's message from `person:amy` with the title "Amy (via relay, laptop)"; how it comes in is what the user chose for the extension's messages. Who may write to people is its row `Claude can send it messages` in the menu.

When it is removed its targets go, its items not yet taken are `failed`, the messages it brought in stay, and an answer to one of them is refused.

## The report of this computer

An extension can be given a report of the computer again and again, to send it wherever it likes: your own page, a database, a chat. Nestbox decides when, gathers what is in it and tries again when it was not taken; where it goes, and in what form, is the extension's own.

```json
"report": { "every": "1h", "run": ["./src/send.sh"], "timeout": "5m" }
```

| Field | Meaning |
| --- | --- |
| `every` | what is proposed to the user, who can change it or turn the report off: `live`, with each reading of the usage, or a fixed interval of `5m` or longer, such as `1h` or `1d` |
| `run` | the program and its first words, as for a command; it can be left out where the service has a [channel](#what-crosses), which then takes the report |
| `timeout` | optional: how long one run may take; two minutes without it |

A **live** report comes as soon as Nestbox has read the usage, every ten minutes unless the user changed `usage.interval`, sooner when somebody asks for the usage but five minutes after the last one at the earliest, and after an hour without a reading. It has the tokens of the hour under way up to that moment; the next one has the same hour again with more, so a receiver that adds rows up counts it several times. One at an interval has only whole hours, each once. It comes at the multiples of the interval from midnight by the computer's clock where that divides a day, `6h` at 00:00, 06:00, 12:00 and 18:00 and `1d` at midnight; another interval, such as `7h`, counts from the last time one was due. One that was missed, while the computer slept or the receiver was away, is made up for by one report as soon as it can be, and a changed interval counts from the change on.

Before the extension is added, the user sees everything a report holds. Nestbox then runs the program with the report as one JSON object on standard input, in the extension's data folder and with the variables above. **Exit 0 only once the receiver has it**, over HTTP an answer of 2xx: a redirect has delivered nothing, and `curl --fail` lets it pass. After any other code, or when the time is over, Nestbox tries again after 1, 5, 15 and 60 minutes, then every hour, a live one also with each reading; nothing is queued, and the next report covers all since the last one taken. The reason you write to standard error shows in `nestbox extensions`. The program can run at the same time as a command of the extension.

A report is an [envelope](#what-crosses) of the type `report`: beside `protocol`, `type` and `id` it has `since` and `until`, `every`, `time_zone`, `host`, and four parts, each `{state, reason, rows}`:

| Part | Its rows | Key |
| --- | --- | --- |
| `accounts` | whose each account is: e-mail address, organisation, plan | `account` |
| `usage` | readings of the accounts' limits: the newest one before the period, each that differs from the one before it, and the newest | `account`, `read_at` |
| `tokens` | the calls, the tokens and an estimate of their cost by hour, account and model | `hour`, all its rows together |
| `folder_days` | each folder's restarts, time offline and time unobserved, by day | `folder`, `day` |

[JSON](json.md#nestbox-report---json) lists the fields. A reading of no account is left out, since the account is its key; where no other is left, `usage` is `unknown` with the reason of the newest one.

What a receiver has to know:

- **One rule keeps it right: what a report has under a key replaces all you kept of the same `host.id` under that key.** The same report can come twice, when the computer stopped before it was noted as taken, a live report has the hour under way each time, and the user can have a period given again. An hour given again is counted from the transcripts that are still there, so a period older than about a month can come back smaller. `host.id` stays when the computer is renamed.
- `state` is `ok`, `off` (the user turned that record off) or `unknown` (it could not be read, `reason` says why). In the last two `rows` is empty, which does not mean that nothing was used. An hour of tokens that could not be read comes with a later report, so rows can be older than `since`; one that still cannot be read a week after it ended is left out, and the hours after it are given.
- An hour of tokens is whole once it has been over for ten minutes. The tokens are somewhat too low: what Claude Code asks beside a conversation, such as reading a page, stands in no transcript. Uncached `input` misses most. Compare computers and accounts by cost, over weeks.
- `cost_usd` of a row of tokens is an estimate of what its calls would cost at the API's present prices, in US dollars. It is no bill, least of all for a subscription. The prices are those Claude Code keeps on that computer when the report is made, so an hour given again can come back with another cost. It is `null` when a price is not known: count such a row's tokens, and do not take its cost for nothing. A later report does not make it up; `nestbox report send <name>` gives a period again, at the prices known then. The surcharge for data kept in the US is not in it.
- A `plan` is what Claude Code on that computer calls it, and two computers on one account can differ for a while after a change. Take the newest of each computer, and show both where they differ; `null` means that it did not say.
- The first report covers seven days. On one busy computer that was 67 KB, and thirty days 311 KB.
- Not in it: anything of a conversation, a folder's path, events.

`nestbox report` shows what is in a report without sending anything, with `--json` in the same form but for `schema` in place of `protocol`, `type` and `id`. So `nestbox report --json | NESTBOX_EXT_SET_URL=http://127.0.0.1:8765/report ./src/send.sh` tries the example by hand; the variable is its setting, which Nestbox gives it otherwise. `nestbox report send <name> --since 7d` has Nestbox run the program once with that period.

## Background service

A program that has to run all the time, such as one that keeps a connection open and passes on what comes in, is a background service. Nestbox runs it beside the folders' services, without a terminal of its own:

```json
"service": { "run": ["./src/serve.sh"] }
```

| Field | Meaning |
| --- | --- |
| `run` | the program and its first words, as for a command |
| `on` | optional: `true` or `false`, `true` without it: whether the service is on at first |
| `without` | optional: what does not work while it is off, in one line |

It starts with Nestbox and once the extension is added, unless it is off at first; no folder's service and no Claude Code is needed for it. The extension's data folder is its working folder, its environment is that of your login shell without the variables of `env.exclude` (one you add there reaches it once the extension is changed, or the computer starts again), it has the variables above with `NESTBOX_EXT_CALLER` set to `nestbox`, and the folder of the `nestbox` program comes first in PATH, so it can run [`nestbox api send`](#sending). Whatever its exit code, it is started again, at once and then after 10, 30, 60, 120 and 300 seconds, back to at once after 10 minutes of running; a program with nothing to do waits rather than ends. Saving `nestbox extensions set <name>` restarts it, but for one with a [channel](#what-crosses), which is told of the change there; an update stops it before its data is copied and starts the new version after (one that cannot be stopped keeps the version in use), and removing the extension or uninstalling Nestbox stops it. It runs on while Nestbox updates its background process, and stops for some seconds when Nestbox updates the process that runs the services. On macOS a connection to another computer of the local network may need the user's permission.

`nestbox extensions stop <name>` ends the program at once and keeps it stopped, across restarts and updates, and says what does not work without it where the manifest has `without`; `nestbox extensions start <name>` has it run again whenever Nestbox does. So the extension needs no commands of its own for that.

With `"on": false` the service is off at first. Below the permissions the user then sees `Its background service: off at first`; the permission is the same as of any other service. The answer to the add says that it is off, with the manifest's `without`, and how to turn it on: `weather was added; run 'nestbox help weather' to see its commands. Its background service is off: storm warnings do not arrive; run 'nestbox extensions start weather' to turn it on.` In the menu of an update that brings the service, its row is at `no`. A proposal in an entry session can have it the other way, with `service` in its `choices`. From then on what the user chose counts: neither a later version with another `on`, nor `--back`, nor an edit of the manifest in place changes it, and nothing is asked about it. An extension with the field needs Nestbox 0.5.1 and says so in `needs`: `"needs": { "nestbox": "0.5.1" }`. An earlier Nestbox then names the version that it needs, and keeps an installed version in use.

When it is added the user sees: `A background service runs all the time and starts with nestbox.` An update that brings one asks the same, and so do `nestbox extensions update <name>` and `nestbox extensions set <name>` for one that the folder of an extension added from a folder gains later; until the user allows it there, it does not run. `nestbox extensions` shows it in the column SERVICE: `running`, `starting` (with what it waits for in the column REASON: your login shell's environment, or the extension's preparation, as when its program is not found; Nestbox looks again every 30 seconds, and reads your login shell again for it after a while, at the latest every 5 minutes), `exited` once a run ended by itself and `backoff` while it waits for its next start, with how it ended in the column REASON, `stopped` while an update has it stopped, `off` when the user turned it off with `nestbox extensions stop <name>` or in the menu of `nestbox extensions set <name>`, or refused it, or it is off at first, which keeps it stopped until it is turned on with `nestbox extensions start <name>` or there, or `held` while it waits to be allowed. Write a line when its state changes, such as `connected to example.com`; `nestbox extensions -v` shows since when it runs and its last 5 lines (of standard error, or of standard output when it wrote nothing there), or, once it has ended, when and with which exit code and the last lines it printed, kept across a restart of the computer; of a service that is `off` it says only that, and until when it ran last. After 3 ends in a row within 10 minutes of their start the extension's state is `problem`, with the last line as the reason (or that its program could not be started), until a run lasts 10 minutes or the extension is changed, as by `nestbox extensions set <name>` or an update. What each run that ended by itself printed is kept in `logs/services/extension/<name>/service.log` in Nestbox's data location, at most its last 256 KB of each output, and deleted with the other logs (`limits.log_retention`, `limits.log_total_mb`); so print no secret. `nestbox status -v` shows each background service with its state, how often it was started again, its memory and the size of its log. Changes in the folder of an extension added from a folder take effect at its next start, not at once.

## Publishing

Put the extension in a Git repository of its own, with the manifest at its root and the program in `src/` ([Files](extension-design.md#files)), and tag each version `vX.Y.Z`, equal to the manifest's `version`. Then anyone can add it by its address:

```console
$ nestbox extensions add https://github.com/someone/nestbox-weather
$ nestbox extensions update weather          # to the highest tag
$ nestbox extensions update weather --back   # back to the version before, with its data
```

Nestbox fetches it with the `git` program, so a private repository works with the user's own access. An update keeps the settings and choices, and asks only for what is new, a command that was an `action` or a `change` and is a `query` now among it, since Claude can run that in every conversation; one that fails the check leaves the old version in use. While its data is copied nothing of the extension runs: its service is stopped, a command that is running is waited for, and one typed then waits for some seconds; a command that does not end leaves the old version in use too.

### The list of extensions

Nestbox carries a list of extensions that are added by name, without their address:

```console
$ nestbox extensions available       # the names, each with what it is for
$ nestbox extensions add weather     # a name from the list
```

The list is [`go/internal/extform/available.json`](../go/internal/extform/available.json). It is kept by hand and only points, with no version and no code: a name is fetched from its repository at its highest tag like any address. To have an extension listed, open a pull request that adds its entry, in the order of the names:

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
- Its commands, the list and the help's section need Nestbox to run: without it a command says so and ends with exit code 4, a tool answers so, and `nestbox help` has one line in place of the section. While an update moves the data of an extension, for a moment, none of its commands runs: they say that it is being changed and end with exit code 1.
- In the services' Claude Code sessions each query and action is an MCP tool, `ext_<name>_<command>`; open sessions see a new extension without a restart.

An extension's data folder is not in Nestbox's backups. `nestbox uninstall` keeps it; `--purge` deletes it with the rest of Nestbox's data.

## The contract

The number in `interface` is that of the whole contract: the manifest, and what Nestbox and the extension exchange. This version serves 2. Within a number the contract only grows, so an extension goes on working when Nestbox is updated.

Nestbox runs the commands of an extension, with their settings and their environment, the `service`, with a channel or without, the `health` check and the `page`, and gives it the `report`. It sends messages, brings in those of the targets of its `inbox`, and looks after the ones that are for it. It is given its messages, the replies to messages of its own, the states of those, the events of Nestbox, and what is for the targets of its `inbox`: by the program that `run` names in an entry of `messages.subscribe`, on the channel of its service, or when it asks with `poll`. Its program that looks for messages is run at set times. That is the whole contract. One that asks for a part which a version knows and does not run yet, as one of a later version may be, is refused by `nestbox extensions check` and `add` with a line that names what; unless the manifest has the capability in `optional`. One that runs in place and is changed so has the state `problem` with that line: none of its programs is started then, `send` and the other requests about messages are refused, while `config`, `targets` and `progress` are answered (not the last two where `optional` has it pass over `inbox`), and what is sent to it waits in the inbox. A background service that is running from before is stopped with the next `nestbox extensions update <name>` or `set <name>`, or when Nestbox starts again. The same holds for a manifest that is wrong. Where `optional` has it pass over `messages`, those requests are refused and what is sent to it waits in the same way.

### From interface 1 to 2

Nestbox before 0.5.0 served interface 1, and no later version does. `nestbox extensions check` and `add` refuse such an extension, and an installed one has the state `problem`: nothing of it is run, its settings, choices and data stay, and what is sent to it waits in the inbox, for seven days at most. `nestbox extensions update <name>` brings a version of it for interface 2, which goes on with all of that and is given what waited, in the form of 2. A Nestbox before 0.5.0 refuses that version when it is updated to, and keeps the one in use. There is no `--back` from it to the version for interface 1. To write it, set `interface` to `2` and change this:

| Interface 1 | Interface 2 |
| --- | --- |
| an item `{"schema": 1, "id", "kind", "at", ...}` | an envelope, `{"protocol": 2, "type": "item", "id", "kind", "created_at", ...}`; the variables keep their names |
| the kind `status`: how a message of its own ended, `done`, `skipped` or `expired` | the kind `state`: each new state, or those that the entry names: `unclaimed`, `unread`, `read`, `expired`, `deleted`; as `status` did, `["read", "expired"]`. What was `done` or `skipped` is `read` now, also in `NESTBOX_EXT_ITEM_STATE`, and `NESTBOX_EXT_ITEM_KIND` is `state` |
| `nestbox api send --from <extension>` | `--extension <extension>`; `--from` says whose message it is, such as `person:amy` |
| `--id`, and `id` in the JSON | `--source-msg-id`, `source_msg_id` |
| `--expires`, and `expires` in the JSON | `--expires-at`, `expires_at` |
| `api send` answers in the form of its own | the envelope `answer`, with `error` `null` or `{code, message, retry}`; the code `message_rate` is `rate` |
| the report `{"schema": 1, "kind": "report", ...}` with `logins`, and an account's id in the field `login` (in `host.login` in `id`) | an envelope of the type `report` with `accounts`, and the id in `account`; a state that was `unavailable` is `unknown`, a time that was `unknown` is `null`, and a reading of no account is left out |

New in 2 are the kind `event`, `service`, items on its channel or by `poll`, `optional`, `inbox`, `fetch`, `health`, `page` and the requests of [Sending and asking](#sending-and-asking) but `send`. The exit codes of a program mean what they did.

### Capabilities

A word in braces stands for what the manifest says there.

<!-- generated: capabilities -->

| Capability | What it is | What the user is told before adding |
| --- | --- | --- |
| [`messages`](#part-messages) | It writes messages into the inbox, is given what it takes from there, or both. | Sends messages into the inbox, for the folders you choose below: {send}<br>Gets from the inbox, by running its program: {takes}<br>Gets from the inbox: {takes} |
| [`inbox`](#part-inbox) | It registers targets that sessions can write to, such as people, and carries the messages to them and theirs back. | Carries messages between the sessions here and {names}; Claude can write to them where its row allows.<br>Says of each sender: {sender} |
| [`fetch`](#part-fetch) | Nestbox runs its program at set times, to look for messages somewhere outside. | Runs by itself every {every} to look for messages. |
| [`report`](#part-report) | It is given the report of this computer again and again. | Gets a report {every} and sends it where it likes: this computer's name, system and time zone, an id of this installation, your user name and the versions in use; your accounts with e-mail address, organisation, plan and the end of the sign-in, their usage, and the tokens used by hour and model with an estimate of their cost, if counted; each folder's name with its restarts and time offline or asleep. Nothing of your conversations. The first covers the last seven days. To see it: nestbox report |
| [`service`](#part-service) | Nestbox keeps its program running all the time in the background. | A background service runs all the time and starts with nestbox. |
| [`health`](#part-health) | Its program says whether it works, for an extension without a channel. | nothing |
| [`page`](#part-page) | It has a page, which `nestbox <name> open` opens in the browser. | nothing |

In the menu the user chooses:

| Row | For | Choices | Without a change |
| --- | --- | --- | --- |
| `Sends messages to` | `messages`, with `send` | folders, the entry one of them | none: one has to be ticked |
| `Message delivery` | `messages`, with `send` | `Manual`, `Next turn`, `Automatic`, `Scheduled`, `Ask first` | what the lists of the ticked folders do |
| `Delivery timing` | `messages`, with `Scheduled` | every 15 minutes, 30 minutes or hour, or times of day | as in these lists; every 30 minutes once `Scheduled` is picked |
| `Session` | `messages`, with any delivery but `Manual` | the one that the extension names, a session of a folder it sends to, or with `Automatic` and `Scheduled` a new one | as in these lists, else the one that it names |
| `Its messages are` | `messages`, with `send` | information only, handled as the user writes there, or requests | information only |
| `Claude can send it messages` | `messages`, with an entry of `kind` `message` | every folder, some folders, or no | every folder |
| `Gets these events` | `messages`, with an entry of `kind` `event` | each code of the manifest, on or off | all on |
| `Looks for messages` | `fetch` | an interval, or `No` | the manifest's `timing` |
| `Gets a report of this host` | `report` | `Live, with each usage reading`, an interval, or `No` | the manifest's `every` |
| `Runs its background service` | `service`, in `nestbox extensions set`, and in an update that brings the service | yes or no | yes; no where the manifest has `on` `false` |
| `Checks that it works` | `health` | `When it is looked at`, or an interval | `When it is looked at` |

<!-- end: capabilities -->

### The manifest in full

A field whose name starts with `x-` is the author's own note, in every part, and is ignored. Any other field or value that Nestbox does not know refuses the extension, but for two places: in a command it turns off that command, and in a capability that `optional` names it passes over the capability. What is wrong is told with its place, all of it at once.

<!-- generated: manifest -->

The file `nestbox-extension.json` at the extension's root, one JSON object.

| Field | Holds | Meaning |
| --- | --- | --- |
| `interface` | `2` | required: the number of the contract this manifest is written for |
| `name` | a text of one line | required: the name it is installed under unless the user gives another: 2 to 12 lower-case letters, digits and hyphens, a letter first |
| `version` | `"1.0.0"` | required: its version, three numbers |
| `brief` | a text of one line | required: what it is for |
| `docs` | a text of one line | where its documentation is: an `https://` or `http://` address without a name, a password or a space, or a file of the extension, starting with `./` |
| `needs` | [object](#part-needs) | what it needs of the computer |
| `optional` | a list of names | those of its capabilities that it can do without. One that the user's Nestbox does not have is passed over, and `check`, `add` and `nestbox extensions -v` name it; without this it refuses the extension |
| `settings` | a list of [objects](#part-settings) | what the user is asked when it is added |
| `commands` | a list of [objects](#part-commands) | the commands it adds |
| `environment` | a list of [objects](#part-environment) | ways to prepare what its programs need, tried in order |
| `messages` | [object](#part-messages) | capability: It writes messages into the inbox, is given what it takes from there, or both |
| `inbox` | [object](#part-inbox) | capability: It registers targets that sessions can write to, such as people, and carries the messages to them and theirs back |
| `fetch` | [object](#part-fetch) | capability: Nestbox runs its program at set times, to look for messages somewhere outside |
| `report` | [object](#part-report) | capability: It is given the report of this computer again and again |
| `service` | [object](#part-service) | capability: Nestbox keeps its program running all the time in the background |
| `health` | [object](#part-health) | capability: Its program says whether it works, for an extension without a channel |
| `page` | [object](#part-page) | capability: It has a page, which `nestbox <name> open` opens in the browser |

#### Part `needs`

What the extension needs of the computer; what is missing refuses the install.

| Field | Holds | Meaning |
| --- | --- | --- |
| `nestbox` | `"0.5.0"` | the lowest version of Nestbox |
| `programs` | a list of names | programs that must be found in PATH |
| `platforms` | a list of `linux` and `macos` | the systems it runs on; every one without it |

#### Part `settings`

Each setting is asked when the extension is added, and changed with `nestbox extensions set`.

| Field | Holds | Meaning |
| --- | --- | --- |
| `key` | a name | required: at most 30 lower-case letters, digits and hyphens, a letter first; its value is in `NESTBOX_EXT_SET_<KEY>` |
| `ask` | a text of one line | required: the question it is asked with |
| `type` | `text`, `number`, `path` or `switch` | `text` without it. A path is made absolute; a switch is a yes or no question and gives `1` or `0` |
| `default` | a text, a number, `true` or `false` | the value without an answer; a switch without one is off |
| `optional` | `true` or `false` | whether it may stay without a value, which leaves its variable unset |
| `choices` | a list of texts or numbers | the only values it takes; not for a path or a switch |
| `secret` | `true` or `false` | whether it is kept in a file of its own and never shown: a text without a default or choices, whose file's path is in `NESTBOX_EXT_SECRET_<KEY>` |

#### Part `commands`

Each command is run as `nestbox <extension> <command>`. A field or a value here that a version of Nestbox does not know turns off that command only.

| Field | Holds | Meaning |
| --- | --- | --- |
| `name` | one or two words | required: lower-case letters, digits and hyphens, each word with a letter first, at most 18 characters together; not `help`, nor `open` beside `page` |
| `kind` | `query`, `action` or `change` | required: `query` reads and may be run by every session; `action` does something, and the user says which folders' sessions may run it; `change` changes the extension itself and is for a person at a terminal |
| `brief` | a text of one line | required: what it does |
| `help` | a text | more about it, for its help |
| `args` | a list of [objects](#part-commandsargs) | its arguments, in order |
| `flags` | a list of [objects](#part-commandsflags) | its options; each may be left out |
| `examples` | a list of texts | each as typed after `nestbox <extension>`, starting with the command's name |
| `output` | [object](#part-commandsoutput) | the form of what it prints, for a command that prints rows |
| `run` | a list of texts | required: the program and its first arguments, started without a shell; `./` starts a file of the extension, and a program without a path is looked up in the environment's `path`, then in PATH |
| `timeout` | a duration in hours, minutes and seconds, such as `"30s"` or `"1h30m"` | for a `query` only: how long it may run, 2m without it |

#### Part `commands.args`

Those that may be left out come last.

| Field | Holds | Meaning |
| --- | --- | --- |
| `name` | a name | required: as a setting's `key` |
| `brief` | a text of one line | required: what it is |
| `type` | `text`, `number` or `path` | `text` without it |
| `choices` | a list of texts or numbers | the only values it takes |
| `optional` | `true` or `false` | whether it may be left out |
| `many` | `true` or `false` | whether it takes every word that is left; the last argument only |

#### Part `commands.flags`

The options `json`, `fields`, `limit`, `plain`, `help`, `h` and `q` are Nestbox's; `since` and `until` (`text`), `all` (`switch`) and `folder` (`text`) are declared only with their usual meaning.

| Field | Holds | Meaning |
| --- | --- | --- |
| `name` | a name | required: as a setting's `key`, without the dashes |
| `brief` | a text of one line | required: what it does |
| `type` | `text`, `number`, `path` or `switch` | `text` without it |
| `choices` | a list of texts or numbers | the only values it takes |

#### Part `commands.output`

With it Nestbox lays out the rows as a table and gives them with `--json`; a command without it prints as it likes.

| Field | Holds | Meaning |
| --- | --- | --- |
| `format` | `json` or `tab` | `json` without it: an array of objects, or an object whose member `rows` holds one; `tab`: a line for each row, a tab between the columns |
| `rows` | a member's name | for `json`: the member that holds the rows |
| `columns` | a list of names or [objects](#part-commandsoutputcolumns) | required: the columns, for `tab` in the order of the line |

#### Part `commands.output.columns`

A column is the name of its field alone, or an object.

| Field | Holds | Meaning |
| --- | --- | --- |
| `field` | a name | required: the member of a row |
| `head` | a text of one line | its heading; the field in capitals without it |
| `as` | `text`, `number`, `bytes`, `seconds` or `time` | what the value is; `text` without it. A `time` is in RFC 3339 |

#### Part `environment`

Each entry is one way to prepare what the programs need, such as packages; the first that can be prepared is used.

| Field | Holds | Meaning |
| --- | --- | --- |
| `name` | a name | required: as a setting's `key` |
| `needs` | a list of names | programs that must be found in PATH; an entry without one of them is passed over |
| `setup` | a list of texts | a program and its arguments that prepares it, run in the extension's folder when it is added and updated |
| `path` | a list of folders | folders of the extension that come first in PATH, relative to its own |

#### Part `messages`

It writes messages into the inbox, is given what it takes from there, or both. At least one of the two.

| Field | Holds | Meaning |
| --- | --- | --- |
| `send` | a text of one line | what it sends; without it the extension can only reply and write to a session that called it |
| `subscribe` | a list of [objects](#part-messagessubscribe) | what it takes; the first entry that matches an item takes it |

```json
{
  "interface": 2,
  "name": "backups",
  "version": "1.0.0",
  "brief": "tell of each backup, and start one when asked",
  "messages": {
    "send": "the result of each backup",
    "subscribe": [
      { "kind": "event", "code": ["folder_down", "login_expiring"], "state": ["open", "closed"], "run": ["./src/notify.sh"] },
      { "kind": "message", "from": ["docs", "website"], "label": "backup", "run": ["./src/backup.sh"], "timeout": "30s" },
      { "kind": "reply", "run": ["./src/notify.sh"] },
      { "kind": "state", "state": ["unclaimed", "expired"], "run": ["./src/notify.sh"] }
    ]
  }
}
```

#### Part `messages.subscribe`

Each entry says which items it takes and which program is run for one.

| Field | Holds | Meaning |
| --- | --- | --- |
| `kind` | `message`, `reply`, `state` or `event` | required: a message to the extension or to a target of its own, an answer to a message of its own, a new state of one, or an event of Nestbox |
| `from` | a text or a list | for `message` and `reply`: only from these senders, a folder's short name or a session's address |
| `label` | a text or a list | for `message` and `reply`: only with one of these labels |
| `code` | a text or a list | for `event`, and required there: the [event codes](#event-codes) |
| `state` | a text or a list | for `event`: `open`, which it is without it, `closed`, or both. For `state`: which of `unclaimed`, `unread`, `read`, `expired` and `deleted`; all without it |
| `run` | a list of texts | the program and its first arguments, as for a command, started for each item. Without it the items go to the service's channel, or are asked for with the request `poll` |
| `timeout` | a duration in hours, minutes and seconds, such as `"30s"` or `"1h30m"` | how long one item may take, 2m without it |

#### Part `inbox`

It needs an entry of `kind` `message` in `messages.subscribe` and, beside `messages.send`, one of `kind` `reply`.

| Field | Holds | Meaning |
| --- | --- | --- |
| `schemes` | a list of [objects](#part-inboxschemes) | required: the kinds of target it registers |
| `max_text_kb` | a whole number | its own limit of a message's text in kilobytes, at least 1 and at most the computer's `messaging.max_body_kb` |
| `sender` | a list of names | what it says of the sender of a message, of `title`, `account_id`, `mail`, `device`, `host` and `sent_at` |

```json
{
  "interface": 2,
  "name": "relay",
  "version": "2.0.0",
  "brief": "carry messages to people and to other computers",
  "messages": {
    "send": "what others write",
    "subscribe": [{ "kind": "message" }, { "kind": "reply" }]
  },
  "inbox": {
    "schemes": [
      { "scheme": "person", "names": ["person", "people"] },
      { "scheme": "host", "names": ["computer", "computers"], "folders": true }
    ],
    "max_text_kb": 32,
    "sender": ["title", "account_id", "mail", "device", "host", "sent_at"]
  }
}
```

#### Part `inbox.schemes`

A target is written as `<scheme>:<name>`.

| Field | Holds | Meaning |
| --- | --- | --- |
| `scheme` | a name | required: the word before the colon, such as `person`, formed as a setting's `key`. `session`, `folder`, `entry`, `extension`, `nestbox`, `schedule` and `run` are Nestbox's own; `host` is for an extension that links computers |
| `names` | a list of two texts | required: what the targets are, singular and plural, each in one or two words: `["person", "people"]` |
| `folders` | `true` or `false` | whether a target can be written to with a folder, `host:<name>/<folder>`; for the scheme `host` alone |

#### Part `fetch`

It needs `messages.send`. An extension with a service looks for messages there.

| Field | Holds | Meaning |
| --- | --- | --- |
| `timing` | [object](#part-fetchtiming) | required: when, as proposed to the user |
| `run` | a list of texts | required: the program and its first arguments, as for a command. It prints each message as a request `send` with a `source_msg_id`, one to a line, and ends with exit code 0 |
| `timeout` | a duration in hours, minutes and seconds, such as `"30s"` or `"1h30m"` | how long it may run, 2m without it |

```json
{
  "interface": 2,
  "name": "mail",
  "version": "1.0.0",
  "brief": "bring in the mails of a mailbox",
  "messages": { "send": "each new mail" },
  "fetch": { "timing": { "every": "30m", "catch_up": false }, "run": ["./src/mail.py", "new"], "timeout": "1m" }
}
```

#### Part `fetch.timing`

A schedule, of which only an interval is taken.

| Field | Holds | Meaning |
| --- | --- | --- |
| `every` | a duration in hours and minutes, such as `"30m"` | required: the interval, at least 5m |
| `catch_up` | `true` or `false` | whether a run missed while the computer was off or asleep is made up for once; `true` without it |

#### Part `report`

It is given the report of this computer again and again.

| Field | Holds | Meaning |
| --- | --- | --- |
| `every` | `"live"` or a duration, such as `"1h"` or `"1d"` | required: the interval proposed to the user, at least 5m; `live` is with each reading of the usage |
| `run` | a list of texts | the program and its first arguments, as for a command, given the report on standard input. It can be left out only where the service has a channel, which then takes the report |
| `timeout` | a duration in hours, minutes and seconds, such as `"30s"` or `"1h30m"` | how long it may take, 2m without it |

```json
{
  "interface": 2,
  "name": "post-report",
  "version": "2.0.0",
  "brief": "post the report of this computer to an address",
  "report": { "every": "1h", "run": ["./src/send.sh"], "timeout": "1m" }
}
```

#### Part `service`

Nestbox keeps its program running all the time in the background.

| Field | Holds | Meaning |
| --- | --- | --- |
| `run` | a list of texts | required: the program and its first arguments, as for a command |
| `channel` | `"stdio"` | it exchanges envelopes on its standard input and output, one JSON object to a line |
| `window` | a whole number | for a channel: how many items it may have at once, 1 without it, at most 32 |
| `without` | a text of one line | what does not work while the user keeps the service off, such as `messages from the server do not arrive` |
| `on` | `true` or `false` | whether the service is on when the extension is added, or an update brings the service; `true` without it. Then the user's choice counts. A manifest with it needs `nestbox` `0.5.1` |

```json
{
  "interface": 2,
  "name": "bridge",
  "version": "1.0.0",
  "brief": "keep a connection to a server",
  "service": { "run": ["./src/serve.py"], "channel": "stdio", "window": 4, "without": "messages from the server do not arrive" },
  "report": { "every": "live" },
  "page": {}
}
```

#### Part `health`

Its program says whether it works, for an extension without a channel. A service with a channel says it there instead.

| Field | Holds | Meaning |
| --- | --- | --- |
| `run` | a list of texts | required: the program and its first arguments, as for a command. It prints `{"state": "ok", "message": "..."}`, `state` `ok` or `problem`, `message` one line |
| `timeout` | a duration in hours, minutes and seconds, such as `"30s"` or `"1h30m"` | how long it may take, 2m without it |

```json
{
  "interface": 2,
  "name": "share",
  "version": "1.0.0",
  "brief": "put files on a share",
  "commands": [{ "name": "put", "kind": "action", "brief": "put a file on the share", "run": ["./src/share.sh", "put"] }],
  "health": { "run": ["./src/share.sh", "health"], "timeout": "10s" }
}
```

#### Part `page`

It has a page, which `nestbox <name> open` opens in the browser.

| Field | Holds | Meaning |
| --- | --- | --- |
| `url` | a text of one line | the page's address, `http://` or `https://`, in which `{settings.<key>}` stands for a setting that is no secret. It can be left out only where the service has a channel, on which it says the address |

```json
{
  "interface": 2,
  "name": "dashboard",
  "version": "2.0.0",
  "brief": "show the status on a page",
  "settings": [{ "key": "port", "ask": "The port of the page", "type": "number", "default": 8765 }],
  "service": { "run": ["./src/serve.py"] },
  "page": { "url": "http://127.0.0.1:{settings.port}/" }
}
```

<!-- end: manifest -->

### Event codes

The codes an entry of the kind `event` can name; [events.md](events.md) says what each means. They are part of the contract: codes are only added, and one that Nestbox no longer raises is still taken, with a remark of `nestbox extensions check`. The codes of the kind `record` in events.md never open and are not taken. For `folder_recovered`, take `folder_down` with `state` `closed`, and for `hook_recovered` likewise `hook_broken`.

An event is `closed` once its cause has cleared, whether the user marked it handled before or not: marking it is not its end, and a code that only that closes gives no `closed`. `account_changed` alone ends by it, since marking it accepts the account. The user turns single events off in the row `Gets these events`; what waits of one goes then. The extension is given what opens and what ends from the time it was added or the event was turned on, the end of an event already open included. An event that ended while its opening still waits, as while the outside is away, is told of by neither. An item of an event stands in `nestbox inbox` only once it is `failed`.

<!-- generated: event codes -->

`account_changed`, `backup_destination_unusable`, `backup_retention_failed`, `boot_file_changed`, `change_apply_stalled`, `claude_check_failed`, `claude_unavailable`, `config_invalid`, `disk_low`, `extension_name_clash`, `folder_down`, `folder_missing`, `folder_needs_action`, `folder_new_computer`, `hook_broken`, `inbox_full`, `keeper_unresponsive`, `keeper_update_delayed`, `login_expiring`, `login_invalid`, `memory_low`, `nestbox_check_failed`, `nestbox_damaged`, `nestbox_update_waiting`, `rules_disabled`, `session_open_failed`, `state_restored`, `trust_revoke_failed`, `unconfirmed_change_detected`, `usage_read_spent`, `version_switch_delayed`, `warden_file_refused`

<!-- end: event codes -->

### What crosses

This part is the contract, so that an extension can be written against it. This version of Nestbox runs all of it.

Everything that crosses between Nestbox and an extension is an envelope: one JSON object in UTF-8 with these three fields and those of its type beside them.

| Field | Holds |
| --- | --- |
| `protocol` | `2`, the number of the contract |
| `type` | one of the types below |
| `id` | a text of at most 64 characters, made by the side that sends first; an answer or an acknowledgement has the `id` of what it answers |

**Give every request a new `id`,** also after your program has started again: Nestbox keeps the `id` with the message a `send` wrote, takes a second request with the same one that says the same for a repetition of the first, and writes nothing. So do not count from 1 at each start; take a random one, or the time with a number. Only a request whose answer was lost is written again with the same `id`.

A time is in RFC 3339 in UTC, as `2026-12-31T09:30:00Z`, a duration is written as `30s`, `30m`, `1h30m` or `2d`. A field without a value is left out, and `null` means the same, but where a table below says "or null". Ignore a field, a `notice`, a reason or an action that you do not know, and the same goes for Nestbox: fields are only added within a number. A name that stands twice in an object, a `\u` escape that is half of a character, text that is not UTF-8, or more than 64 objects and lists inside one another refuses the envelope. The samples are in [examples/envelopes](../examples/envelopes); Nestbox's own tests read them.

<!-- generated: envelope types -->

| Type | Written by | Answered by | What it is |
| --- | --- | --- | --- |
| [`hello`](#envelope-hello) | both | `hello` | It opens a service's channel: Nestbox writes it first, and the program answers with one of its own that has the same id. |
| [`item`](#envelope-item) | Nestbox | `ack` | Something for the extension, such as a message; its id is the same each time it is handed over. |
| [`report`](#envelope-report) | Nestbox | `ack` | The report of the computer. |
| [`notice`](#envelope-notice) | Nestbox | - | Something the extension is told, which it does not answer. |
| [`answer`](#envelope-answer) | Nestbox | - | The answer to a request, with the request's id and, beside error, the fields that the request names; to a line that is no envelope, without an id. |
| [`ack`](#envelope-ack) | the extension | - | What became of an item or a report, with its id; on the command line it is answered by an answer. |
| [`health`](#envelope-health) | the extension | - | How the extension stands, written on a channel whenever that changes. |
| [`page`](#envelope-page) | the extension | - | Where the extension's page is, written on a channel; the last one counts. |
| [`send`](#envelope-send) | the extension | `answer` | It writes a message into the inbox. |
| [`targets`](#envelope-targets) | the extension | `answer` | It registers whom or what sessions can write to through the extension. |
| [`progress`](#envelope-progress) | the extension | `answer` | It says how far a message for a target has come. |
| [`config`](#envelope-config) | the extension | `answer` | It asks what the user chose for the extension. |
| [`poll`](#envelope-poll) | the extension | `answer` | It asks for the items of the entries that have no program and no channel; each is acknowledged with an ack. |
| [`status_of`](#envelope-status_of) | the extension | `answer` | It asks how a message stands that the extension wrote. |
| [`inbox_list`](#envelope-inbox_list) | the extension | `answer` | It lists the messages that are for the extension. |
| [`inbox_read`](#envelope-inbox_read) | the extension | `answer` | It asks for one message, whole. |
| [`inbox_claim`](#envelope-inbox_claim) | the extension | `answer` | It takes a message, which is then not handed over as an item, and gives it whole. |
| [`inbox_mark`](#envelope-inbox_mark) | the extension | `answer` | It marks a message as read or unread. |
| [`inbox_reassign`](#envelope-inbox_reassign) | the extension | `answer` | It gives a message to another receiver. |
| [`inbox_reply`](#envelope-inbox_reply) | the extension | `answer` | It answers a message. |

<!-- end: envelope types -->

A form is the same whatever carries it. There are three ways:

**A program for each item.** The entry of `messages.subscribe`, or `report`, has a `run`: Nestbox starts the program for one item or one report and gives it the envelope on standard input. The program's exit code is its acknowledgement, and the first line of standard error the reason; what it prints is not read. For short scripts the main fields of an item are variables too: `NESTBOX_EXT_ITEM_ID`, `NESTBOX_EXT_ITEM_KIND`, `NESTBOX_EXT_ITEM_TEXT`, `NESTBOX_EXT_ITEM_FROM`, `NESTBOX_EXT_ITEM_CODE` (an event's), `NESTBOX_EXT_ITEM_STATE` and `NESTBOX_EXT_ITEM_FOLDER` (an event's). One without a value, or with one that no variable can hold, is not set. At the end of its time the program and all it started are ended.

<!-- generated: exit codes of a program -->

| Exit code | Means |
| --- | --- |
| 0 | `done` |
| 6 | `later`: it cannot reach the outside |
| 7 | `later`: try again |
| 1 | `failed`, as is any other code, an end by a signal, and the end of its time |

<!-- end: exit codes of a program -->

**The channel of a service.** The service has `"channel": "stdio"`: Nestbox writes envelopes on its standard input and reads its own on standard output, one to a line; what it writes on standard error is its log. A line that the program writes has at most 1,048,576 bytes; one that it reads can be longer, up to 4 MiB, as a report can be. Write each line out at once (flush it).

- Nestbox writes `hello` first, with `window`, how many items the program may have at once. The program answers with a `hello` of the same `id` within 30 seconds, and nothing else is exchanged before. Take a `hello` at any line: it comes again when Nestbox's background process has started anew, and the items that were not acknowledged come again after it. A program that does not answer in time makes the state of the extension `problem`, and is asked again with the same `id` after 1, 5, 15 and 60 minutes, then every hour; an answer that comes late opens the channel all the same.
- After each `hello` write how the extension stands, as `health`, and, for a `page` without a `url`, where the page is, as `page`; write them again when they change. Neither is answered. What a run said counts while that runs: with the state `problem` in `health` the extension's state is `problem`, with the `message` as the reason, and nothing is held up by it.
- Every item of the extension comes on the channel, up to `window` at once, in the order in which they arrived; they can be acknowledged in any order. After a `later` nothing new comes until that item was taken. Each item has its entry's `timeout` from the moment it is written, also while the program is busy with another. While the user keeps the service off, or has not allowed it yet, the program that `run` names in an entry is started for each item, and those of an entry without `run` wait; the others do not wait for them. While the service runs and does not answer, all wait.
- Requests can be written at any time; an answer has the request's `id`, and answers need not come in order. Write a request again whose answer was lost, with the same `id`; a `source_msg_id` keeps a `send` from counting twice.
- A changed choice of the user's comes as the `notice` `config_changed`, and so do the targets once they are registered; the program is not restarted for it. The notice comes with the same configuration when the user gave a secret setting a new value: read its file again. The variables of the program can be older than the configuration, also after the program ended and was started again, so go by `hello` and this notice.
- The `notice` `stopping` says that the program is about to be stopped: finish what is under way and end. It comes where Nestbox knows of the stop before, as for an update or a removal of the extension; the program is sent SIGINT in every case.
- A `report` waits until the channel is open. While the user keeps the service off, the program that `run` in `report` names is given it, and without one it waits.
- A line that is no envelope, such as a stray print, is answered with an `answer` without an `id`, or with it where it could be read, and goes to the service's log; the channel stays open. Of many such lines the first 50 in ten seconds are answered and kept in the log, and the others counted there. So print nothing else on standard output.
- Nestbox takes up to 10,000 lines a second. A program that writes more for long waits when it writes, and nothing else waits for it; after ten seconds of that the extension's state is `problem`, until it has not had to wait for ten seconds. A burst does no harm.
- Read your input all the time: a program that does not read holds itself up.

**Asking for items.** An extension without a channel whose entry has no `run` asks for the items of that entry itself: `nestbox api poll --json` prints an `answer` whose `items` are those that wait, the oldest first, one without `--limit`, and none where nothing waits; with `--wait 2m` it stays up to that long for the first. Acknowledge each with `nestbox api ack`. An item that was not acknowledged is given again to whoever asks after it was given, also after Nestbox has started anew; two that ask at the same time are not given the same. So have one program ask, and ask again once it has acknowledged what it was given. Entries with a `run` beside it have an order of their own: neither waits for the other. `poll` waits for nothing else than an item, and ends with the program that asks.

**The command line.** `nestbox api <request>` makes one request, for a program that Nestbox runs, for a script of yours or for cron. `<request>` is the request's type with `-` for `_`, and its fields are options of the same names, likewise with `-`: `nestbox api status-of --source-msg-id mail-4711`. `--label` is given once for each label, and `--text -` reads the text from standard input. Without options one JSON object with the fields is read there; so are fields that are objects themselves, as `targets` and `sender`. `--extension <name>` says for which extension it is; a program that Nestbox runs need not say it. It prints the answer in words, and with `--json` the envelope `answer`. `nestbox api ack --id <id> --outcome done` acknowledges an item that `poll` gave, or an item or a report while its program runs, which can so say what became of it before it ends.

Each extension has a credential of its own, which Nestbox makes when it is added and `nestbox api` reads for the extension that is named: it says whose request it is, and nothing that the program writes in the request does. A request in the name of an extension that has none, or with another's, is refused with `not_allowed`.

<!-- generated: exit codes of nestbox api -->

| Exit code | Means |
| --- | --- |
| 0 | taken |
| 2 | refused with `bad_arguments` or `unknown_operation` |
| 7 | refused with an error whose `retry` is true, or Nestbox did not answer for a minute: try again later |
| 3 | refused with any other error |

<!-- end: exit codes of nestbox api -->

### Health check and page

An extension without a channel can say how it stands by a program, `health`. It prints one JSON object, such as `{"state": "problem", "message": "signed out"}`, and ends. The user chooses when it runs: when somebody looks, that is with `nestbox extensions`, `nestbox status` or the tool `status_show`, at most once a minute; or at an interval of at least a minute, also while nobody looks, which then shows the last answer. `nestbox extensions` waits at most 5 seconds for it and then shows the last answer, while the check goes on; `nestbox extensions -v` shows every answer with its time. One that does not answer within its `timeout` is ended, and the extension's state is `problem` with the reason `no answer`. A change of the extension has it run anew.

`page` gives the extension the command `nestbox <name> open`, for a person at a terminal: it prints the address of the page and opens it in the browser. The address is the `url` of the manifest with the settings filled in, or without one what the service said last. It is `http://` or `https://`, without a name or a password in it. One that is not of this computer is printed and not opened.

### Items

An item has a `kind`. The manifest says which kinds the extension takes, and a new kind or state comes only to an extension that names it there.

<!-- generated: item kinds -->

| Kind | What it is | Fields beside `kind` and `created_at`; those in bold are always there | `state` |
| --- | --- | --- | --- |
| `message` | A message to the extension, or to a target that it registered. | **text**, title, from, from_title, **to**, labels, expires_at | - |
| `reply` | An answer to a message that the extension wrote. | **text**, title, from, from_title, **to**, labels, expires_at, **reply_to**, source_msg_id | - |
| `state` | A new state of a message that the extension wrote. | **reply_to**, source_msg_id, **state**, reason | `unclaimed`, `unread`, `read`, `expired`, `deleted` |
| `event` | An event of Nestbox that opened or ended. | **text**, **event** | - |

<!-- end: item kinds -->

A message to a target of the extension says neither from which session nor from which folder it comes, and its answer finds the session by `reply_to`. An event's `text` stands on its own: the computer, the folder where it has one, and what happened, without what to do where that would name sessions by their titles, or at its end that it ended and since when it had been open. Sessions write to the extension itself as `extension:<name>`, also where it has an `inbox`. A session, or the user, can hand a message over to it that was for somebody else: that is a `message` as well, and `from` is who wrote it.

A program that is run for an item reads the envelope on standard input. The main fields are variables too: `NESTBOX_EXT_ITEM_ID`, `NESTBOX_EXT_ITEM_KIND`, `NESTBOX_EXT_ITEM_TEXT`, `NESTBOX_EXT_ITEM_FROM`, `NESTBOX_EXT_ITEM_STATE` and, of an event, `NESTBOX_EXT_ITEM_CODE` and `NESTBOX_EXT_ITEM_FOLDER`, each only where the item has the field; a very long text is on standard input alone.

**The states of a message of yours.** An item of the kind `state` comes for each new one, once: `unclaimed` with the `reason`, and again when the reason is another; `unread`, once a session is certain for it again; `read`; `expired`; and `deleted`, when the user deletes it. What you know is not told: that it was written, and what your extension did itself. An answer is an item of its own, and comes before the `read` that it brought about. An entry with `state` gets the states it names. An extension that asks later is told what changes from then on.

**What becomes of an item** is told by the acknowledgement, whatever carries it:

| `outcome` | An item | A report |
| --- | --- | --- |
| `done` | it was taken, and the next follows | it was taken; the next one covers the time from here on |
| `later` | it is handed over again after 1, 5, 15 and 60 minutes, then every hour, until it expires; those behind it wait | it is made anew and handed over after the same waits, until one is taken |
| `failed` | it is handed over once more after a minute; the second time it is `failed` with the reason, and the next follows | as `later` |

Items come in the order they arrived. No acknowledgement within the entry's `timeout` counts as `failed`, and so does a service that ends without one, for the oldest item it had. An item that `poll` gave has no such time: it waits for its `ack` until it expires, and the next `poll` gives it again. **Each item and each report can come twice**, always with the same `id` for an item, and the first run may even still be going on after a restart: where a second time would do harm, note the `id` before you begin. Acknowledge a report with `done` only once the receiver has it. The first word counts: once `nestbox api ack` was answered, the program's exit code says nothing more, and the same word again changes nothing; the next item is handed over once the program has ended. A report made anew has a new `id`. A word on an item or a report that was given up, or whose program has ended, changes nothing, and is refused with `not_found` where your program had said nothing of it before; so is a word repeated after Nestbox itself has started anew on what a program was run for, or on a report: the first one counted all the same. On an item that came on a channel or that `poll` gave a word counts also after Nestbox has started anew.

What no entry of the manifest takes any more, once the user has agreed to that by an update or a `set`, ends: a `message` or a `reply` is `failed`, so that who sent it sees why, a `state` is deleted. A manifest that is changed in its folder alone, or cannot be read, and a folder that is away end nothing; the items wait.

**Looking at set times.** The program of `fetch` gets no envelope. It prints each message as an envelope `send` with a `source_msg_id`, one to a line, and ends with exit code 0; with any other code nothing is written:

```json
{"protocol":2,"type":"send","id":"mail-4711-2026-12-31","text":"Invoice 17 is due.","source_msg_id":"mail-4711"}
```

- **When.** At once when the user turns it on, by adding the extension or later, and then at the interval that the user chose: one that divides a day comes at its multiples from midnight, `30m` at 10:00 and 10:30, any other is counted from the last run. One run at a time; what falls due meanwhile, or while the computer is off or asleep, is one run afterwards, unless `catch_up` is false. `nestbox extensions set <name>` changes the interval or turns the runs off.
- **Since when.** `NESTBOX_EXT_SINCE` holds the start of the last run that was taken, as `2026-12-31T09:30:00Z`, and is not set before the first: print everything since then. Where the clock of the computer was put back it can lie before the last run, a week at most. Looking a little further back does no harm, as where the clock of a server differs: what is known by its `source_msg_id` comes in once.
- **Taken.** Nestbox writes what was printed after the program has ended with 0, as many messages in a minute as `messaging.rate_per_minute` allows; more wait and none is refused for it. The run is taken once each was written or refused for good. The first one refused so is named in the extension's state, with how many more there were, until a run without one; so is a line that is no `send`, or has no `source_msg_id`.
- **Not taken.** Another exit code, no end within `timeout`, more than 32 MB printed, a full inbox, or a stop of Nestbox before all was written: the extension's state is `problem` with the reason until a run is taken, and the next one comes at its usual time and gets the same `NESTBOX_EXT_SINCE`. So **do not take what you printed as delivered**, as by marking a mail as seen: what the next run no longer finds is lost.
- **Its environment** is that of a program for an item, without an item. An extension with a service does its looking there.

### Sending and asking

`send` writes a message. It goes to a folder that the user chose for the extension, to a session there, or, while it is open, to a session that called one of its tools; without `to` and `reply_to` it stays in the inbox and belongs to no folder. An extension without `messages.send` only answers, and writes to a session that called it. What you may not write to is refused with `not_allowed`, whether it is there or not; a session that is not there, in a folder that was chosen, with `target_unknown`.

- **Once.** Give each message a `source_msg_id`. A second `send` with it writes nothing: its answer names the first message, with `duplicate` true, or false for the very same request whose answer was lost. The id counts for the whole extension, whomever a message is from.
- **An answer** has `reply_to`, the id of an item. It goes where that message came from and comes in as information, whatever the user chose for the extension's messages.
- **How it stands** says `status_of`, by either id: `unclaimed` with its `reason`, `unread`, `read`, `expired` or `failed`, and `reply_id` once it was answered. Only of messages that the extension wrote.
- **How messages come in** is in the configuration, `choices.messages.deliver`, by folder and under `""` for those of no folder. It follows the delivery lists; `config_changed` tells of a change.
- **At most** as many messages in a minute as the user's `messaging.rate_per_minute` says, `send` and `inbox_reply` together, for each extension by itself. Beyond that the answer is `rate`: try again later.

```
{"protocol":2,"type":"send","id":"r-7f3a","text":"Backup done","to":"docs","source_msg_id":"run-41"}
{"protocol":2,"type":"answer","id":"r-7f3a","error":null,"message_id":"msg-01KD7P9A","delivery":"subscribed","next":{"action":"next_turn"},"duplicate":false}
```

### An inbox extension

An extension with `inbox` registers targets, such as people; sessions write to them with the inbox's own tools, as `person:amy`.

1. **Register** with `targets`, the whole list of a scheme each time: when the service starts, and again when the list changes, not at each look at your server. Without a service any program of yours does it, with `nestbox api targets`.
2. **Take an item at once.** A message to a target is an item of the kind `message` with `to` `person:amy`. Put it into a queue of your own and acknowledge `done`; `later` only when you cannot keep it, since a waiting item holds up those behind it.
3. **Say how far it came** with `progress`: `message_id` is the item's `id`. Until your first word the sender sees `held`.
4. **Write what others write** with `send`: `from` the target's address, registered or not, but none that only another extension registered, `sender` more about them, `group` the group it was sent to, which the user and Claude are shown with the message, `source_msg_id` the other side's id. `to` is where it belongs by your rules and settings; without it the message belongs to no folder. The sender never names one of the user's folders, and is shown none.
5. **An answer from the other side** to a message of a session is a `send` with `from` and `reply_to`, that message's id here. A session's answer to a message you brought in is an item of the kind `reply`, with the other side's id in `source_msg_id`.
6. **Lose no message:** when `to` is refused, as for a folder that is not there any more, write it again without `to`, with a new `id`; when an answer is `not_found`, since the message in `reply_to` was deleted meanwhile, without `reply_to`. On `rate` and `capacity` stop for this time, and go on with the rest at your next look: what is refused is kept for the user and told by an event, 20 messages in a minute at most.
7. **Relay and nothing more:** groups, members and accounts stay on your side, and neither side's folders or sessions are told to the other. Commands of the extension's own are of the kind `change`.

### The inbox's operations

A program can also look after the messages for the extension itself, with the requests `inbox_list`, `inbox_read`, `inbox_claim`, `inbox_mark`, `inbox_reassign` and `inbox_reply`. They work on the messages whose receiver the extension is, those to its targets included; any other is `not_found`. The message is always `message_id`, since `id` is the request's own. One that the program claimed or marked as read is not handed over as an item; marked as unread by the program it is again, after the same waits as for `later`, so acknowledge with `later` what cannot be taken now. It can be reassigned only to where the extension may send. `inbox_list` has what Nestbox tells the extension itself, the items of the kinds `state` and `event`, only once they failed, as `nestbox inbox` does; such an item goes to no other, and one of an event is not made unread once the event has ended. Of a message to a target neither the list nor the message says who wrote it. `inbox_reply` is a `send` with `reply_to`.

### What happens next with a message

`next` in an answer says what Nestbox does next with a message:

| `action` | Means |
| --- | --- |
| `next_turn` | it comes in at the user's next turn in its session |
| `automatic` | it comes in as soon as its session can take it |
| `scheduled` | it comes in at the time in `at` |
| `ask` | the user is asked about it as soon as its session is idle |
| `new_session` | a new session opens for it |
| `expires` | its validity ends first, at the time in `at` |
| `retry`, `queued` | it is for an extension: it is tried again, or waits behind another |
| `other_account`, `needs_restart` | its session, or its folder, runs under another account |
| `your_answer` | its session waits for an answer of the user's |
| `when_open` | its session is not open |
| `kept_out` | Claude Code's settings for its folder let nothing begin a turn there |
| `manual` | it comes in only when somebody asks for it |

A message is `unclaimed` when no session has it, and `reason` says why: `needs_session`, no session is named for it; `session_gone`, its session is archived or has ended; `open_failed`, no new session could be opened; `maybe_received`, it was sent and its session did not report it; `broken_off`, the turn it came into ended early; `put_off`, the user chose later; `waiting`, it has waited for long and still comes in as `next` says.

### Errors

An `answer` has `error`: `null` when the request was done, else `code`, `message` and `retry`. Go by `code`, never by `message`.

<!-- generated: errors -->

| `code` | When | `retry` |
| --- | --- | --- |
| `bad_arguments` | A field is missing or wrong, or the line is no envelope; the message says which and why. | no |
| `unknown_operation` | This Nestbox has no envelope of the type. | no |
| `not_allowed` | The credential is not known, the manifest lacks the capability, or the user did not allow it. | no |
| `not_found` | There is no such message, or it is not the extension's. | no |
| `target_unknown` | There is no such folder, session or target. | no |
| `target_ambiguous` | Two extensions registered a target of this name. | no |
| `size` | The text is larger than the computer's `messaging.max_body_kb`, or the title is no line of at most 100 characters. | no |
| `rate` | The extension sent more messages in a minute than `messaging.rate_per_minute`. | yes |
| `capacity` | The inbox is full. | yes |
| `internal` | Nestbox failed; its log says how. | yes |

<!-- end: errors -->

### Envelopes

<!-- generated: envelopes -->

#### Envelope `hello`

It opens a service's channel: Nestbox writes it first, and the program answers with one of its own that has the same id.

| Field | Holds | Meaning |
| --- | --- | --- |
| `nestbox` | a text | from Nestbox, which always has it: its version |
| `host` | an object | from Nestbox, which always has it: the computer |
| `host.name` | a text | always there: its name, the first part of a folder's address |
| `window` | a whole number | from Nestbox, which always has it: how many items the extension may have at once |
| `config` | [object](#configuration) | from Nestbox, which always has it: what the user chose for the extension, as the request config gives it |

```json
{"protocol":2,"type":"hello","id":"h-7"}
```

Samples: [hello-nestbox](../examples/envelopes/2/hello-nestbox.json)

#### Envelope `item`

Something for the extension, such as a message; its id is the same each time it is handed over.

| Field | Holds | Meaning |
| --- | --- | --- |
| `kind` | a text | always there: the kind of item |
| `created_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it was written |
| `title` | a text | the title that its sender gave it |
| `text` | a text | its text; of an event a sentence that stands on its own |
| `from` | a text | who wrote it: a session's address as studio/web/1, or a folder's as studio/web. Left out for a message to a target and for a reply to a target's |
| `from_title` | a text | the title of the session that wrote it |
| `to` | a text | whom it is for: extension:\<name>, or a target of its own as person:amy, or host:studio-2/docs with a folder |
| `labels` | a list: each a text | its labels |
| `expires_at` | a time in UTC, as `2026-12-31T09:30:00Z` | until when it is handed over; without it for 7 days |
| `reply_to` | a text | the message that it answers, or whose state it tells |
| `source_msg_id` | a text | the id that the extension gave that message |
| `state` | a text | the new state of that message |
| `reason` | a text | with unclaimed, why: needs_session, session_gone, open_failed, maybe_received, broken_off, put_off or waiting; take one that you do not know as unknown |
| `event` | an object | the event |
| `event.id` | a text | always there: its id, the same at its opening and its end |
| `event.code` | a text | always there: its event code |
| `event.folder` | a text | the folder it is about; left out for one of the computer |
| `event.state` | one of `open`, `closed` | always there: whether this item tells of its opening or of its end |
| `event.created_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it opened |
| `event.closed_at` | a time in UTC, as `2026-12-31T09:30:00Z` | when it ended |

```json
{"protocol":2,"type":"item","id":"msg-01KD7S3E","kind":"event","created_at":"2026-12-31T09:30:00Z","text":"studio, folder docs: Not online since 2026-12-31 09:20 (exit 1); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder docs'.","event":{"id":"evt-41","code":"folder_down","folder":"docs","state":"open","created_at":"2026-12-31T09:25:00Z"}}
```

Samples: [item-event-closed](../examples/envelopes/2/item-event-closed.json), [item-message](../examples/envelopes/2/item-message.json), [item-message-target](../examples/envelopes/2/item-message-target.json), [item-reply](../examples/envelopes/2/item-reply.json), [item-state](../examples/envelopes/2/item-state.json), [item-state-unclaimed](../examples/envelopes/2/item-state-unclaimed.json)

#### Envelope `report`

The report of the computer.

| Field | Holds | Meaning |
| --- | --- | --- |
| `since` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: the beginning of the period |
| `until` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: its end |
| `every` | a text, or null | always there: live, or the interval in force as 1h |
| `time_zone` | a text | always there: the computer's time zone, which a day is in |
| `host` | an object | always there: the computer |
| `host.id` | a text | always there: a random id of this installation, which stays when the computer is renamed |
| `host.name` | a text | always there: its name |
| `host.system` | a text | always there: macos, linux, ha-addon or unraid |
| `host.user` | a text | always there: the system user's name |
| `host.nestbox` | a text | always there: the version of Nestbox in use |
| `host.claude_code` | a text, or null | always there: the version of Claude Code in use |
| `host.login` | an object, or null | always there: the login that the services use; null while none was read |
| `host.login.login` | a text | always there: its name: default for the one that all services share |
| `host.login.account` | a text, or null | always there: the id of its account, the one last read also while logged out |
| `host.login.state` | one of `valid`, `invalid`, `unknown` | always there: whether it is valid |
| `host.login.expires` | an object | always there: when it ends |
| `host.login.expires.earlier` | a time in UTC, as `2026-12-31T09:30:00Z`, or null | always there: at the earliest; null where that is not known |
| `host.login.expires.later` | a time in UTC, as `2026-12-31T09:30:00Z`, or null | always there: at the latest; null where that is not known |
| `accounts` | an object | always there: whose each account is |
| `accounts.state` | one of `ok`, `off`, `unknown` | always there: ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `accounts.reason` | a text, or null | always there: with unknown, why, as a code |
| `accounts.rows` | a list: each an object | always there: a row for each account; its key is account |
| `accounts.rows[].account` | a text | always there: its id |
| `accounts.rows[].email` | a text, or null | always there: the e-mail address, as last read |
| `accounts.rows[].organization` | a text, or null | always there: the organisation, as last read |
| `accounts.rows[].plan` | a text, or null | always there: the plan that its newest reading says |
| `usage` | an object | always there: readings of the accounts' limits: the newest one at or before since, each that differs from the one before it, and the newest there is |
| `usage.state` | one of `ok`, `off`, `unknown` | always there: ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `usage.reason` | a text, or null | always there: with unknown, why, as a code |
| `usage.rows` | a list: each an object | always there: a row for each reading; its key is account and read_at together |
| `usage.rows[].account` | a text | always there: whose reading it is |
| `usage.rows[].read_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it was read |
| `usage.rows[].login` | a text | always there: the login it was read by |
| `usage.rows[].plan` | a text, or null | always there: the plan then |
| `usage.rows[].state` | one of `ok`, `unknown` | always there: whether it could be read |
| `usage.rows[].reason` | a text, or null | always there: with unknown, why |
| `usage.rows[].quotas` | a list: each an object | always there: the limits |
| `usage.rows[].quotas[].kind` | a text | always there: Claude Code's name of the limit |
| `usage.rows[].quotas[].scope` | a text, or null | always there: what it is limited to, such as a model |
| `usage.rows[].quotas[].percent` | a number, or null | always there: how much of it is used, 0 to 100 |
| `usage.rows[].quotas[].resets_at` | a time in UTC, as `2026-12-31T09:30:00Z`, or null | always there: when it starts again |
| `usage.rows[].quotas[].severity` | a text, or null | always there: Claude Code's word for how near it is |
| `tokens` | an object | always there: the calls and tokens by hour, account and model; rows can be older than since, when they could not be read before |
| `tokens.state` | one of `ok`, `off`, `unknown` | always there: ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `tokens.reason` | a text, or null | always there: with unknown, why, as a code |
| `tokens.rows` | a list: each an object | always there: a row for each hour, account and model; all rows of an hour together are one key |
| `tokens.rows[].hour` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: the start of the hour |
| `tokens.rows[].account` | a text, or null | always there: the account under which the session was begun; null when nothing says so |
| `tokens.rows[].model` | a text | always there: the model |
| `tokens.rows[].calls` | a whole number | always there: how many calls |
| `tokens.rows[].input` | a whole number | always there: the tokens sent, those of the cache left out |
| `tokens.rows[].output` | a whole number | always there: the tokens written |
| `tokens.rows[].cache_write_5m` | a whole number | always there: the tokens written to the cache for five minutes |
| `tokens.rows[].cache_write_1h` | a whole number | always there: the tokens written to the cache for an hour |
| `tokens.rows[].cache_read` | a whole number | always there: the tokens read from the cache |
| `tokens.rows[].cost_usd` | a number, or null | always there: an estimate of what the calls would cost at the API's present prices, in US dollars; it is no bill, and null when a price is not known |
| `folder_days` | an object | always there: each folder's restarts, time offline and time unobserved, by day |
| `folder_days.state` | one of `ok`, `off`, `unknown` | always there: ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `folder_days.reason` | a text, or null | always there: with unknown, why, as a code |
| `folder_days.rows` | a list: each an object | always there: a row for each folder and day; its key is folder and day together |
| `folder_days.rows[].folder` | a text | always there: the folder's short name |
| `folder_days.rows[].day` | a text | always there: the day in the computer's time zone, as 2026-12-31 |
| `folder_days.rows[].restarts` | a whole number | always there: the restarts of its service |
| `folder_days.rows[].unplanned_restarts` | a whole number | always there: those after it ended by itself or could not be reached |
| `folder_days.rows[].offline_seconds` | a whole number | always there: the time not online |
| `folder_days.rows[].unobserved_seconds` | a whole number | always there: the time that the computer or Nestbox was not running, which is not in offline_seconds |
| `folder_days.rows[].versions` | a list: each a text | always there: the versions of Claude Code that ran |

Samples: [report](../examples/envelopes/2/report.json), [report-unknown](../examples/envelopes/2/report-unknown.json)

#### Envelope `notice`

Something the extension is told, which it does not answer.

| Field | Holds | Meaning |
| --- | --- | --- |
| `what` | a text | always there: config_changed: the user's choices, or what Nestbox keeps for the extension, changed; stopping: the program is about to be stopped. Ignore one that you do not know |
| `config` | [object](#configuration) | with config_changed: the new one |

Samples: [notice-config_changed](../examples/envelopes/2/notice-config_changed.json), [notice-stopping](../examples/envelopes/2/notice-stopping.json)

#### Envelope `answer`

The answer to a request, with the request's id and, beside error, the fields that the request names; to a line that is no envelope, without an id.

| Field | Holds | Meaning |
| --- | --- | --- |
| `error` | an object, or null | always there: null when the request was done, else why it was not |
| `error.code` | a text | always there: the code |
| `error.message` | a text | always there: what is wrong, for people; a program goes by the code |
| `error.retry` | `true` or `false` | always there: whether the same request can succeed later |

```json
{"protocol":2,"type":"answer","id":"msg-01KD7Q2W","error":null}
```

Samples: [answer-config](../examples/envelopes/2/answer-config.json), [answer-config-service](../examples/envelopes/2/answer-config-service.json), [answer-error-bad_arguments](../examples/envelopes/2/answer-error-bad_arguments.json), [answer-error-capacity](../examples/envelopes/2/answer-error-capacity.json), [answer-error-internal](../examples/envelopes/2/answer-error-internal.json), [answer-error-line](../examples/envelopes/2/answer-error-line.json), [answer-error-not_allowed](../examples/envelopes/2/answer-error-not_allowed.json), [answer-error-not_found](../examples/envelopes/2/answer-error-not_found.json), [answer-error-rate](../examples/envelopes/2/answer-error-rate.json), [answer-error-size](../examples/envelopes/2/answer-error-size.json), [answer-error-target_ambiguous](../examples/envelopes/2/answer-error-target_ambiguous.json), [answer-error-target_unknown](../examples/envelopes/2/answer-error-target_unknown.json), [answer-error-unknown_operation](../examples/envelopes/2/answer-error-unknown_operation.json), [answer-inbox_claim](../examples/envelopes/2/answer-inbox_claim.json), [answer-inbox_claim-event](../examples/envelopes/2/answer-inbox_claim-event.json), [answer-inbox_list](../examples/envelopes/2/answer-inbox_list.json), [answer-inbox_list-none](../examples/envelopes/2/answer-inbox_list-none.json), [answer-inbox_mark](../examples/envelopes/2/answer-inbox_mark.json), [answer-inbox_read](../examples/envelopes/2/answer-inbox_read.json), [answer-inbox_read-event](../examples/envelopes/2/answer-inbox_read-event.json), [answer-inbox_reassign](../examples/envelopes/2/answer-inbox_reassign.json), [answer-inbox_reply](../examples/envelopes/2/answer-inbox_reply.json), [answer-poll](../examples/envelopes/2/answer-poll.json), [answer-poll-none](../examples/envelopes/2/answer-poll-none.json), [answer-progress](../examples/envelopes/2/answer-progress.json), [answer-send](../examples/envelopes/2/answer-send.json), [answer-send-later](../examples/envelopes/2/answer-send-later.json), [answer-send-waits](../examples/envelopes/2/answer-send-waits.json), [answer-status_of](../examples/envelopes/2/answer-status_of.json), [answer-status_of-unclaimed](../examples/envelopes/2/answer-status_of-unclaimed.json), [answer-targets](../examples/envelopes/2/answer-targets.json)

#### Envelope `ack`

What became of an item or a report, with its id; on the command line it is answered by an answer.

| Field | Holds | Meaning |
| --- | --- | --- |
| `outcome` | one of `done`, `later`, `failed` | always there: done: it was taken; later: not now, hand it over again; failed: it cannot be done |
| `reason` | a text | why not, for the user: one line, cut at 300 characters |

```json
{"protocol":2,"type":"ack","id":"msg-01KD7Q2W","outcome":"done"}
```

Samples: [ack-failed](../examples/envelopes/2/ack-failed.json), [ack-later](../examples/envelopes/2/ack-later.json)

#### Envelope `health`

How the extension stands, written on a channel whenever that changes.

| Field | Holds | Meaning |
| --- | --- | --- |
| `state` | one of `ok`, `problem` | always there: whether it works |
| `message` | a text | always there: how it stands, in one line |

```json
{"protocol":2,"type":"health","id":"s-1","state":"ok","message":"connected to example.com as amy"}
```

Samples: [health-problem](../examples/envelopes/2/health-problem.json)

#### Envelope `page`

Where the extension's page is, written on a channel; the last one counts.

| Field | Holds | Meaning |
| --- | --- | --- |
| `url` | a text | always there: its address |

```json
{"protocol":2,"type":"page","id":"s-3","url":"http://127.0.0.1:8420/"}
```

#### Envelope `send`

It writes a message into the inbox.

| Field | Holds | Meaning |
| --- | --- | --- |
| `title` | a text | a few words by which the user knows it again, one line of at most 100 characters; any other is refused with size |
| `text` | a text | always there: the message |
| `to` | a text | where it belongs: a folder that the user chose, by its short name, entry, or the address or the id of a session there. Without it and reply_to the message stays in the inbox and belongs to no folder |
| `reply_to` | a text | the message it answers; to is then left out, and the answer goes where that one came from |
| `source_msg_id` | a text | an id of the extension's own, one line of at most 1000 characters; a second send with the same one is taken once |
| `labels` | a list: each a text | labels, by which the user can have messages come in differently; at most 50, each of at most 300 characters |
| `expires_at` | a time in UTC, or a duration from now, as `2d` | the end of its validity; without it the message does not expire |
| `handling` | `data` | data: this one message is information only, whatever the user chose |
| `from` | a text | an inbox extension's only: whose message it brings in, a target's address as person:amy, registered or not |
| `sender` | an object | an inbox extension's only: more about who wrote it, each cut at 300 characters |
| `sender.title` | a text | the name as people read it |
| `sender.account_id` | a text | the account's id on the other side |
| `sender.mail` | a text | the e-mail address |
| `sender.device` | a text | the device it was written on |
| `sender.host` | a text | the computer it was written on |
| `sender.sent_at` | a time in UTC, as `2026-12-31T09:30:00Z` | when it was sent there |
| `group` | a text | an inbox extension's only: the group it was sent to, where it was sent to one, a name of one line of at most 300 characters |

```json
{"protocol":2,"type":"send","id":"r-1","title":"Backup of 31 December","text":"The backup failed: the disk is full.","to":"docs","source_msg_id":"backup-2026-12-31","labels":["backup"],"expires_at":"2d","handling":"data"}
```

Samples: [send-reply](../examples/envelopes/2/send-reply.json), [send-target](../examples/envelopes/2/send-target.json)

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message's id |
| `delivery` | one of `subscribed`, `waits` | always there: subscribed: it comes into a session, or a session is told of it; waits: it waits in the inbox and comes in only when the user asks for it |
| `next` | an object | what Nestbox does next with it; left out for one that is unclaimed for another reason than waiting |
| `next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |
| `duplicate` | `true` or `false` | always there: whether another request had brought the same source_msg_id before; nothing was written then |

```json
{"protocol":2,"type":"answer","id":"r-1","error":null,"message_id":"msg-01KD7P9A","delivery":"subscribed","next":{"action":"next_turn"},"duplicate":false}
```

Samples: [answer-send-later](../examples/envelopes/2/answer-send-later.json), [answer-send-waits](../examples/envelopes/2/answer-send-waits.json)

#### Envelope `targets`

It registers whom or what sessions can write to through the extension.

| Field | Holds | Meaning |
| --- | --- | --- |
| `scheme` | a text | always there: one of the manifest's inbox.schemes |
| `targets` | a list: each an object | always there: every target of the scheme; the list replaces the one before, and an empty one takes all of them out |
| `targets[].name` | a text | always there: its name in the address \<scheme>:\<name>: letters and digits of any script, ., _ and -, at most 64 characters |
| `targets[].title` | a text | its name as people read it, one line |
| `targets[].folders` | a list: each a text | its folders, for a scheme whose targets have folders |

```json
{"protocol":2,"type":"targets","id":"r-4","scheme":"person","targets":[{"name":"amy","title":"Amy"},{"name":"ζωή"},{"name":"bob b"}]}
```

Samples: [targets-folders](../examples/envelopes/2/targets-folders.json), [targets-none](../examples/envelopes/2/targets-none.json)

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `left_out` | a list: each an object | the targets that were not registered; the others were |
| `left_out[].name` | a text | always there: its name |
| `left_out[].reason` | a text | always there: why, in words |

```json
{"protocol":2,"type":"answer","id":"r-4","error":null,"left_out":[{"name":"bob b","reason":"a name has letters, digits, '.', '_' and '-' only"}]}
```

#### Envelope `progress`

It says how far a message for a target has come.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message, by the id of its item |
| `state` | one of `held`, `delivered`, `unclaimed`, `read`, `answered`, `failed` | always there: how far it has come; in any order, the last one counts, and until the first it is held |
| `note` | a text | more for the sender: one line, cut at 300 characters |

```json
{"protocol":2,"type":"progress","id":"r-7","message_id":"msg-01KD7Q2W","state":"delivered","note":"on her phone"}
```

Its answer has `error` alone.

#### Envelope `config`

It asks what the user chose for the extension.

It has no fields of its own.

```json
{"protocol":2,"type":"config","id":"r-8"}
```

Its answer has, beside `error`, the fields of [the configuration](#configuration).

#### Envelope `poll`

It asks for the items of the entries that have no program and no channel; each is acknowledged with an ack.

| Field | Holds | Meaning |
| --- | --- | --- |
| `wait` | a duration, as `30m` | how long to wait for an item when there is none, at most 2 minutes; without it not at all |
| `limit` | a whole number | how many items at most, 1 without it and 32 at the most |

```json
{"protocol":2,"type":"poll","id":"r-10","wait":"30s","limit":5}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `items` | a list: each a whole envelope | always there: the items, each a whole envelope of the type item, in order; empty when there is none |

```json
{"protocol":2,"type":"answer","id":"r-10","error":null,"items":[{"protocol":2,"type":"item","id":"msg-01KD7Q2W","kind":"message","created_at":"2026-12-31T09:30:00Z","text":"Lunch?","from":"studio/web/1","to":"extension:notes"}]}
```

Samples: [answer-poll-none](../examples/envelopes/2/answer-poll-none.json)

#### Envelope `status_of`

It asks how a message stands that the extension wrote.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | the message, by its id |
| `source_msg_id` | a text | or by the id that the extension gave it; one of the two is given |

```json
{"protocol":2,"type":"status_of","id":"r-12","source_msg_id":"mail-4711"}
```

Samples: [status_of-id](../examples/envelopes/2/status_of-id.json)

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message's id |
| `source_msg_id` | a text | the id that the extension gave it |
| `state` | one of `unread`, `unclaimed`, `read`, `expired`, `failed` | always there: its state |
| `state_changed_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: since when |
| `reason` | a text | with unclaimed, why, as in an item of the kind state |
| `next` | an object | what Nestbox does next with it; left out for one that is unclaimed for another reason than waiting, and for one that has ended |
| `next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |
| `reply_id` | a text | the answer to it, where it was answered |

```json
{"protocol":2,"type":"answer","id":"r-12","error":null,"message_id":"msg-01KD7P9A","source_msg_id":"mail-4711","state":"read","state_changed_at":"2026-12-31T09:31:00Z","reply_id":"msg-01KD7Q2W"}
```

Samples: [answer-status_of-unclaimed](../examples/envelopes/2/answer-status_of-unclaimed.json)

#### Envelope `inbox_list`

It lists the messages that are for the extension.

| Field | Holds | Meaning |
| --- | --- | --- |
| `state` | one of `unread`, `read`, `answered`, `expired`, `failed` | only those in this state; without it the unread and the failed ones |
| `from` | a text | only those of this sender, a folder's short name or a session's address |
| `all` | `true` or `false` | the ended ones too |
| `since` | a time in UTC, or how long ago, as `3h` | only those from then on |
| `until` | a time in UTC, or how long ago, as `3h` | only those up to then |
| `limit` | a whole number | how many at most, the newest; 0 for all |

```json
{"protocol":2,"type":"inbox_list","id":"r-14","state":"failed","from":"docs","all":true,"since":"1d","until":"2026-12-31T09:00:00Z","limit":20}
```

Samples: [inbox_list-unread](../examples/envelopes/2/inbox_list-unread.json)

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `total` | a whole number | always there: how many match, those left out included |
| `truncated` | `true` or `false` | always there: whether some were left out at the limit |
| `rows` | a list: each an object | always there: the messages |
| `rows[].id` | a text | always there: its id, which the requests take as message_id |
| `rows[].kind` | a text | always there: its kind, as an item's |
| `rows[].state` | a text | always there: unread, read, answered, expired or failed |
| `rows[].state_changed_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: since when |
| `rows[].created_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it was written |
| `rows[].from` | a text | who wrote it, as in an item; left out for a message to a target |
| `rows[].from_title` | a text | the title of the session that wrote it |
| `rows[].title` | a text | the title that its sender gave it |
| `rows[].to` | a text | whom it is for: extension:\<name>, or a target of its own |
| `rows[].labels` | a list: each a text | its labels |
| `rows[].expires_at` | a time in UTC, as `2026-12-31T09:30:00Z` | the end of its validity |
| `rows[].reply_to` | a text | the message that it answers |
| `rows[].source_msg_id` | a text | the id that the extension gave that message |
| `rows[].next` | an object | what Nestbox does next with it |
| `rows[].next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `rows[].next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |
| `rows[].excerpt` | a text | the beginning of its text |

Samples: [answer-inbox_list](../examples/envelopes/2/answer-inbox_list.json), [answer-inbox_list-none](../examples/envelopes/2/answer-inbox_list-none.json)

#### Envelope `inbox_read`

It asks for one message, whole.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message, by its id |

```json
{"protocol":2,"type":"inbox_read","id":"r-16","message_id":"msg-01KD7Q2W"}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message` | [object](#whole-message) | always there: the message, whole |

Samples: [answer-inbox_read](../examples/envelopes/2/answer-inbox_read.json), [answer-inbox_read-event](../examples/envelopes/2/answer-inbox_read-event.json)

#### Envelope `inbox_claim`

It takes a message, which is then not handed over as an item, and gives it whole.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message, by its id |

```json
{"protocol":2,"type":"inbox_claim","id":"r-17","message_id":"msg-01KD7Q2W"}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message` | [object](#whole-message) | always there: the message, whole |

```json
{"protocol":2,"type":"answer","id":"r-17","error":null,"message":{"id":"msg-01KD7Q2W","kind":"message","state":"read","state_changed_at":"2026-12-31T09:31:00Z","created_at":"2026-12-31T09:30:00Z","title":"Lunch on Monday","to":"person:amy","text":"Lunch?","replies":[]}}
```

Samples: [answer-inbox_claim-event](../examples/envelopes/2/answer-inbox_claim-event.json)

#### Envelope `inbox_mark`

It marks a message as read or unread.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message, by its id |
| `state` | one of `read`, `unread` | always there: read: it is not handed over; unread: it is handed over again |

```json
{"protocol":2,"type":"inbox_mark","id":"r-18","message_id":"msg-01KD7Q2W","state":"unread"}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message |
| `state` | a text | always there: its state now |

```json
{"protocol":2,"type":"answer","id":"r-18","error":null,"message_id":"msg-01KD7Q2W","state":"unread"}
```

#### Envelope `inbox_reassign`

It gives a message to another receiver.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message, by its id |
| `to` | a text | always there: the new receiver, one that the extension may send to |

```json
{"protocol":2,"type":"inbox_reassign","id":"r-19","message_id":"msg-01KD7Q2W","to":"website"}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message reassigned, or the answer written |
| `delivery` | one of `subscribed`, `waits` | always there: as in the answer to send |
| `next` | an object | as in the answer to send |
| `next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |

```json
{"protocol":2,"type":"answer","id":"r-19","error":null,"message_id":"msg-01KD7Q2W","delivery":"waits"}
```

#### Envelope `inbox_reply`

It answers a message.

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message it answers, by its id |
| `title` | a text | as in send |
| `text` | a text | always there: the answer |

```json
{"protocol":2,"type":"inbox_reply","id":"r-21","message_id":"msg-01KD7Q2W","title":"The demo","text":"It is online."}
```

Its answer, beside `error`:

| Field | Holds | Meaning |
| --- | --- | --- |
| `message_id` | a text | always there: the message reassigned, or the answer written |
| `delivery` | one of `subscribed`, `waits` | always there: as in the answer to send |
| `next` | an object | as in the answer to send |
| `next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |

```json
{"protocol":2,"type":"answer","id":"r-21","error":null,"message_id":"msg-01KD7V2B","delivery":"subscribed","next":{"action":"scheduled","at":"2026-12-31T17:30:00Z"}}
```

#### Configuration

| Field | Holds | Meaning |
| --- | --- | --- |
| `name` | a text | always there: the name it is installed under |
| `version` | a text | always there: its version |
| `choices` | an object | always there: what the user chose; a part the manifest does not ask for is left out |
| `choices.settings` | an object: each value any value | by key, the value of each setting that has one; of a secret one {"set": true} or {"set": false}, its value being in the file that NESTBOX_EXT_SECRET_<KEY> names |
| `choices.messages` | an object | for messages |
| `choices.messages.folders` | a list: each a text | the folders it may send to |
| `choices.messages.deliver` | an object: each value an object | how its messages come into a folder's conversations, by the folder's name; under "" for its messages of no folder |
| `choices.messages.deliver.<key>.way` | a text | always there: manual, next_turn, automatic, scheduled or ask_first |
| `choices.messages.deliver.<key>.timing` | an object | when, for scheduled |
| `choices.messages.deliver.<key>.timing.at` | any value | a time of day as "09:00", or a list of them, in the computer's time zone |
| `choices.messages.deliver.<key>.timing.days` | a list: each a text | with at: only on these days, of mon, tue, wed, thu, fri, sat and sun |
| `choices.messages.deliver.<key>.timing.every` | a duration, as `30m` | an interval |
| `choices.messages.deliver.<key>.timing.catch_up` | `true` or `false` | whether one that was missed is made up for once; true without it |
| `choices.messages.deliver.<key>.session` | a text | the session they come into, where the user named one: its address, new for a new session, or docs/new for a new one in that folder |
| `choices.messages.handling` | one of `data`, `task`, `request` | how a session takes them |
| `choices.messages.task` | a text | with task: the user's words for it |
| `choices.messages.senders` | an object | whose sessions may send it messages |
| `choices.messages.senders.all` | `true` or `false` | always there: whether those of every folder may |
| `choices.messages.senders.folders` | a list: each a text | else the folders whose sessions may |
| `choices.messages.events` | an object: each value `true` or `false` | by event code, whether it is given the event |
| `choices.service` | an object, or null | for a background service; null while the user has not been asked about it |
| `choices.service.on` | `true` or `false` | always there: whether it is on |
| `choices.health` | an object | for a health check |
| `choices.health.every` | a text | always there: look, when somebody looks at the extension, or an interval as 10m |
| `choices.fetch` | an object | for a program that looks for messages |
| `choices.fetch.on` | `true` or `false` | always there: whether it does |
| `choices.fetch.timing` | an object | always there: when |
| `choices.fetch.timing.every` | a duration, as `30m` | always there: the interval |
| `choices.report` | an object | for the report of the computer |
| `choices.report.on` | `true` or `false` | always there: whether it does |
| `choices.report.every` | a text | live, with each reading of the usage, or an interval as 1h |
| `targets` | an object: each value a list: each an object | the targets it last registered, by their scheme |
| `targets.<key>[].name` | a text | always there: its name in the address \<scheme>:\<name>: letters and digits of any script, ., _ and -, at most 64 characters |
| `targets.<key>[].title` | a text | its name as people read it, one line |
| `targets.<key>[].folders` | a list: each a text | its folders, for a scheme whose targets have folders |
| `skipped` | a list: each a text | the capabilities that the manifest names in optional and this Nestbox does not have |

#### Whole message

| Field | Holds | Meaning |
| --- | --- | --- |
| `id` | a text | always there: its id, which the requests take as message_id |
| `kind` | a text | always there: its kind, as an item's |
| `state` | a text | always there: unread, read, answered, expired or failed |
| `state_changed_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: since when |
| `created_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it was written |
| `from` | a text | who wrote it, as in an item; left out for a message to a target |
| `from_title` | a text | the title of the session that wrote it |
| `title` | a text | the title that its sender gave it |
| `to` | a text | whom it is for: extension:\<name>, or a target of its own |
| `labels` | a list: each a text | its labels |
| `expires_at` | a time in UTC, as `2026-12-31T09:30:00Z` | the end of its validity |
| `reply_to` | a text | the message that it answers |
| `source_msg_id` | a text | the id that the extension gave that message |
| `next` | an object | what Nestbox does next with it |
| `next.action` | a text | always there: next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open, kept_out or manual; take one that you do not know as unknown |
| `next.at` | a time in UTC, as `2026-12-31T09:30:00Z` | when, where a time is known |
| `text` | a text | its whole text |
| `event` | an object | of one of the kind event: the event |
| `event.id` | a text | always there: its id, the same at its opening and its end |
| `event.code` | a text | always there: its event code |
| `event.folder` | a text | the folder it is about; left out for one of the computer |
| `event.state` | one of `open`, `closed` | always there: whether this item tells of its opening or of its end |
| `event.created_at` | a time in UTC, as `2026-12-31T09:30:00Z` | always there: when it opened |
| `event.closed_at` | a time in UTC, as `2026-12-31T09:30:00Z` | when it ended |
| `replies` | a list: each an object | always there: the answers to it |
| `replies[].id` | a text | always there: the answer's id |

<!-- end: envelopes -->
