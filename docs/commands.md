<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Terminal commands

Every terminal command, grouped as the help groups them. Every command takes `--help`, and all but `nestbox claude` take `--json`. A command's kind says where it runs. A query runs anywhere: in a terminal, a script or a Claude Code session. The others need a terminal of your own: a read shows kept content, an action acts at once, a change says what it will do and asks where a confirmation is needed, a confirm answers a waiting change, and an install sets up or removes nestbox itself. `nestbox inbox mark` runs anywhere too. With `actions.unattended` on, programs of the host may restart a folder, update and back up without a terminal. nestbox runs as two background processes: the keeper, which starts the folders' services and keeps them running, and the warden, which answers commands and tools and does the rest of the work.

## backup

Backups of sessions and folders.

### `nestbox backup`

Show the backup state: the destination, the schedule, the retention and the last run.

A backup holds the transcripts of the folders' sessions and Claude Code's memory files, not the files of your projects. It runs daily at `backup.schedule` once `backup.destination` names a folder; a run missed while the host was off is made up for. `folder.backup.exclude` leaves a folder out, `entry.backup.exclude` the entry.

A run copies what changed and refers to earlier runs for the rest, so leave the run folders to nestbox: it deletes the old ones itself.

Kind: query.

```console
# See where backups go, when the next one runs and how the last one went.
$ nestbox backup
```

### `nestbox backup run`

Run a backup now, without confirmation; nestbox backup shows its result.

While a new nestbox is on trial or being switched to, the backup begins once that has ended.

Kind: action.

```console
# Back up now, outside the daily schedule.
$ nestbox backup run
```

### `nestbox backup restore <address-or-id> | --folder <name> [--to <path>]`

Restore a session, or with --folder a folder, from the backups after confirmation; files in the way keep their content under their name with .pre-restore-\<time> added, never overwritten.

The newest intact copy of each file is used, and the question says how many files are written and names those that are replaced, ten of them at most. One that changes before the yes is not written over: nothing is restored then. A session in progress is not restored in place; use `--to` for it.

`nestbox changes revert` does not undo a restore; the renamed files are the way back.

Kind: change.

| Option | Does |
| --- | --- |
| `--folder <name>` | restore this folder's sessions and memory |
| `--to <path>` | restore under this absolute path instead of the original place |

```console
# Put one session's transcript back in its original place.
$ nestbox backup restore notes/3

# Write a folder's sessions and memory under another path and leave the originals alone.
$ nestbox backup restore --folder notes --to ~/restored
```

## blocked

Content kept of inputs nestbox refused.

### `nestbox blocked [--since <time>] [--until <time>]`

List the kept blocked items, newest first, without their content; 50 unless --limit says otherwise.

When the inbox refuses a session's message, its text is kept here so that you can read it. REASON says why it was refused: `scope` (the sender may not write there), `rate`, `size`, `capacity` (the inbox is full), `target_unknown` or `source`.

Items are deleted after `blocked.retention`; before that the oldest go first once all of them together pass `blocked.total_mb`.

Kind: query.

A list with the columns ID, FROM, TO, TIME, REASON, SIZE; `-q` prints only the ids, one per line. It keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--since <time>` | only items from this time or this long ago |
| `--until <time>` | only items up to this time or this long ago |

```console
# List what was refused and kept.
$ nestbox blocked

# List at most ten items of the last seven days.
$ nestbox blocked --since 7d --limit 10
```

### `nestbox blocked read <id>`

Show one kept blocked item with its source, its text shown as data; the command needs a terminal of your own, and a session reads an item only through its tool, which asks you first.

Of an item larger than `blocked.max_entry_kb` only the start is kept.

Kind: read.

```console
# Read one item with its sender, its target and the reason it was refused.
$ nestbox blocked read blk-1a2b3c4d
```

### `nestbox blocked delete <id>`

Delete one kept blocked item after confirmation.

Kind: change.

```console
# Delete one item now instead of waiting for its retention to end.
$ nestbox blocked delete blk-1a2b3c4d
```

## changes

Changes to settings and folders, and their confirmation.

### `nestbox changes [--all]`

List the changes waiting for your answer; --all adds the others with their state, newest first.

A change waits here when it was asked for in an entry session, or when one of nestbox's settings files was edited by hand in a way that needs your confirmation. It expires after `changes.expiry`; one made by a hand edit stays until you answer it.

STATE is pending, applying, applied, failed, rejected, expired or superseded (a newer change of the same thing replaced it).

Kind: query.

A list with the columns ID, STATE, FOLDER, DESCRIPTION, FROM; `-q` prints only the ids, one per line. With `--all` it keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--all` | include the changes that are not pending |

```console
# List what waits for your answer.
$ nestbox changes
ID        STATE    FOLDER  DESCRIPTION                               FROM
chg-7K3M  pending  -       defaults.messaging.scope: host -> folder  entry/1
chg-P3QX  pending  web     folder.service.extra_flags: add --beta    entry/1

To answer one: nestbox changes confirm chg-7K3M, or to refuse it: nestbox changes reject chg-7K3M

# List the last 100 changes in every state.
$ nestbox changes --all --limit 100
```

### `nestbox changes show <id>`

Show one recorded change and its state.

Kind: query.

```console
# See what a change does, who asked for it, when it takes effect and its state.
$ nestbox changes show chg-7K3M
```

### `nestbox changes confirm <id>`

Show a pending change and confirm it when you answer yes.

Any answer but yes leaves the change pending; `nestbox changes reject` ends it.

Kind: confirm.

```console
# Read a pending change and apply it by answering y.
$ nestbox changes confirm chg-7K3M
Set defaults.messaging.scope to folder now for every folder without its own value (currently host).
Asked by entry/1 at 2026-12-16 20:57; expires 2026-12-17 20:57.
Continue? [y/N] y
defaults.messaging.scope is folder.
```

### `nestbox changes reject <id>`

Reject a pending change.

A confirmed change that keeps failing to apply is ended the same way: it is not tried again, and the steps already made stay.

Kind: confirm.

```console
# Turn a pending change down, so that nothing is applied.
$ nestbox changes reject chg-7K3M
```

### `nestbox changes revert <id>`

Undo a recorded change by restoring the previous version.

Settings, Claude Code settings, what was chosen for an extension, an extension's update while the version before is kept, expiries, enabling or disabling a folder and an earlier undoing can be undone. Adding or removing a folder or an extension, a restore and a deletion cannot: add or remove it again instead.

Undoing is a change of its own: it asks first where the original did, and is recorded with the id of the change it undoes. In an entry session Claude can propose it too, and it always asks you.

Kind: change.

```console
# Put back what an applied change replaced.
$ nestbox changes revert chg-7K3M
```

## claude

Claude Code in your own terminal.

### `nestbox claude [<argument>...]`

Open Claude Code in the current folder, in the version nestbox verified and with Remote Control on. The folder, or one above it, must be listed; nestbox add lists it.

Every argument goes to Claude Code as you type it, `--json` and `--plain` too. Only `--help` or `-h` as the first one is nestbox's own; `nestbox claude -- --help` shows Claude Code's.

`claude.remote_control` turns Remote Control off for these sessions. It is also left out with `-p` and for Claude Code's own commands, such as `mcp` and `doctor`.

`nestbox sessions` lists the session until you close it. It has nestbox's tools only while `plugin.by_hand` is on, and it does not keep the folder's service from restarting.

When Claude Code closes it names the command that goes on with the conversation, `claude --resume <id>`. Where nestbox's Claude Code is the only one, type `nestbox claude --resume <id>`.

While nestbox is not running the command still opens Claude Code, so you can use it to find out why.

Kind: action.

```console
# Open Claude Code in the current folder.
$ nestbox claude

# Go on with the folder's latest conversation.
$ nestbox claude --continue

# Run one of Claude Code's own commands.
$ nestbox claude mcp list
```

## diag

Timings and the report archive for a bug report.

### `nestbox diag perf [--since <time>] [--op <name>]`

Show, from the timing records of the logs, how often nestbox answered each kind of request, how often it failed, and the p50, p95, p99 and maximum time the answer took, the kind with the highest p95 first.

