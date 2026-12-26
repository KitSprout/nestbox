<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# JSON for other programs

What another program reads from nestbox: the JSON of the queries, `nestbox <command> --json`. A query needs no terminal, changes nothing and, but for `usage`, which asks Claude Code, answers from what nestbox holds. It runs as the user nestbox runs as, on the same host.

- **What stays.** Every answer listed here is an object with `schema`, the version of its form (`logs` gives one object a line, with `v`). `--fields`, where the command takes it, picks the fields of the rows of a list, and leaves the rest of the answer as it is; in an answer that is not a list it picks from the whole, so name `schema` (in `logs`, `v`) there to get it. While that number stays the same, a field listed here keeps its name, type and meaning, and fields are only added: ignore one you do not know. A field that is not listed here, and the JSON of a command that is not, may change.
- **Words.** A state, reason or code can get new values; treat one you do not know as unknown. The sentences are for people and may be worded anew.
- **Times** are in RFC 3339, such as `2026-12-31T09:30:00Z`. A duration is written with its units, such as `10m`, `2160h` or `90d`.
- **Type.** "or null": the field is there with no value. "may be absent": the field is left out when it has none.
- **Not read.** In `nestbox status`, a value that could not be read is the text `unknown`, whatever the field's type.
- **Failure.** The exit code is not 0, and standard output holds an object with `error`: its `code`, `message` and `exit`. Exit code 4: nestbox is not running, not installed, or did not answer.
- **Lists** that keep growing are cut: `total` counts the rows that match, and `--limit 0` gives all.

A field of an object inside another is written with a dot, and `[]` stands for each row of a list.

## `nestbox backup --json`

Show the backup state: the destination, the schedule, the retention and the last run.

| Field | Type | Meaning |
| --- | --- | --- |
| `destination` | text | the folder the backups go to; empty when backups are off |
| `schedule` | text | the time of day they run, in the host's zone |
| `keep_count` | number | how many of the newest runs are kept whatever their age |
| `keep_age` | text | how old a run beside those may get |
| `running` | true or false | whether one runs now |
| `next_at` | time, may be absent | when the next one runs |
| `last` | object, may be absent | the last run; absent before the first |
| `last.at` | time | when it ran |
| `last.trigger` | text | schedule or request |
| `last.destination` | text | where it went |
| `last.run_dir` | text, may be absent | the folder of this run |
| `last.files` | number | how many files it holds |
| `last.copied` | number | how many of them were copied anew |
| `last.bytes` | number | the bytes copied |
| `last.manifest_sha256` | text, may be absent | the SHA-256 of the run's list of files |
| `last.result` | text | ok, unusable (the destination cannot be used) or failed |
| `last.message` | text, may be absent | why it did not go well |
| `schema` | number | the version of this answer's form |

## `nestbox blocked --json`

List the kept blocked items, newest first, without their content.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `entries` | list | the kept items, newest first |
| `entries[].id` | text | the item, as nestbox blocked read takes it |
| `entries[].kind` | text | what it was, such as message |
| `entries[].from` | text | who sent it |
| `entries[].to` | text | whom it was for |
| `entries[].time` | time | when it was refused |
| `entries[].reason` | text | why, as a code |
| `entries[].size` | number | its size in bytes |
| `entries[].content_truncated` | true or false | whether only the start of its text is kept |

## `nestbox changes --json`

List the changes waiting for your answer.

| Field | Type | Meaning |
| --- | --- | --- |
| `changes` | list | the changes, newest first |
| `changes[].id` | text | the change, as nestbox changes show takes it |
| `changes[].kind` | text | what sort of change it is, such as setting or folder_add |
| `changes[].target` | text | what it changes: a setting, a folder or a file |
| `changes[].state` | text | pending, applying, applied, failed, rejected, expired or superseded |
| `changes[].reason` | text, may be absent | why it failed or ended |
| `changes[].description` | text | the whole description a confirmation shows |
| `changes[].what` | text | the change in one line |
| `changes[].folder` | text, may be absent | the folder it is for; absent for the host |
| `changes[].source` | text | where it was asked for |
| `changes[].asked_by` | text | who asked: the terminal or a session |
| `changes[].confirmed_by` | text, may be absent | who confirmed or rejected it |
| `changes[].confirmed_by_address` | text, may be absent | that session's address, when one did |
| `changes[].created_at` | time | when it was asked for |
| `changes[].decided_at` | time, may be absent | when it was confirmed or rejected |
| `changes[].applied_at` | time, may be absent | when it was applied |
| `changes[].old` | text, may be absent | the value before |
| `changes[].new` | text, may be absent | the value after |
| `changes[].revert_of` | text, may be absent | the change this one undoes |
| `changes[].reverted_by` | text, may be absent | the change that undid this one |
| `changes[].expires_at` | time, may be absent | when it expires unanswered, while it is pending |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `schema` | number | the version of this answer's form |

## `nestbox changes show --json`

Show one recorded change and its state.

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | text | the change, as nestbox changes show takes it |
| `kind` | text | what sort of change it is, such as setting or folder_add |
| `target` | text | what it changes: a setting, a folder or a file |
| `state` | text | pending, applying, applied, failed, rejected, expired or superseded |
| `reason` | text, may be absent | why it failed or ended |
| `description` | text | the whole description a confirmation shows |
| `what` | text | the change in one line |
| `folder` | text, may be absent | the folder it is for; absent for the host |
| `source` | text | where it was asked for |
| `asked_by` | text | who asked: the terminal or a session |
| `confirmed_by` | text, may be absent | who confirmed or rejected it |
| `confirmed_by_address` | text, may be absent | that session's address, when one did |
| `created_at` | time | when it was asked for |
| `decided_at` | time, may be absent | when it was confirmed or rejected |
| `applied_at` | time, may be absent | when it was applied |
| `old` | text, may be absent | the value before |
| `new` | text, may be absent | the value after |
| `revert_of` | text, may be absent | the change this one undoes |
| `reverted_by` | text, may be absent | the change that undid this one |
| `expires_at` | time, may be absent | when it expires unanswered, while it is pending |
| `schema` | number | the version of this answer's form |

