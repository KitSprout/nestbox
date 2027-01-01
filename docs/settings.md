<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Settings

Every settings key with its default, values, scope, confirmation and meaning, grouped by the first word of its name. In the confirmation column C needs the user's confirmation and A is applied at once and recorded, but asked for in a session it is confirmed too; a suffix says when it takes effect: r at the service's next restart, s at each service's next start, i when the folder is idle or at once on request; no suffix, at once.

## general

Settings of the host that belong to no larger group.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `actions.unattended` | `false` | `true` or `false` | host | C | On: programs on this host may restart a folder, install updates and run a backup without a terminal. |
| `changes.expiry` | `"1d"` | a length of time | host | A | A pending change expires after this. |
| `claude.remote_control` | `true` | `true` or `false` | host | A | Open Claude Code with Remote Control on when you run `nestbox claude`. |
| `env.exclude` | `[]` | a list of texts | host | As | Names of variables the login shell gives that services do not get. |
| `host_name` | `the hostname` | lowercase letters, digits and hyphens, at most 32 characters | host | As | This host's name in session addresses and in the app: lowercase letters, digits and hyphens, at most 32; earlier names still resolve. |
| `log.debug` | `[]` | a list of texts | host | A | Components, folder:\<name> or * logged at debug level. |
| `login.remind_days` | `[7, 3, 1]` | a list of whole numbers | host | A | How many days before the login's earlier end its one reminder opens or is updated, as a list. |
| `plugin.by_hand` | `"off"` | `on` or `off` | host | C | Whether Claude Code sessions you open yourself have nestbox's tools. |
| `protect.files` | `true` | `true` or `false` | host | Cs | On: every service's settings file keeps file tools from reading the login data and from changing files in the data location. Off: it carries no such rule. |
| `provider.start_at_boot` | `"nestbox"` | text | host | A | Who starts the services when the computer starts. Reserved: nothing but nestbox can do it yet; setting it is refused. |
| `report.tokens` | `true` | `true` or `false` | host | A | Count the tokens used in the Claude Code folder nestbox uses, for the report an extension is given. |
| `system_service.restore` | `true` | `true` or `false` | host | A | Put back a missing or changed start-at-boot file; off: only record an event. |

### `actions.unattended`

For a scheduled job or a home automation: `nestbox restart` with one folder, `nestbox update` and `nestbox backup run`, and nothing else. A command that a session runs stays refused, but one it leaves running in the background, whose parent has ended, counts as a program of the host.

```console
# Let a scheduled job restart a folder.
$ nestbox settings set actions.unattended true
```

### `changes.expiry`

A change that waits longer is marked expired and nothing is applied; ask for it again. A hand edit that waits for your answer does not expire.

```console
# Give yourself three days to answer.
$ nestbox settings set changes.expiry 3d
```

### `claude.remote_control`

With it on, the session you open in the terminal is also in the Claude app. It says nothing about a `claude` you run yourself; Claude Code's own setting `remoteControlAtStartup` does.

```console
# Open sessions that stay in the terminal.
$ nestbox settings set claude.remote_control false
```

### `env.exclude`

A service starts with the variables your login shell gives. Name the ones Claude Code should not see. When a service does not register because of a variable, the event `folder_needs_action` names it.

```console
# Keep two variables from every service.
$ nestbox settings set env.exclude '["GH_TOKEN", "AWS_PROFILE"]'
```

### `host_name`

It is the first part of a session's address, such as `studio/notes/3`, and of the name a folder's service registers with Claude under. nestbox reads it when it starts: run `nestbox restart --all` for a new name to count.

```console
# Name this host studio.
$ nestbox settings set host_name studio
```

### `log.debug`

An item is the name of a part of nestbox such as `warden` or `keeper`, `folder:<name>`, or `*` for everything. It stays on until you take it out; `nestbox logs --debug` does the same for a set time and ends by itself.

```console
# Record one folder in more detail.
$ nestbox settings set log.debug '["folder:notes"]'
```

### `login.remind_days`

On each of these days before the login ends, the event `login_expiring` opens or is updated. With an empty list there is no reminder.

```console
# Be reminded two weeks, one week and one day before.
$ nestbox settings set login.remind_days '[14, 7, 1]'
```

### `plugin.by_hand`

Such a session has nestbox's tools and nothing else of it: no message comes in by itself, and `nestbox sessions` lists it only when `nestbox claude` opened it. In a listed folder, or below one, it acts as that folder, by the folder it is in at the time, but it changes no settings, the entry's folder included; what it sends comes from the folder, and an answer goes there. Outside the folders nestbox lists it can query only: anything else, sending a message among it, is refused, saying to open it in a listed folder or to list the folder.

The value is kept in your Claude Code user settings, not in nestbox's files, and read from there: turned off in Claude Code's `/plugin`, it is off. nestbox changes it by Claude Code's own `claude plugin` commands, which the confirmation lists. Two installs of nestbox under one Claude Code configuration share these settings: while they lead to the other one, the value is off here, and turning it on replaces the other's. Claude Code loads the files of the nestbox version in use, also after an update. The sessions of nestbox's services always have a plugin of their own.

```console
# Give the sessions you open with claude nestbox's tools.
$ nestbox settings set plugin.by_hand on

# Leave nestbox out of the sessions you open yourself.
$ nestbox settings set plugin.by_hand off
```

### `protect.files`

The rules are Claude Code permission rules, so they hold back its file tools. A command that a session runs is held back only by a sandbox.

```console
# Leave the rules out.
$ nestbox settings set protect.files false
```

### `report.tokens`

They are counted from Claude Code's transcripts, numbers only, and only when a report is made. They are somewhat too low: requests Claude Code makes beside a conversation, such as reading a page, stand in no transcript.

```console
# Leave the tokens out of the report.
$ nestbox settings set report.tokens false
```

### `system_service.restore`

The file is what starts nestbox with the host. The event `boot_file_changed` says what was found, whether the file is put back or not.

After an update nestbox also writes the file of the new version where it differs; off: the earlier one stays until the next `nestbox install`.

```console
# Only be told when the file changes.
$ nestbox settings set system_service.restore false
```

## backup

Where backups of the sessions go, when they run and how long they are kept.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `backup.destination` | `""` | an absolute path | host | C | The folder backups are written to; empty: no backup. |
| `backup.schedule` | `"03:30"` | a time of day, HH:MM | host | A | The daily backup time, HH:MM in the host's local time. |
| `backup.keep_count` | `14` | a whole number, at least 1 | host | A | The number of newest backup runs kept. |
| `backup.keep_age` | `"90d"` | a length of time | host | A | Backup runs older than this are deleted once they are not among the newest kept. |

### `backup.destination`