It reads the log files, so it works while nestbox is stopped and goes back as far as the logs are kept (`limits.log_retention`). A request is what a command, a tool or a hook asks nestbox; the time is nestbox's own, without the start of the program that asked. `--since` takes a duration such as `90m`, `48h` or `7d`, or a time such as `2026-12-12 14:00`.

Kind: query.

| Option | Does |
| --- | --- |
| `--since <time>` | only records from this time or this long ago |
| `--op <name>` | only this kind of request, as the first column names it, such as status_show |

```console
# See how fast nestbox answered its requests in the last day.
$ nestbox diag perf --since 24h
```

### `nestbox diag bundle`

Write one archive to the current folder for a bug report: the recent logs, the status, the versions, the events, the settings with secrets masked and the keeper's state.

The file is `nestbox-bundle-<time>.tar.gz`. Masked are the settings whose names hold a word such as token, password or secret, and the environment values in the keeper's state. The logs, the events and the status still hold folder names and paths, so look through the archive before you share it.

Kind: query.

```console
# Write the archive for a bug report into the current folder.
$ nestbox diag bundle
```

## events

Open events and the record of earlier ones.

### `nestbox events [--all]`

List the open events with their ids, newest first; --all adds the closed ones and the records.

An open event says what is wrong and what to do. Many close by themselves once the cause is gone; close the others with `nestbox events ack`. A record only tells what happened and needs nothing.

Kind: query.

A list with the columns ID, CODE, FOLDER, STATE, CREATED; `-q` prints only the ids, one per line. With `--all` it keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--all` | include closed events and records |

```console
# List what needs you now.
$ nestbox events
ID     CODE      FOLDER  STATE  CREATED
evt-1  disk_low  -       open   2026-12-16 20:57

disk_low: Free disk 9.4% (limit 10%): free some space.

When done: nestbox events ack evt-1

# List the last 100 events, closed ones and records included.
$ nestbox events --all --limit 100
```

### `nestbox events ack <id>`

Acknowledge an open event; it closes and the terminal is recorded as who acknowledged it.

For some events the acknowledgement is the answer: for `account_changed` it accepts the new account, and for `usage_read_spent` it lets the usage readings go on.

Kind: action.

```console
# Close an event you have dealt with.
$ nestbox events ack evt-1
```

## extensions

Extensions: programs of their own that add commands to nestbox.

### `nestbox api send --text <text> [--title <title>] [--to <target>] [--reply-to <id>] [--source-msg-id <own-id>] [--label <label>] [--expires-at <time>] [--handling data] [--from <address>] [--sender <json>] [--group <name>] [--extension <name>] [--id <own-id>] [--expires <time>] [--person <json>]`

Send a message into the inbox as an installed extension whose manifest has messages. It is run by the extension's program or a script of yours, as your user, and needs no terminal.

The message goes to a folder you chose for the extension when you added it, or to a session of one; without `--to` it belongs to no folder, and `defaults.deliver` is looked at for it. A delivery item of the user's says whether, when and into which session it comes; otherwise it waits in the inbox. With `-` as its text, `--text` reads the text from standard input; without options one JSON object with the same fields is read from it. All tries of one command send one message, also where an answer was lost.

An inbox extension, one whose manifest has inbox, brings in the message of one of its targets with `--from`, the target's address, and where known `--sender`, a JSON object with title, account_id, mail, device, host and sent_at, and `--group`. With `--reply-to` it is that target's answer to a message sent to it from this host.

An extension of interface 1 names itself with `--from`, its own id of the message with `--id`, the end of its validity with `--expires`, and the person who wrote it with `--person`, a JSON object with name and where known the fields of `--sender`; these do not go with the options of interface 2. In a program that nestbox runs for an extension the name may be left out.

The exit code is 0 when the message was taken, 2 for a usage error, 3 when it was refused, and 7 when it can be sent again later: nestbox is restarting, the extension sent too many messages in a minute, or the inbox is full.

Kind: query.

| Option | Does |
| --- | --- |
| `--text <text>` | the message's text; - reads it from standard input |
| `--title <title>` | a few words by which you know the message again, one line of at most 100 characters |
| `--to <target>` | a folder chosen for the extension, or a session of one; without it the message belongs to no folder |
| `--reply-to <id>` | the message this answers, sent to the extension or to one of its targets |
| `--source-msg-id <own-id>` | the extension's own id of the message; one id is taken once |
| `--label <label>` | a label, for delivery items; it may be given more than once |
| `--expires-at <time>` | when it expires unhandled: a time, or a duration from now |
| `--handling <data>` | this message is information only, whatever you chose for the extension's messages |
| `--from <address>` | an inbox extension's only: whose message it brings in, such as person:amy; for interface 1 the extension that sends |
| `--sender <json>` | an inbox extension's only: more about who wrote it |
| `--group <name>` | an inbox extension's only: the group it was sent to |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |
| `--id <own-id>` | source-msg-id for an extension of interface 1 |
| `--expires <time>` | expires-at for an extension of interface 1 |
| `--person <json>` | for an inbox extension of interface 1: the person elsewhere who wrote it, as JSON with name required |

```console
# Send a message that belongs to no folder.
$ nestbox api send --extension nightly --text "Backup failed: the disk is full"

# Send to the folder notes, once for this id, valid for two days.
$ nestbox api send --extension nightly --to notes --source-msg-id run-41 --expires-at 2d --text "Backup done"
```

### `nestbox api people [--from <extension>]`

Register the people an inbox extension carries messages to, read from standard input as one JSON object with people, a list of each one's name, title and folders, the whole list in place of the earlier one. Run by the extension's program.

A name has letters, digits, dots, underscores and hyphens, at most 64 characters; title and folders may be left out. Sessions write to `person:<name>`, or `person:<name>/<folder>`, and `nestbox inbox targets` lists them.

The exit code is 0 when the list was taken, 2 when one entry is wrong (the list is refused whole, naming it), 3 when the extension is no inbox extension, and 7 when it can be sent again later.

Kind: query.

| Option | Does |
| --- | --- |
| `--from <extension>` | the inbox extension, by the name it is installed under |

```console
# Register the people the inbox extension relay reaches, read as JSON from standard input, such as {"people": [{"name": "amy", "title": "Amy", "folders": ["notes"]}]}.
$ nestbox api people --from relay
```

### `nestbox api progress --message-id <id> --state <state> [--note <text>] [--extension <name>] [--id <id>] [--from <extension>]`

Say how far a message has come that an inbox extension carries to a person or another target of its own: held, delivered, read, answered or failed, in any order, the last kept. Run by the extension's program.

An extension of interface 2 gives `--message-id`, and `--extension` unless nestbox runs it; without options one JSON object with message_id, state and note is read from standard input, and the answer is that of the other requests, with --json the envelope `answer`. It has the state unclaimed too. One of interface 1 gives `--id` and `--from`, and has the state done.

The sending session sees it with the tool inbox_sent_status, and `nestbox inbox read` and the JSON of `nestbox inbox` give it as remote; it is never brought into a conversation. `--note` is one line, cut at 300 characters.

The exit code is 0 when it was kept, 2 for a usage error or a state outside the list, 3 when the message was not handed to this extension, and 7 when it can be sent again later.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <id>` | the message, by the id of its item |
| `--id <id>` | the same for an extension of interface 1 |
| `--state <state>` | held, delivered, unclaimed, read, answered or failed; for interface 1 done, and not unclaimed |
| `--note <text>` | one line said with it |
| `--extension <name>` | the inbox extension, by the name it is installed under |
| `--from <extension>` | the same for an extension of interface 1 |

```console
# Say that a message the extension relay carries has reached the person.
$ nestbox api progress --extension relay --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --state delivered
```

### `nestbox api status-of [--message-id <id>] [--source-msg-id <own-id>] [--extension <name>]`