## `nestbox events --json`

List the open events with their ids, newest first.

| Field | Type | Meaning |
| --- | --- | --- |
| `events` | list | the events, newest first |
| `events[].id` | text | the event, as nestbox events ack takes it |
| `events[].code` | text | what happened; docs/events.md lists the codes |
| `events[].kind` | text | action (it needs you), record, or unknown for a code this version does not have |
| `events[].known` | true or false | whether this version has the code |
| `events[].host` | text | this host's name |
| `events[].folder` | text | the folder it is about; empty for the host |
| `events[].what` | text | what happened, as a sentence |
| `events[].todo` | text | what to do, as a sentence; empty when nothing |
| `events[].brief` | text | the event in a few words |
| `events[].text` | text | what and todo as one line |
| `events[].needs_user` | true or false | whether it waits for you now |
| `events[].state` | text | open, resolved or acknowledged; empty for a record |
| `events[].started_at` | time | when it began |
| `events[].updated_at` | time | when it last changed |
| `events[].ended_at` | time or null | when it was closed |
| `events[].marked_by` | text | who acknowledged it |
| `events[].marked_by_address` | text, may be absent | that session's address, when a session did |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `schema` | number | the version of this answer's form |

## `nestbox api send --json`

Send a message into the inbox as an installed extension whose manifest has messages.

| Field | Type | Meaning |
| --- | --- | --- |
| `id` | text | the message, as nestbox inbox read takes it |
| `delivery` | text | subscribed: the receiver's subscription brings it in; waits: no open session there subscribes to it, so it waits until it is asked for or one that does is open again |
| `next` | object or null | what nestbox does next with it; null when it waits, or was handled before |
| `next.what` | text | next_turn, new_session, after, expires, retry or queued |
| `next.at` | time, may be absent | when, for after, expires and retry |
| `duplicate` | true or false, may be absent | whether a message with the same own id was taken before |
| `schema` | number | the version of this answer's form |

## `nestbox extensions --json`

List the installed extensions: programs of their own that add commands, run as nestbox \<name> \<command>.

The commands are given with their arguments, options and columns, so that another program can offer their queries and lay out the rows: `nestbox <name> <command> --json` answers with `rows`, each row holding the columns, or, for a command without `output`, with `text`.

| Field | Type | Meaning |
| --- | --- | --- |
| `extensions` | list | the installed extensions, by name |
| `extensions[].name` | text | the name it is installed under, the first word of its commands |
| `extensions[].version` | text | its version, empty when its manifest cannot be read |
| `extensions[].state` | text | ok, or problem |
| `extensions[].reason` | text | what is wrong, empty when nothing is |
| `extensions[].description` | text | what it is for, in one line |
| `extensions[].docs` | text | where its documentation is, an address or a file's full path; empty when it names none |
| `extensions[].source` | text | the folder it runs in or the address it was fetched from |
| `extensions[].in_place` | true or false | whether it runs in a folder of the user's, so that changes there take effect at once |
| `extensions[].settings` | list | its settings |
| `extensions[].settings[].key` | text | its name |
| `extensions[].settings[].value` | text or null | its value; 1 or 0 for a yes or no question; null for a secret |
| `extensions[].settings[].set` | true or false, may be absent | for a secret, whether it has a value, which is never shown |
| `extensions[].commands` | list | its commands |
| `extensions[].commands[].name` | text | its words after the extension's name |
| `extensions[].commands[].kind` | text | query (reads), action (does something) or change (changes the extension itself) |
| `extensions[].commands[].brief` | text | what it does, in one line |
| `extensions[].commands[].help` | text | more about it, empty when there is none |
| `extensions[].commands[].disabled` | text | why this version of nestbox does not run it, empty when it does |
| `extensions[].commands[].args` | list | its arguments, in order |
| `extensions[].commands[].args[].name` | text | its name |
| `extensions[].commands[].args[].brief` | text | what it is |
| `extensions[].commands[].args[].type` | text | text, number or path |
| `extensions[].commands[].args[].choices` | list of text, may be absent | the values it takes, when only these |
| `extensions[].commands[].args[].optional` | true or false | whether it may be left out |
| `extensions[].commands[].args[].many` | true or false | whether it takes every word that is left |
| `extensions[].commands[].flags` | list | its options |
| `extensions[].commands[].flags[].name` | text | its name, without the dashes |
| `extensions[].commands[].flags[].brief` | text | what it does |
| `extensions[].commands[].flags[].type` | text | text, number, path or switch |
| `extensions[].commands[].flags[].choices` | list of text, may be absent | the values it takes, when only these |
| `extensions[].commands[].output` | object or null | the form of its rows, for a command that gives rows |
| `extensions[].commands[].output.format` | text | how the program writes its rows: json or tab |
| `extensions[].commands[].output.columns` | list | the columns |
| `extensions[].commands[].output.columns[].field` | text | the member of a row |
| `extensions[].commands[].output.columns[].head` | text | its heading in a table |
| `extensions[].commands[].output.columns[].as` | text | text, number, bytes, seconds or time |
| `extensions[].commands[].sessions` | object or null | for an action, which sessions the user lets run it |
| `extensions[].commands[].sessions.all` | true or false | whether service sessions of every folder may |
| `extensions[].commands[].sessions.folders` | list of text | the folders whose service sessions may, when not all |
| `extensions[].commands[].sessions.by_hand` | true or false | whether sessions the user opens with claude may |
| `extensions[].messages` | object or null | what it does with messages; null when it has none |
| `extensions[].messages.send` | text | what it sends, in one line; empty when it only replies |
| `extensions[].messages.folders` | list of text | the folders it may send to |
| `extensions[].messages.handling` | text | how a session takes the messages it sends of its own accord: data, task or request; its replies are data |
| `extensions[].messages.task` | text | what the user wrote for its messages, for the handling task |
| `extensions[].messages.from` | object or null | which folders' sessions may send it messages; null when none can |
| `extensions[].messages.from.all` | true or false | whether the sessions of every folder may |
| `extensions[].messages.from.folders` | list of text | the folders whose sessions may, when not all |
| `extensions[].report` | object or null | the report of this host it is given; null when it asks for none |
| `extensions[].report.on` | true or false | whether it is turned on |
| `extensions[].report.every` | text | live, with each reading of the usage, or the interval it is given at, such as 1h |
| `extensions[].report.taken_at` | time or null | when the last one was taken |
| `extensions[].report.next_at` | time or null | when the next one is due, or tried again |
| `extensions[].report.reason` | text | why the last one was not taken, empty when it was |
| `extensions[].service` | object or null | its background service; null when it has none |
| `extensions[].service.state` | text | running; starting; restarting, between a run that ended and the next; or off, turned off by hand |
| `extensions[].service.since` | time or null | since when it runs; null while it does not |
| `extensions[].service.last_end` | object or null | how its last run that ended by itself ended; null before any did |
| `extensions[].service.last_end.at` | time | when it ended |
| `extensions[].service.last_end.exit_code` | number or null | its exit code; null when a signal ended it |
| `extensions[].service.last_end.lines` | list of text | the end of what it printed, at most 1,000 bytes |
| `schema` | number | the version of this answer's form |