Choose a folder on another disk, so that a backup is not lost together with the original. Each host writes to a folder of its own name there, so several hosts can share one destination. Create the folder first; nestbox does not.

When the folder cannot be used, the run is skipped and the event `backup_destination_unusable` opens.

```console
# Start making backups.
$ nestbox settings set backup.destination ~/backups

# Stop making backups.
$ nestbox settings set backup.destination ""
```

### `backup.schedule`

A run missed while the host was off is made up for.

```console
# Back up at three in the morning.
$ nestbox settings set backup.schedule 03:00
```

### `backup.keep_count`

A run is deleted only when it is not among this many newest ones and also older than `backup.keep_age`.

```console
# Keep the 30 newest runs whatever their age.
$ nestbox settings set backup.keep_count 30
```

### `backup.keep_age`

The newest `backup.keep_count` runs stay whatever their age.

```console
# Keep every run for half a year.
$ nestbox settings set backup.keep_age 180d
```

## blacklist

What nestbox must never write or pass on, whoever asks for it.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `blacklist.settings` | `[]` | a list of texts | host | C | Claude Code setting key paths nestbox never writes; a hand edit of Claude Code's files is not affected. |
| `blacklist.flags` | `[]` | a list of texts | host | C | Start options nestbox never passes to a service. |

### `blacklist.settings`

Write a key as `nestbox settings set --claude` takes it, such as `permissions.defaultMode`; it also covers the keys under it. A change of such a key is refused, whoever asks for it.

```console
# Keep nestbox from ever writing the default permission mode.
$ nestbox settings set blacklist.settings '["permissions.defaultMode"]'
```

### `blacklist.flags`

An option named here is refused in `folder.service.extra_flags` and `entry.service.extra_flags`. One that a hand edit put there all the same is left out of the service's start, and a change of this list that has the service start otherwise restarts it when it is idle. The change is refused while one of those two keys uses the option.

```console
# Never pass this option to a service.
$ nestbox settings set blacklist.flags '["--verbose"]'
```

## blocked

How much is kept of the messages nestbox refused, and for how long. `nestbox blocked` lists them.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `blocked.max_entry_kb` | `64` | a whole number, at least 1, or `off` | host | A | The largest kept blocked item in KB; a larger one keeps its start; off: no cap. |
| `blocked.total_mb` | `100` | a whole number, at least 1, or `off` | host | A | The total of kept blocked content in MB; over it the oldest goes first; off: no cap. |
| `blocked.retention` | `"30d"` | a length of time, at least 1h, or `off` | host | A | Kept blocked content is deleted after this; off: it is kept. |

### `blocked.max_entry_kb`

```console
# Keep up to 256 KB of each refused message.
$ nestbox settings set blocked.max_entry_kb 256
```

### `blocked.total_mb`

```console
# Keep at most 20 MB of refused messages.
$ nestbox settings set blocked.total_mb 20
```

### `blocked.retention`

```console
# Keep refused messages for a week.
$ nestbox settings set blocked.retention 7d
```

## defaults

The values a folder and the entry have when they set none of their own.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `defaults.capacity` | `unset` | a whole number, at least 1 | host | Cr | The host default of --capacity, the most sessions a service runs at once; unset: Claude Code's own. |
| `defaults.spawn` | `unset` | `same-dir`, `worktree` or `session` | host | Cr | The host default of --spawn: same-dir, worktree or session; unset: Claude Code's own. |
| `defaults.messaging.scope` | `"host"` | `host` or `folder` | host | C | The host default of folder.messaging.scope and entry.messaging.scope. |
| `defaults.messaging.scope_pairs` | `[]` | a list of words or tables | host | C | The host default of folder.messaging.scope_pairs and entry.messaging.scope_pairs. |
| `defaults.deliver` | `[]` | a list of tables with from, to, kind, label, way, content, timing and session | host | A | The host default of folder.deliver, and the list for messages that belong to no folder. Empty: nothing comes in by itself. |

### `defaults.capacity`

It counts for the entry and for every folder without a value of its own. Claude Code's default is 32. Claude Code applies a capacity only in the spawn modes `same-dir` and `worktree`.

```console
# Let each service run at most eight sessions.
$ nestbox settings set defaults.capacity 8
```

### `defaults.spawn`

It counts for the entry and for every folder without a value of its own. `folder.spawn` says what each mode does.

```console
# Give new sessions a git worktree of their own in every folder.
$ nestbox settings set defaults.spawn worktree
```

### `defaults.messaging.scope`

It counts for every folder, and for the entry, without a value of its own. `folder.messaging.scope` says what each value allows.

```console
# Let sessions write only to their own folder and the entry.
$ nestbox settings set defaults.messaging.scope folder
```

### `defaults.messaging.scope_pairs`

Each item is a table with `to`, the folder that may be written to, and `from`, the folder that may write. Without `from` it holds for every folder. The pairs count only where the scope is `folder`.

```console
# Let web's sessions also write to docs.
$ nestbox settings set defaults.messaging.scope_pairs '[{from = "web", to = "docs"}]'
```

### `defaults.deliver`

It counts for the entry and for every folder without a list of its own. `folder.deliver` says what a list may hold.

```console
# Bring messages sent to a session into it when you next speak there.
$ nestbox settings set defaults.deliver '[{way = "next_turn"}]'

# Bring an extension's messages into one session as they arrive, those for no folder too.
$ nestbox settings set defaults.deliver --add '{from = "extension:relay", way = "automatic", session = "notes/1"}'
```

## entry

The entry's own values: the session from which you set up folders in the Claude app.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `entry.permission_mode` | `unset` | a permission mode of Claude Code | entry | Cr | The entry's permission mode, as folder.permission_mode. |
| `entry.capacity` | `[defaults]` | a whole number, at least 1 | entry | Cr | The entry's --capacity. |
| `entry.spawn` | `[defaults]` | `same-dir`, `worktree` or `session` | entry | Cr | The entry's --spawn. |
| `entry.create_session` | `false` | `true` or `false` | entry | Cr | On: the entry's service opens a session of its own when it starts. Off: the entry starts with none. |
| `entry.service.extra_flags` | `[]` | a list of texts | entry | Cr | The entry's other start options, as folder.service.extra_flags. |
| `entry.backup.exclude` | `false` | `true` or `false` | entry | A | As folder.backup.exclude, for the entry. |
| `entry.sender_only` | `false` | `true` or `false` | entry | A | On: what comes into the entry by itself is given as senders and counts; content only when asked. |
| `entry.messaging.scope` | `[defaults]` | `host` or `folder` | entry | C | Where the entry's sessions may send: host, anywhere on this host; folder, only to the entry itself and its scope pairs. |
| `entry.messaging.scope_pairs` | `[defaults]` | a list of words or tables | entry | C | The folders that an entry restricted to itself may also send to, as {from, to} pairs. |
| `entry.deliver` | `[defaults]` | a list of tables with from, to, kind, label, way, content, timing and session | entry | A | The entry's delivery list, as folder.deliver. |
| `entry.peer_messages` | `"request"` | `request` or `data` | entry | A | As folder.peer_messages, for the messages the entry receives. |