Say how a message stands that the extension sent or brought in, by its id or by the extension's own id of it: unread, unclaimed and why, read, expired or failed, what nestbox does next with it, and the answer to it.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message, by its id |
| `--source-msg-id <source-msg-id>` | or by the id that the extension gave it; one of the two is given |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Say how the message stands that was sent with this id of the extension's own.
$ nestbox api status-of --extension nightly --source-msg-id run-41
```

### `nestbox api inbox-list [--state <state>] [--from <sender>] [--all] [--since <time>] [--until <time>] [--limit <n>] [--extension <name>]`

List the messages that are for the extension or one of its targets: the unread and the failed ones, the oldest first.

With `--all` the ended ones too, the newest first. Without options nothing is read from standard input.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--state <unread\|read\|answered\|expired\|failed>` | only those in this state; without it the unread and the failed ones |
| `--from <from>` | only those of this sender, a folder's short name or a session's address |
| `--all` | the ended ones too |
| `--since <since>` | only those from then on |
| `--until <until>` | only those up to then |
| `--limit <limit>` | how many at most, the newest; 0 for all |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# List what waits for the extension notes.
$ nestbox api inbox-list --extension notes
```

### `nestbox api inbox-read --message-id <id> [--extension <name>]`

Give one message for the extension whole. It changes nothing of the message.

It is a message whose receiver the extension is, or one of its targets; any other is not found.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message, by its id |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Read one message for the extension notes.
$ nestbox api inbox-read --extension notes --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y
```

### `nestbox api inbox-claim --message-id <id> [--extension <name>]`

Take a message for the extension, which is then not handed over to it, and give it whole.

It is a message whose receiver the extension is, or one of its targets; any other is not found.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message, by its id |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Take one message, so that no program is run for it.
$ nestbox api inbox-claim --extension notes --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y
```

### `nestbox api inbox-mark --message-id <id> --state <read|unread> [--extension <name>]`

Mark a message for the extension: `read`, it is not handed over; `unread`, it is handed over again.

It is a message whose receiver the extension is, or one of its targets; any other is not found.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message, by its id |
| `--state <read\|unread>` | read: it is not handed over; unread: it is handed over again |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Have one message handed over again.
$ nestbox api inbox-mark --extension notes --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --state unread
```

### `nestbox api inbox-reassign --message-id <id> --to <target> [--extension <name>]`

Give a message for the extension to a folder that it may send to, or to a session there.

It is a message whose receiver the extension is, or one of its targets; any other is not found.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message, by its id |
| `--to <to>` | the new receiver, one that the extension may send to |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Give one message to the folder docs.
$ nestbox api inbox-reassign --extension notes --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --to docs
```

### `nestbox api inbox-reply --message-id <id> --text <text> [--title <title>] [--extension <name>]`

Answer a message for the extension. The answer goes where the message came from.

It is a message whose receiver the extension is, or one of its targets; any other is not found.

With `-` as its text, `--text` reads the text from standard input.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--message-id <message-id>` | the message it answers, by its id |
| `--title <title>` | as in send |
| `--text <text>` | the answer |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Answer one message.
$ nestbox api inbox-reply --extension notes --message-id msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y --text "It is noted."
```

### `nestbox api config [--extension <name>]`

Give an extension's program what you chose for the extension, its settings among them, and the targets it registered. Of a secret setting it says only whether it has a value.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Give a script the settings of the extension notes.
$ nestbox api config --extension notes --json
```

### `nestbox api targets --scheme <scheme> --targets <json> [--extension <name>]`

Register for an inbox extension whom or what sessions can write to through it: the whole list of one scheme of its manifest, in place of the one before.

A name has letters and digits of any script, dots, underscores and hyphens, at most 64 characters. One that is wrong or there twice is left out and named in the answer; the others are registered. Without options one JSON object with scheme and targets is read from standard input.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--scheme <scheme>` | one of the manifest's inbox.schemes |
| `--targets <json>` | every target of the scheme; the list replaces the one before, and an empty one takes all of them out |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Register one person for the inbox extension relay, who can be written to as person:amy.
$ nestbox api targets --extension relay --scheme person --targets '[{"name": "amy", "title": "Amy"}]'
```

### `nestbox api poll [--wait <duration>] [--limit <number>] [--extension <name>]`

Give an extension's program the items of the entries of its manifest that have no run, in the order in which they arrived: messages, replies and new states of its own messages. Without `wait` it answers at once, also with none.

Say with `nestbox api ack` what became of each; one that was not acknowledged is given again to whoever asks next. Two that ask at the same time are not given the same. After a `later` nothing that came after that item is given until it was taken.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--wait <wait>` | how long to wait for an item when there is none, at most 2 minutes; without it not at all |
| `--limit <limit>` | how many items at most, 1 without it and 32 at the most |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Give a script the oldest item that waits for the extension notes, if there is one.
$ nestbox api poll --extension notes --json

# Give it up to ten, and wait up to two minutes for the first.
$ nestbox api poll --extension notes --wait 2m --limit 10 --json
```

### `nestbox api ack --id <id> --outcome <done|later|failed> [--reason <text>] [--extension <name>]`

Say for an extension what became of an item or the report it was handed: `done`, it was taken; `later`, it is to be handed over again later; `failed`, it cannot be done. An item that failed is handed over once more, a report is made anew and tried again. The first word counts.

A program that nestbox runs says the same by its exit code; this is for one that knows before it ends, and for one that asked with `nestbox api poll`. Once a program that nestbox ran has ended nothing waits for a word any more, and it is refused. Without options one JSON object with id, outcome and reason is read from standard input.

The answer is printed in words, and with --json as the envelope `answer`, a refusal too. The exit code is 0 when the request was done, 2 when a field or an option is wrong, 7 when it can be made again later, also when nestbox did not answer for a minute, and 3 for any other refusal. It needs no terminal; it is for an extension of interface 2.

Kind: query.

| Option | Does |
| --- | --- |
| `--id <id>` | the id of what it is about |
| `--outcome <done\|later\|failed>` | done: it was taken; later: not now, hand it over again; failed: it cannot be done |
| `--reason <reason>` | why not, for the user: one line, cut at 300 characters |
| `--extension <name>` | the extension, by the name it is installed under; a program that nestbox runs for it need not say it |

```console
# Say that the item with this id was taken.
$ nestbox api ack --extension notes --id msg-01KD4T7M9Q2W5X8Z3B6C1F0G4H --outcome done

# Say that the report with this id was taken.
$ nestbox api ack --extension mail --id rep-3f9a1c77d2e04b5a61c2d3e4 --outcome done

# Have it handed over again later, and say why.
$ nestbox api ack --extension mail --id rep-3f9a1c77d2e04b5a61c2d3e4 --outcome later --reason "the server does not answer"
```

### `nestbox extensions [-v]`

List the installed extensions: programs of their own that add commands, run as nestbox \<name> \<command>. nestbox help \<name> shows the commands of one.

The state is `problem` when none of its commands can run (its folder or a program it needs is missing, its manifest cannot be read, a setting has no value), when its background service ended 3 times in a row within 10 minutes of its start or does not answer nestbox or writes to it without a pause, when the extension itself says that it does not work, when a message or a report was not taken, or when a command is turned off because it needs a newer nestbox. All but the first hold up nothing else. The reason is the first of these that holds.

The service column is `running`, `starting`, `exited` or `backoff` (it ended by itself and is started again), `stopped`, `off` (you turned it off or refused it), `held` (the folder it runs in gained it, and `nestbox extensions update` asks you about it), or `-` for an extension without a background service. A background service starts with nestbox and is started again whenever it ends.

An extension with a health check is asked first how it stands, at most once a minute, unless you chose an interval for that. This waits at most 5 seconds, then the last answer is shown.

Kind: query.

A list with the columns NAME, VERSION, STATE, SERVICE, REASON, DESCRIPTION; `-q` prints only the names, one per line.

| Option | Does |
| --- | --- |
| `-v, --verbose` | add what each extension said of how it stands, and each background service's last lines, or how it last ended |

```console
# List the installed extensions and whether each can be used.
$ nestbox extensions

# Add what each extension said of how it stands, and for each background service since when it runs and its last lines, or how it last ended.
$ nestbox extensions -v
```

### `nestbox extensions add <source> [--as <name>]`

Add an extension: show what it is, what it runs and what it needs, then a menu of its settings and of what Claude may run, with their defaults; Enter on its Add row adds it as shown. Nothing is written before. One added from a folder runs there, so a change takes effect at once; one added from an address is fetched with git at its highest version tag (v1.2.0); a name alone is one that nestbox extensions available lists.