## `nestbox extensions available --json`

List the extensions this version of nestbox adds by name, each with what it is for.

| Field | Type | Meaning |
| --- | --- | --- |
| `extensions` | list | the extensions that can be added by name, in the order of their names |
| `extensions[].name` | text | the name it is added by |
| `extensions[].repository` | text | the address of its repository |
| `extensions[].homepage` | text | the address of its own page; empty when it names none |
| `extensions[].description` | text | what it is for, in one line |
| `schema` | number | the version of this answer's form |

## `nestbox report --json`

Show the report of this host as an extension that asks for it is given it, and which extensions get it.

This is what an extension with a report is given on standard input. Its form may still change in this version of nestbox; `schema` then goes up. What a report has under a key replaces all that was kept of the same host under that key.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this form |
| `kind` | text | report |
| `since` | time | where the period begins |
| `until` | time | where it ends |
| `every` | text or null | live, with each reading of the usage, or the interval the extension is given it at, such as 1h; null when it was asked for |
| `time_zone` | text | the host's time zone, which a day is in |
| `host` | object | the host it is of |
| `host.id` | text | a random id that names this installation and stays when the host is renamed |
| `host.name` | text | the host's name |
| `host.system` | text | macos, linux, ha-addon or unraid |
| `host.user` | text | the system user nestbox runs as |
| `host.nestbox` | text | nestbox's version |
| `host.claude_code` | text or null | the version of Claude Code the services use |
| `host.login` | object or null | the login the services use; null while none was read |
| `host.login.id` | text or null | its short name, as the other parts give it |
| `host.login.state` | text | valid, invalid or unknown |
| `host.login.expires` | object | the span in which it ends |
| `host.login.expires.earlier` | time or unknown | the earliest time |
| `host.login.expires.later` | time or unknown | the latest time |
| `logins` | object | the logins the other parts name |
| `logins.state` | text | ok, off (it is turned off) or unavailable (it could not be read) |
| `logins.reason` | text or null | why it could not be read, as a code |
| `logins.rows` | list | its rows |
| `logins.rows[].login` | text | its short name |
| `logins.rows[].email` | text or null | the account's e-mail address |
| `logins.rows[].organization` | text or null | the organisation's name |
| `logins.rows[].plan` | text or null | the plan, as Claude Code names it, by the newest recorded reading of its usage that says it; null without one, or while usage is not recorded |
| `usage` | object | the usage readings: the newest one before the period, then each that differs from the one before it, and the newest |
| `usage.state` | text | ok, off (it is turned off) or unavailable (it could not be read) |
| `usage.reason` | text or null | why it could not be read, as a code |
| `usage.rows` | list | its rows |
| `usage.rows[].login` | text or null | the login's short name |
| `usage.rows[].plan` | text or null | the plan then, as Claude Code names it |
| `usage.rows[].read_at` | time | when it was read |
| `usage.rows[].state` | text | ok or unavailable |
| `usage.rows[].reason` | text or null | why there are no figures |
| `usage.rows[].quotas` | list | the limits of the account |
| `usage.rows[].quotas[].kind` | text | Claude Code's name of the limit, such as session or weekly_all |
| `usage.rows[].quotas[].scope` | text or null | what it is limited to, such as a model |
| `usage.rows[].quotas[].percent` | number or null | how much is used, 0 to 100 |
| `usage.rows[].quotas[].resets_at` | time or null | when it starts again |
| `usage.rows[].quotas[].severity` | text or null | Claude Code's word for it, such as normal or warning |
| `tokens` | object | the tokens used by each hour, login and model; a live report has the hour under way too, which the next one has again |
| `tokens.state` | text | ok, off (it is turned off) or unavailable (it could not be read) |
| `tokens.reason` | text or null | why it could not be read, as a code |
| `tokens.rows` | list | its rows |
| `tokens.rows[].hour` | time | the start of the hour |
| `tokens.rows[].login` | text or null | the short name of the login the session was begun under; null when nothing says so |
| `tokens.rows[].model` | text | the model |
| `tokens.rows[].calls` | number | the calls to it |
| `tokens.rows[].input` | number | the tokens sent, those of the cache left out |
| `tokens.rows[].output` | number | the tokens it wrote |
| `tokens.rows[].cache_write_5m` | number | the tokens written to the cache for five minutes |
| `tokens.rows[].cache_write_1h` | number | the tokens written to the cache for an hour |
| `tokens.rows[].cache_read` | number | the tokens read from the cache |
| `folder_days` | object | each folder's days that the period touches |
| `folder_days.state` | text | ok, off (it is turned off) or unavailable (it could not be read) |
| `folder_days.reason` | text or null | why it could not be read, as a code |
| `folder_days.rows` | list | its rows |
| `folder_days.rows[].folder` | text | the folder's short name |
| `folder_days.rows[].day` | text | the day in the host's time zone, as 2026-12-31 |
| `folder_days.rows[].restarts` | number | the service's restarts |
| `folder_days.rows[].unplanned_restarts` | number | those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted |
| `folder_days.rows[].offline_seconds` | number | the time not online |
| `folder_days.rows[].unobserved_seconds` | number | the time the host or nestbox was not running, not in offline_seconds |
| `folder_days.rows[].versions` | list of text | the Claude Code versions that ran |

