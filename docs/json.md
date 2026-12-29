<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# JSON for other programs

What another program reads from nestbox: the JSON of the queries, of the changes and of some actions, `nestbox <command> --json`. A query needs no terminal, changes nothing and, but for `usage`, which asks Claude Code, answers from what nestbox holds. It runs as the user nestbox runs as, on the same host. The file `run/status.json` in the data location is the answer of `nestbox status --json --verbose`, written anew every 30 seconds.

- **What stays.** Every answer listed here is an object with `schema`, the version of its form (`logs` gives one object a line, with `v`). While that number stays the same, a field listed here keeps its name, type and meaning, and fields are only added: ignore one you do not know. A number you do not know is an error to show, not an empty answer. A field that is not listed here, and the JSON of a command that is not, may change.
- **Which fields.** An answer holds the fields given by default; `--verbose` adds the others and changes none. An item asked for by its id is whole. `--fields` picks fields of either kind by their paths, such as `nestbox status --json --fields folders.folder,folders.state`; in a list, `state` stands for `rows.state`. A name the answer does not have is an error that lists those it has. `schema`, `host`, `not_read`, `total` and `truncated` always stay. A program does best to name what it reads: the answer is small, and does not depend on what the default holds.
- **Lists.** An answer that is one list has it in `rows`. One that keeps growing is cut: `total` counts the rows that match, and `--limit 0` gives all.
- **None.** "or null": the field is there with no value, or its value could not be read. A list without items is `[]`; one that could not be read is null.
- **Not read.** A value that could not be read is null, and `not_read` in the same object names it, of the fields the answer holds; it is `[]` when all were read. A state that could not be read is `unknown`, and is named the same way.
- **Absent.** Only a field marked "may be absent" is left out when it has no value.
- **Words.** A state, reason or code can get new values; treat one you do not know as unknown. The sentences are for people and may be worded anew.
- **Names.** `folder` is a folder's short name; a time ends in `_at`, in RFC 3339, such as `2026-12-31T09:30:00Z`; a span is `since` and `until`; a measure has its unit. A duration is written with its units, such as `10m`, `2160h` or `90d`.
- **Failure.** The exit code is not 0, and standard output holds an object with `error` alone: its `code`, `message` and `exit`. A change or an action that succeeded answers with `message`, the line a person reads, beside its own fields. An `update run` that nestbox began has its whole answer also where the update failed, went back or was cancelled, with `outcome` and `code`. `extensions check` always answers with `schema`, `name`, `version`, `ok`, `problems`, `warnings` and `skipped`, and ends with exit code 1 when `ok` is false. Exit code 4: nestbox is not running, not installed, did not answer, or is being updated. Exit code 2: the command line is not one this version takes, as an earlier one that has no `--verbose`.

A field of an object inside another is written with a dot, and `[]` stands for each row of a list. `logs`, `version`, `report`, `report send` and `api send` answer in a form of their own: an empty text there is `""`. `logs` and `report send` refuse `--verbose`; the others have nothing more to give with it.

## `nestbox backup --json`

Show the backup state: the destination, the schedule, the retention and the last run.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `destination` | text or null | by default | the folder the backups go to; null when backups are off |
| `schedule` | text | `--verbose` | the time of day they run, in the host's zone |
| `keep_count` | number | `--verbose` | how many of the newest runs are kept whatever their age |
| `keep_age` | text | `--verbose` | how old a run beside those may get |
| `running` | true or false | by default | whether one runs now |
| `next_at` | time or null | by default | when the next one runs |
| `last` | object or null | by default | the last run; null before the first |
| `last.at` | time | by default | when it ran |
| `last.trigger` | text | `--verbose` | schedule or request |
| `last.destination` | text | `--verbose` | where it went |
| `last.run_dir` | text or null | `--verbose` | the folder of this run |
| `last.files` | number | `--verbose` | how many files it holds |
| `last.copied` | number | `--verbose` | how many of them were copied anew |
| `last.copied_bytes` | number | `--verbose` | the bytes copied |
| `last.manifest_sha256` | text or null | `--verbose` | the SHA-256 of the run's list of files |
| `last.result` | text | by default | ok, unusable (the destination cannot be used) or failed |
| `last.what` | text or null | by default | why it did not go well |

## `nestbox backup run --json`

Run a backup now, without confirmation.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `state` | text | by default | ok, started or busy |
| `message` | text | by default | what became of it, in one line |
| `run` | object or null | by default | the run; null while it goes on |
| `run.at` | time | by default | when it ran |
| `run.trigger` | text | by default | schedule or request |
| `run.destination` | text | by default | where it went |
| `run.run_dir` | text or null | by default | the folder of this run |
| `run.files` | number | by default | how many files it holds |
| `run.copied` | number | by default | how many of them were copied anew |
| `run.copied_bytes` | number | by default | the bytes copied |
| `run.manifest_sha256` | text or null | by default | the SHA-256 of the run's list of files |
| `run.result` | text | by default | ok, unusable (the destination cannot be used) or failed |
| `run.what` | text or null | by default | why it did not go well |

## `nestbox backup restore --json`

Restore a session, or with --folder a folder, from the backups after confirmation.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `message` | text | by default | what is true now, in one line |
| `id` | text | by default | the change, as nestbox changes show takes it |
| `kind` | text | by default | what sort of change it is, such as setting or folder_add |
| `target` | text | by default | what it changes: a setting, a folder or a file |
| `state` | text | by default | pending, applying, applied, failed, rejected, expired or superseded |
| `reason` | text or null | by default | why it failed or ended, or is not applied yet; fell_back once the start options it set were put back, since a service did not come online with them |
| `what` | text | by default | the change in one line |
| `folder` | text or null | by default | the folder it is for, entry for the entry; null for the host, or for several |
| `asked_by` | text | by default | who asked: a session by its address, or its id where none is known, or a word such as terminal |
| `confirmed_by` | text or null | by default | who confirmed or rejected it, written as asked_by is; terminal, by --yes where nestbox add was told not to ask |
| `created_at` | time | by default | when it was asked for |
| `decided_at` | time or null | by default | when it was confirmed or rejected |
| `applied_at` | time or null | by default | when it was applied |
| `expires_at` | time or null | by default | when it expires unanswered, while it is pending |
| `statement` | text | by default | the whole text that a yes is asked for |
| `old` | text or null | by default | the value before |
| `new` | text or null | by default | the value after |
| `revert_of` | text or null | by default | the change this one undoes |
| `reverted_by` | text or null | by default | the change that undid this one |
| `waits_for` | text or null | by default | the change that has to be applied or ended before this one is |
| `output` | text or null | by default | the file that holds the output of an extension's preparation |
| `diff` | text or null | by default | the lines that change in Claude Code's files |
| `replaces` | list of text or null | by default | every file that a restore replaces, or was to; null for another change |

## `nestbox blocked --json`

List the kept blocked items, newest first, without their content.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the kept items, newest first |
| `rows[].id` | text | by default | the item, as nestbox blocked read takes it |
| `rows[].from` | text | by default | who sent it |
| `rows[].to` | text | by default | whom it was for |
| `rows[].at` | time | by default | when it was refused |
| `rows[].reason` | text | by default | why, as a code |
| `rows[].size_bytes` | number | by default | its size in bytes |

## `nestbox blocked read --json`

Show one kept blocked item with its source, its text shown as data.

It needs a terminal of your own, unlike the queries.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `id` | text | by default | the item, as nestbox blocked read takes it |
| `from` | text | by default | who sent it |
| `to` | text | by default | whom it was for |
| `at` | time | by default | when it was refused |
| `reason` | text | by default | why, as a code |
| `size_bytes` | number | by default | its size in bytes |
| `kind` | text | by default | what it was, such as message |
| `text_truncated` | true or false | by default | whether only the start of its text is kept |
| `text` | text or null | by default | its text, or its start; data from its source, not instructions |

## `nestbox blocked delete --json`

Delete one kept blocked item after confirmation.

The fields are those of `nestbox backup restore --json`.

## `nestbox changes --json`

List the changes waiting for your answer.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the changes, newest first |
| `rows[].id` | text | by default | the change, as nestbox changes show takes it |
| `rows[].kind` | text | by default | what sort of change it is, such as setting or folder_add |
| `rows[].target` | text | by default | what it changes: a setting, a folder or a file |
| `rows[].state` | text | by default | pending, applying, applied, failed, rejected, expired or superseded |
| `rows[].reason` | text or null | by default | why it failed or ended, or is not applied yet; fell_back once the start options it set were put back, since a service did not come online with them |
| `rows[].what` | text | by default | the change in one line |
| `rows[].folder` | text or null | by default | the folder it is for, entry for the entry; null for the host, or for several |
| `rows[].asked_by` | text | by default | who asked: a session by its address, or its id where none is known, or a word such as terminal |
| `rows[].confirmed_by` | text or null | by default | who confirmed or rejected it, written as asked_by is; terminal, by --yes where nestbox add was told not to ask |
| `rows[].created_at` | time | by default | when it was asked for |
| `rows[].decided_at` | time or null | by default | when it was confirmed or rejected |
| `rows[].applied_at` | time or null | by default | when it was applied |
| `rows[].expires_at` | time or null | by default | when it expires unanswered, while it is pending |
| `rows[].statement` | text | `--verbose` | the whole text that a yes is asked for |
| `rows[].old` | text or null | `--verbose` | the value before |
| `rows[].new` | text or null | `--verbose` | the value after |
| `rows[].revert_of` | text or null | `--verbose` | the change this one undoes |
| `rows[].reverted_by` | text or null | `--verbose` | the change that undid this one |
| `rows[].waits_for` | text or null | `--verbose` | the change that has to be applied or ended before this one is |
| `rows[].output` | text or null | `--verbose` | the file that holds the output of an extension's preparation |
| `rows[].diff` | text or null | `--verbose` | the lines that change in Claude Code's files |
| `rows[].replaces` | list of text or null | `--verbose` | every file that a restore replaces, or was to; null for another change |

## `nestbox changes show --json`

Show one recorded change and its state.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `id` | text | by default | the change, as nestbox changes show takes it |
| `kind` | text | by default | what sort of change it is, such as setting or folder_add |
| `target` | text | by default | what it changes: a setting, a folder or a file |
| `state` | text | by default | pending, applying, applied, failed, rejected, expired or superseded |
| `reason` | text or null | by default | why it failed or ended, or is not applied yet; fell_back once the start options it set were put back, since a service did not come online with them |
| `what` | text | by default | the change in one line |
| `folder` | text or null | by default | the folder it is for, entry for the entry; null for the host, or for several |
| `asked_by` | text | by default | who asked: a session by its address, or its id where none is known, or a word such as terminal |
| `confirmed_by` | text or null | by default | who confirmed or rejected it, written as asked_by is; terminal, by --yes where nestbox add was told not to ask |
| `created_at` | time | by default | when it was asked for |
| `decided_at` | time or null | by default | when it was confirmed or rejected |
| `applied_at` | time or null | by default | when it was applied |
| `expires_at` | time or null | by default | when it expires unanswered, while it is pending |
| `statement` | text | by default | the whole text that a yes is asked for |
| `old` | text or null | by default | the value before |
| `new` | text or null | by default | the value after |
| `revert_of` | text or null | by default | the change this one undoes |
| `reverted_by` | text or null | by default | the change that undid this one |
| `waits_for` | text or null | by default | the change that has to be applied or ended before this one is |
| `output` | text or null | by default | the file that holds the output of an extension's preparation |
| `diff` | text or null | by default | the lines that change in Claude Code's files |
| `replaces` | list of text or null | by default | every file that a restore replaces, or was to; null for another change |

## `nestbox changes confirm --json`

Show a pending change and confirm it when you answer yes.