An extension runs as your user and is not checked by nestbox beyond its manifest: add only what you trust. Claude can always run its queries, and its actions in every conversation unless you choose no, or only some folders, in the menu. It needs a terminal of your own; one that cannot show the menu asks one yes or no with the defaults.

An extension that prepares an environment does so after your yes, and what that prints is shown as it comes; it is also in the file that `nestbox changes show` names. Ctrl+C ends the preparation and adds nothing; a terminal that is closed leaves it to nestbox. In an entry session Claude can propose an extension too, and asks you before anything of it is run.

Kind: change.

| Option | Does |
| --- | --- |
| `--as <name>` | the name its commands start with, instead of its own |

```console
# Add the extension in the folder notes.
$ nestbox extensions add ./notes

# Add it under another name, beside the first one.
$ nestbox extensions add ./notes --as work-notes

# Add the latest version of an extension from its repository.
$ nestbox extensions add https://github.com/someone/nestbox-weather
```

### `nestbox extensions available`

List the extensions this version of nestbox adds by name, each with what it is for. The list only points to each one's own repository; any other extension is added by its address or its folder.

Kind: query.

A list with the columns NAME, DESCRIPTION; `-q` prints only the names, one per line.

```console
# List the extensions that nestbox extensions add takes by name.
$ nestbox extensions available
```

### `nestbox extensions update [<name>] [--back]`

Fetch the highest version tag of an extension added from an address and switch to it when it passes the check; settings and what Claude may run carry over, and the menu asks only for what is new. The data is copied first, so --back returns the previous version with its data as it was; the newer version's data is then the copy, which the next update replaces. One added from a folder runs in place: what is new in its folder is asked about, and its environment is prepared again. It needs a terminal of your own.

The background service is stopped before the data is copied or swapped, and started again after. A command of the extension waits for that some seconds at most; when the service, or a command that runs, does not end, the version in use stays.

An update is a change, listed by `nestbox changes --all`, and `nestbox changes revert` takes it back while the version before is kept. In an entry session Claude can propose one too, and asks you.

Kind: change.

| Option | Does |
| --- | --- |
| `--back` | with an extension's name: go back to the version before the last update, with its data as it was then |

```console
# Update every extension added from an address.
$ nestbox extensions update

# Take notes back to its version before the last update.
$ nestbox extensions update notes --back
```

### `nestbox extensions set <name>`

Show the menu of an extension's settings and of what Claude may run, with their present values; Enter on its Save row keeps the changes. A folder changed there does not move the files already in the old one. It needs a terminal of your own.

For an extension with a background service the menu has the row `Runs its background service`: `no` stops it and keeps it stopped, across restarts and updates, until `yes`. Saving the menu restarts a service that runs, but for one that takes the change while it runs.

What is saved is one change, listed by `nestbox changes --all`; `nestbox changes revert` puts the choices before back, but for a secret setting, of which no former value is kept. In an entry session Claude can propose such a change too, and asks you; a secret setting is given here alone.

Kind: change.

```console
# Change the settings of notes in a menu.
$ nestbox extensions set notes
```

### `nestbox extensions remove <name>`

Remove an extension after a yes or no: its commands, settings and what Claude may run go. The data nestbox keeps for it stays and is used again when it is added under the same name, but not the copy of it from before its last update; a folder it runs in is not touched. Its background service is stopped.

The removal is listed by `nestbox changes --all`. In an entry session Claude can propose one too, and asks you.

Kind: change.

```console
# Remove notes.
$ nestbox extensions remove notes
```

### `nestbox extensions check <path>`

Check the extension in a folder: its nestbox-extension.json, the files its commands run and what it needs of this host. Nothing of it is run or installed. The exit code is 1 when it cannot be installed.

A command that uses something this version of nestbox does not know is turned off with a warning, and the rest can be installed. An unknown field anywhere else is a problem, but in a capability that the manifest names in `optional`: that capability is passed over, and named. With --json the answer has `ok`, `problems`, `warnings` and `skipped`, the capabilities passed over.

Kind: query.

```console
# Check the extension in the folder notes.
$ nestbox extensions check ./notes
```

### `nestbox report [--since <time>]`

Show the report of this host as an extension that asks for it is given it, and which extensions get it. Nothing is sent.

The report holds this host's name, your user name, your accounts with e-mail address, organisation and plan, their usage, the tokens used by hour, account and model, and each folder's days. It holds nothing of your conversations. `report.tokens` turns the count of the tokens off, `nestbox extensions set` the report of one extension.

COST USD is an estimate of what the tokens would cost at the API's present prices, as Claude Code keeps them; it is no bill. It reads - where the price of a call is not known.

Kind: query.

| Option | Does |
| --- | --- |
| `--since <time>` | from this time or this long ago on; a day without it |

```console
# See what an extension with a report would be given now.
$ nestbox report

# Write the report of the last seven days as JSON.
$ nestbox report --since 7d --json
```

### `nestbox report send <extension> [--since <time>]`

Give an extension the report of a period once, for a receiver that lost what it had or to try an extension out.

The reports by the interval go on as they were. It is refused for an extension whose report is off.

The tokens are counted from the transcripts that are still there. Claude Code deletes old ones, after 30 days by default, so an older period can come back smaller than it was, and the receiver then keeps the smaller figures.

Kind: action.

| Option | Does |
| --- | --- |
| `--since <time>` | from this time or this long ago on; a day without it |

```console
# Give the extension ship the last three days again.
$ nestbox report send ship --since 3d
```

## folders

The listed folders: add, remove, enable, disable, restart and expire them, and their daily record.

### `nestbox folders`

List the host entry and each listed folder with its path, whether it is enabled, its expiry and its delivery list.

This is the list as you set it up; whether a folder's service is online is in `nestbox status`.

Kind: query.

A list with the columns FOLDER, PATH, STATE, EXPIRES, ON EXPIRY, DELIVER; `-q` prints only the folders, one per line.

```console
# List every folder with its path, state and expiry.
$ nestbox folders

# Print only the names, for a script.
$ nestbox folders -q
```

### `nestbox add <path> [--name <name>] [--expires <time> --expire-action <action>] [--yes]`

Add a folder to the list; its service starts and comes online.

Without `--name` the name comes from the folder's: lowercase letters, digits and hyphens, at most 24 characters, with `-2`, `-3` and so on when it is taken. The name of a removed folder is never given again, and a name cannot be changed later.

Adding trusts the folder, or the whole git repository it belongs to, except git repositories nested in it: sessions there can read, edit and run files, and its hooks, MCP servers, permission rules and helper commands apply without asking. With `--yes` the command does not ask, and the change records that; it needs a terminal of your own all the same, which stops accidents, not a session that poses as you.

The command waits up to `folders.add_wait` for the service to come online; if that takes longer, the folder stays on the list and nestbox keeps trying.

Kind: change.

| Option | Does |
| --- | --- |
| `--name <name>` | the name to use instead of the folder's own |
| `--expires <time>` | when the folder expires: a time in the host's zone, such as 2026-12-31 18:00, or a duration from now, such as 30d |
| `--expire-action <action>` | what happens at expiry: disable or remove |
| `--yes` | add without the question; what is added and trusted is shown all the same |

```console
# List a folder under its own name.
$ nestbox add ~/git/journal
Add ~/git/journal as journal, start its service and trust everything under it.

Trust: the folder and everything under it, except git repositories nested in it. Sessions there can
  read, edit and run files; its hooks, MCP servers, permission rules and helper commands apply
  without asking
Continue? [y/N] y
journal is online in the Claude app: Code, Devices, this computer, journal.

# List a folder under a name you choose and disable it after 30 days.
$ nestbox add ~/git/site --name web --expires 30d --expire-action disable

# Add a folder without the question, as a setup script in a terminal does.
$ nestbox add ~/git/journal --yes
```

### `nestbox disable <name> [--now]`

Disable a folder: its service stops once the folder is idle, or at once with --now.

The folder keeps its name and its settings. If it stays busy for more than four minutes, the command ends and the folder is disabled later, once it is idle.

The folder's old sessions stay, but after about four hours without the service they cannot be continued.