### `entry.permission_mode`

`folder.permission_mode` says what it does. With `dontAsk` the entry cannot confirm changes any more; they are then confirmed in a terminal only.

```console
# Let new entry sessions edit files without asking.
$ nestbox settings set entry.permission_mode acceptEdits
```

### `entry.capacity`

See `folder.capacity`.

```console
# Let the entry run at most four sessions.
$ nestbox settings set entry.capacity 4
```

### `entry.spawn`

See `folder.spawn`.

```console
# Keep the entry's sessions in its one folder.
$ nestbox settings set entry.spawn same-dir
```

### `entry.create_session`

Off, you open the first session yourself in the Claude app, and the sessions you open there stay over restarts. On, a session is there from the start, and a new one comes at the next restart after you archive it. With the spawn mode `session` the service always starts with its one session.

When the change is applied, it is about five minutes until Claude Code accepts the entry again. The entry then shows as another computer in the app, with none of the sessions of before; changed back, it is the earlier computer again. A new Claude Code version that cannot keep sessions this way is not used; where the one in use cannot, the entry starts with a session.

```console
# Have a session in the entry from its start.
$ nestbox settings set entry.create_session true
```

### `entry.service.extra_flags`

See `folder.service.extra_flags`.

```console
# Start the entry's service with one more option.
$ nestbox settings set entry.service.extra_flags '["--verbose"]'
```

### `entry.backup.exclude`

```console
# Leave the entry's sessions out of the backups.
$ nestbox settings set entry.backup.exclude true
```

### `entry.sender_only`

The entry can change the setup, so this keeps the text of other sessions out of it until it is asked for.

```console
# Show the entry who wrote, not what.
$ nestbox settings set entry.sender_only true
```

### `entry.messaging.scope`

What folders may send to the entry does not depend on it.

```console
# Let the entry's sessions write only to the folders you name in the pairs.
$ nestbox settings set entry.messaging.scope folder
```

### `entry.messaging.scope_pairs`

Each item is a table with `to`, the folder that the entry may also write to. The pairs count only where `entry.messaging.scope` is `folder`.

```console
# Let a restricted entry also write to docs.
$ nestbox settings set entry.messaging.scope_pairs '[{to = "docs"}]'
```

### `entry.deliver`

`folder.deliver` says what a list may hold.

```console
# Bring the messages sent to a session of the entry into it.
$ nestbox settings set entry.deliver '[{way = "next_turn"}]'
```

### `entry.peer_messages`

```console
# Have the entry treat messages as information only.
$ nestbox settings set entry.peer_messages data
```

## events

Whether nestbox shows you its open events in your sessions, and how.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `events.notice.way` | `"off"` | `off`, `next_turn`, `automatic` or `scheduled` | host | A | Whether nestbox tells you of open events that need you: with your next turn in any session, or in a turn of its own in one session, which spends usage; or not at all. |
| `events.notice.format` | `"folded"` | `folded`, `folded_line`, `table`, `quote`, `plain`, `count`, or a line with `{count}`, `{senders}` or `{excerpt}` | host | A | How the notice of events looks, as inbox.notice.format. |
| `events.notice.first` | `unset` | `folded`, `folded_line`, `table`, `quote`, `plain`, `count`, or a line with `{count}`, `{senders}` or `{excerpt}` | host | A | Another form of the notice for the first time a session shows an event; unset: as events.notice.format. |
| `events.notice.repeat` | `unset` | `always`, `once` or a length of time | host | A | When the notice of events comes again while nothing is new, as inbox.notice.repeat. |
| `events.notice.codes` | `unset` | an event's code or a list of them | host | A | Only events of these codes are told of; unset: of all that need you. |
| `events.notice.folders` | `unset` | a folder's short name or `entry`, or a list of them | host | A | The folders, the entry among them, in whose sessions the notice of events is shown; unset: in all. |
| `events.notice.timing` | `unset` | a table with `at` and `days`, or `every`, such as `{at = "18:00"}` | host | A | When the notice of events is told with the way scheduled, which needs it. |
| `events.notice.show_in` | `unset` | a session's address, such as `entry/1` | host | A | The session that tells of events with the ways automatic and scheduled, which need it. |

### `events.notice.way`

As `inbox.notice.way`, for the events that `nestbox events` lists as open. With `next_turn` Claude is not given it and it spends no usage; it is left out in a turn in which the session listed the events. Each notice of `automatic` and `scheduled` is a turn of its own, which spends usage.

nestbox begins a turn by a hook of its own that waits in the session. Where none waits it writes a line to the session, which one that skips permission questions takes only with Claude Code's setting `crossSessionInbound` at `accept`. nestbox sets it for the service of that session, from its next start on, where you have not set it yourself. Messages that other sessions send with Claude Code's own tools then come into a session that skips these questions too. With `hold` or `refuse` there, nestbox begins no turn.

```console
# Be shown in your turns what needs you.
$ nestbox settings set events.notice.way next_turn
```

### `events.notice.format`

The event's code stands where a message has its sender, and the folder with what happened where it has its first words.

```console
# Show one line below the answer.
$ nestbox settings set events.notice.format quote
```

### `events.notice.first`

```console
# Show a new event in a table, and later ones as events.notice.format says.
$ nestbox settings set events.notice.first table
```

### `events.notice.repeat`

```console
# Be shown the notice again only when there is a new event.
$ nestbox settings set events.notice.repeat once
```

### `events.notice.codes`

```console
# Be told of a full disk alone.
$ nestbox settings set events.notice.codes disk_low
```

### `events.notice.folders`

```console
# Show it in the entry and in one folder alone.
$ nestbox settings set events.notice.folders '["entry", "notes"]'
```

### `events.notice.timing`

```console
# Be told at six in the evening.
$ nestbox settings set events.notice.timing '{at = "18:00"}'

# Be told twice on two days of the week.
$ nestbox settings set events.notice.timing '{at = ["09:00", "18:00"], days = ["mon", "fri"]}'
```

### `events.notice.show_in`

As `inbox.notice.show_in`: each notice is a turn there, which spends usage.

```console
# Be told in a session of the entry.
$ nestbox settings set events.notice.show_in entry/1
```

## folder