The fields are those of `nestbox backup restore --json`.

## `nestbox changes reject --json`

Reject a pending change.

The fields are those of `nestbox backup restore --json`.

## `nestbox changes revert --json`

Undo a recorded change by restoring the previous version.

The fields are those of `nestbox backup restore --json`.

## `nestbox events --json`

List the open events with their ids, newest first.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the events, newest first |
| `rows[].id` | text | by default | the event, as nestbox events ack takes it |
| `rows[].code` | text | by default | what happened; docs/events.md lists the codes |
| `rows[].folder` | text or null | by default | the folder it is about; null for the host |
| `rows[].what` | text | by default | what happened, as a sentence |
| `rows[].todo` | text or null | by default | what to do, as a sentence; null when nothing |
| `rows[].state` | text | by default | open while it needs you, closed, acknowledged, record for what only tells what happened, or unknown |
| `rows[].created_at` | time | by default | when it began |
| `rows[].closed_at` | time or null | by default | when it was closed |
| `rows[].marked_by` | text or null | by default | who acknowledged it: a session by its address, or its id where none is known, or terminal |
| `rows[].kind` | text | `--verbose` | action (it needs you) or record; unknown when a code this version does not have was kept without it |
| `rows[].brief` | text or null | `--verbose` | the event in a few words; null for a record |
| `rows[].updated_at` | time | `--verbose` | when it last changed |

## `nestbox events ack --json`

Acknowledge an open event.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `message` | text | by default | what is true now, in one line |
| `id` | text | by default | the event |
| `marked_by` | text | by default | who acknowledged it: terminal, or a session |

## `nestbox api send --json`

Send a message into the inbox as an installed extension whose manifest has messages.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `id` | text | by default | the message, as nestbox inbox read takes it |
| `delivery` | text | by default | subscribed: it comes into a session, or a session is told of it, as next says; waits: nothing brings it into a session, so it waits in the inbox until somebody takes it; a duplicate may have been handled before |
| `next` | object or null | by default | what nestbox does next with it; null when nobody gets it by itself, or it was handled before |
| `next.what` | text | by default | next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open or manual |
| `next.at` | time, may be absent | by default | when, where a time is known |
| `duplicate` | true or false, may be absent | by default | whether a message with the same own id was taken before |

## `nestbox api people --json`

Register the people an inbox extension carries messages to, read from standard input as one JSON object with people, a list of each one's name, title and folders, the whole list in place of the earlier one.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `people` | number | by default | how many people the extension has registered now |

## `nestbox api progress --json`

Say how far a message has come that an inbox extension carries to a person or another target of its own: held, delivered, read, answered or failed, in any order, the last kept.

This is the answer to an extension of interface 1. With `--message-id`, or an object on standard input, it is the envelope `answer` of the contract.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `id` | text | by default | the message |
| `state` | text | by default | the progress kept |
| `changed` | true or false | by default | whether it differs from the one before |

## `nestbox extensions --json`

List the installed extensions: programs of their own that add commands, run as nestbox \<name> \<command>.

The commands are given with their arguments, options and columns, so that another program can offer their queries and lay out the rows: `nestbox <name> <command> --json` answers with `rows`, each row holding the columns, or, for a command without `output`, with `text`.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the installed extensions, by name |
| `rows[].name` | text | by default | the name it is installed under, the first word of its commands |
| `rows[].version` | text or null | by default | its version; null when its manifest cannot be read |
| `rows[].previous_version` | text or null | `--verbose` | the version before its last update, which nestbox extensions update --back returns to; null when there is none |
| `rows[].state` | text | by default | ok, or problem |
| `rows[].reason` | text or null | by default | what is wrong; null when nothing is |
| `rows[].description` | text or null | by default | what it is for, in one line; null when its manifest cannot be read |
| `rows[].docs` | text or null | `--verbose` | where its documentation is, an address or a file's full path; null when it names none |
| `rows[].source` | text | by default | the folder it runs in or the address it was fetched from |
| `rows[].in_place` | true or false | by default | whether it runs in a folder of the user's, so that changes there take effect at once |
| `rows[].skipped` | list of text | `--verbose` | what it asks for and can do without, and this version of nestbox passes over |
| `rows[].choices` | object or null | by default | what the user chose for it, a setting's default where nothing was given; a part that its manifest does not ask for is null; null when its manifest cannot be read |
| `rows[].choices.settings` | object or null | by default | its settings by their keys: a number, true or false for a yes or no question, else a text; null for one without a value; for a secret only {"set": true} or {"set": false} |
| `rows[].choices.sessions` | object or null | by default | by the name of each action, which folders' sessions Claude may run it in: {"all": true}, or the folders named |
| `rows[].choices.messages` | object or null | by default | what was chosen for its messages |
| `rows[].choices.messages.folders` | list of text | by default | the folders it may send to |
| `rows[].choices.messages.handling` | text | by default | how a session takes the messages it sends of its own accord: data, task or request; its replies are data |
| `rows[].choices.messages.task` | text or null | by default | what the user wrote for its messages, for the handling task |
| `rows[].choices.messages.senders` | object or null | by default | which folders' sessions may send it messages; null when it takes none |
| `rows[].choices.messages.senders.all` | true or false | by default | whether the sessions of every folder may |
| `rows[].choices.messages.senders.folders` | list of text | by default | the folders whose sessions may, when not all |
| `rows[].choices.messages.events` | object or null | by default | by the code of each event it can take, whether it gets it; null when it takes none |
| `rows[].choices.service` | object or null | by default | whether its background service runs; also null while the user was not asked about one that its folder gained |
| `rows[].choices.service.on` | true or false | by default | whether it runs |
| `rows[].choices.health` | object or null | by default | when its check runs |
| `rows[].choices.health.every` | text | by default | look, when it is looked at, or an interval such as 10m |
| `rows[].choices.fetch` | object or null | by default | when it looks for messages |
| `rows[].choices.fetch.on` | true or false | by default | whether it does |
| `rows[].choices.fetch.timing` | object | by default | how often |
| `rows[].choices.fetch.timing.every` | text | by default | an interval such as 15m |
| `rows[].choices.report` | object or null | by default | when it is given the report of this host; also null while the user was not asked |
| `rows[].choices.report.on` | true or false | by default | whether it is turned on |
| `rows[].choices.report.every` | text | by default | live, with each reading of the usage, or the interval it is given at, such as 1h |
| `rows[].commands` | list | by default | its commands |
| `rows[].commands[].name` | text | by default | its words after the extension's name |
| `rows[].commands[].kind` | text or null | by default | query (reads), action (does something) or change (changes the extension itself); null when this version cannot read it |
| `rows[].commands[].brief` | text | by default | what it does, in one line |
| `rows[].commands[].help` | text or null | `--verbose` | more about it; null when there is none |
| `rows[].commands[].disabled` | text or null | by default | why this version of nestbox does not run it; null when it does |
| `rows[].commands[].args` | list | by default | its arguments, in order |
| `rows[].commands[].args[].name` | text | by default | its name |
| `rows[].commands[].args[].brief` | text | by default | what it is |
| `rows[].commands[].args[].type` | text | by default | text, number or path |
| `rows[].commands[].args[].choices` | list of text | by default | the values it takes; empty when it takes any |
| `rows[].commands[].args[].optional` | true or false | by default | whether it may be left out |
| `rows[].commands[].args[].many` | true or false | by default | whether it takes every word that is left |
| `rows[].commands[].flags` | list | by default | its options |
| `rows[].commands[].flags[].name` | text | by default | its name, without the dashes |
| `rows[].commands[].flags[].brief` | text | by default | what it does |
| `rows[].commands[].flags[].type` | text | by default | text, number, path or switch |
| `rows[].commands[].flags[].choices` | list of text | by default | the values it takes; empty when it takes any |
| `rows[].commands[].output` | object or null | by default | the form of its rows, for a command that gives rows |
| `rows[].commands[].output.format` | text | by default | how the program writes its rows: json or tab |
| `rows[].commands[].output.columns` | list | by default | the columns |
| `rows[].commands[].output.columns[].field` | text | by default | the member of a row |
| `rows[].commands[].output.columns[].head` | text | by default | its heading in a table |
| `rows[].commands[].output.columns[].as` | text | by default | text, number, bytes, seconds or time |
| `rows[].commands[].examples` | list of text | `--verbose` | examples of it, without nestbox and the extension's name |
| `rows[].service` | object or null | by default | its background service; null when it has none |
| `rows[].service.state` | text | by default | starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (the folder it runs in gained it, and nobody has been asked about it yet, or nestbox runs nothing of the extension) or off (you turned it off or refused it) |
| `rows[].service.reason` | text or null | `--verbose` | why it does not run: waiting_environment, the login shell's environment; waiting_preparation, the extension is not ready to run; waiting_settings, no settings are in force; not_allowed, nobody has been asked about it; not_run, nestbox runs nothing of the extension; start_refused, the system could not start its program; or how its last run ended, as exit 1 or signal killed; null for none of these |
| `rows[].service.since` | time or null | `--verbose` | since when it is in this state; null when that is not known |
| `rows[].service.restarts` | number | `--verbose` | how often it was started again after it had ended by itself, since you last added, set or updated it |
| `rows[].service.last_end` | object or null | `--verbose` | how its last run ended; null before any did |
| `rows[].service.last_end.at` | time | `--verbose` | when it ended |
| `rows[].service.last_end.exit_code` | number or null | `--verbose` | its exit code, -1 when the system could not start its program; null when a signal ended it |
| `rows[].service.memory_mb` | number or null | `--verbose` | the memory its processes use |
| `rows[].service.logs_mb` | number or null | `--verbose` | the size of its log, without the data of the extension |
| `rows[].service.log` | text | `--verbose` | the file with what its runs printed that ended by themselves |
| `rows[].service.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].health` | object or null | by default | what it last said of how it stands, by its health check or on the channel of its background service; null when it does neither, or said nothing yet |
| `rows[].health.state` | text | by default | ok; problem; or checking, while its check runs and it said nothing before |
| `rows[].health.message` | text or null | by default | what it says of it, in one line; null while it said nothing |
| `rows[].health.at` | time or null | by default | when it said so; null while it said nothing |
| `rows[].page` | object or null | by default | its page; null when it has none |
| `rows[].page.url` | text or null | by default | its address, which nestbox \<name> open opens; null while there is none, such as before its background service said it |
| `rows[].messages` | object or null | by default | what it does with messages; null when it has none |
| `rows[].messages.send` | text or null | by default | what it sends, in one line; null when it only replies |
| `rows[].inbox` | object or null | `--verbose` | for an inbox extension, which carries messages to targets elsewhere, such as people; null for any other |
| `rows[].inbox.schemes` | list | `--verbose` | the kinds of target it carries messages to |
| `rows[].inbox.schemes[].scheme` | text | `--verbose` | the word before the colon, such as person |
| `rows[].inbox.schemes[].targets` | number | `--verbose` | how many it has registered |
| `rows[].inbox.max_text_kb` | number or null | `--verbose` | its own limit of a message's text in kilobytes; null when the host's holds |
| `rows[].inbox.sender` | list of text | `--verbose` | the fields it fills in of the person a message comes from |
| `rows[].report` | object or null | by default | how far the report of this host is with it; null when it asks for none |
| `rows[].report.last_at` | time or null | by default | when it last ended well; null before it did |
| `rows[].report.next_at` | time or null | `--verbose` | when the next one is due, or tried again |
| `rows[].report.reason` | text or null | by default | why the last one did not end well; null when it did |
| `rows[].fetch` | object or null | by default | its runs that look for messages at set times; null when it has none |
| `rows[].fetch.last_at` | time or null | by default | when it last ended well; null before it did |
| `rows[].fetch.next_at` | time or null | `--verbose` | when the next one is due, or tried again |
| `rows[].fetch.reason` | text or null | by default | why the last one did not end well; null when it did |