Kind: change.

| Option | Does |
| --- | --- |
| `--now` | stop at once, not when the folder is idle |

```console
# Stop a folder's service once the folder is idle.
$ nestbox disable journal
Disable journal (its service stops when it is idle)? [y/N] y
journal is disabled.

# Stop it at once, in the middle of a turn if need be.
$ nestbox disable journal --now
```

### `nestbox enable <name>`

Enable a disabled folder: its service starts again.

The command waits up to `folders.add_wait` for the service to come online. An expiry that has passed is cleared.

Kind: change.

```console
# Start a disabled folder's service again.
$ nestbox enable journal
Enable journal and start its service now? [y/N] y
journal is online.
```

### `nestbox remove <name> [--now]`

Remove a folder from the list: its service stops once the folder is idle, or at once with --now; its files on disk stay.

The folder's sessions stay in the Claude app until you archive them there. The trust nestbox wrote for the folder is taken back unless another listed folder uses it. The name is never given to another folder.

Kind: change.

| Option | Does |
| --- | --- |
| `--now` | stop at once, not when the folder is idle |

```console
# Take a folder off the list once it is idle.
$ nestbox remove journal
Remove journal from the list when it is idle; nothing on disk is deleted.

Trust: taken back
Continue? [y/N] y
journal is removed.

# Take it off at once, in the middle of a turn if need be.
$ nestbox remove journal --now
```

### `nestbox expire <name> [<time> <action>] [--cancel]`

Set or change a folder's expiry, or cancel it.

When the time has come and the folder is idle, it is disabled or removed without asking again; nothing on disk is deleted. A length of time is written in minutes, hours, days or weeks: `90m`, `12h`, `30d`, `2w`.

Kind: change.

| Option | Does |
| --- | --- |
| `--cancel` | cancel the expiry |

```console
# Disable a folder in 30 days.
$ nestbox expire journal 30d disable

# Take a folder off the list at a set time, in the host's time zone.
$ nestbox expire journal "2026-12-31 18:00" remove

# Cancel the expiry.
$ nestbox expire journal --cancel
```

### `nestbox restart <name> | --all [--now]`

Restart a folder's service once the folder is idle, or at once with --now; --all first restarts nestbox's background process (the warden), which stops no service, then every enabled folder's service.

The command does not wait: for a busy folder the restart follows later by itself. A disabled folder is not restarted; enable it instead.

Kind: action.

| Option | Does |
| --- | --- |
| `--all` | restart nestbox's background process, then every enabled folder's service |
| `--now` | restart at once, not when the folder is idle |

```console
# Restart a folder's service once the folder is idle.
$ nestbox restart journal
journal is restarting.

# Restart it at once, in the middle of a turn if need be.
$ nestbox restart journal --now

# Restart nestbox's background process, then every folder once it is idle.
$ nestbox restart --all
```

### `nestbox folders history [--folder <name>] [--since <time>] [--until <time>]`

List the daily record per folder, newest first; 50 rows unless --limit says otherwise.

UNPLANNED counts the restarts after the service ended by itself or could not be reached, but not those while Claude Code refused the folder for some minutes, as it does after a change of how the service starts. OFFLINE is the time the folder was not online; UNOBSERVED is the time nestbox or the host was not running, or the record was off, counted apart from it.

A day is kept for `folders.history_retention`, and `folders.history` turns the record off.

Kind: query.

A list with the columns DAY, FOLDER, RESTARTS, UNPLANNED, OFFLINE, UNOBSERVED, VERSIONS; `-q` prints only the folders, one per line. It keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--folder <name>` | only this folder |
| `--since <time>` | only days from this time or this long ago |
| `--until <time>` | only days up to this time or this long ago |

```console
# See how a folder did in the last seven days.
$ nestbox folders history --folder journal --since 7d

# List every day since a date, for every folder.
$ nestbox folders history --since 2026-12-01 --limit 0
```

### `nestbox folders states [--folder <name>] [--since <time>] [--until <time>]`

List when each folder came online, went offline or changed otherwise, newest first; 50 rows unless --limit says otherwise.

Each row is a stretch of one folder in one state, up to the folder's next row; UNTIL is empty for the state now. STATE is as `nestbox status` shows it, or `unobserved` while the host or nestbox was not running for more than three minutes or the record was off, or `removed` once the folder was taken off the list.

The record is kept with the daily one: for `folders.history_retention`, and while `folders.history` is on.

Kind: query.

A list with the columns FROM, UNTIL, FOLDER, STATE, REASON; `-q` prints only the folders, one per line. It keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--folder <name>` | only this folder |
| `--since <time>` | only states that lasted into this time or this long ago |
| `--until <time>` | only states that began up to this time or this long ago |

```console
# See when a folder was offline in the last seven days, and why.
$ nestbox folders states --folder journal --since 7d

# Give a program every change since a date.
$ nestbox folders states --since 2026-12-01 --limit 0 --json
```

## inbox

The host's inbox: messages for its folders and sessions.

### `nestbox inbox [--folder <name>] [--state <state>] [--unclaimed] [--from <sender>] [--all] [--since <time>] [--until <time>]`

List the inbox's unread and failed messages; --all adds the ended ones, newest first.

A session can write to a folder or to another session on the same host. The message waits here, on disk, until a session is given it or you mark it. STATE is `unread`, `read` once a session was given it, and `answered` once it was answered; `unclaimed` is an unread one that no session gets by itself, for one of these reasons: no session is certain for it, its session is archived, you put it off at the question, its turn ended early, its session did not say that it got it, or no new session could be opened; or one that has waited for longer than `inbox.unread_warn_after`. SESSION is the one that has it or that it is for. TEXT holds its title, where its sender gave it one, and its first words; `nestbox inbox read` shows all of it.

NEXT says what nestbox does next with a message that waits, by the delivery list of its folder (`folder.deliver`): `next turn`, it comes in when you next speak in its session; `now`, as soon as its session can take it; `at` with a time, then; `ask`, you are asked about it once its session is idle; `new session`, a new session opens for it, once fewer than `inbox.new_sessions` are at work; `expires`, its validity ends before that; `queued` and `retry` with a time, it is handed to an extension's program. For a message that nobody has it says why instead: `needs session`, `session gone`, `put off`, `broken off`, `maybe received` or `open failed`. A line below the list says what to do for each such word, and for `your answer`, `when open`, `other account`, `needs restart`, `kept out` and `manual`. A message an extension could not take is `failed` and stays in the list until you mark it; marked `unread` it is tried again.

Read, expired and failed messages are deleted after `inbox.finished_retention`.

Kind: query.

A list with the columns ID, STATE, NEXT, FROM, TO, RECEIVED, SESSION, TEXT; `-q` prints only the ids, one per line. With `--all` it keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--folder <name>` | only messages for this folder and its sessions |
| `--state <state>` | only messages in this state, as the list shows it: unread, unclaimed, read, answered, expired or failed |
| `--unclaimed` | only messages that nobody has |
| `--from <sender>` | only messages of this sender: a session's address, a folder, extension:\<name> or person:\<name> |
| `--all` | include read and expired messages |
| `--since <time>` | only messages received from this time or this long ago |
| `--until <time>` | only messages received up to this time or this long ago |

```console
# List the messages that wait or failed.
$ nestbox inbox

# List a folder's messages that nobody has.
$ nestbox inbox --folder notes --unclaimed

# List at most 100 messages, ended ones included.
$ nestbox inbox --all --limit 100
```

### `nestbox inbox read <id>`

Show one message in full, with its state and history; reading it here changes nothing.

Kind: query.

```console
# Read one message in full.
$ nestbox inbox read msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y
```

### `nestbox inbox mark <id> <state>`

Mark a message read or unread.

A message that has expired cannot be marked, only deleted.

Kind: action.

```console
# Close a message you have dealt with yourself.
$ nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y read