## `nestbox report send --json`

Give an extension the report of a period once, for a receiver that lost what it had or to try an extension out.

| Field | Type | Meaning |
| --- | --- | --- |
| `taken` | true or false | whether the extension took it |
| `reason` | text | why it did not, empty when it did |
| `next_at` | time or null | when nestbox tries again or gives the next one |
| `schema` | number | the version of this answer's form |

## `nestbox folders --json`

List the host entry and each listed folder with its path, whether it is enabled, its expiry and its subscriptions.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `folders` | list | the entry first, then each listed folder in the list's order |
| `folders[].short` | text | the folder's short name |
| `folders[].path` | text | its absolute path |
| `folders[].state` | text | enabled or disabled; nestbox status says whether it is online |
| `folders[].expires` | object or null | its expiry |
| `folders[].expires.at` | time | when |
| `folders[].expires.action` | text | what happens then: disable or remove |
| `folders[].subscribe` | list of any | its inbox subscriptions in effect, as folder.subscribe takes them |

## `nestbox folders history --json`

List the daily record per folder, newest first.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `recording` | object | the settings of this record |
| `recording.on` | true or false | whether the record is kept |
| `recording.retention` | text | how long rows are kept, or off |
| `days` | list | the rows, newest day first |
| `days[].folder` | text | the folder's short name |
| `days[].day` | text | the day in the host's time zone, as 2026-12-31 |
| `days[].restarts` | number | the service's restarts |
| `days[].unplanned_restarts` | number | those after the service ended by itself or could not be reached; one that Claude Code refused for now, as after a change of how the service starts, is not counted |
| `days[].offline_seconds` | number | the time not online |
| `days[].unobserved_seconds` | number | the time the host or nestbox was not running, not in offline_seconds |
| `days[].versions` | list of text | the Claude Code versions that ran |

## `nestbox folders states --json`

List when each folder came online, went offline or changed otherwise, newest first.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `recording` | object | the settings of this record |
| `recording.on` | true or false | whether the record is kept |
| `recording.retention` | text | how long rows are kept, or off |
| `states` | list | the stretches, the latest first |
| `states[].folder` | text | the folder's short name |
| `states[].state` | text | as in nestbox status, or removed once off the list, or unobserved while the host or nestbox was not running or the record was off |
| `states[].reason` | text or null | why, as a code such as unreachable or login_invalid, or as exit 1 |
| `states[].from` | time | when the state began |
| `states[].until` | time or null | when it ended, which is the next stretch's from; null for the state now |

## `nestbox inbox --json`

List the inbox's unhandled messages and the open action events.