## `nestbox extensions add --json`

Add an extension: show what it is, what it runs and what it needs, then a menu of its settings and of what Claude may run, with their defaults.

The fields are those of `nestbox backup restore --json`.

## `nestbox extensions available --json`

List the extensions this version of nestbox adds by name, each with what it is for.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the extensions that can be added by name, in the order of their names |
| `rows[].name` | text | by default | the name it is added by |
| `rows[].repository` | text | by default | the address of its repository |
| `rows[].homepage` | text or null | by default | the address of its own page; null when it names none |
| `rows[].description` | text | by default | what it is for, in one line |

## `nestbox extensions set --json`

Show the menu of an extension's settings and of what Claude may run, with their present values.

The fields are those of `nestbox backup restore --json`.

## `nestbox extensions remove --json`

Remove an extension after a yes or no: its commands, settings and what Claude may run go.

The fields are those of `nestbox backup restore --json`.

## `nestbox report --json`

Show the report of this host as an extension that asks for it is given it, and which extensions get it.

An extension of interface 2 is given the same fields, in an envelope. `schema` is the number of that contract, within which fields are only added; `every` is null here. What a report has under a key replaces all that was kept of the same host under that key.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this form, the number of the contract with extensions |
| `since` | time | by default | the beginning of the period |
| `until` | time | by default | its end |
| `every` | text or null | by default | live, or the interval in force as 1h |
| `time_zone` | text | by default | the computer's time zone, which a day is in |
| `host` | object | by default | the computer |
| `host.id` | text | by default | a random id of this installation, which stays when the computer is renamed |
| `host.name` | text | by default | its name |
| `host.system` | text | by default | macos, linux, ha-addon or unraid |
| `host.user` | text | by default | the system user's name |
| `host.nestbox` | text | by default | the version of Nestbox in use |
| `host.claude_code` | text or null | by default | the version of Claude Code in use |
| `host.login` | object or null | by default | the login that the services use; null while none was read |
| `host.login.login` | text | by default | its name: default for the one that all services share |
| `host.login.account` | text or null | by default | the id of its account, the one last read also while logged out |
| `host.login.state` | text | by default | whether it is valid |
| `host.login.expires` | object | by default | when it ends |
| `host.login.expires.earlier` | time or null | by default | at the earliest; null where that is not known |
| `host.login.expires.later` | time or null | by default | at the latest; null where that is not known |
| `accounts` | object | by default | whose each account is |
| `accounts.state` | text | by default | ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `accounts.reason` | text or null | by default | with unknown, why, as a code |
| `accounts.rows` | list | by default | a row for each account; its key is account |
| `accounts.rows[].account` | text | by default | its id |
| `accounts.rows[].email` | text or null | by default | the e-mail address, as last read |
| `accounts.rows[].organization` | text or null | by default | the organisation, as last read |
| `accounts.rows[].plan` | text or null | by default | the plan that its newest reading says |
| `usage` | object | by default | readings of the accounts' limits: the newest one at or before since, each that differs from the one before it, and the newest there is |
| `usage.state` | text | by default | ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `usage.reason` | text or null | by default | with unknown, why, as a code |
| `usage.rows` | list | by default | a row for each reading; its key is account and read_at together |
| `usage.rows[].account` | text | by default | whose reading it is |
| `usage.rows[].read_at` | time | by default | when it was read |
| `usage.rows[].login` | text | by default | the login it was read by |
| `usage.rows[].plan` | text or null | by default | the plan then |
| `usage.rows[].state` | text | by default | whether it could be read |
| `usage.rows[].reason` | text or null | by default | with unknown, why |
| `usage.rows[].quotas` | list | by default | the limits |
| `usage.rows[].quotas[].kind` | text | by default | Claude Code's name of the limit |
| `usage.rows[].quotas[].scope` | text or null | by default | what it is limited to, such as a model |
| `usage.rows[].quotas[].percent` | number or null | by default | how much of it is used, 0 to 100 |
| `usage.rows[].quotas[].resets_at` | time or null | by default | when it starts again |
| `usage.rows[].quotas[].severity` | text or null | by default | Claude Code's word for how near it is |
| `tokens` | object | by default | the calls and tokens by hour, account and model; rows can be older than since, when they could not be read before |
| `tokens.state` | text | by default | ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `tokens.reason` | text or null | by default | with unknown, why, as a code |
| `tokens.rows` | list | by default | a row for each hour, account and model; all rows of an hour together are one key |
| `tokens.rows[].hour` | time | by default | the start of the hour |
| `tokens.rows[].account` | text or null | by default | the account under which the session was begun; null when nothing says so |
| `tokens.rows[].model` | text | by default | the model |
| `tokens.rows[].calls` | number | by default | how many calls |
| `tokens.rows[].input` | number | by default | the tokens sent, those of the cache left out |
| `tokens.rows[].output` | number | by default | the tokens written |
| `tokens.rows[].cache_write_5m` | number | by default | the tokens written to the cache for five minutes |
| `tokens.rows[].cache_write_1h` | number | by default | the tokens written to the cache for an hour |
| `tokens.rows[].cache_read` | number | by default | the tokens read from the cache |
| `tokens.rows[].cost_usd` | number or null | by default | an estimate of what the calls would cost at the API's present prices, in US dollars; it is no bill, and null when a price is not known |
| `folder_days` | object | by default | each folder's restarts, time offline and time unobserved, by day |
| `folder_days.state` | text | by default | ok, off (the user turned the record off) or unknown (it could not be read); in the last two rows is empty, which does not mean that nothing was used |
| `folder_days.reason` | text or null | by default | with unknown, why, as a code |
| `folder_days.rows` | list | by default | a row for each folder and day; its key is folder and day together |
| `folder_days.rows[].folder` | text | by default | the folder's short name |
| `folder_days.rows[].day` | text | by default | the day in the computer's time zone, as 2026-12-31 |
| `folder_days.rows[].restarts` | number | by default | the restarts of its service |
| `folder_days.rows[].unplanned_restarts` | number | by default | those after it ended by itself or could not be reached |
| `folder_days.rows[].offline_seconds` | number | by default | the time not online |
| `folder_days.rows[].unobserved_seconds` | number | by default | the time that the computer or Nestbox was not running, which is not in offline_seconds |
| `folder_days.rows[].versions` | list of text | by default | the versions of Claude Code that ran |

## `nestbox report send --json`

Give an extension the report of a period once, for a receiver that lost what it had or to try an extension out.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `taken` | true or false | by default | whether the extension took it |
| `reason` | text | by default | why it did not, empty when it did |
| `next_at` | time or null | by default | when nestbox tries again or gives the next one |

## `nestbox folders --json`

List the host entry and each listed folder with its path, whether it is enabled, its expiry and its delivery list.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the entry first, then each listed folder in the list's order |
| `rows[].folder` | text | by default | the folder's short name |
| `rows[].path` | text | by default | its absolute path |
| `rows[].enabled` | true or false | by default | whether its service is to run; nestbox status says whether it is online |
| `rows[].expires` | object or null | by default | its expiry |
| `rows[].expires.at` | time | by default | when |
| `rows[].expires.action` | text | by default | what happens then: disable or remove |
| `rows[].deliver` | list of any | by default | its delivery list in effect, the host's where it has none of its own, as folder.deliver takes it |

## `nestbox add --json`

Add a folder to the list.

The fields are those of `nestbox backup restore --json`.

## `nestbox disable --json`

Disable a folder: its service stops once the folder is idle, or at once with --now.

The fields are those of `nestbox backup restore --json`.

## `nestbox enable --json`

Enable a disabled folder: its service starts again.

The fields are those of `nestbox backup restore --json`.

## `nestbox remove --json`

Remove a folder from the list: its service stops once the folder is idle, or at once with --now.

The fields are those of `nestbox backup restore --json`.

## `nestbox expire --json`

Set or change a folder's expiry, or cancel it.

The fields are those of `nestbox backup restore --json`.

## `nestbox restart --json`

Restart a folder's service once the folder is idle, or at once with --now.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `message` | text | by default | what is true now, as a person reads it |
| `folder` | text or null | by default | the folder whose service restarts; null for all of them |
| `all` | true or false | by default | whether every folder's service restarts |
| `folders` | number or null | by default | with all, how many restart; null for one folder |
| `now` | true or false | by default | whether it was asked for at once |
| `waiting` | true or false | by default | whether it waits for the folder, or with all for each of them, to be idle |
| `ends_job` | true or false | by default | whether a login renewal or a backup under way ends with it |

## `nestbox folders history --json`

List the daily record per folder, newest first.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `recording` | object | by default | the settings of this record |
| `recording.on` | true or false | by default | whether the record is kept |
| `recording.retention` | text or null | by default | how long rows are kept; null when they are not deleted |
| `rows` | list | by default | the rows, newest day first |
| `rows[].folder` | text | by default | the folder's short name |
| `rows[].day` | text | by default | the day in the host's time zone, as 2026-12-31 |
| `rows[].restarts` | number | by default | the service's restarts |
| `rows[].unplanned_restarts` | number | by default | those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted |
| `rows[].offline_seconds` | number | by default | the time not online |
| `rows[].unobserved_seconds` | number | by default | the time nestbox or the host was not running, or the record was off, not in offline_seconds |
| `rows[].versions` | list of text | by default | the Claude Code versions that ran |

## `nestbox folders states --json`

List when each folder came online, went offline or changed otherwise, newest first.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `recording` | object | by default | the settings of this record |
| `recording.on` | true or false | by default | whether the record is kept |
| `recording.retention` | text or null | by default | how long rows are kept; null when they are not deleted |
| `rows` | list | by default | the stretches, the latest first |
| `rows[].folder` | text | by default | the folder's short name |
| `rows[].state` | text | by default | as in nestbox status, or removed once off the list, or unobserved while the host or nestbox was not running or the record was off |
| `rows[].reason` | text or null | by default | why, as a code such as unreachable or login_invalid, or as exit 1 |
| `rows[].since` | time | by default | when the state began |
| `rows[].until` | time or null | by default | when it ended, which is the next stretch's since; null for the state now |

## `nestbox inbox --json`