# Have a message wait again, as if it had just arrived.
$ nestbox inbox mark msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y unread
```

### `nestbox inbox delete <id>`

Delete a message from the inbox after confirmation.

Kind: change.

```console
# Delete a message for good.
$ nestbox inbox delete msg-01JF5Z8Q3V7M2K4N6P8R0T2W4Y
```

### `nestbox inbox targets`

List whom a session can write to: this host's folders, then the targets that extensions registered.

An inbox extension carries messages to targets of its own, such as people elsewhere: a session writes to the address in TARGET. A name that two extensions registered is written with the one that is meant, `person:<name>@<extension>`. Without one installed only the folders are listed.

Kind: query.

A list with the columns TARGET, VIA, TITLE; `-q` prints only the targets, one per line.

```console
# List this host's folders and the targets that extensions registered.
$ nestbox inbox targets
```

## install

Setting up and removing nestbox on this host.

### `nestbox install [--entry <path>] [--version <X.Y.Z>]`

Set up nestbox on this host: place the program, download and verify Claude Code, check the login and register the system service. It asks nothing but the login, and, when the folder given by --entry already has a CLAUDE.md, whether to overwrite it with the entry's own text (default no). The entry's place changes only by nestbox uninstall and a new install. Steps already done are skipped, so it can be run again. Optional afterwards: nestbox autostart on (start at boot on macOS), nestbox settings set --claude user autoUpdatesChannel stable (Claude Code's stable channel) and nestbox settings set plugin.by_hand on (nestbox's tools in Claude Code sessions you open yourself).

The entry is nestbox's own folder: in its sessions in the Claude app you ask for folders and settings to be changed. If the folder of the `nestbox` command is not on your PATH, install says whether a new terminal (on Linux, a new log-in) finds it, or which line to add to which startup file.

Ctrl+C ends install, and the next one goes on from there. Once a change of version has begun to stop or convert something, it goes on by itself and install says so. While install waits for the login, or for a service to come online, Ctrl+C ends that wait alone.

With an earlier version than the one in place, --version goes back to it. Where that version does not read the stored data, the newest saved copy that it reads takes the data's place. If anything is lost by it, or an extension does not run there, install lists it and asks first (default no); without a terminal it lists it and changes nothing.

Kind: install.

| Option | Does |
| --- | --- |
| `--entry <path>` | the absolute path of the entry's working folder, instead of nestbox-entry beside the data location; given only at install |
| `--version <X.Y.Z>` | fetch this release from GitHub, verify it and install it, instead of the program that runs |

```console
# Set up nestbox on this host.
$ nestbox install
Downloading Claude Code 2.1.345...
nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry.
Next: nestbox add <path>

# Use a folder of your own for the entry and keep the CLAUDE.md it has.
$ nestbox install --entry /work/nestbox-entry
/work/nestbox-entry is not empty.
Overwrite /work/nestbox-entry/CLAUDE.md with nestbox's entry text? [y/N] n
Kept your CLAUDE.md; the entry runs without nestbox's text.
Downloading Claude Code 2.1.345...
nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry.
Next: nestbox add <path>

# Install the release 0.5.1.
$ nestbox install --version 0.5.1
```

### `nestbox autostart on`

Start nestbox at boot on macOS: install the system service that starts it before anyone logs in; it asks for the administrator password. Elsewhere start at boot comes with the system service and nothing changes; on Linux, where your account may not run services without a login, it names the command to run.

On a Mac with an encrypted disk and no automatic login, someone must still unlock it after a reboot before nestbox can run.

Kind: install.

```console
# Start the folders after a reboot before anyone logs in.
$ nestbox autostart on
```

### `nestbox autostart off`

Stop starting nestbox at boot on macOS: remove the system service; it asks for the administrator password.

Kind: install.

```console
# Stop starting nestbox at boot.
$ nestbox autostart off
```

### `nestbox uninstall [--purge]`

Remove nestbox from this host: stop every service, remove its system service and the link to the nestbox command, and take back the Remote Control consent and the entry folder's trust where nestbox wrote them; its records, settings, inbox and extensions stay, and --purge also deletes them (the data location) and the entry's working folder. It lists what it will do and asks yes or no (default no); the login is not touched.

Your folders, their trust and your Claude Code settings stay in both cases.

Once you said yes, uninstall waits for an update that is under way, and first settles one that was cut off, so that the data that stays is whole. Where the update does not get on, for at least 20 minutes in one stage, uninstall removes nothing and names the log to read; the exit code is then 4. With --purge an update never holds it up: it waits at most 2 minutes, then stops everything and deletes the data. Where the update ends meanwhile and another version runs then, uninstall removes nothing, with --purge too, and says to run it again.

Where the data location is a link, or a folder in it, its database or a settings file is one that leads out of it, --purge deletes only the link: what is at the place it leads to stays, nestbox's data too, and uninstall names that place.

Kind: install.

| Option | Does |
| --- | --- |
| `--purge` | also delete the data location and the entry's working folder (a folder nestbox did not create, or one given by --entry that holds something of yours, stays, without nestbox's CLAUDE.md) |

```console
# Remove nestbox and keep its data.
$ nestbox uninstall
Uninstall nestbox: stops 2 services and removes the nestbox command and its system service.
Kept: your data (~/Library/Application Support/nestbox), the folders' trust, Claude Code settings.
Continue? [y/N] y
nestbox is uninstalled. Your data is kept. To delete it, run: ~/Library/Application\ Support/nestbox/bin/nestbox uninstall --purge

# Remove nestbox together with its data and the entry's folder.
$ nestbox uninstall --purge
```

## login

The login the services use.

### `nestbox login`

Show the login nestbox's services use: its state, its account and the window in which it ends.

An event reminds you before the end, on the days `login.remind_days` lists.

Kind: query.

```console
# See whether the login is valid, whose it is and when it ends.
$ nestbox login
```

### `nestbox login renew`

Renew the login in this terminal: open the URL shown, log in, and paste the code at the prompt.

It works over SSH too: open the URL in a browser on any device. The code has to be given within 15 minutes; pressing Enter without one leaves the earlier login as it is. After a renewal each running service restarts once, when it is idle, to use the new login. A service of another account than the new login's is not restarted, and the renewal names its folder.

While a new nestbox is on trial or being switched to, the renewal begins once that has ended.

If the renewal fails, the earlier login is put back, except where the macOS keychain holds it: there it cannot be copied first.

Kind: action.

```console
# Log in again from this terminal.
$ nestbox login renew
```

## logs

The logs and the debug switch.

### `nestbox logs [--comp <name>] [--folder <name>] [--level <level>] [--since <time>] [--limit <n>] [--cid <id>] [--debug <selector> --for <duration>]`

Show the logs, one line for each record, oldest first, read from the files without the warden. --comp, --folder, --level (that level and above), --since (a duration back such as 2h, or a time) and --cid select records; without --since or --limit the newest 100 are shown, and timing records only with --comp. --debug turns debug records on for a component, folder:\<name> or * for the time given with --for, beside the log.debug setting.

`--since` takes a time, or a duration such as `90m`, `48h` or `7d`. `--debug` and `--for` go together and take no other option. The records of one request share a `cid`, so `--cid` follows a request through the logs.

Kind: query.

| Option | Does |
| --- | --- |
| `--comp <name>` | only this component |
| `--folder <name>` | only this folder |
| `--level <level>` | this level and above: debug, info, warn, error |
| `--since <time>` | records from a duration ago, or from a time |
| `--limit <n>` | the newest n records; 0 shows all; without it the newest 100, or all with --since |
| `--cid <id>` | records of one correlation id |
| `--debug <selector>` | turn debug records on for a component, folder:\<name> or * |
| `--for <duration>` | how long the debug switch stays on, such as 10m |

```console
# Show the newest 100 records.
$ nestbox logs

# Show the warnings and errors of the last two hours.
$ nestbox logs --level warn --since 2h

# Show a folder's records from a time on.
$ nestbox logs --folder notes --since "2026-12-12 14:00"