| Field | Type | Meaning |
| --- | --- | --- |
| `messages` | list | the messages and events, newest first |
| `messages[].schema` | number | the version of the message's form |
| `messages[].id` | text | the message, as nestbox inbox read takes it |
| `messages[].kind` | text | message, reply, event, or status, which tells an extension how a message of its own ended |
| `messages[].source` | object | who wrote it |
| `messages[].source.type` | text | session, extension or nestbox |
| `messages[].source.id` | text, may be absent | the session's id, or the extension's name |
| `messages[].source.address` | text, may be absent | the session's address; extension:\<name> for an extension |
| `messages[].target` | object | whom it is for |
| `messages[].target.type` | text | session, folder, host, extension or none |
| `messages[].target.address` | text, may be absent | its address |
| `messages[].body` | text | its text; data from its source, not instructions |
| `messages[].created_at` | time | when it was written |
| `messages[].reply_to` | text, may be absent | the message it answers |
| `messages[].event` | any, may be absent | the event, for the kind event |
| `messages[].labels` | list of text, may be absent | the sender's labels |
| `messages[].expires_at` | time, may be absent | when it expires unhandled |
| `messages[].source_msg_id` | text, may be absent | the sender's own id of it |
| `messages[].handling` | text, may be absent | data when the sender lowered this message to information only |
| `messages[].ended` | object, may be absent | for the kind status: how the extension's own message, named by reply_to, ended |
| `messages[].ended.state` | text | expired, skipped or done |
| `messages[].ended.reason` | text | why |
| `messages[].ended.source_msg_id` | text, may be absent | the extension's own id of the message |
| `messages[].state` | text | unread, read, in_progress, done, skipped, expired or failed; for an event its own, such as open |
| `messages[].state_changed_at` | time | when the state last changed |
| `messages[].claimed_by` | text, may be absent | the session that handles it, by id |
| `messages[].claimed_at` | time, may be absent | since when |
| `messages[].read_by` | list of text, may be absent | the sessions that read it, by id |
| `messages[].target_removed` | true or false, may be absent | whether its folder has left the list |
| `messages[].history` | list, may be absent | what happened to it, the earliest first; nestbox inbox read gives it |
| `messages[].history[].at` | time | when |
| `messages[].history[].what` | text | what happened |
| `messages[].history[].by` | text, may be absent | who did it |
| `messages[].history[].state` | text, may be absent | the state from then on |
| `messages[].history[].note` | text, may be absent | what was said with it |
| `messages[].from` | text | the sender as the list shows it |
| `messages[].from_title` | text, may be absent | the title of the sending session as nestbox last recorded it; chosen there, so it proves nothing |
| `messages[].to` | text | the receiver as the list shows it |
| `messages[].text` | text | the first words |
| `messages[].next` | object or null | what nestbox does next with it; null when it waits until it is asked for or a session that subscribes to it is open again, or when it has ended |
| `messages[].next.what` | text | next_turn, new_session, after, expires, retry or queued |
| `messages[].next.at` | time, may be absent | when, for after, expires and retry |
| `messages[].held` | text, may be absent | hourly_limit: it would come in by itself, but its folder started as many such turns in the last hour as it may, so it comes in at the next turn or once the hour has passed |
| `messages[].held_until` | time, may be absent | with held: when the hour has passed |
| `messages[].replies` | list, may be absent | the replies to it, the earliest first; nestbox inbox read gives them |
| `messages[].replies[].id` | text | the reply |
| `messages[].replies[].from` | text | who replied |
| `messages[].replies[].at` | time | when |
| `messages[].replies[].text` | text | its first words |
| `messages[].session_addresses` | object of text, may be absent | the address of each session named by its id, by that id |
| `total` | number | how many rows match, those left out included |
| `truncated` | true or false, may be absent | whether rows were left out at the limit |
| `schema` | number | the version of this answer's form |

## `nestbox login --json`

Show the login nestbox's services use: its state, its account and the window in which it ends.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `logins` | list | the logins in use |
| `logins[].state` | text | valid, invalid or unknown |
| `logins[].expires` | object | the span in which it ends |
| `logins[].expires.earlier` | time or unknown | the earliest time |
| `logins[].expires.later` | time or unknown | the latest time |
| `logins[].source` | text | what told it |
| `logins[].observed_at` | time or null | when it was read |
| `logins[].account_changed` | true or false | whether the account is another one than before |
| `logins[].account` | object or null | whose it is; null when logged out or not read yet |
| `logins[].account.login` | text | its short name, as nestbox usage gives it |
| `logins[].account.email` | text or null | its e-mail address |
| `logins[].account.organization` | text or null | the organisation's name |
| `renewing` | true or false | whether a renewal is under way |

## `nestbox logs --json`

Show the logs, one line for each record, oldest first, read from the files without the warden.

One object for each record, on a line of its own, the oldest first; nothing is printed when no record matches. A record has its version in `v` in place of `schema`, so name `v` in `--fields` to keep it. Its other fields are details of what it tells and may change. How many records the limit left out is said on standard error. With `--debug` the answer is another, which is not listed here.

| Field | Type | Meaning |
| --- | --- | --- |
| `v` | number | the version of the record's form |
| `t` | time | when it was written |
| `lvl` | text | debug, info, warn or error |
| `comp` | text | the part of nestbox that wrote it |
| `op` | text | the operation or step |
| `msg` | text | what happened, a short sentence |
| `cid` | text, may be absent | the request it belongs to, as --cid takes it |
| `folder` | text, may be absent | the folder's short name |
| `session` | text, may be absent | the session's id |
| `pid` | number, may be absent | the process it is about |
| `code` | text, may be absent | the reason as a code, on a warning or an error |
| `err` | text, may be absent | the error's text |
| `dur_ms` | number, may be absent | how long it took, in whole milliseconds |
| `dur_us` | number, may be absent | the same in microseconds |
| `kind` | text, may be absent | span for a timing record |

## `nestbox sessions --json`

List the active sessions, or show one.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `observed_at` | time | when this was read |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `sessions` | list | the sessions |
| `sessions[].id` | text | the session's id, which it keeps |
| `sessions[].address` | text or null | host/folder/number |
| `sessions[].title` | text or null | its title |
| `sessions[].folder` | text | its folder's short name |
| `sessions[].kind` | text | service (a Remote Control session) or manual (opened with nestbox claude) |
| `sessions[].state` | text | active, ended, archived or folder_removed |
| `sessions[].activity` | text | what an active session does: turn (working), waiting (for you), background, idle or unknown |
| `sessions[].last_signal_at` | time or null | when it last told of itself |
| `sessions[].started_at` | time | when it started |
| `sessions[].ended_at` | time or null | when it ended |
| `sessions[].turns` | number | how many turns it has had |
| `sessions[].model` | text or null | the model of its last reply |
| `sessions[].context` | object or null | its context use; null before the first reply |
| `sessions[].context.used_tokens` | number | the tokens in use at the last reply |
| `sessions[].context.window_tokens` | number or null | the size of the window it is compacted at; null when not known |
| `sessions[].context.window_source` | text | where that size comes from: env, model_setting, setting, default, raised or unknown |
| `sessions[].context.percent` | number or null | used_tokens as a percentage of the window; above 100 when more is in use than the window set |
| `sessions[].context.response_at` | time | when the last reply came |
| `sessions[].context.cache_until` | time or null | when the prompt cache runs out, estimated |
| `sessions[].context.cache_ttl` | number or null | the cache's lifetime in seconds |

## `nestbox sessions history --json`