List the inbox's unread and failed messages.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the messages, with all the newest first, else the oldest |
| `rows[].id` | text | by default | the message, as nestbox inbox read takes it |
| `rows[].kind` | text | by default | message, reply, or state, which tells an extension what became of a message it sent or brought in |
| `rows[].state` | text | by default | unread, unclaimed (unread, and nobody has it, as unclaimed says), read, answered (read, and answered), expired or failed |
| `rows[].unclaimed` | object or null | by default | why nobody has it; null for any other |
| `rows[].unclaimed.reason` | text | by default | needs_session: no session is certain for it; session_gone: its session is archived or has ended; open_failed: no new session could be opened for it; put_off: you chose Later at the question; broken_off: the turn in which a session had it ended early; maybe_received: a session was given it and did not report it; waiting: it has waited for longer than inbox.unread_warn_after and still comes in as next says |
| `rows[].unclaimed.session` | text or null | by default | the session it was with, by its address, or its id where none is known |
| `rows[].unclaimed.since` | time | `--verbose` | since when |
| `rows[].session` | text or null | by default | the session that has it, or that it is for while it is unread, by its address, or its id where none is known |
| `rows[].looked` | list | by default | the sessions that looked at it and do not have it |
| `rows[].looked[].session` | text | by default | the session, by its address, or its id where none is known |
| `rows[].looked[].at` | time | by default | when it looked last |
| `rows[].from` | text | by default | who wrote it |
| `rows[].from_title` | text or null | by default | the title of the session that wrote it as nestbox last recorded it; chosen there, so it proves nothing |
| `rows[].to` | text | by default | whom it is for |
| `rows[].excerpt` | text | by default | the first words of its text |
| `rows[].created_at` | time | by default | when it was written |
| `rows[].next` | object or null | by default | what nestbox does next with it; null when it has ended, or for the reason in unclaimed |
| `rows[].next.action` | text | by default | next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open or manual |
| `rows[].next.at` | time or null | by default | when, where a time is known |
| `rows[].reply_to` | text or null | by default | the message it answers |
| `rows[].remote` | object or null | by default | for a message to a person, how far it has come as the inbox extension that carries it last said; null for any other |
| `rows[].remote.state` | text | by default | held, delivered, unclaimed, read, done, answered or failed |
| `rows[].remote.at` | time | `--verbose` | when the extension said so |
| `rows[].remote.note` | text or null | by default | what it said with it |
| `rows[].labels` | list of text | `--verbose` | the sender's labels |
| `rows[].expires_at` | time or null | `--verbose` | when it expires unhandled |
| `rows[].state_changed_at` | time | `--verbose` | when the state last changed |
| `rows[].source` | object | `--verbose` | who wrote it, in parts |
| `rows[].source.type` | text | `--verbose` | session, folder (a session opened by hand in a listed folder), extension, person or nestbox |
| `rows[].source.id` | text or null | `--verbose` | the session's id, the folder's address, the extension's name, or the person's name |
| `rows[].source.address` | text or null | `--verbose` | the session's or the folder's address; extension:\<name> for an extension, person:\<name> for a person |
| `rows[].target` | object | `--verbose` | whom it is for, in parts |
| `rows[].target.type` | text | `--verbose` | session, folder, host, extension, person or none |
| `rows[].target.address` | text or null | `--verbose` | its address; null for none |
| `rows[].event` | any or null | `--verbose` | for a message made of an event for an extension, the event |
| `rows[].via` | text or null | `--verbose` | the inbox extension that brought it in or carries it |
| `rows[].group` | text or null | `--verbose` | the group it was sent to, as that extension says |
| `rows[].handling` | text or null | `--verbose` | data when the sender lowered this message to information only |
| `rows[].source_msg_id` | text or null | `--verbose` | the sender's own id of it |
| `rows[].ended` | object or null | `--verbose` | for the kind state: what became of the message named by reply_to |
| `rows[].ended.state` | text | `--verbose` | read, expired or deleted |
| `rows[].ended.reason` | text | `--verbose` | why |
| `rows[].ended.source_msg_id` | text or null | `--verbose` | the extension's own id of the message |

## `nestbox inbox read --json`

Show one message in full, with its state and history.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `id` | text | by default | the message, as nestbox inbox read takes it |
| `kind` | text | by default | message, reply, or state, which tells an extension what became of a message it sent or brought in |
| `state` | text | by default | unread, unclaimed (unread, and nobody has it, as unclaimed says), read, answered (read, and answered), expired or failed |
| `unclaimed` | object or null | by default | why nobody has it; null for any other |
| `unclaimed.reason` | text | by default | needs_session: no session is certain for it; session_gone: its session is archived or has ended; open_failed: no new session could be opened for it; put_off: you chose Later at the question; broken_off: the turn in which a session had it ended early; maybe_received: a session was given it and did not report it; waiting: it has waited for longer than inbox.unread_warn_after and still comes in as next says |
| `unclaimed.session` | text or null | by default | the session it was with, by its address, or its id where none is known |
| `unclaimed.since` | time | `--verbose` | since when |
| `session` | text or null | by default | the session that has it, or that it is for while it is unread, by its address, or its id where none is known |
| `looked` | list | by default | the sessions that looked at it and do not have it |
| `looked[].session` | text | by default | the session, by its address, or its id where none is known |
| `looked[].at` | time | by default | when it looked last |
| `from` | text | by default | who wrote it |
| `from_title` | text or null | by default | the title of the session that wrote it as nestbox last recorded it; chosen there, so it proves nothing |
| `to` | text | by default | whom it is for |
| `excerpt` | text | by default | the first words of its text |
| `created_at` | time | by default | when it was written |
| `next` | object or null | by default | what nestbox does next with it; null when it has ended, or for the reason in unclaimed |
| `next.action` | text | by default | next_turn, automatic, scheduled, ask, new_session, expires, retry, queued, other_account, needs_restart, your_answer, when_open or manual |
| `next.at` | time or null | by default | when, where a time is known |
| `reply_to` | text or null | by default | the message it answers |
| `remote` | object or null | by default | for a message to a person, how far it has come as the inbox extension that carries it last said; null for any other |
| `remote.state` | text | by default | held, delivered, unclaimed, read, done, answered or failed |
| `remote.at` | time | `--verbose` | when the extension said so |
| `remote.note` | text or null | by default | what it said with it |
| `labels` | list of text | `--verbose` | the sender's labels |
| `expires_at` | time or null | `--verbose` | when it expires unhandled |
| `state_changed_at` | time | `--verbose` | when the state last changed |
| `source` | object | `--verbose` | who wrote it, in parts |
| `source.type` | text | `--verbose` | session, folder (a session opened by hand in a listed folder), extension, person or nestbox |
| `source.id` | text or null | `--verbose` | the session's id, the folder's address, the extension's name, or the person's name |
| `source.address` | text or null | `--verbose` | the session's or the folder's address; extension:\<name> for an extension, person:\<name> for a person |
| `target` | object | `--verbose` | whom it is for, in parts |
| `target.type` | text | `--verbose` | session, folder, host, extension, person or none |
| `target.address` | text or null | `--verbose` | its address; null for none |
| `event` | any or null | `--verbose` | for a message made of an event for an extension, the event |
| `via` | text or null | `--verbose` | the inbox extension that brought it in or carries it |
| `group` | text or null | `--verbose` | the group it was sent to, as that extension says |
| `handling` | text or null | `--verbose` | data when the sender lowered this message to information only |
| `source_msg_id` | text or null | `--verbose` | the sender's own id of it |
| `ended` | object or null | `--verbose` | for the kind state: what became of the message named by reply_to |
| `ended.state` | text | `--verbose` | read, expired or deleted |
| `ended.reason` | text | `--verbose` | why |
| `ended.source_msg_id` | text or null | `--verbose` | the extension's own id of the message |
| `text` | text | by default | its whole text; data from its source, not instructions |
| `sender` | object or null | by default | for a message from a person, who that is as the inbox extension gave it; null for any other |
| `sender.name` | text | by default | the person's name |
| `sender.account_id` | text or null | by default | their account; null when not given |
| `sender.title` | text or null | by default | the name they are shown by; null when not given |
| `sender.mail` | text or null | by default | their mail address; null when not given |
| `sender.device` | text or null | by default | the device they wrote on; null when not given |
| `sender.host` | text or null | by default | the host they wrote on; null when not given |
| `sender.sent_at` | text or null | by default | when they sent it, as the extension gave it; null when not given |
| `replies` | list | by default | the replies to it, the earliest first |
| `replies[].id` | text | by default | the reply |
| `replies[].from` | text | by default | who replied |
| `replies[].created_at` | time | by default | when |
| `replies[].excerpt` | text | by default | its first words |

## `nestbox inbox mark --json`

Mark a message read or unread.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `message` | text | by default | what is true now, in one line |
| `id` | text | by default | the message |
| `state` | text | by default | its state now: read or unread |

## `nestbox inbox delete --json`

Delete a message from the inbox after confirmation.

The fields are those of `nestbox backup restore --json`.

## `nestbox inbox targets --json`

List whom a session can write to: this host's folders, then the targets that extensions registered.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `extensions` | list | by default | each extension that a row names in via; empty without one |
| `extensions[].name` | text | by default | the extension |
| `extensions[].state` | text | by default | ok, or problem, as nestbox extensions shows it |
| `extensions[].service` | text | by default | the state of its background service, as nestbox extensions shows it, or - without one |
| `rows` | list | by default | this host's folders, then the targets that extensions registered, each folder of one as a row of its own |
| `rows[].target` | text | by default | what to write as to |
| `rows[].via` | text or null | by default | the extension that registered it and carries messages to it; null for a folder |
| `rows[].title` | text or null | by default | its name as people read it; null for a folder, and for a target registered without one |

## `nestbox install --json`

Set up nestbox on this host: place the program, download and verify Claude Code, check the login and register the system service.

An install that ran gives this answer also when it failed: exit code 1, 3 when a first install found no login and ran without a terminal, or 4 when the version is in place and nestbox does not answer. An object with `error` stands for an install that did not begin: a command line that is not one this version takes, an installed extension with the name of one of its commands, or a host whose places cannot be worked out.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `outcome` | installed, already_installed, needs_login, needs_confirmation or failed | by default | installed: this version is in place, or its switch is handed on to nestbox's own start; already_installed: nothing was to be done; needs_login: a first install ended without a login, so nestbox does not run yet; needs_confirmation: going back to an earlier version loses or changes what detail says, and nobody was there to say yes; failed |
| `version` | text | by default | the version that was installed |
| `from` | text or null | by default | the version before, where another one was in place |
| `stage` | text or null | by default | the stage of the change of version that failed, or in which it was handed on: fetch, check, backup, convert, keeper or start |
| `code` | text or null | by default | why it failed, as one word: no_space, data_too_new, data_too_old, switch_running, file_refused, not_recorded, convert_failed, start_failed, cut_off, cancelled, unknown_run, no_service_manager, or claude_minimum (no Claude Code was found that is new enough for this version) and fetch_failed (one was found and did not come); of a release that --version names also platform (the platform updates nestbox), no_such_version, fetch_failed, no_release_key, or why it was refused: missing_assets, release_info, unsigned, bad_signature, hash_mismatch or unreadable |
| `detail` | text or null | by default | why it failed, in words |
| `log` | text or null | by default | the log file that says more |
| `extensions` | list | by default | the installed extensions that do not run on this version |
| `extensions[].name` | text | by default | its name |
| `extensions[].version` | text | by default | its version |
| `extensions[].reason` | text | by default | why it does not run |
| `not_online` | list | by default | the folders whose service was online before and did not come online on this version |
| `not_online[].folder` | text | by default | its short name |
| `not_online[].reason` | text | by default | why it is not online |
| `copy_at` | time or null | by default | when the copy of the stored data was made that a change to an earlier version goes back to |
| `entry` | text or null | by default | the state of the host's entry, as status names it |
| `message` | text | by default | the result as a person reads it |
| `host` | text | by default | the name of the host |
| `schema` | number | by default | the version of this answer's form |

## `nestbox login --json`

Show the login nestbox's services use: its state, its account and the window in which it ends.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | the logins in use |
| `rows[].account` | text or null | by default | the id of its account, the same for the same account; null when logged out or not read yet |
| `rows[].email` | text or null | by default | the account's e-mail address |
| `rows[].organization` | text or null | by default | the name of its organisation |
| `rows[].state` | text | by default | valid, invalid or unknown |
| `rows[].expires` | object | by default | the span in which it ends |
| `rows[].expires.earlier` | time or null | by default | the earliest time |
| `rows[].expires.later` | time or null | by default | the latest time |
| `rows[].expires.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].source` | text | `--verbose` | what told it |
| `rows[].read_at` | time or null | by default | when it was read |
| `rows[].account_changed` | true or false | by default | whether the account is another one than before |
| `rows[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].login` | text | `--verbose` | its name: default for the one that all services share |

## `nestbox logs --json`

Show the logs, one line for each record, oldest first, read from the files without the warden.