# Record a folder in more detail for ten minutes.
$ nestbox logs --debug folder:notes --for 10m
```

## sessions

Sessions of the services, current and earlier.

### `nestbox sessions [<address-or-id>] [--folder <name>] [--all] [--since <time>] [--until <time>] [--title <words>] [--state <state>] [-v]`

List the active sessions, or show one; a search filter (--all, --since, --until, --title, --state) searches every session, newest first. CACHE is the time left before the session's prompt cache runs out, estimated from its transcript.

The sessions of the account in use are listed, and those of which nestbox does not know the account. Those of another account are kept; a line says how many there are, and they are listed again once their account is in use.

STATE says what an active session is doing: working, waiting (for your answer), background (its turn has ended and work it began goes on) or idle; it is unknown while the folder's service is not running, and - for a session opened by hand. CONTEXT is the tokens in use and, when the window is known, their share of it; it reads - until the first reply. CACHE reads cold once the prompt cache has run out.

Kind: query.

A list with the columns ADDRESS, TITLE, STATE, CONTEXT, CACHE, LAST ACTIVE, and with `-v` MODEL, TURNS, STARTED, FOLDER, ID; `-q` prints only the addresses, one per line. With `--all` or `--since` or `--until` or `--title` or `--state` it keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--folder <name>` | only this folder's sessions |
| `--all` | search every state: ended, archived and removed folders' sessions too |
| `--since <time>` | only sessions whose last signal is from this time or this long ago |
| `--until <time>` | only sessions whose last signal is before this time |
| `--title <words>` | only sessions whose title has all these words |
| `--state <state>` | only this state: active, ended, archived or folder_removed (repeat it for more) |
| `-v, --verbose` | add the columns MODEL, TURNS, STARTED, FOLDER and ID; with --json every field |

```console
# List the active sessions.
$ nestbox sessions
ADDRESS    TITLE            STATE    CONTEXT       CACHE  LAST ACTIVE
entry/1    entry/1 hello    working  102k (51.1%)  -      2026-12-16 20:57
journal/1  journal/1 hello  idle     45k           -      2026-12-16 20:41

# Show one session.
$ nestbox sessions journal/1

# Find a folder's sessions of the last seven days, ended ones included.
$ nestbox sessions --folder notes --since 7d

# Search every session by a word of its title.
$ nestbox sessions --all --title release
```

### `nestbox sessions history [<address-or-id>] [--folder <name>] [--since <time>] [--until <time>] [-v]`

List the sessions history, newest first; 50 rows unless --limit says otherwise. A row is written when a session's turns, context, state, title or model changed since its last row; CACHE is the time its prompt cache had left at the row's time.

The rows of sessions of another account than the one in use are left out, as in `nestbox sessions`; a line says how many.

nestbox looks at the active sessions every `sessions.history_interval`; what changed and changed back between two looks is not seen. Rows are kept for `sessions.history_retention`, and `sessions.history` turns the record off.

Kind: query.

A list with the columns READ AT, ADDRESS, TITLE, STATE, MODEL, CONTEXT, CACHE, and with `-v` TURNS, FOLDER, ID; `-q` prints only the addresses, one per line. It keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--folder <name>` | only this folder's sessions |
| `--since <time>` | only rows from this time or this long ago |
| `--until <time>` | only rows up to this time or this long ago |
| `-v, --verbose` | add the columns TURNS, FOLDER and ID; with --json every field |

```console
# See how the sessions changed over time.
$ nestbox sessions history
READ AT           ADDRESS    TITLE                     STATE  MODEL              CONTEXT       CACHE
2026-12-16 21:10  journal/1  journal/1 hello           ended  claude-test-model  45k           -
2026-12-16 21:00  journal/1  journal/1 hello           idle   claude-test-model  45k           -
2026-12-16 20:50  entry/1    entry/1 review the re...  idle   claude-haiku-5-5   102k (25.5%)  50m
2026-12-16 20:40  entry/1    -                         idle   -                  -             -
2026-12-16 20:40  journal/1  -                         idle   -                  -             -

# Follow one session over the last day.
$ nestbox sessions history web/3 --since 1d
```

## settings

nestbox settings, start options and Claude Code settings.

### `nestbox settings [--folder <name>] [--effective] [-v]`

Show the host's nestbox settings and, for each folder, the values in effect of its permission mode, sandbox, model and messages; --folder shows one folder's keys with the level each value comes from, --effective every key and rule in effect with its file, -v every key, those at their default too.

LEVEL names the place of a value: `user`, `shared` (the folder's `.claude/settings.json`), `local` (its `.claude/settings.local.json`), `service` (the file nestbox gives the service), `managed`, or `folder` for nestbox's own setting of the folder. `-` is the default.

Kind: query.

| Option | Does |
| --- | --- |
| `--folder <name>` | the folder to show (entry for the entry); every folder when left out |
| `--effective` | the settings in effect, combined |
| `-v, --verbose` | every key, those at their default too; with --json every field |

```console
# See the host's settings and what is in effect in each folder.
$ nestbox settings
host_name           = studio
update.claude       = auto
update.nestbox      = auto
backup.destination  = -
usage.record        = true
protect.files       = true
plugin.by_hand      = off
autostart           = on (nestbox autostart on|off)

FOLDER   PERMISSION MODE  SANDBOX  MODEL   DELIVER  MESSAGING  INBOUND
entry    default          off      opus    -        host       -
journal  acceptEdits      off      sonnet  1 item   folder     -

71 other keys are at their default; run 'nestbox settings -v' to list them.
Run 'nestbox settings --folder <name>' for one folder, 'nestbox settings keys' for every key.

# See one folder's settings and where each value comes from.
$ nestbox settings --folder journal
warning: crossSessionInbound accept in ~/git/journal/.claude/settings.json has no effect; a folder's
  own files can only make it stricter
journal  ~/git/journal  Claude Code 2.1.345

KEY                      VALUE          LEVEL
permissions.defaultMode  acceptEdits    local
sandbox.enabled          false          -
permissions.deny         3 rules        service, shared
permissions.allow        2 rules        local
model                    sonnet         shared
enabledPlugins           4 plugins      user
extraKnownMarketplaces   1 marketplace  user
hooks                    1 hook         user
modelSettings            1 key          user
crossSessionInbound      -              -
folder.deliver           1 item         folder
folder.messaging.scope   folder         folder
folder.peer_messages     request        -

8 other keys; run 'nestbox settings --folder journal --effective' to list every key and rule with
  its file.

# List every setting of the host with its default.
$ nestbox settings -v

# List every key and rule in effect with the file it is in.
$ nestbox settings --folder journal --effective
```

### `nestbox settings set [<key> [<value>]] [--claude <target>] [--folder <name>] [--remove | --add <item> | --drop <item>] [--now]`

Change settings in a menu or, with a key, one setting: nestbox's own or, with --claude, one of Claude Code's in the file it names. A start option applies when the services it changes restart, each when its folder is idle, or at once with --now. The Claude Code update mode is the setting update.claude.

Without a key it opens a menu of the settings: each with its value, where that comes from and what it is for. Typing searches them. Nothing is changed until you save, and all of it is one change, reverted together. Where one of the settings asks for confirmation, and when you leave with Esc, the menu first lists what changes and when it takes effect. The menu needs a terminal of your own.

With a key, give one operation: a value, `--remove`, or for a list `--add` or `--drop`, each of them several times if you like; an item that is there already, or is not there, is left out and named. A folder that follows the host's list gets one of its own when you add an item to it or drop one.

`nestbox settings keys` lists nestbox's keys, which of them ask for confirmation and when each takes effect. Text is written as it is (`30m`, `auto`) and a list in brackets with quoted items.

With `--claude` it is a setting of Claude Code's, and the option names the file: `user` (your user settings), `entry` (the entry folder's `.claude/settings.json`), or, with `--folder`, `local` or `shared` (that folder's `.claude/settings.local.json` or `.claude/settings.json`). Values and items are JSON; other text is a string. It shows the file and what changes in it, and asks before it writes. In the key path, a name with a dot in it is in double quotes; a key that is there already is found without them too. The setting also applies to sessions you start by hand where Claude Code reads that file. A key covered by `blacklist.settings` is never written.

If a service fails to start three times with a new start option, or is not online within three minutes, the previous option is put back and the event `settings_rolled_back` says why.

Kind: change.

| Option | Does |
| --- | --- |
| `--claude <target>` | a setting of Claude Code's, in the user settings (user), the entry folder's file (entry) or, with --folder, the folder's local or shared file (local, shared) |
| `--folder <name>` | the folder whose setting it is (entry for the entry) |
| `--remove` | take the value out, so that the default or another level's value counts |
| `--add <item>` | add an item to a list; can be given several times |
| `--drop <item>` | take an item out of a list; can be given several times |
| `--now` | with a start option: restart at once, not when the folder is idle |

```console
# See and change every setting in a menu.
$ nestbox settings set