One folder's own values. Set them with `--folder <name>`.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `folder.short` | `required` | text | folder | C | The folder's short name, fixed once chosen; a direct edit never changes it. |
| `folder.path` | `required` | an absolute path | folder | C | The folder's path; a direct edit never changes it. |
| `folder.state` | `"enabled"` | `enabled` or `disabled` | folder | Ci | Whether the folder's service runs: enabled or disabled. |
| `folder.expires` | `unset` | a table | folder | C | When the folder expires and what then happens: { at = <time with zone>, action = "disable" or "remove" }; absent for none. |
| `folder.config_dir` | `unset` | text | folder | Cr | The Claude Code config folder of this folder's service. Reserved: one config folder per service, for several accounts. |
| `folder.permission_mode` | `unset` | a permission mode of Claude Code | folder | Cr | The service's permission mode, as --permission-mode; unset: permissions.defaultMode in effect. |
| `folder.capacity` | `[defaults]` | a whole number, at least 1 | folder | Cr | The service's --capacity. |
| `folder.spawn` | `[defaults]` | `same-dir`, `worktree` or `session` | folder | Cr | The service's --spawn. |
| `folder.create_session` | `false` | `true` or `false` | folder | Cr | On: the folder's service opens a session of its own when it starts. Off: the folder starts with none. |
| `folder.service.extra_flags` | `[]` | a list of texts | folder | Cr | Other start options of the service, minus the blacklist and the options nestbox sets itself. |
| `folder.backup.exclude` | `false` | `true` or `false` | folder | A | Leave the folder out of backups and summaries; its sessions are still listed. |
| `folder.messaging.scope` | `[defaults]` | `host` or `folder` | folder | C | Where the folder's sessions may send: host, anywhere on this host; folder, only to their own folder, the entry and the scope pairs. |
| `folder.messaging.scope_pairs` | `[defaults]` | a list of words or tables | folder | C | Extra {from, to} pairs of folders a folder restricted to itself may send between. |
| `folder.deliver` | `[defaults]` | a list of tables with from, to, kind, label, way, content, timing and session | folder | A | A folder's delivery list: which messages come into which session, how and when; the first item that matches a message decides. |
| `folder.peer_messages` | `"request"` | `request` or `data` | folder | A | How the folder's sessions are told to treat a message from another session: request, or data (information only). |

### `folder.short`

It is set when the folder is added with `nestbox add`. For another name, remove the folder and add it again.

### `folder.path`

It is set when the folder is added with `nestbox add`. For another path, remove the folder and add the new one.

### `folder.state`

Change it with `nestbox enable` and `nestbox disable`.

### `folder.expires`

Set or cancel it with `nestbox expire`.

### `folder.permission_mode`

It is the mode new sessions start in; you can switch a session to another in the app. The modes are Claude Code's, such as `default`, `acceptEdits` or `plan`, and only one that the version in use knows is taken.

Set here, it comes before `permissions.defaultMode` of Claude Code's own files.

```console
# Let new sessions of a folder edit files without asking.
$ nestbox settings set folder.permission_mode acceptEdits --folder notes
```

### `folder.capacity`

When a service is full, a new session cannot open and the event `session_open_failed` names the idle ones to close. Claude Code's default is 32. Claude Code applies a capacity only in the spawn modes `same-dir` and `worktree`.

```console
# Let a folder run at most four sessions at once.
$ nestbox settings set folder.capacity 4 --folder notes
```

### `folder.spawn`

It says where a new session works. With `same-dir` all sessions share the folder's files, so their edits can meet. With `worktree` each has a git worktree of its own, which needs a git repository. With `session` the service holds one session only. A session that Nestbox opens for a message works in the folder itself too, unless this is `worktree` or your Claude Code settings set `worktree.bgIsolation`.

Changed to or from `session`, the folder becomes another computer in the app once, as with `folder.create_session`.

```console
# Give each new session of a folder its own worktree.
$ nestbox settings set folder.spawn worktree --folder notes
```

### `folder.create_session`

Off, you open the first session yourself in the Claude app, and the sessions you open there stay over restarts. On, a session is there from the start, and a new one comes at the next restart after you archive it. With the spawn mode `session` the service always starts with its one session.

When the change is applied, it is about five minutes until Claude Code accepts the folder again. The folder then shows as another computer in the app, with none of the sessions of before; changed back, it is the earlier computer again. A new Claude Code version that cannot keep sessions this way is not used; where the one in use cannot, the folder starts with a session.

```console
# Have a session in a folder from its start.
$ nestbox settings set folder.create_session true --folder notes
```

### `folder.service.extra_flags`

Each word is an item of the list, as `claude remote-control` takes it. Refused are an option that the Claude Code version in use does not know, one in `blacklist.flags`, and one that nestbox sets itself, such as the name, the capacity or the permission mode; the refusal names the setting to use.

```console
# Start a folder's service with one more option.
$ nestbox settings set folder.service.extra_flags '["--verbose"]' --folder notes
```

### `folder.backup.exclude`

It holds for all that ran at the folder's path, also once the folder is removed, until one is added there again.

```console
# Leave a folder out of the backups.
$ nestbox settings set folder.backup.exclude true --folder notes
```

### `folder.messaging.scope`

A message outside the scope is refused and kept, so that you can read it with `nestbox blocked`.

```console
# Let a folder's sessions write only to their own folder and the entry.
$ nestbox settings set folder.messaging.scope folder --folder notes
```

### `folder.messaging.scope_pairs`

Each item is a table with `to`, the folder that may also be written to. The pairs count only where `folder.messaging.scope` is `folder`.

```console
# Let a restricted folder also write to docs.
$ nestbox settings set folder.messaging.scope_pairs '[{to = "docs"}]' --folder notes
```

### `folder.deliver`

A message comes only into a session that is certain for it: the one it was sent to, for a reply the one that asked, else the one that the item names with `session`, such as `notes/3`. Any other waits in the inbox until a session is asked to read it.