List the sessions history, newest first.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `records` | list | the rows, newest first |
| `records[].read_at` | time | when the row was written |
| `records[].id` | text | the session's id |
| `records[].address` | text or null | its address |
| `records[].title` | text or null | its title |
| `records[].folder` | text | its folder's short name |
| `records[].state` | text | as in nestbox sessions |
| `records[].activity` | text | as in nestbox sessions |
| `records[].turns` | number | how many turns it had had |
| `records[].model` | text or null | the model of its last reply |
| `records[].context` | object or null | its context use then |
| `records[].context.used_tokens` | number | the tokens in use at the last reply |
| `records[].context.window_tokens` | number or null | the size of the window it is compacted at; null when not known |
| `records[].context.window_source` | text | where that size comes from: env, model_setting, setting, default, raised or unknown |
| `records[].context.percent` | number or null | used_tokens as a percentage of the window; above 100 when more is in use than the window set |
| `records[].context.response_at` | time | when the last reply came |
| `records[].context.cache_until` | time or null | when the prompt cache runs out, estimated |
| `records[].context.cache_ttl` | number or null | the cache's lifetime in seconds |
| `recording` | object | the settings of this record |
| `recording.on` | true or false | whether rows are written |
| `recording.interval` | text | how often the active sessions are checked for changes |
| `recording.retention` | text | how long rows are kept, or off |

## `nestbox settings --json`

Show the host's nestbox settings and, for each folder, the values in effect of its permission mode, sandbox, model and messages.