# Open the menu on the settings of one folder, its model and sandbox among them.
$ nestbox settings set --folder notes

# Change a setting that asks for confirmation.
$ nestbox settings set backup.destination ~/backups
Set backup.destination to ~/backups now (currently unset)? [y/N] y
backup.destination is ~/backups.

# Change a setting that is applied at once.
$ nestbox settings set backup.schedule 03:00
backup.schedule is 03:00.

# Change a start option of one folder and restart its service now.
$ nestbox settings set folder.capacity 4 --folder notes --now

# Bring the messages sent to a session of a folder into it when you next speak there.
$ nestbox settings set folder.deliver --add '{way = "next_turn"}' --folder notes

# Put a setting back to its default.
$ nestbox settings set usage.interval --remove

# Set the model in your user settings.
$ nestbox settings set --claude user model sonnet

# Allow several commands in one folder, as one change.
$ nestbox settings set --claude local --folder notes permissions.allow --add "Bash(ls:*)" --add "Bash(cat:*)"

# Turn a plugin off in one folder.
$ nestbox settings set --claude local --folder notes 'enabledPlugins."helper@my.market"' false

# Remove a key from a folder's file, so that the value from another level (shared or user settings) applies.
$ nestbox settings set --claude local --folder notes model --remove
```

### `nestbox settings keys`

List every nestbox settings key with its default, scope, confirmation, effect and meaning.

Kind: query.

A list with the columns KEY, DEFAULT, SCOPE, CONFIRM, EFFECT, MEANING; `-q` prints only the keys, one per line.

```console
# Find the key to set, with its default and meaning.
$ nestbox settings keys

# Print only the keys, for a search.
$ nestbox settings keys -q
```

## status

The host, its folders and the events that need you.

### `nestbox status [<name>] [-v]`

Show the host, each folder and the open events that need you; -v the full status: each folder in one row, sessions, events and limits as numbers, and the values at their normal state counted and not shown (--json gives a short form too, and with --verbose all, with where and when each was read); \<name> shows one folder.

STATE is online, starting, down, disabled, missing (the path does not exist), needs_action (a cause only you can clear) or unknown (the state could not be read). REASON gives the cause in a few words, and EVENTS counts the folder's open events; `nestbox events` says what to do about them.

Kind: query.

| Option | Does |
| --- | --- |
| `-v, --verbose` | the full status |

```console
# See at a glance which folders are online and what needs you.
$ nestbox status
studio  online  nestbox 0.2.0  Claude Code 2.1.345  login valid  zone +08:00

FOLDER   STATE   SESSIONS  LAST ACTIVE       EVENTS  REASON
entry    online  1         2026-12-16 20:57  -       -
journal  online  1         2026-12-16 20:41  -       -
web      down    0         2026-12-15 18:02  2       exit 1 on Claude 2.1.348
docs     online  2         2026-12-16 20:30  1       service full

CODE      MESSAGE
disk_low  9.4% free (limit 10%)

What to do: nestbox events
2 pending changes; run 'nestbox changes' to answer them.

# See the full status of one folder.
$ nestbox status journal -v
```

## time

The host time and zone.

### `nestbox time`

Show the host's current date, time and time zone.

Kind: query.

```console
# See the clock and zone that schedules and times on this host follow.
$ nestbox time
```

## update

Updating Claude Code and nestbox.

### `nestbox update`

Update Claude Code and nestbox to their latest versions now, whatever the update mode.

The command follows the update to its end: it says each stage as it begins and then the result, or that there is no newer version. Its exit code is 0 when the update is done or nothing was new, and 1 when it failed, went back, was cancelled, a check failed, or no folder can try the new Claude Code for now, which then goes on by itself; a release that was refused and a switch that failed are recorded as events too. A new version of either is switched to at once: one folder tries it first, then every service restarts together, that of the folder that asked last, and turns in progress are interrupted. An update that waits for idle folders is finished at once.

A new nestbox is fetched and checked while everything runs, and the extensions that cannot run on it and the folders at work are named. Those extensions are updated after the switch, one after the other, where a version is out that runs and brings nothing to decide; the command says what became of each. Until the switch begins Ctrl+C cancels the update, with exit code 1, and a restart of nestbox ends it; after that Ctrl+C ends the command alone. A version that needs all services stopped, as `nestbox version` then says, is never taken by itself, only by this command and the tool update_run. When the switch does not work, the earlier version runs again on its data as it was.

Where a later nestbox wrote the stored data and the one that runs does not read it, as after an older program was put back, the command installs the newest release itself, as `nestbox install --version` does; Claude Code is not checked then.

Before the switch the command waits for a login renewal, a backup or a usage reading, and until a new Claude Code is there too, which comes with the same switch. While the switch is under way, `install` is refused with exit code 1, and `autostart on`, `autostart off` and the commands that change extensions with exit code 4; `uninstall` waits for its end.

With `update.claude` and `update.nestbox` on auto, a new version is also checked for every `update.check_interval` and taken by itself, as `update.restart` says. Set to off, a program changes only by this command or the tool. How the versions stand, `nestbox version` shows. The channel, latest or stable, is Claude Code's own setting `autoUpdatesChannel`.

Kind: action.

```console
# Update both programs now instead of waiting for the next check.
$ nestbox update
```

## usage

The account usage, now and recorded.

### `nestbox usage`

Show the account's usage: each quota's percent used and reset time, with when and from where it was read.

A reading starts Claude Code to see which account is logged in, then once more to ask for its `/usage`, which normally spends no usage; if a reading does, readings stop until the `usage_read_spent` event is acknowledged. A reading less than 30 seconds old is given again. It covers the whole account, not only this host, and needs a claude.ai login.

Kind: query.

```console
# See how much of each limit is used and when it resets.
$ nestbox usage
```

### `nestbox usage history [--since <time>] [--until <time>] [--kind <kind>] [-v]`

List recorded usage readings, newest first; 50 unless --limit says otherwise.

The readings of the account in use are listed, and those without an account. Those of another account are kept; a line says how many there are, and they are listed again once their account is in use.

While `usage.record` is true, as it is by default, a reading is kept every `usage.interval`, for as long as `usage.retention` says. An interval reading that fails as the newest recorded interval reading did (the same reason and account) is kept once, until the outcome changes.

Kind: query.

A list with the columns ID, READ AT, TRIGGER, STATE, FIGURES, and with `-v` LOGIN; `-q` prints only the ids, one per line. It keeps growing, so it shows 50 rows unless `--limit <n>` or `--limit 0` says otherwise; JSON carries `truncated` and `total`.

| Option | Does |
| --- | --- |
| `--since <time>` | only readings from this time or this long ago |
| `--until <time>` | only readings up to this time or this long ago |
| `--kind <kind>` | only readings that have this quota kind, as --json names it: five_hour, session, weekly_all, weekly_scoped |
| `-v, --verbose` | add the column LOGIN; with --json every field |

```console
# List the readings of the last seven days.
$ nestbox usage history --since 7d

# List the last 100 readings that have the weekly limit for all models.
$ nestbox usage history --kind weekly_all --limit 100
```

## version

The versions of nestbox and Claude Code.

### `nestbox version [--check] [--json]`

Show the versions of nestbox and Claude Code: the one in use, a newer one that is available, the last check, a switch that is under way and how the last one went.

The first line is the version of the command itself. While nestbox does not run it is all there is, with the switch that the host's record names.

With `--check` both programs are looked for on their release sites first, also with `update.claude` and `update.nestbox` set to off. It counts as a check, a failed one too; nothing is downloaded, and `nestbox update` updates.

Kind: query.

| Option | Does |
| --- | --- |
| `--check` | look for new versions of both programs first; nothing is fetched or changed |

```console
# See the versions, as a bug report asks for them.
$ nestbox version

# Look for new versions first.
$ nestbox version --check

# Print them for a script.
$ nestbox version --json
```