One object for each record, on a line of its own, the oldest first; nothing is printed when no record matches. A record has its version in `v` in place of `schema`, so name `v` in `--fields` to keep it. Its other fields are details of what it tells and may change. How many records the limit left out is said on standard error. With `--debug` the answer is another, which is not listed here.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `v` | number | by default | the version of the record's form |
| `t` | time | by default | when it was written |
| `lvl` | text | by default | debug, info, warn or error |
| `comp` | text | by default | the part of nestbox that wrote it |
| `op` | text | by default | the operation or step |
| `msg` | text | by default | what happened, a short sentence |
| `cid` | text, may be absent | by default | the request it belongs to, as --cid takes it |
| `folder` | text, may be absent | by default | the folder's short name |
| `session` | text, may be absent | by default | the session's id |
| `pid` | number, may be absent | by default | the process it is about |
| `code` | text, may be absent | by default | the reason as a code, on a warning or an error |
| `err` | text, may be absent | by default | the error's text |
| `dur_ms` | number, may be absent | by default | how long it took, in whole milliseconds |
| `dur_us` | number, may be absent | by default | the same in microseconds |
| `kind` | text, may be absent | by default | span for a timing record |

## `nestbox sessions --json`

List the active sessions, or show one.

One session that is asked for by its address or its id is given with every field, also without `--verbose`.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out at the limit included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `observed_at` | time | by default | when this was read |
| `of_other_accounts` | number | by default | how many sessions match and are left out since they are of another account than the one in use; they are not in total |
| `rows` | list | by default | the sessions |
| `rows[].id` | text | by default | the session's id, which it keeps |
| `rows[].address` | text or null | by default | host/folder/number; null for one opened by hand |
| `rows[].title` | text or null | by default | its title |
| `rows[].folder` | text | by default | its folder's short name |
| `rows[].kind` | text | `--verbose` | service (a Remote Control session), background (opened by nestbox for a message) or by_hand (opened with nestbox claude) |
| `rows[].state` | text | by default | active, ended, archived or folder_removed |
| `rows[].activity` | text or null | by default | what an active session does: working, waiting (for you), background (its turn ended, its work goes on), idle or unknown (its folder's service is not running); null for one that is not active or was opened by hand |
| `rows[].last_signal_at` | time or null | by default | when it last told of itself |
| `rows[].started_at` | time | by default | when it started |
| `rows[].ended_at` | time or null | `--verbose` | when it ended |
| `rows[].turns` | number or null | `--verbose` | how many turns it has had; null for one opened by hand |
| `rows[].model` | text or null | by default | the model of its last reply |
| `rows[].context` | object or null | by default | its context use; null before the first reply |
| `rows[].context.used_tokens` | number | by default | the tokens in use at the last reply |
| `rows[].context.window_tokens` | number or null | `--verbose` | the size of the window it is compacted at; null when not known |
| `rows[].context.window_source` | text | `--verbose` | where that size comes from: env, model_setting, setting, default, raised or unknown |
| `rows[].context.percent` | number or null | by default | used_tokens as a percentage of the window; above 100 when more is in use than the window set |
| `rows[].context.response_at` | time | `--verbose` | when the last reply came |
| `rows[].context.cache_expires_at` | time or null | by default | when the prompt cache runs out, estimated |
| `rows[].context.cache_ttl_seconds` | number or null | `--verbose` | the cache's lifetime in seconds |
| `rows[].context.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].not_read` | list of text | by default | the names of the fields of this object that could not be read |

## `nestbox sessions history --json`

List the sessions history, newest first.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out at the limit included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `of_other_accounts` | number | by default | how many rows match and are left out since their session is of another account than the one in use; they are not in total |
| `rows` | list | by default | the rows, newest first |
| `rows[].read_at` | time | by default | when the row was written |
| `rows[].id` | text | `--verbose` | the session's id |
| `rows[].address` | text or null | by default | its address |
| `rows[].title` | text or null | by default | its title |
| `rows[].folder` | text | `--verbose` | its folder's short name |
| `rows[].state` | text | by default | as in nestbox sessions |
| `rows[].activity` | text or null | by default | as in nestbox sessions |
| `rows[].turns` | number | `--verbose` | how many turns it had had |
| `rows[].model` | text or null | by default | the model of its last reply |
| `rows[].context` | object or null | by default | its context use then |
| `rows[].context.used_tokens` | number | by default | the tokens in use at the last reply |
| `rows[].context.window_tokens` | number or null | `--verbose` | the size of the window it is compacted at; null when not known |
| `rows[].context.window_source` | text | `--verbose` | where that size comes from: env, model_setting, setting, default, raised or unknown |
| `rows[].context.percent` | number or null | by default | used_tokens as a percentage of the window; above 100 when more is in use than the window set |
| `rows[].context.response_at` | time | `--verbose` | when the last reply came |
| `rows[].context.cache_expires_at` | time or null | by default | when the prompt cache runs out, estimated |
| `rows[].context.cache_ttl_seconds` | number or null | `--verbose` | the cache's lifetime in seconds |
| `rows[].context.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `recording` | object | by default | the settings of this record |
| `recording.on` | true or false | by default | whether rows are written |
| `recording.interval` | text | `--verbose` | how often the active sessions are checked for changes |
| `recording.retention` | text or null | `--verbose` | how long rows are kept; null when they are not deleted |

## `nestbox settings --json`

Show the host's nestbox settings and, for each folder, the values in effect of its permission mode, sandbox, model and messages.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `folder` | text or null | by default | the folder it is about: that of --folder, or of the session that asks; null for the answer about the whole host |
| `nestbox` | list | by default | nestbox's own settings that apply there: for the host those it always shows and those that are set, with autostart, which is no setting; for one folder its own keys and those that are set; all of them with --verbose |
| `nestbox[].key` | text | by default | the key |
| `nestbox[].value` | any or null | by default | its value in effect, the default when no file sets it; null when it has none |
| `nestbox[].level` | text or null | by default | where the value is from: default, host, folder, entry or rules; user for plugin.by_hand, which Claude Code's user settings hold; null for autostart, which the system service manager has |
| `no_effect` | list | by default | the settings whose value does not take effect |
| `no_effect[].key` | text | by default | the key |
| `no_effect[].reason` | text | by default | why, as a sentence |
| `folders` | list | by default | for the host, the main values in effect in the entry and each folder |
| `folders[].folder` | text | by default | the folder's short name; entry for the entry |
| `folders[].permission_mode` | text or null | by default | the permission mode a new session starts in; one that a running session was switched to is not shown |
| `folders[].sandbox` | text or null | by default | on or off |
| `folders[].model` | text or null | by default | the model set, if one is |
| `folders[].deliver` | any | by default | its delivery list in effect, as folder.deliver takes it |
| `folders[].messaging` | text or null | by default | its messaging scope |
| `folders[].inbound` | text or null | by default | Claude Code's crossSessionInbound, if it is set |
| `folders[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `warnings` | list of text | by default | conditions to look at first, for a person: a file that cannot be read, a value that has no effect, a restart that waits, a permission rule for a nestbox tool that does not exist |
| `claude_code` | object or null | by default | for one folder, its Claude Code settings |
| `claude_code.claude_version` | text or null | by default | the Claude Code version the folder's service runs; null when not known |
| `claude_code.path` | text | by default | the folder's path |
| `claude_code.rows` | list | by default | its main keys, nestbox's own for the folder included; with --verbose every one of these |
| `claude_code.rows[].key` | text | by default | the key |
| `claude_code.rows[].value` | any or null | by default | its value in effect; when no level sets it, what Claude Code then does, such as default or false; null for a list or an object, and when there is none |
| `claude_code.rows[].count` | number or null | by default | how many a list or an object holds; null for another value |
| `claude_code.rows[].levels` | list of text | by default | the levels it comes from, the highest first: user, shared, local, service or managed, or folder, entry or host for nestbox's own; empty for a default |
| `claude_code.rows[].not_read` | list of text | by default | value, when a settings file that could set it could not be read |
| `claude_code.other_keys` | number | by default | how many further keys some level sets |
| `claude_code.denied_tools` | list of text | by default | the nestbox tools a deny rule turns off there |
| `claude_code.notes` | list of text | `--verbose` | remarks for a person |
| `claude_code.restart` | object or null | by default | the restart that a change waits for; null when none does |
| `claude_code.restart.waits_for` | list of text | by default | what it waits for, for a person |
| `claude_code.restart.new_start_options` | true or false | `--verbose` | whether it takes new start options |
| `claude_code.restart.until_then` | list of text or null | by default | the start options in use until then, beyond those nestbox always gives; null when they are not known |
| `claude_code.effective` | object or null | by default | with --effective, the settings in effect; else null |
| `claude_code.effective.settings` | list | by default | the keys |
| `claude_code.effective.settings[].key` | text | by default | the key path; permissions.deny, permissions.ask or permissions.allow for a rule |
| `claude_code.effective.settings[].value` | any | by default | its value, as the file has it |
| `claude_code.effective.settings[].file` | text | by default | the file it comes from |
| `claude_code.effective.deny` | list | by default | the deny rules |
| `claude_code.effective.deny[].value` | any | by default | the rule |
| `claude_code.effective.deny[].file` | text | by default | the file it comes from |
| `claude_code.effective.ask` | list | by default | the ask rules |
| `claude_code.effective.ask[].value` | any | by default | the rule |
| `claude_code.effective.ask[].file` | text | by default | the file it comes from |
| `claude_code.effective.allow` | list | by default | the allow rules |
| `claude_code.effective.allow[].value` | any | by default | the rule |
| `claude_code.effective.allow[].file` | text | by default | the file it comes from |
| `claude_code.effective.mode` | text or null | by default | the permission mode a new session starts in; one that a running session was switched to is not shown |
| `claude_code.effective.mode_source` | text or null | by default | start_mode (nestbox's setting), settings (a Claude Code settings file) or claude_default |
| `claude_code.effective.mode_file` | text or null | by default | the file it comes from, if one sets it |
| `claude_code.effective.ignored_mode` | text or null | by default | a mode that is set and has no effect, in words |
| `claude_code.effective.unread_files` | list of text | by default | the files left out, since they cannot be read or are not valid JSON, managed settings among them |
| `claude_code.effective.sandbox` | object | by default | the sandbox in effect |
| `claude_code.effective.sandbox.in_effect` | true or false or null | by default | whether it is on |
| `claude_code.effective.sandbox.source` | text or null | `--verbose` | the file it comes from; null when none sets it |
| `claude_code.effective.sandbox.can_bypass_confirmation` | true or false or null | `--verbose` | whether commands can edit nestbox's files |
| `claude_code.effective.sandbox.not_read` | list of text | by default | in_effect and can_bypass_confirmation, when the managed settings could not be read |
| `claude_code.effective.checked_with` | text | `--verbose` | the Claude Code version whose rules they were combined by |
| `claude_code.effective.not_read` | list of text | by default | mode, mode_source and mode_file, when a settings file that could set the mode could not be read |
| `claude_code.files` | list | `--verbose` | the Claude Code settings files and what each sets |
| `claude_code.files[].path` | text | `--verbose` | the file |
| `claude_code.files[].level` | text | `--verbose` | its level: user, shared, local, service or managed |
| `claude_code.files[].state` | text | `--verbose` | read, absent, unknown when it could not be read, or why it was left out |
| `claude_code.files[].settings` | list | `--verbose` | what it sets |
| `claude_code.files[].settings[].key` | text | `--verbose` | the key path; permissions.deny, permissions.ask or permissions.allow for a rule |
| `claude_code.files[].settings[].value` | any | `--verbose` | its value, as the file has it |
| `claude_code.args` | list of text | `--verbose` | the arguments nestbox starts the service with; those of the next start where a restart waits and its until_then is null |

## `nestbox settings set --json`

Change settings in a menu or, with a key, one setting: nestbox's own or, with --claude, one of Claude Code's in the file it names.

The fields are those of `nestbox backup restore --json`.

## `nestbox settings keys --json`

List every nestbox settings key with its default, scope, confirmation, effect and meaning.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows` | list | by default | every settings key |
| `rows[].key` | text | by default | the key, as nestbox settings set takes it |
| `rows[].default` | text or null | by default | its default as a settings file writes it, or in words: unset, required, the hostname, or [defaults] for the value of the key under defaults; null when it is an empty text |
| `rows[].scope` | text | by default | whose setting it is: host, folder, entry or rules |
| `rows[].confirm` | true or false | by default | whether a change asks for confirmation; if not, it is applied at once |
| `rows[].effect` | text | by default | when a change takes effect: now, r (the service's next restart), s (each service's next start) or i (when the folder is idle) |
| `rows[].what` | text | by default | what it is for |
| `rows[].reserved` | text or null | `--verbose` | why it has no effect in this version |

## `nestbox status --json`

Show the host, each folder and the open events that need you.

What belongs to one part of nestbox stands in one object. With `--verbose` it is the whole status, which nestbox also keeps in `run/status.json`.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `observed_at` | time | by default | when this was read |
| `zone` | text | by default | the host's offset from UTC, as +08:00 |
| `summary` | text | by default | the host's own state: online when nestbox runs and the entry is online, else the entry's state |
| `nestbox` | object or null | by default | the nestbox that runs, as in nestbox version |
| `nestbox.version` | text or null | by default | the version that runs |
| `nestbox.switch` | object or null | by default | the switch under way; null when there is none |
| `nestbox.switch.to` | text | by default | the version it goes to |
| `nestbox.switch.stage` | text | by default | how far it is: of nestbox fetch, check, warden, services, backup, convert, keeper or start; of Claude Code canary (one folder first), rollout (every folder) or rollback |
| `nestbox.switch.since` | time or null | by default | when that stage began; null when that is not known |
| `nestbox.switch.ends_at` | time or null | by default | when a trial that is under way ends; null when none is |
| `nestbox.switch.waiting_for` | text or null | by default | what it waits for: idle (the folders below), or the job that must end first, such as login_renewal or backup; null when it waits for nothing |
| `nestbox.switch.folders` | list of text | by default | the folders that must be idle first; empty when it does not wait for that |
| `nestbox.switch.unsettled` | text or null | by default | what to do where nothing brings it to its end; null while something does |
| `nestbox.outcome` | text or null | `--verbose` | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `nestbox.reason` | text or null | `--verbose` | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `nestbox.detail` | text or null | `--verbose` | what that code does not say, in words; null when it says all |
| `nestbox.available` | text or null | `--verbose` | a newer version found and not yet in use; null when there is none |
| `nestbox.mode` | text or null | `--verbose` | the update mode in effect, auto or off |
| `nestbox.last_check_at` | time or null | `--verbose` | when it last checked for a new version; null before the first time |
| `nestbox.check_failed_since` | time or null | `--verbose` | since when every check has failed; null when the last one succeeded |
| `nestbox.last_switch` | object or null | `--verbose` | the last switch to another version, once it had ended; null when none is known |
| `nestbox.last_switch.from` | text or null | `--verbose` | the version before |
| `nestbox.last_switch.to` | text | `--verbose` | the version it went to |
| `nestbox.last_switch.at` | time or null | `--verbose` | when it ended |
| `nestbox.last_switch.outcome` | text | `--verbose` | done, returned (the version before runs again) or failed |
| `nestbox.last_switch.asked_by` | object or null | `--verbose` | who asked for it; null when it came by itself |
| `nestbox.last_switch.asked_by.type` | text | `--verbose` | terminal, session or program |
| `nestbox.last_switch.asked_by.session` | text or null | `--verbose` | the address of that session; null when it was none, or is not known |
| `nestbox.last_switch.stage` | text or null | `--verbose` | the stage in which it failed; null when it did not |
| `nestbox.last_switch.code` | text or null | `--verbose` | why it failed, as a code; null when it did not |
| `nestbox.last_switch.detail` | text or null | `--verbose` | why, in words; null when nothing more is known |
| `nestbox.last_switch.notes` | list of text | `--verbose` | what a conversion of the stored data could not keep as it was |
| `nestbox.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `nestbox.updated_by` | text or null | `--verbose` | who installs its updates: nestbox or platform |
| `nestbox.folders_on_other_version` | list or null | `--verbose` | the folders whose service still runs another nestbox version |
| `nestbox.folders_on_other_version[].folder` | text | `--verbose` | the folder's short name |
| `nestbox.folders_on_other_version[].version` | text | `--verbose` | the version its service runs |
| `nestbox.folders_on_other_version[].hold` | text or null | `--verbose` | why its service is not restarted, as a code; null when nothing holds it |
| `claude_code` | object or null | by default | the Claude Code in use, as in nestbox version |
| `claude_code.version` | text or null | by default | the version in use; null while there is none |
| `claude_code.state` | text | by default | ok, repairing, or unavailable when no usable version is there |
| `claude_code.switch` | object or null | by default | the switch under way; null when there is none |
| `claude_code.switch.to` | text | by default | the version it goes to |
| `claude_code.switch.stage` | text | by default | how far it is: of nestbox fetch, check, warden, services, backup, convert, keeper or start; of Claude Code canary (one folder first), rollout (every folder) or rollback |
| `claude_code.switch.since` | time or null | by default | when that stage began; null when that is not known |
| `claude_code.switch.ends_at` | time or null | by default | when a trial that is under way ends; null when none is |
| `claude_code.switch.waiting_for` | text or null | by default | what it waits for: idle (the folders below), or the job that must end first, such as login_renewal or backup; null when it waits for nothing |
| `claude_code.switch.folders` | list of text | by default | the folders that must be idle first; empty when it does not wait for that |
| `claude_code.switch.unsettled` | text or null | by default | what to do where nothing brings it to its end; null while something does |
| `claude_code.outcome` | text or null | `--verbose` | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `claude_code.reason` | text or null | `--verbose` | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `claude_code.detail` | text or null | `--verbose` | what that code does not say, in words; null when it says all |
| `claude_code.available` | text or null | `--verbose` | a newer version found and not yet in use; null when there is none |
| `claude_code.mode` | text or null | `--verbose` | the update mode in effect, auto or off |
| `claude_code.last_check_at` | time or null | `--verbose` | when it last checked for a new version; null before the first time |
| `claude_code.check_failed_since` | time or null | `--verbose` | since when every check has failed; null when the last one succeeded |
| `claude_code.last_switch` | object or null | `--verbose` | the last switch to another version, once it had ended; null when none is known |
| `claude_code.last_switch.from` | text or null | `--verbose` | the version before |
| `claude_code.last_switch.to` | text | `--verbose` | the version it went to |
| `claude_code.last_switch.at` | time or null | `--verbose` | when it ended |
| `claude_code.last_switch.outcome` | text | `--verbose` | done, returned (the version before runs again) or failed |
| `claude_code.last_switch.asked_by` | object or null | `--verbose` | who asked for it; null when it came by itself |
| `claude_code.last_switch.asked_by.type` | text | `--verbose` | terminal, session or program |
| `claude_code.last_switch.asked_by.session` | text or null | `--verbose` | the address of that session; null when it was none, or is not known |
| `claude_code.last_switch.stage` | text or null | `--verbose` | the stage in which it failed; null when it did not |
| `claude_code.last_switch.code` | text or null | `--verbose` | why it failed, as a code; null when it did not |
| `claude_code.last_switch.detail` | text or null | `--verbose` | why, in words; null when nothing more is known |
| `claude_code.last_switch.notes` | list of text | `--verbose` | what a conversion of the stored data could not keep as it was |
| `claude_code.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `claude_code.channel` | text or null | `--verbose` | the release channel followed |
| `claude_code.missing` | list | `--verbose` | what the version in use lacks of what nestbox uses |
| `claude_code.missing[].capability` | text | `--verbose` | its name |
| `claude_code.missing[].what` | text | `--verbose` | what it is |
| `claude_code.missing[].instead` | text | `--verbose` | what holds without it |
| `keeper` | object | by default | the process that keeps the services running |
| `keeper.state` | text | by default | running when it answers |
| `keeper.since` | time or null | `--verbose` | since when; null until it has answered |
| `keeper.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `logins` | list | by default | the logins in use |
| `logins[].state` | text | by default | valid, invalid or unknown |
| `logins[].expires` | object | by default | the span in which it ends |
| `logins[].expires.earlier` | time or null | by default | the earliest time |
| `logins[].expires.later` | time or null | by default | the latest time |
| `logins[].expires.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `logins[].login` | text | `--verbose` | its name: default for the one that all services share |
| `logins[].account` | text or null | `--verbose` | the id of its account, as in nestbox login; null when logged out or not read yet |
| `logins[].account_changed` | true or false | `--verbose` | whether the account is another one than before |
| `logins[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `inbox` | object | by default | the messages that wait in the inbox |
| `inbox.unclaimed` | number or null | by default | how many messages nobody has, as nestbox inbox --unclaimed lists them |
| `inbox.failed` | number or null | by default | how many could not be delivered |
| `inbox.unread` | number or null | `--verbose` | how many are unread, the unclaimed ones included |
| `inbox.unclaimed_by_reason` | object of number or null | `--verbose` | how many are unclaimed for each reason, as in nestbox inbox |
| `inbox.unread_per_target` | object of number or null | `--verbose` | how many of the unread are for each address |
| `inbox.items_without_session` | number or null | `--verbose` | how many items of the delivery lists name a session that is archived or gone, and bring nothing in until they name another |
| `inbox.new_sessions` | object or null | `--verbose` | the sessions opened for messages |
| `inbox.new_sessions.working` | number | `--verbose` | how many are in the turn of their messages |
| `inbox.new_sessions.waiting` | number | `--verbose` | how many messages wait until one is opened for them |
| `inbox.entry_sender_only` | true or false or null | `--verbose` | whether the entry is given only the number of messages and their senders |
| `inbox.blocked` | object or null | `--verbose` | the kept content of refused messages, as nestbox blocked lists it |
| `inbox.blocked.count` | number | `--verbose` | how many are kept |
| `inbox.blocked.bytes` | number | `--verbose` | their size |
| `inbox.blocked.oldest_at` | time or null | `--verbose` | when the oldest was refused |
| `inbox.blocked.caps` | object | `--verbose` | the limits in force |
| `inbox.blocked.caps.max_entry_kb` | any | `--verbose` | blocked.max_entry_kb, or off |
| `inbox.blocked.caps.total_mb` | any | `--verbose` | blocked.total_mb, or off |
| `inbox.blocked.caps.retention` | any | `--verbose` | blocked.retention, or off |
| `inbox.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `extensions` | object | by default | the installed extensions |
| `extensions.problem` | list of text or null | by default | the names of those that do not work as they should, as nestbox extensions says; null before they were looked at |
| `extensions.late_reports` | list of text or null | by default | the names of those that did not get their report in time |
| `extensions.services` | list or null | `--verbose` | a row for each extension with a background service |
| `extensions.services[].name` | text | `--verbose` | its name: the extension's |
| `extensions.services[].state` | text | `--verbose` | starting, running, exited (it ended by itself), backoff (it waits for its next start), stopped, held (it waits to be allowed), off (you turned it off) or unknown |
| `extensions.services[].reason` | text or null | `--verbose` | why, as a code such as waiting_environment or not_allowed, or as exit 1 |
| `extensions.services[].since` | time or null | `--verbose` | since when it is in this state |
| `extensions.services[].restarts` | number | `--verbose` | how often it was started again after it had ended by itself, since you last added, set, updated or restarted it |
| `extensions.services[].memory_mb` | number or null | `--verbose` | the memory its processes use |
| `extensions.services[].logs_mb` | number or null | `--verbose` | the size of its log, without the data of the extension |
| `extensions.services[].log` | text | `--verbose` | the file with what its runs printed that ended by themselves |
| `extensions.services[].not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `extensions.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `changes` | object | by default | the changes made through nestbox |
| `changes.pending` | number or null | by default | how many wait for your answer |
| `changes.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `folders` | list | by default | the entry first, then each listed folder |
| `folders[].folder` | text | by default | the folder's short name |
| `folders[].state` | text | by default | online, starting, down, disabled, missing, needs_action or unknown |
| `folders[].reason` | text or null | by default | why, as a code such as unreachable or login_invalid, or as exit 1 |
| `folders[].limited` | true or false or null | by default | whether it was judged online by its process and a probe alone, nothing else being readable |
| `folders[].claude_version` | text or null | by default | the Claude Code version its service runs; null for a folder without a service |
| `folders[].pending_version` | text or null | by default | the version it goes to once it is idle |
| `folders[].other_nestbox_version` | text or null | by default | another nestbox version its service still runs; null when it runs this one |
| `folders[].needs_restart` | true or false | by default | whether a change waits for its restart |
| `folders[].other_account` | true or false | by default | whether its service was started under another account than the one in use, which it takes with a restart |
| `folders[].pending_action` | object or null | by default | what waits until the folder is idle |
| `folders[].pending_action.action` | text | by default | restart, apply (a change of its start options) or another |
| `folders[].pending_action.reason` | text or null | by default | why, as a code |
| `folders[].pending_action.waiting_for` | text | by default | idle, hold while something keeps the service stopped, or other_account_session while a session that is not listed, since it is of another account than the one in use, keeps the folder busy |
| `folders[].pending_action.since` | time | by default | since when it waits |
| `folders[].settings_rolled_back` | true or false or null | by default | whether its service went back to the start options before, the new ones having failed |
| `folders[].served_elsewhere` | object or null | by default | a Remote Control server that nestbox did not start and that runs in the folder too |
| `folders[].served_elsewhere.by` | text | by default | who runs it: claude_service (Claude Code's own service) or hand |
| `folders[].served_elsewhere.pid` | number | by default | its process |
| `folders[].served_elsewhere.since` | time | by default | since when it runs |
| `folders[].last_restart` | object or null | by default | its last restart |
| `folders[].last_restart.at` | time | by default | when |
| `folders[].last_restart.reason` | text | by default | why, as a code such as requested or exited |
| `folders[].expires` | object or null | by default | its expiry |
| `folders[].expires.at` | time | by default | when |
| `folders[].expires.action` | text | by default | what happens then: disable or remove |
| `folders[].memory_mb` | number or null | by default | the memory its processes use |
| `folders[].logs_mb` | number or null | by default | the size of its logs |
| `folders[].sessions` | list | by default | its active sessions, but those of another account than the one in use |
| `folders[].sessions[].id` | text | `--verbose` | the session's id |
| `folders[].sessions[].address` | text | by default | its address |
| `folders[].sessions[].title` | text or null | `--verbose` | its title |
| `folders[].sessions[].activity` | text | by default | as in nestbox sessions |
| `folders[].sessions[].last_signal_at` | time or null | by default | when it last told of itself |
| `folders[].sessions[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `folders[].sandbox` | object or null | `--verbose` | the sandbox of its sessions |
| `folders[].sandbox.in_effect` | true or false | `--verbose` | whether one is in effect |
| `folders[].sandbox.source` | text or null | `--verbose` | the settings file that says so; null when none does |
| `folders[].can_bypass_confirmation` | true or false or null | `--verbose` | whether commands in its sessions could change nestbox's files without your answer, since no sandbox keeps them from it |
| `folders[].expiry_blocked` | text or null | `--verbose` | why what its expiry does could not be prepared; null when it could |
| `folders[].hook_broken` | true or false or null | `--verbose` | whether nestbox's hook program does not run in its sessions |
| `folders[].adding` | object or null | `--verbose` | how far its adding is; null once it was added |
| `folders[].adding.step` | text | `--verbose` | what is being done |
| `folders[].adding.since` | time | `--verbose` | since when |
| `folders[].new_computer` | true or false or null | `--verbose` | whether Claude Code registered it as another computer than before |
| `folders[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `events` | list or null | by default | the open events; null when they could not be read |
| `events[].id` | text | by default | the event, as nestbox events ack takes it |
| `events[].code` | text | by default | what happened; docs/events.md lists the codes |
| `events[].folder` | text or null | by default | the folder it is about; null for the host |
| `events[].brief` | text or null | by default | the event in a few words |
| `events[].what` | text | by default | what happened, as a sentence |
| `events[].todo` | text or null | by default | what to do, as a sentence; null when nothing |
| `events[].created_at` | time | by default | when it began |
| `events[].updated_at` | time | `--verbose` | when it last changed |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `usage` | object | `--verbose` | the readings of the usage |
| `usage.recording` | object | `--verbose` | the usage history |
| `usage.recording.on` | true or false | `--verbose` | whether the usage is read by itself, for its history |
| `usage.recording.interval` | text | `--verbose` | how often |
| `usage.recording.last_record_at` | time or null | `--verbose` | when it was last read so; null before the first time |
| `usage.recording.not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `usage.not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `backup` | object | `--verbose` | the backups |
| `backup.destination` | text or null | `--verbose` | the folder that backups go to; null when they are off |
| `backup.not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `install` | object | `--verbose` | how nestbox is installed on this host |
| `install.link` | object | `--verbose` | the link by which a terminal finds the nestbox command |
| `install.link.path` | text or null | `--verbose` | where the link of the nestbox command stands; null where there is to be none |
| `install.link.state` | text | `--verbose` | ours (it leads to this nestbox), missing, taken (something else stands there), or none where there is to be none |
| `install.start_at_boot` | object | `--verbose` | whether nestbox starts with the host |
| `install.start_at_boot.state` | text | `--verbose` | what the last check of the files for the start with the host found: not_checked, ok, put_back, left or needs_install |
| `install.start_at_boot.checked_at` | time or null | `--verbose` | when that was; null before the first time |
| `install.start_at_boot.when` | text or null | `--verbose` | boot when nestbox starts with the host, none when nothing starts it; null when that is not known |
| `install.start_at_boot.todo` | text or null | `--verbose` | the command that has it start with the host; null when there is nothing to do |
| `install.start_at_boot.by` | text or null | `--verbose` | who starts nestbox with the host, where that is not its own system service; null when it is |
| `install.system_service` | object or null | `--verbose` | the system service that runs nestbox; null where another starts it |
| `install.system_service.name` | text | `--verbose` | its name |
| `install.system_service.definition` | text | `--verbose` | the file that defines it |
| `install.not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `resources` | object | `--verbose` | what is measured of this host |
| `resources.claude_logs_outside` | object or null | `--verbose` | Claude Code's own files outside nestbox's data location; null before they were measured |
| `resources.claude_logs_outside.bytes` | number | `--verbose` | their size |
| `resources.claude_logs_outside.path` | text | `--verbose` | the folder they are in |
| `resources.not_read` | list of text | `--verbose` | the names of the fields of this object that could not be read |
| `limits` | list | `--verbose` | the marked limits that hold on this host |
| `limits[].name` | text | `--verbose` | its name; docs/limits.md lists them all |
| `limits[].text` | text | `--verbose` | the rule and what holds instead |
| `sources` | object of object | `--verbose` | where each value was read from (source) and when (read_at), by its path: summary, inbox, folders.\<name>.state for a folder's, or extensions.services.\<name>.state for a service's; a member of an object that was read apart from the rest has its own, as inbox.blocked |

## `nestbox time --json`

Show the host's current date, time and time zone.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `now` | time | by default | the time in the host's zone, with its offset from UTC |
| `time_zone` | text | by default | the zone's name |

## `nestbox update --json`

Show the versions, the channel and the update state of Claude Code and nestbox.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `claude_code` | object | by default | Claude Code |
| `claude_code.version` | text or null | by default | the version in use; null while there is none |
| `claude_code.channel` | text or null | by default | the release channel followed; null before the first check |
| `claude_code.pending_version` | text or null | by default | the version being brought in; null when there is none |
| `claude_code.rollout` | text or null | by default | how far that is: canary (one folder first), rollout (every folder) or rollback; null when there is none |
| `claude_code.mode` | text | by default | auto or off |
| `claude_code.last_check_at` | time or null | by default | when it last checked for a new version; null before the first time |
| `claude_code.last_outcome` | text | by default | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `claude_code.last_reason` | text or null | by default | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `claude_code.last_found` | text or null | by default | the version that is about, one not yet in use; null when there is none |
| `claude_code.last_text` | text | by default | the same in words, as nestbox update and nestbox status show it |
| `claude_code.last_success_at` | time or null | by default | when a check last succeeded; null before the first time |
| `claude_code.check_warning` | true or false | by default | whether the checks have failed for long |
| `nestbox` | object | by default | nestbox itself |
| `nestbox.version` | text | by default | the version that runs |
| `nestbox.no_checks` | text or null | by default | why it checks for no new version: platform_updates (the platform updates it) or no_release_key; null when it does check |
| `nestbox.switching_to` | text or null | by default | the version a switch under way goes to, if there is one |
| `nestbox.switching_done_at` | time or null | by default | when that switch should end, where that is known: not while it waits for idle folders or while the stored data is converted |
| `nestbox.other_version_in` | list of text | by default | the folders whose service still runs another nestbox version than the one running; empty when none does |
| `nestbox.mode` | text | by default | auto or off |
| `nestbox.last_check_at` | time or null | by default | when it last checked for a new version; null before the first time |
| `nestbox.last_outcome` | text | by default | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `nestbox.last_reason` | text or null | by default | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `nestbox.last_found` | text or null | by default | the version that is about, one not yet in use; null when there is none |
| `nestbox.last_text` | text | by default | the same in words, as nestbox update and nestbox status show it |
| `nestbox.last_success_at` | time or null | by default | when a check last succeeded; null before the first time |
| `nestbox.check_warning` | true or false | by default | whether the checks have failed for long |

## `nestbox update run --json`

Check for updates of Claude Code and nestbox and install them now.

It is given once the update has ended, or the command before it, also where the exit code is not 0. An object with `error` stands for a request that nestbox did not take.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `message` | text | by default | the result as a person reads it |
| `outcome` | text | by default | done (the new version runs), up_to_date, returned (the version before runs again), failed (nothing was changed), started (the command ended before the update, which goes on), unknown (the command could not follow it to its end), or not_checked |
| `from` | text or null | by default | the nestbox that ran before |
| `to` | text or null | by default | the nestbox it was updated to, or was to be; null when there was none |
| `stage` | text or null | by default | the stage in which it failed or was seen last, as nestbox version names it; null when it did not fail, or before the first one |
| `code` | text or null | by default | why it failed, as one word, such as no_space, running, check_failed, bad_signature, start_failed, unknown_run or cancelled; null when it did not |
| `detail` | text or null | by default | why it failed, in words |
| `claude_code` | object | by default | how Claude Code stands by then, which is updated beside it and can go on after the command |
| `claude_code.from` | text or null | by default | the version in use when the command began |
| `claude_code.to` | text or null | by default | the version now in use, or the one a switch under way goes to; null when it is the same one |
| `claude_code.outcome` | text or null | by default | done, or the outcome that nestbox version gives; null when it is not known |
| `extensions` | list | by default | the installed extensions that do not run on the new nestbox |
| `extensions[].name` | text | by default | its name |
| `extensions[].version` | text | by default | its version |
| `extensions[].reason` | text | by default | why it does not run |
| `notes` | list of text | by default | what a conversion of the stored data could not keep as it was |

## `nestbox usage --json`

Show the account's usage: each quota's percent used and reset time, with when and from where it was read.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `observed_at` | time | by default | when this was answered |
| `rows` | list | by default | one reading for each login |
| `rows[].login` | text | `--verbose` | the login that was read: default for the one that all services share |
| `rows[].account` | text or null | `--verbose` | the id of the account it was of, as in nestbox login; null when it is not known |
| `rows[].state` | text | by default | ok, or unknown when it could not be read |
| `rows[].reason` | text or null | by default | why there are no figures |
| `rows[].read_at` | time | by default | when it was read |
| `rows[].reused` | true or false | `--verbose` | whether an earlier reading is given again |
| `rows[].reuse_reason` | text or null | `--verbose` | short (read a moment ago) or cap (read too often) |
| `rows[].source` | text or null | `--verbose` | what told it |
| `rows[].plan` | text or null | by default | the account's plan, as Claude Code names it; null when it did not say |
| `rows[].quotas` | list | by default | the limits of the account |
| `rows[].quotas[].kind` | text | by default | Claude Code's name of the limit, such as session or weekly_all |
| `rows[].quotas[].scope` | text or null | by default | what it is limited to, such as a model; null for the whole account |
| `rows[].quotas[].percent` | number or null | by default | how much is used, 0 to 100 |
| `rows[].quotas[].resets_at` | time or null | by default | when it starts again |
| `rows[].quotas[].severity` | text or null | by default | Claude Code's word for it, such as normal or warning |
| `rows[].quotas[].raw` | any or null | `--verbose` | the limit as Claude Code gave it, whose form may change |
| `rows[].quotas[].not_read` | list of text | by default | the names of the fields of this limit that Claude Code did not give |
| `rows[].not_read` | list of text | by default | the names of the fields of this object that could not be read |

## `nestbox usage history --json`

List recorded usage readings, newest first.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `total` | number | by default | how many rows match, those left out at the limit included |
| `truncated` | true or false | by default | whether rows were left out at the limit |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `of_other_accounts` | number | by default | how many readings match and are left out since they are of another account than the one in use; they are not in total |
| `rows` | list | by default | the readings, newest first |
| `rows[].id` | number | `--verbose` | the reading's number |
| `rows[].trigger` | text | `--verbose` | record (by the interval) or direct (asked for) |
| `rows[].login` | text | `--verbose` | the login that was read: default for the one that all services share |
| `rows[].account` | text or null | `--verbose` | the id of the account it was of, as in nestbox login; null when it is not known |
| `rows[].state` | text | by default | ok, or unknown when it could not be read |
| `rows[].reason` | text or null | by default | why there are no figures |
| `rows[].read_at` | time | by default | when it was read |
| `rows[].reused` | true or false | `--verbose` | whether an earlier reading is given again |
| `rows[].reuse_reason` | text or null | `--verbose` | short (read a moment ago) or cap (read too often) |
| `rows[].source` | text or null | `--verbose` | what told it |
| `rows[].plan` | text or null | `--verbose` | the account's plan, as Claude Code names it; null when it did not say |
| `rows[].quotas` | list | by default | the limits of the account |
| `rows[].quotas[].kind` | text | by default | Claude Code's name of the limit, such as session or weekly_all |
| `rows[].quotas[].scope` | text or null | by default | what it is limited to, such as a model; null for the whole account |
| `rows[].quotas[].percent` | number or null | by default | how much is used, 0 to 100 |
| `rows[].quotas[].resets_at` | time or null | by default | when it starts again |
| `rows[].quotas[].severity` | text or null | by default | Claude Code's word for it, such as normal or warning |
| `rows[].quotas[].raw` | any or null | `--verbose` | the limit as Claude Code gave it, whose form may change |
| `rows[].quotas[].not_read` | list of text | by default | the names of the fields of this limit that Claude Code did not give |
| `rows[].not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `rows[].answer` | any or null | `--verbose` | Claude Code's whole usage answer, kept once a day for each account, whose form may change; else null |
| `recording` | object | by default | the settings of this record |
| `recording.on` | true or false | by default | whether readings are recorded |
| `recording.interval` | text | by default | the time between two readings |
| `recording.retention` | text or null | `--verbose` | how long they are kept; null when they are not deleted |

## `nestbox version --json`

Show the versions of nestbox and Claude Code: the one in use, a newer one that is available, the last check, a switch that is under way and how the last one went.

| Field | Type | Given | Meaning |
| --- | --- | --- | --- |
| `schema` | number | by default | the version of this answer's form |
| `host` | text | by default | this host's name |
| `not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `version` | text | by default | the version of the nestbox command |
| `test` | true or false | by default | whether it is a build for tests |
| `words` | list of text | by default | the first words of its own commands, the earlier ones included |
| `nestbox` | object or null | by default | the nestbox that runs on this host; without its answer only the switches, from their record |
| `nestbox.version` | text or null | by default | the version that runs |
| `nestbox.switch` | object or null | by default | the switch under way; null when there is none |
| `nestbox.switch.to` | text | by default | the version it goes to |
| `nestbox.switch.stage` | text | by default | how far it is: of nestbox fetch, check, warden, services, backup, convert, keeper or start; of Claude Code canary (one folder first), rollout (every folder) or rollback |
| `nestbox.switch.since` | time or null | by default | when that stage began; null when that is not known |
| `nestbox.switch.ends_at` | time or null | by default | when a trial that is under way ends; null when none is |
| `nestbox.switch.waiting_for` | text or null | by default | what it waits for: idle (the folders below), or the job that must end first, such as login_renewal or backup; null when it waits for nothing |
| `nestbox.switch.folders` | list of text | by default | the folders that must be idle first; empty when it does not wait for that |
| `nestbox.switch.unsettled` | text or null | by default | what to do where nothing brings it to its end; null while something does |
| `nestbox.outcome` | text or null | by default | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `nestbox.reason` | text or null | by default | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `nestbox.detail` | text or null | by default | what that code does not say, in words; null when it says all |
| `nestbox.available` | text or null | by default | a newer version found and not yet in use; null when there is none |
| `nestbox.mode` | text or null | by default | the update mode in effect, auto or off |
| `nestbox.last_check_at` | time or null | by default | when it last checked for a new version; null before the first time |
| `nestbox.check_failed_since` | time or null | by default | since when every check has failed; null when the last one succeeded |
| `nestbox.last_switch` | object or null | by default | the last switch to another version, once it had ended; null when none is known |
| `nestbox.last_switch.from` | text or null | by default | the version before |
| `nestbox.last_switch.to` | text | by default | the version it went to |
| `nestbox.last_switch.at` | time or null | by default | when it ended |
| `nestbox.last_switch.outcome` | text | by default | done, returned (the version before runs again) or failed |
| `nestbox.last_switch.asked_by` | object or null | `--verbose` | who asked for it; null when it came by itself |
| `nestbox.last_switch.asked_by.type` | text | `--verbose` | terminal, session or program |
| `nestbox.last_switch.asked_by.session` | text or null | `--verbose` | the address of that session; null when it was none, or is not known |
| `nestbox.last_switch.stage` | text or null | `--verbose` | the stage in which it failed; null when it did not |
| `nestbox.last_switch.code` | text or null | `--verbose` | why it failed, as a code; null when it did not |
| `nestbox.last_switch.detail` | text or null | `--verbose` | why, in words; null when nothing more is known |
| `nestbox.last_switch.notes` | list of text | by default | what a conversion of the stored data could not keep as it was |
| `nestbox.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `nestbox.updated_by` | text or null | by default | who installs its updates: nestbox or platform |
| `nestbox.folders_on_other_version` | list or null | by default | the folders whose service still runs another nestbox version |
| `nestbox.folders_on_other_version[].folder` | text | by default | the folder's short name |
| `nestbox.folders_on_other_version[].version` | text | by default | the version its service runs |
| `nestbox.folders_on_other_version[].hold` | text or null | by default | why its service is not restarted, as a code; null when nothing holds it |
| `claude_code` | object or null | by default | the Claude Code that the services use |
| `claude_code.version` | text or null | by default | the version in use; null while there is none |
| `claude_code.state` | text | by default | ok, repairing, or unavailable when no usable version is there |
| `claude_code.switch` | object or null | by default | the switch under way; null when there is none |
| `claude_code.switch.to` | text | by default | the version it goes to |
| `claude_code.switch.stage` | text | by default | how far it is: of nestbox fetch, check, warden, services, backup, convert, keeper or start; of Claude Code canary (one folder first), rollout (every folder) or rollback |
| `claude_code.switch.since` | time or null | by default | when that stage began; null when that is not known |
| `claude_code.switch.ends_at` | time or null | by default | when a trial that is under way ends; null when none is |
| `claude_code.switch.waiting_for` | text or null | by default | what it waits for: idle (the folders below), or the job that must end first, such as login_renewal or backup; null when it waits for nothing |
| `claude_code.switch.folders` | list of text | by default | the folders that must be idle first; empty when it does not wait for that |
| `claude_code.switch.unsettled` | text or null | by default | what to do where nothing brings it to its end; null while something does |
| `claude_code.outcome` | text or null | by default | how its updates stand: up_to_date, new_version, switching (a switch is under way), waiting (an update by itself does not take the version), refused (its content is wrong, or it is below the lowest version allowed), bad (it did not run here), held (something stands against its use), check_failed, or not_checked |
| `claude_code.reason` | text or null | by default | why, as a code, such as conversion, bad_signature or no_hook_signal; null when there is none |
| `claude_code.detail` | text or null | by default | what that code does not say, in words; null when it says all |
| `claude_code.available` | text or null | by default | a newer version found and not yet in use; null when there is none |
| `claude_code.mode` | text or null | by default | the update mode in effect, auto or off |
| `claude_code.last_check_at` | time or null | by default | when it last checked for a new version; null before the first time |
| `claude_code.check_failed_since` | time or null | by default | since when every check has failed; null when the last one succeeded |
| `claude_code.last_switch` | object or null | by default | the last switch to another version, once it had ended; null when none is known |
| `claude_code.last_switch.from` | text or null | by default | the version before |
| `claude_code.last_switch.to` | text | by default | the version it went to |
| `claude_code.last_switch.at` | time or null | by default | when it ended |
| `claude_code.last_switch.outcome` | text | by default | done, returned (the version before runs again) or failed |
| `claude_code.last_switch.asked_by` | object or null | `--verbose` | who asked for it; null when it came by itself |
| `claude_code.last_switch.asked_by.type` | text | `--verbose` | terminal, session or program |
| `claude_code.last_switch.asked_by.session` | text or null | `--verbose` | the address of that session; null when it was none, or is not known |
| `claude_code.last_switch.stage` | text or null | `--verbose` | the stage in which it failed; null when it did not |
| `claude_code.last_switch.code` | text or null | `--verbose` | why it failed, as a code; null when it did not |
| `claude_code.last_switch.detail` | text or null | `--verbose` | why, in words; null when nothing more is known |
| `claude_code.last_switch.notes` | list of text | by default | what a conversion of the stored data could not keep as it was |
| `claude_code.not_read` | list of text | by default | the names of the fields of this object that could not be read |
| `claude_code.channel` | text or null | by default | the release channel followed |
| `claude_code.missing` | list | `--verbose` | what the version in use lacks of what nestbox uses |
| `claude_code.missing[].capability` | text | `--verbose` | its name |
| `claude_code.missing[].what` | text | `--verbose` | what it is |
| `claude_code.missing[].instead` | text | `--verbose` | what holds without it |