`from` (a folder, a session, `extension:<name>` or a target's address such as `person:<name>`), `to` (`me` or `group:<name>`), `kind` (`message` or `reply`) and `label` say which messages an item is for, each one value or a list; what is left out matches all. An item with `session` is for that session's messages and for those of no certain session. With `automatic` and `scheduled` it can be a new one, `notes/new`, or `new` for one in the message's own folder: Nestbox opens a session in Claude Code's background for each message, or for all that have gathered by the time, with no service needed. An answer goes to the session that asked. The Claude app shows such a session under the computer, without a folder, so its title begins with its address. It goes on until you archive it, Claude Code ends it or its folder is removed. `inbox.new_sessions` says how many work at a time, and each spends usage, about 48,000 tokens or more in its first turn.

`way` is `manual` (they wait until they are asked for, the default), `next_turn` (when you next speak there), `automatic` (as they arrive: a session that is idle begins a turn with them, one at work takes them at its next step and goes on with its work), `scheduled` (all together at the time of `timing`, `{at = "18:00"}`, with `days` where wanted, or `{every = "30m"}`) or `ask_first` (the session asks you as soon as it is idle). `automatic` and `scheduled` act without you, and each turn spends usage and reads the session's whole context; while a usage limit is met they wait for its reset. `content = "one_line"` gives one line with the number and the senders.

After its service restarts, a session that messages for `automatic`, `scheduled` or `ask_first` wait for is open again without you, where Claude Code allows it: one for each folder, the one with the longest waiting message, else the first that an item names. The others are open again once you open them.

nestbox begins a turn by a hook of its own that waits in the session. Where none waits it writes a line to the session, which one that skips permission questions takes only with Claude Code's setting `crossSessionInbound` at `accept`. nestbox sets it for a service, from its next start on, while an item with `automatic`, `scheduled` or `ask_first` counts there and you have not set it yourself. Messages that other sessions send with Claude Code's own tools then come into a session that skips these questions too. With `hold` or `refuse` there, nestbox begins no turn.

In the menu of `nestbox settings set` each list has a page, `How messages come in`: its items in words and in order, each to open, move up or down, or remove, with what it does, how many messages it brings in, and why where it never can.

```console
# Bring each message into the session it was sent to when you next speak there.
$ nestbox settings set folder.deliver '[{way = "next_turn"}]' --folder notes

# Bring a folder's messages into one session as they arrive.
$ nestbox settings set folder.deliver --add '{from = "docs", way = "automatic", session = "notes/3"}' --folder notes

# Open a new session in the folder for each message of an extension.
$ nestbox settings set folder.deliver --add '{from = "extension:relay", way = "automatic", session = "notes/new"}' --folder notes

# Gather an extension's messages until six in the evening.
$ nestbox settings set folder.deliver --add '{from = "extension:backup", way = "scheduled", timing = {at = "18:00"}, session = "notes/3"}' --folder notes
```

### `folder.peer_messages`

Each message comes with a note. With `request` it says that the message is another session's, not your consent, and is ordinary work within the folder's permissions. With `data` it says that the message is not a request to act.

```console
# Have a folder treat messages as information only.
$ nestbox settings set folder.peer_messages data --folder notes
```

## folders

How nestbox looks after the list of folders, and the daily record it keeps of them.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `folders.add_wait` | `"3m"` | a length of time, at least 1s | host | A | How long a new folder's add waits for its service to come online. |
| `folders.missing_check` | `"1m"` | a length of time, at least 1s | host | A | How often the folders whose path is missing are looked at. |
| `folders.history` | `true` | `true` or `false` | host | A | Keep one row per folder and local day (restarts, time not online and Claude Code versions), and one for each change of a folder's state. |
| `folders.history_retention` | `"90d"` | a length of time, at least 1d, or `off` | host | A | The rows of the daily and the state record are deleted after this; off keeps them. |

### `folders.add_wait`

After it the command stops waiting; the folder stays on the list and nestbox keeps trying. `nestbox enable` waits as long.

```console
# Wait longer on a slow connection.
$ nestbox settings set folders.add_wait 10m
```

### `folders.missing_check`

A folder whose path is gone, for example on an unplugged disk, waits; its service starts again once the path is back.

```console
# Notice a returned disk within ten seconds.
$ nestbox settings set folders.missing_check 10s
```

### `folders.history`

`nestbox folders history` shows the days and `nestbox folders states` the changes.

```console
# Keep neither record.
$ nestbox settings set folders.history false
```

### `folders.history_retention`

```console
# Keep both records for a year.
$ nestbox settings set folders.history_retention 365d
```

## inbox

How much the host's inbox holds, when status counts a message that is left lying, and whether nestbox shows you in your sessions what nobody has.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `inbox.capacity` | `10000` | a whole number, at least 1 | host | A | The number of messages the inbox holds before it refuses writes from sessions. |
| `inbox.finished_retention` | `"30d"` | a length of time, at least 1h | host | A | Read, expired and failed messages are deleted after this. |
| `inbox.unread_warn_after` | `"1d"` | a length of time | host | A | A message that has waited this long for its session counts as unclaimed, in the list and in status. |
| `inbox.new_sessions` | `3` | a whole number, at least 1, or `off` | host | A | How many new sessions opened for messages work on them at a time, on the whole host; off: no bound. |
| `inbox.notice.way` | `"off"` | `off`, `next_turn`, `automatic` or `scheduled` | host | A | Whether nestbox tells you of the inbox's unclaimed messages: with your next turn in any session, or in a turn of its own in one session, which spends usage; or not at all. |
| `inbox.notice.format` | `"folded"` | `folded`, `folded_line`, `table`, `quote`, `plain`, `count`, or a line with `{count}`, `{senders}` or `{excerpt}` | host | A | How the notice of unclaimed messages looks: a folded row at the end of the turn, or a table, a quote or a line below the answer. |
| `inbox.notice.first` | `unset` | `folded`, `folded_line`, `table`, `quote`, `plain`, `count`, or a line with `{count}`, `{senders}` or `{excerpt}` | host | A | Another form of the notice for the first time a session shows a message; unset: as inbox.notice.format. |
| `inbox.notice.repeat` | `unset` | `always`, `once` or a length of time | host | A | When the notice comes again while nothing is new: always, after a length of time, or once, not at all; unset: always with next_turn, else after a day. |
| `inbox.notice.from` | `unset` | a sender or a list of them | host | A | Only messages of these senders are told of; unset: of all. |
| `inbox.notice.folders` | `unset` | a folder's short name or `entry`, or a list of them | host | A | The folders, the entry among them, in whose sessions the notice of unclaimed messages is shown; unset: in all. |
| `inbox.notice.timing` | `unset` | a table with `at` and `days`, or `every`, such as `{at = "18:00"}` | host | A | When the notice of unclaimed messages is told with the way scheduled, which needs it. |
| `inbox.notice.show_in` | `unset` | a session's address, such as `entry/1` | host | A | The session that tells of unclaimed messages with the ways automatic and scheduled, which need it. |

### `inbox.capacity`

When it is full, ended messages make room first. When none is left, writes from sessions are refused and the event `inbox_full` opens.

```console
# Let the inbox hold twice as many messages.
$ nestbox settings set inbox.capacity 20000
```

### `inbox.finished_retention`

```console
# Delete ended messages after a week.
$ nestbox settings set inbox.finished_retention 7d
```

### `inbox.unread_warn_after`

It still comes in as its delivery item says. A message that no session is certain for counts at once. `nestbox status` shows the count, without sender or content.

```console
# Count such a message only after three days.
$ nestbox settings set inbox.unread_warn_after 3d
```

### `inbox.new_sessions`

A delivery item with a `session` such as `notes/new` has Nestbox open one. Further messages wait until one of these sessions has ended its turn.

```console
# Have messages handled one after the other.
$ nestbox settings set inbox.new_sessions 1
```

### `inbox.notice.way`

With `next_turn` nestbox itself shows how many there are, with their senders and first words, in each turn that you begin. Claude is not given it and it spends no usage. The messages stay as they are: ask a session for them, or run `nestbox inbox --unclaimed`. It is left out in a turn in which the session listed or read the inbox, and in sessions you opened by hand.

`automatic` tells of them as soon as one is unclaimed, `scheduled` at the times of `inbox.notice.timing`: nestbox begins a turn in the session of `inbox.notice.show_in`, once it is idle, and Claude says in one line how many there are and from whom. Each such turn spends usage and reads that session's whole context. None begins while a usage limit is met. `automatic` tells of what you put off with `Later` only after a day.

nestbox begins a turn by a hook of its own that waits in the session. Where none waits it writes a line to the session, which one that skips permission questions takes only with Claude Code's setting `crossSessionInbound` at `accept`. nestbox sets it for the service of that session, from its next start on, where you have not set it yourself. Messages that other sessions send with Claude Code's own tools then come into a session that skips these questions too. With `hold` or `refuse` there, nestbox begins no turn.

Several ways are written as a list.

```console
# Be shown in your turns what nobody has.
$ nestbox settings set inbox.notice.way next_turn

# Be told of it at once as well, in the session of inbox.notice.show_in.
$ nestbox settings set inbox.notice.way '["next_turn", "automatic"]'
```

### `inbox.notice.format`

`folded` is a row at the end of the turn with a line for each message, and `folded_line` one with a single line; an app may show either unfolded. `table`, `quote` and `plain` stand below the first text of the turn, `count` there as the number alone.

A line of your own stands there too: `{count}` is the number, `{senders}` who wrote, `{excerpt}` the first words of the newest. Markdown in it counts.

What stands below an answer needs a hook in the service's settings, so a folder shows it from its service's next start. A session that nestbox opened by itself shows it as `folded_line`. In a session that others can read on claude.ai it looks like Claude's own words.

```console
# Show a table below the answer.
$ nestbox settings set inbox.notice.format table

# Show a line of your own below the answer.
$ nestbox settings set inbox.notice.format '**Inbox** {count}: {senders}'
```

### `inbox.notice.first`

```console
# Show a new message in a table, and later ones as inbox.notice.format says.
$ nestbox settings set inbox.notice.first table
```

### `inbox.notice.repeat`

`always` is at each of your turns and at each time of `scheduled`; `automatic`, which would begin one turn after another, takes it as a day, and never comes again within the hour. A new message brings the whole notice back, with those that it has told of before.

```console
# Be shown the notice again only when there is something new.
$ nestbox settings set inbox.notice.repeat once

# Be shown it again after four hours, or when there is something new.
$ nestbox settings set inbox.notice.repeat 4h
```

### `inbox.notice.from`

A sender is written as in `folder.deliver`: a folder, a session such as `notes/3`, `extension:<name>`, or a target's address such as `person:<name>`.

```console
# Be told of the messages of two senders alone.
$ nestbox settings set inbox.notice.from '["person:kim", "extension:backup"]'
```

### `inbox.notice.folders`

```console
# Show it in the entry and in one folder alone.
$ nestbox settings set inbox.notice.folders '["entry", "notes"]'
```

### `inbox.notice.timing`

With nothing to tell no turn begins. A time at which the session could not be reached has passed, and the next one tells; while it is at work the notice waits until it is idle. Of two times a day the second tells only what is new, unless `inbox.notice.repeat` is `always`.

```console
# Be told at six in the evening.
$ nestbox settings set inbox.notice.timing '{at = "18:00"}'

# Be told twice on two days of the week.
$ nestbox settings set inbox.notice.timing '{at = ["09:00", "18:00"], days = ["mon", "fri"]}'
```

### `inbox.notice.show_in`

Each notice is a turn there, which spends usage and reads the session's whole context, so a session with little in it costs least. While that session is archived, gone or of another account than the one in use, the notice is shown with your next turn instead, with a line that says so.

```console
# Be told in a session of the entry.
$ nestbox settings set inbox.notice.show_in entry/1
```

## limits

The caps on nestbox's own logs, and the free disk and memory below which you are told.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `limits.log_file_mb` | `10` | a whole number, at least 1, or `off` | host | A | Size in MB at which a log file is rotated; off: files are not rotated. |
| `limits.log_retention` | `"30d"` | a length of time, at least 1h, or `off` | host | A | Logs, closed events, change records but the last confirmed copies, and rejected settings files are deleted after this; off: they are kept. |
| `limits.log_total_mb` | `500` | a whole number, at least 1, or `off` | host | A | Total size in MB of all logs; the smaller of this and the share of the partition applies; off: no cap. |
| `limits.log_total_partition_pct` | `20` | a whole number from 1 to 100, or `off` | host | A | Total size of all logs as a percent of the data location's partition; off: no cap. |
| `limits.disk_free_pct` | `10` | a whole number from 1 to 100, or `off` | host | A | Free disk in percent below which the event disk_low opens; off: not watched. |
| `limits.memory_free_pct` | `10` | a whole number from 1 to 100, or `off` | host | A | Free memory in percent below which, for the window, the event memory_low opens; off: not watched. |
| `limits.memory_free_window` | `"5m"` | a length of time, at least 1s, or `off` | host | A | How long free memory stays below limits.memory_free_pct before memory_low opens; off: at once. |

### `limits.log_file_mb`

```console
# Let a log file grow to 50 MB.
$ nestbox settings set limits.log_file_mb 50
```

### `limits.log_retention`

An event that is still open is never deleted.

```console
# Keep logs, closed events and change records for 90 days.
$ nestbox settings set limits.log_retention 90d
```

### `limits.log_total_mb`

Over the cap the oldest log files go first, and the event `log_cap_reached` records it, at most once a day.

```console
# Let all logs together take at most 200 MB.
$ nestbox settings set limits.log_total_mb 200
```

### `limits.log_total_partition_pct`

On a small disk this cap is reached before `limits.log_total_mb`.

```console
# Let the logs take at most a twentieth of the disk.
$ nestbox settings set limits.log_total_partition_pct 5
```

### `limits.disk_free_pct`

The disk is the one that holds nestbox's data. nestbox keeps running and trims its logs at once.

```console
# Be told only below five percent.
$ nestbox settings set limits.disk_free_pct 5
```

### `limits.memory_free_pct`

Nothing is stopped; `nestbox status -v` shows which folder uses how much.

```console
# Be told only below five percent.
$ nestbox settings set limits.memory_free_pct 5
```

### `limits.memory_free_window`

A longer time leaves out short peaks, such as a build.

```console
# Be told only when memory stays low for a quarter of an hour.
$ nestbox settings set limits.memory_free_window 15m
```

## messaging

How much one session may send to others.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `messaging.rate_per_minute` | `60` | a whole number, at least 1, or `off` | host | A | The messages one session may send per minute; off: no cap. |
| `messaging.max_body_kb` | `64` | a whole number, at least 1, or `off` | host | A | The largest message body in kilobytes; off: no cap. Send a file's path for more. |

### `messaging.rate_per_minute`

A message over the cap is refused; the session is told to wait and send again.

```console
# Let a session send at most 20 messages a minute.
$ nestbox settings set messaging.rate_per_minute 20
```

### `messaging.max_body_kb`

```console
# Allow messages of up to 256 KB.
$ nestbox settings set messaging.max_body_kb 256
```

## online

How soon a folder that is not online is restarted, and when you are told.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `online.restart_after` | `"3m"` | a length of time, at least 1s | host | A | A service unreachable this long while the probe of the backend succeeds is restarted once idle. |
| `online.probe_interval` | `"1m"` | a length of time, at least 1s | host | A | The time between two probes of the backend. |
| `online.recovery_grace` | `"1m"` | a length of time, at least 1s | host | A | A service not online this long after the network returns is restarted once idle. |
| `online.down_event_after` | `"15m"` | a length of time, at least 1s | host | A | A folder down this long gets one folder_down event. |

### `online.restart_after`

The probe tells a broken service from a lost network. After a lost network `online.recovery_grace` counts instead.

```console
# Give a service ten minutes to reconnect by itself.
$ nestbox settings set online.restart_after 10m
```

### `online.probe_interval`

The backend is Anthropic's side of Remote Control. A shorter time notices a lost or returned network sooner.

```console
# Probe twice a minute.
$ nestbox settings set online.probe_interval 30s
```

### `online.recovery_grace`

```console
# Give services three minutes to reconnect after the network returns.
$ nestbox settings set online.recovery_grace 3m
```

### `online.down_event_after`

nestbox keeps restarting the folder all the while; this decides only when the event is recorded.

```console
# Be told after five minutes.
$ nestbox settings set online.down_event_after 5m
```

## rules

Which folder gets a message sent without a target. They are in `rules.toml`.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `rules.schedule` | `[]` | a list of words or tables | rules | C | The [[schedule]] tables: timed triggers, each naming a folder and a task. Reserved: nestbox has no timed triggers; setting it is refused. |
| `rules.schema` | `2` | a whole number, at least 1 | rules | C | The format version; the first line of every nestbox settings file. |
| `rules.default_handler.untargeted` | `""` | a folder's short name | rules | C | The folder that handles messages sent with no target; empty: the entry. |
| `rules.dispatch` | `unset` | a list of tables | rules | C | The [[dispatch]] rules: from, label and to; the first that matches an untargeted message names its folder. |

### `rules.schema`

nestbox writes it. Leave it as it is.

### `rules.default_handler.untargeted`

A message without a target goes to the first rule of `rules.dispatch` that matches, then to this folder, then to the entry.

```console
# Give such messages to notes.
$ nestbox settings set rules.default_handler.untargeted notes
```

### `rules.dispatch`

Each rule is a table. `to` is the folder that gets the message. `from` (a folder, a session's address or `nestbox`) and `label` narrow it, each one text or a list; what is left out matches everything. A rule whose folder is not listed is skipped, and the event `rules_disabled` names it.

```console
# Send messages labelled docs to the folder docs.
$ nestbox settings set rules.dispatch '[{label = "docs", to = "docs"}]'
```

## runs

Keys reserved for one-shot runs, which nestbox does not have.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `runs.timeout` | `"10m"` | a length of time | host | A | The time cap of a one-shot run. Reserved: nestbox has no one-shot runs; setting it is refused. |
| `runs.max_cost_usd` | `1.0` | a number | host | A | The cost cap of a one-shot run, in US dollars. Reserved: nestbox has no one-shot runs; setting it is refused. |
| `runs.per_folder` | `1` | a whole number | host | A | How many one-shot runs a folder has at a time. Reserved: nestbox has no one-shot runs; setting it is refused. |

## sessions

When a silent turn counts as ended, and the history kept of the sessions.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `sessions.turn_timeout` | `"6h"` | a length of time, at least 1m | host | A | A turn with no signal this long counts as ended, except while it waits for the user. |
| `sessions.history` | `true` | `true` or `false` | host | A | Keep a row per active session at intervals when its turns, context, state, title or model changed. |
| `sessions.history_interval` | `"10m"` | a length of time, at least 1m | host | A | The time between two looks of the sessions history; at least a minute. |
| `sessions.history_retention` | `"90d"` | a length of time, at least 1d, or `off` | host | A | The sessions history's rows are deleted after this; off keeps them. |

### `sessions.turn_timeout`

Restarts and updates wait while a session works. This keeps a turn whose end was never reported from holding them up.

```console
# Allow turns that are silent for half a day.
$ nestbox settings set sessions.turn_timeout 12h
```

### `sessions.history`

`nestbox sessions history` shows the rows.

```console
# Keep no history of the sessions.
$ nestbox settings set sessions.history false
```

### `sessions.history_interval`

```console
# Look every five minutes.
$ nestbox settings set sessions.history_interval 5m
```

### `sessions.history_retention`

```console
# Keep the history for a month.
$ nestbox settings set sessions.history_retention 30d
```

## summaries

Keys reserved for summaries of sessions, which nestbox does not make.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `summaries.when` | `"off"` | text | host | A | When sessions are summarized. Reserved: nestbox makes no summaries; setting it is refused. |
| `summaries.max_cost_usd` | `1.0` | a number | host | A | The cost cap of all summaries of a day, in US dollars. Reserved: nestbox makes no summaries; setting it is refused. |

## update

How new versions of Claude Code and nestbox are checked for and taken.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `update.check_interval` | `"1d"` | a length of time, at least 1m | host | A | Time between update checks, of Claude Code and of nestbox. |
| `update.check_failed_after` | `"7d"` | a length of time, at least 1m | host | A | With no successful update check this long, status carries a warning mark and an event opens. |
| `update.restart` | `"idle"` | `idle` or `now` | host | A | After an update of Claude Code or nestbox, services restart when idle (idle) or at once, one at a time (now). |
| `update.idle_limit` | `"off"` | a length of time, at least 1m, or `off` | host | A | How long an update by itself waits for idle folders; then it goes on as with update.restart at now. off: without end. |
| `update.switch_delayed_after` | `"7d"` | a length of time, at least 1m | host | A | A switch to a new Claude Code version, or a restart onto a new nestbox version, waiting this long on a busy folder gets one event. |
| `update.claude` | `"auto"` | `auto` or `off` | host | A | Claude Code update mode: auto checks, verifies and switches to new versions; off changes nothing until asked. |
| `update.nestbox` | `"auto"` | `auto` or `off` | host | A | nestbox's own update mode: auto checks and updates by itself; off only on nestbox update. |
| `update.trial` | `"2m"` | a duration of at least 1m, or 0 for no trial | host | A | How long a new nestbox must run well before it replaces the old one; 0 does not wait. |

### `update.check_interval`

`nestbox update` checks at once, whatever the interval.

```console
# Check four times a day.
$ nestbox settings set update.check_interval 6h
```

### `update.check_failed_after`

The events are `claude_check_failed` and `nestbox_check_failed`. The versions in use keep running meanwhile.

```console
# Be told after two days without a successful check.
$ nestbox settings set update.check_failed_after 2d
```

### `update.restart`

`now` does not wait for a turn in progress. An update that you ask for does not go by this setting: it waits for no turn, and restarts the services together once one of them has tried the new version. A new nestbox that needs all services stopped does not go by this setting: once you have asked for it, they all stop together, at once.

```console
# Move the services to a new version without waiting.
$ nestbox settings set update.restart now
```

### `update.idle_limit`

The time counts from the moment the update of Claude Code or of nestbox begins to wait, over all folders and also over a restart of nestbox. Until then each service restarts once its folder is idle; after that the update is finished at once, and turns in progress are interrupted. A backup, a login renewal and a usage reading are still waited for.

```console
# Let an update cut into a folder that has been busy for two hours.
$ nestbox settings set update.idle_limit 2h

# Wait for idle folders without end.
$ nestbox settings set update.idle_limit off
```

### `update.switch_delayed_after`

The event is `version_switch_delayed`. The switch itself still waits for the folder to be idle.

```console
# Be told when a switch has waited for two days.
$ nestbox settings set update.switch_delayed_after 2d
```

### `update.claude`

A new version is verified before it is used, and the services go back to the earlier one when they fail on it. Which versions are offered is set in your Claude Code user settings: `autoUpdatesChannel` (latest or stable) and `minimumVersion`.

```console
# Update Claude Code only when you run nestbox update.
$ nestbox settings set update.claude off
```

### `update.nestbox`

A new version runs on trial first, and the earlier one comes back when the trial fails. One that can only be switched to with all services stopped is never taken by itself: an event says so, and `nestbox update` takes it.

```console
# Update nestbox only when you run nestbox update.
$ nestbox settings set update.nestbox off
```

### `update.trial`

An update by itself that keeps the services running has two such waits, for the background process and then for the program that keeps them running; one that needs them all stopped, or that you ask for, has none. The earlier version comes back when the new one fails within its time. At 0 a version that does not start still goes back, and a failure after its start does not. A change counts from the next trial.

```console
# Take a new version after about two minutes.
$ nestbox settings set update.trial 1m

# Do not wait for a new version to prove itself.
$ nestbox settings set update.trial 0
```

## usage

The record of the account's usage.

| Key | Default | Values | Scope | Confirmation | Meaning |
| --- | --- | --- | --- | --- | --- |
| `usage.record` | `true` | `true` or `false` | host | A | Read the account's usage at intervals and keep the readings. |
| `usage.interval` | `"10m"` | a length of time, at least 5m | host | A | The time between two recorded usage readings; at least five minutes. |
| `usage.retention` | `"90d"` | a length of time, at least 1h, or `off` | host | A | Recorded usage readings are deleted after this; off keeps them. |
| `usage.session_reads_per_hour` | `"off"` | a whole number, at least 1, or `off` | host | A | The most usage reads one session may start in an hour; later queries get the latest reading. |

### `usage.record`

Reading the usage normally spends none of it. `nestbox usage history` shows what was kept.

```console
# Stop keeping the readings.
$ nestbox settings set usage.record false
```

### `usage.interval`

```console
# Keep a reading every half hour.
$ nestbox settings set usage.interval 30m
```

### `usage.retention`

```console
# Keep the readings for a year.
$ nestbox settings set usage.retention 365d
```

### `usage.session_reads_per_hour`

```console
# Let a session start at most six readings an hour.
$ nestbox settings set usage.session_reads_per_hour 6
```

## Claude Code

nestbox leaves these in Claude Code's own files, where they also count for the sessions you start by hand. `nestbox settings set --claude` writes one after showing you the file and what changes in it; editing the file by hand does the same. `user` names your user settings, `local` with `--folder` a folder's local ones. Claude Code's documentation has all of them: https://code.claude.com/docs/en/settings-reference.

### `model`

The model new sessions start with: a short name such as `sonnet` or a full model name. You can still switch in a session.

```console
$ nestbox settings set --claude user model sonnet
```

### `effortLevel`

How much the model thinks in new sessions, such as `low` or `high`. In your user settings, newer models ignore it. In the same file, a level saved for one model comes before it.

```console
$ nestbox settings set --claude local --folder notes effortLevel high
```

### `permissions.defaultMode`

The permission mode new sessions start in. Claude Code takes `auto` and `bypassPermissions` not from a folder's files; set them in your user settings. For one folder's service, `folder.permission_mode` comes before it.

```console
$ nestbox settings set --claude local --folder notes permissions.defaultMode acceptEdits
```

### `permissions.allow`

The tool uses that run without asking. A change applies at once, also in running sessions.

```console
$ nestbox settings set --claude local --folder notes permissions.allow --add "Bash(git status)"
```

### `permissions.deny`

The tool uses that are blocked, whatever else allows them. A change applies at once, also in running sessions.

```console
$ nestbox settings set --claude local --folder notes permissions.deny --add "Read(./.env)"
```

### `sandbox.enabled`

Runs Bash commands in a sandbox. Linux needs `bubblewrap` and `socat` for it; without them, commands run outside a sandbox. Without a sandbox, a session's commands can change every file your account can, nestbox's own included.

```console
$ nestbox settings set --claude local --folder notes sandbox.enabled true
```

### `autoUpdatesChannel`

Which releases of Claude Code nestbox takes: `latest`, or `stable`, which is usually about a week older. nestbox reads it from your user settings.

```console
$ nestbox settings set --claude user autoUpdatesChannel stable
```

### `minimumVersion`

The lowest version of Claude Code nestbox switches to. nestbox reads it from your user settings.

```console
$ nestbox settings set --claude user minimumVersion 2.1.345
```

### `disableRemoteControl`

While this is `true`, no folder it covers can come online, and the event `folder_needs_action` names the file. The example removes it from your user settings.

```console
$ nestbox settings set --claude user disableRemoteControl --remove
```