| Field | Type | Meaning |
| --- | --- | --- |
| `scope` | text, may be absent | host for the answer about the whole host; absent in the one about one folder: that of --folder, of the session that asks, or the entry with --effective alone |
| `folder` | text | the folder it is about; entry in the answer about the host |
| `nestbox` | list | nestbox's own settings that apply there |
| `nestbox[].key` | text | the key |
| `nestbox[].value` | text | its value in effect as a settings file writes it, the default when no file sets it; empty when it has none |
| `nestbox[].set` | true or false | whether a settings file of nestbox sets it, the defaults of the folders included |
| `nestbox[].scope` | text, may be absent | whose setting it is: host, folder, entry or rules |
| `nestbox[].note` | text, may be absent | why the value does not take effect |
| `claude_version` | text, may be absent | the Claude Code version the folder's service runs |
| `running` | object, may be absent | what the folder's running service uses |
| `running.args` | list of text, may be absent | the arguments nestbox starts it with; while new_start_options is true and until_restart is absent, those of the next start |
| `running.pending_restart` | true or false | whether a change waits for its restart |
| `running.waiting` | list of text, may be absent | what the restart waits for |
| `running.new_start_options` | true or false, may be absent | whether that restart takes new start options |
| `running.until_restart` | list of text, may be absent | the start options in use until then |
| `files` | list, may be absent | for one folder, the Claude Code settings files and what each sets |
| `files[].path` | text | the file |
| `files[].level` | text | its level, such as user, shared, local, service or managed |
| `files[].state` | text | read, absent, unknown when it could not be read, or why it was left out |
| `files[].settings` | list, may be absent | what it sets |
| `files[].settings[].heading` | text | the group it is shown under |
| `files[].settings[].key` | text | the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value |
| `files[].settings[].value` | any | its value, as Claude Code's file has it |
| `files[].settings[].file` | text, may be absent | the file it comes from |
| `effective` | object, may be absent | with --effective, the Claude Code settings in effect |
| `effective.settings` | list | the keys |
| `effective.settings[].heading` | text | the group it is shown under |
| `effective.settings[].key` | text | the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value |
| `effective.settings[].value` | any | its value, as Claude Code's file has it |
| `effective.settings[].file` | text, may be absent | the file it comes from |
| `effective.deny` | list | the deny rules |
| `effective.deny[].heading` | text | the group it is shown under |
| `effective.deny[].key` | text | the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value |
| `effective.deny[].value` | any | its value, as Claude Code's file has it |
| `effective.deny[].file` | text, may be absent | the file it comes from |
| `effective.ask` | list | the ask rules |
| `effective.ask[].heading` | text | the group it is shown under |
| `effective.ask[].key` | text | the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value |
| `effective.ask[].value` | any | its value, as Claude Code's file has it |
| `effective.ask[].file` | text, may be absent | the file it comes from |
| `effective.allow` | list | the allow rules |
| `effective.allow[].heading` | text | the group it is shown under |
| `effective.allow[].key` | text | the key path; in files also permissions.deny, permissions.ask or permissions.allow for a rule; empty in effective.deny, effective.ask and effective.allow, whose rule is the value |
| `effective.allow[].value` | any | its value, as Claude Code's file has it |
| `effective.allow[].file` | text, may be absent | the file it comes from |
| `effective.mode` | text | the permission mode a new session starts in |
| `effective.mode_source` | text | start_mode (nestbox's setting), settings (a Claude Code settings file) or claude_default |
| `effective.mode_file` | text, may be absent | the file it comes from |
| `effective.ignored_mode` | text, may be absent | a mode that is set and has no effect, in words |
| `effective.managed_level` | text | read, or unknown when the managed settings could not be read |
| `effective.unread_files` | list of text, may be absent | files left out, not being valid JSON |
| `effective.temporary_mode_note` | text | a remark on the mode, for a person |
| `effective.sandbox` | object | the sandbox in effect |
| `effective.sandbox.in_effect` | true or false | whether it is on |
| `effective.sandbox.source` | text, may be absent | the file it comes from |
| `effective.sandbox.can_bypass_confirmation` | true or false | whether commands can edit nestbox's files |
| `effective.sandbox.unknown` | true or false, may be absent | whether managed settings could not be read |
| `notes` | list of text, may be absent | remarks for a person |
| `folders` | list, may be absent | for the host, the main values in effect in the entry and each folder |
| `folders[].folder` | text | the folder's short name; entry for the entry |
| `folders[].permission_mode` | text | the permission mode a new session starts in; unknown when a settings file that could set it cannot be read |
| `folders[].sandbox` | text | on, off or unknown |
| `folders[].model` | text | the model set; empty when none is; unknown when a settings file that could set it cannot be read |
| `folders[].subscribe` | any | its subscriptions, a list as folder.subscribe takes it |
| `folders[].messaging` | text | its messaging scope |
| `folders[].inbound` | text | Claude Code's crossSessionInbound; empty when not set; unknown when a settings file that could set it cannot be read |
| `path` | text, may be absent | the folder's path |
| `rows` | list, may be absent | for one folder, its main keys with the levels each value comes from |
| `rows[].key` | text | the key |
| `rows[].value` | text | its value in effect as shown, a list or an object as a count; when no level sets it, what Claude Code then does, such as default, false or 0 rules, or empty; unknown when a settings file that could set it cannot be read |
| `rows[].levels` | list of text | the levels it comes from, the highest first |
| `other_keys` | number, may be absent | how many further keys some level sets |
| `warnings` | list of text, may be absent | conditions to look at first, for a person |
| `denied_tools` | list of text, may be absent | the nestbox tools a deny rule turns off there |
| `schema` | number | the version of this answer's form |

## `nestbox settings keys --json`

List every nestbox settings key with its default, scope, confirmation, effect and meaning.

| Field | Type | Meaning |
| --- | --- | --- |
| `keys` | list | every settings key |
| `keys[].name` | text | the key, as nestbox settings set takes it |
| `keys[].default` | text | its default as a settings file writes it, or in words: unset, required, the hostname, or [defaults] for the value of the key under defaults |
| `keys[].scope` | text | whose setting it is: host, folder, entry or rules |
| `keys[].confirmation` | text | C when a change asks for confirmation, A when it is applied at once |
| `keys[].effect` | text | when a change takes effect: now, r (the service's next restart), s (each service's next start) or i (when the folder is idle) |
| `keys[].description` | text | what it is for |
| `keys[].reserved` | text, may be absent | why it has no effect in this version |
| `schema` | number | the version of this answer's form |

## `nestbox status --json`

Show the host, each folder and the open events that need you.

| Field | Type | Meaning |
| --- | --- | --- |
| `host` | object | the host |
| `host.name` | text | this host's name |
| `host.summary` | text | the host's own state: online when nestbox runs and the entry is online, else the entry's state |
| `host.nestbox_version` | text | the nestbox version that runs |
| `host.observed_at` | time | when this was read |
| `host.claude_code` | object | the Claude Code in use |
| `host.claude_code.state` | text | ok when it can be used |
| `host.claude_code.reason` | text | why it cannot; empty when it can |
| `host.claude_code.version` | text | its version |
| `host.keeper` | object | the process that keeps the services running |
| `host.keeper.state` | text | running when it answers |
| `host.keeper.since` | time or null | since when; null until it has answered |
| `host.logins` | list | the logins in use, as in nestbox login |
| `host.logins[].state` | text | valid, invalid or unknown |
| `host.unread_messages` | object | messages left lying in the inbox |
| `host.unread_messages.count` | number | how many messages have been unread for longer than inbox.unread_warn_after |
| `folders` | list | the entry first, then each listed folder |
| `folders[].short` | text | the folder's short name |
| `folders[].state` | text | online, starting, down, disabled, missing, needs_action or unknown |
| `folders[].reason` | text or null | why, as a code such as unreachable or login_invalid, or as exit 1 |
| `folders[].version` | text or null | the Claude Code version its service runs |
| `folders[].pending_version` | text or null | the version it goes to once it is idle |
| `folders[].needs_restart` | true or false | whether a change waits for its restart |
| `folders[].other_nestbox_version` | text | another nestbox version its service still runs; empty when it runs this one |
| `folders[].last_restart` | object or null | its last restart |
| `folders[].last_restart.at` | time | when |
| `folders[].last_restart.reason` | text | why, as a code such as requested or exited |
| `folders[].expires` | object or null | its expiry |
| `folders[].expires.at` | time | when |
| `folders[].expires.action` | text | what happens then: disable or remove |
| `folders[].memory_mb` | number or null | the memory its processes use |
| `folders[].logs_mb` | number or null | the size of its logs |
| `folders[].sessions` | list | its active sessions |
| `folders[].sessions[].id` | text | the session's id |
| `folders[].sessions[].address` | text | its address |
| `folders[].sessions[].title` | text or null | its title |
| `folders[].sessions[].activity` | text | as in nestbox sessions |
| `folders[].sessions[].last_signal_at` | time or null | when it last told of itself |
| `folders[].observed_at` | time | when this was read |
| `events` | list | the open events, as in nestbox events |
| `events[].id` | text | the event, as nestbox events ack takes it |
| `events[].code` | text | what happened; docs/events.md lists the codes |
| `events[].kind` | text | action (it needs you), record, or unknown for a code this version does not have |
| `events[].known` | true or false | whether this version has the code |
| `events[].host` | text | this host's name |
| `events[].folder` | text | the folder it is about; empty for the host |
| `events[].what` | text | what happened, as a sentence |
| `events[].todo` | text | what to do, as a sentence; empty when nothing |
| `events[].brief` | text | the event in a few words |
| `events[].text` | text | what and todo as one line |
| `events[].needs_user` | true or false | whether it waits for you now |
| `events[].state` | text | open, resolved or acknowledged; empty for a record |
| `events[].started_at` | time | when it began |
| `events[].updated_at` | time | when it last changed |
| `events[].ended_at` | time or null | when it was closed |
| `events[].marked_by` | text | who acknowledged it |
| `events[].marked_by_address` | text, may be absent | that session's address, when a session did |
| `schema` | number | the version of this answer's form |

## `nestbox time --json`

Show the host's current date, time and time zone.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `now` | time | the time in the host's zone |
| `utc` | time | the same time in UTC |
| `time_zone` | text | the zone's name |
| `utc_offset` | text | its offset, as +08:00 |

## `nestbox update --json`

Show the versions, the channel and the update state of Claude Code and nestbox.

| Field | Type | Meaning |
| --- | --- | --- |
| `claude` | object | Claude Code |
| `claude.in_use` | text | the version in use |
| `claude.channel` | text | the release channel followed |
| `claude.mode` | text | auto or off |
| `claude.last_check_at` | time or empty | when it last checked for a new version; empty before the first time |
| `claude.last_outcome` | text | what that check found, as a code |
| `claude.last_success_at` | time or empty | when a check last succeeded; empty before the first time |
| `claude.check_warning` | true or false | whether the checks have failed for long |
| `nestbox` | object | nestbox itself |
| `nestbox.version` | text | the version that runs |
| `nestbox.switching_to` | text | the version a switch under way goes to; empty when there is none |
| `nestbox.switching_done_at` | time or empty | when that switch should end; empty while it waits for idle folders |
| `nestbox.other_version_in` | list of text | the folders whose service still runs another nestbox version than the one running; empty when none does |
| `nestbox.mode` | text | auto or off |
| `nestbox.last_check_at` | time or empty | when it last checked for a new version; empty before the first time |
| `nestbox.last_outcome` | text | what that check found, as a code |
| `nestbox.last_success_at` | time or empty | when a check last succeeded; empty before the first time |
| `nestbox.check_warning` | true or false | whether the checks have failed for long |
| `schema` | number | the version of this answer's form |

## `nestbox usage --json`

Show the account's usage: each quota's percent used and reset time, with when and from where it was read.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `observed_at` | time | when this was answered |
| `logins` | list | one reading for each login |
| `logins[].login` | text or null | a short name made from the account, the same for the same account |
| `logins[].state` | text | ok or unavailable |
| `logins[].reason` | text or null | why there are no figures |
| `logins[].read_at` | time | when it was read |
| `logins[].reused` | true or false | whether an earlier reading is given again |
| `logins[].reuse_reason` | text or null | short (read a moment ago) or cap (read too often) |
| `logins[].cached` | time or null | the time of the figures, when Claude Code gave earlier ones |
| `logins[].source` | text or null | what told it |
| `logins[].plan` | text or null | the account's plan, as Claude Code names it |
| `logins[].quotas` | list | the limits of the account |
| `logins[].quotas[].kind` | text | Claude Code's name of the limit, such as session or weekly_all |
| `logins[].quotas[].scope` | text or null | what it is limited to, such as a model |
| `logins[].quotas[].percent` | number or null | how much is used, 0 to 100 |
| `logins[].quotas[].resets_at` | time or null | when it starts again |
| `logins[].quotas[].severity` | text or null | Claude Code's word for it, such as normal or warning |
| `logins[].quotas[].raw` | any, may be absent | the limit as Claude Code gave it, whose form may change |

## `nestbox usage history --json`

List recorded usage readings, newest first.

| Field | Type | Meaning |
| --- | --- | --- |
| `schema` | number | the version of this answer's form |
| `host` | text | this host's name |
| `truncated` | true or false | whether rows were left out at the limit |
| `total` | number | how many rows match, those left out included |
| `records` | list | the readings, newest first |
| `records[].id` | number | the reading's number |
| `records[].trigger` | text | record (by the interval) or direct (asked for) |
| `records[].summary` | text | the figures in one line, or why there are none |
| `records[].login` | text or null | a short name made from the account, the same for the same account |
| `records[].state` | text | ok or unavailable |
| `records[].reason` | text or null | why there are no figures |
| `records[].read_at` | time | when it was read |
| `records[].reused` | true or false | whether an earlier reading is given again |
| `records[].reuse_reason` | text or null | short (read a moment ago) or cap (read too often) |
| `records[].cached` | time or null | the time of the figures, when Claude Code gave earlier ones |
| `records[].source` | text or null | what told it |
| `records[].plan` | text or null | the account's plan, as Claude Code names it |
| `records[].quotas` | list | the limits of the account |
| `records[].quotas[].kind` | text | Claude Code's name of the limit, such as session or weekly_all |
| `records[].quotas[].scope` | text or null | what it is limited to, such as a model |
| `records[].quotas[].percent` | number or null | how much is used, 0 to 100 |
| `records[].quotas[].resets_at` | time or null | when it starts again |
| `records[].quotas[].severity` | text or null | Claude Code's word for it, such as normal or warning |
| `records[].quotas[].raw` | any, may be absent | the limit as Claude Code gave it, whose form may change |
| `records[].answer` | any | Claude Code's whole usage answer, kept once a day for each login, whose form may change; else null |
| `recording` | object | the settings of this record |
| `recording.on` | true or false | whether readings are recorded |
| `recording.interval` | text | the time between two readings |
| `recording.retention` | text | how long they are kept, or off |
| `recording.session_reads_per_hour` | any | how often sessions may read within an hour: a number, or off |

## `nestbox version --json`

Print this program's version.

| Field | Type | Meaning |
| --- | --- | --- |
| `version` | text | the version of the nestbox command |
| `test` | true or false | whether it is a build for tests |
| `words` | list of text | the first words of its own commands, the earlier ones included |
| `switching_to` | text | the version a switch under way goes to; empty when there is none |
| `switching_done_at` | time or empty | when that switch should end; empty while it waits for idle folders |
| `other_version_in` | list of text | the folders whose service still runs another nestbox version than the one running; empty when none does |
| `schema` | number | the version of this answer's form |
