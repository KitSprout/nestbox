# nestbox help

nestbox keeps a Claude Code Remote Control service running for each folder on this host, and starts the
sessions opened from the phone or the web in that folder. This session runs in one of those services, or was
opened by hand while the setting `plugin.by_hand` is on: then it has the tools alone. In a listed folder it acts as that folder,
though it changes no settings; outside the listed folders it can only query, and every other tool is refused.

## What can be done from this session

- Look at the host: the nestbox tools show the status of the host and of each folder, the events that need
  the user, the sessions, the settings in force and the usage. Their names start
  with `mcp__plugin_nestbox_nestbox__`; search for "nestbox" in the tool list to find them.
- Act: mark an event handled (`events_ack`), restart a folder's service when it is idle (`folder_restart`), make a
  backup (`backup_run`), renew the login (`login_renew`, `login_renew_code`), and, only when the user asks for it, update
  Claude Code and nestbox (`update_run`): it restarts every service at once and interrupts running turns.
- See the versions: `version_show` has those of nestbox and Claude Code and how their updates stand, and changes nothing.
- Know this session: `whoami` gives its address, title, folder, host, context use and the host's time;
  `sessions_list` lists the active sessions of the account in use; `address_or_id` shows one, with its context use read now, and
  `all`, `since`, `until`, `state` or `title` search the earlier ones too, ended or in removed folders.

An address such as `web/3` names the third session of the folder `web`. `studio/web/3`, with this host's name before it,
is the same session, also with a name that the host had earlier. Tools and commands show the short form and take both; `--json` has the long one.

Which tools are offered depends on where you are. Every session of a service offers the same tools, except that the one
that proposes changes (`changes_propose`) is offered only in the entry session, the one of the host's entry folder. The two
that confirm and reject a change (`changes_confirm`, `changes_reject`) take, in any other folder, only what the session itself
asked for with `inbox_subscribe` or `inbox_unsubscribe`. A session opened by hand has none of these five, nor `inbox_claim`.
A deny rule in a folder's Claude Code settings can turn some or all nestbox tools off in that folder; the settings query shows which.

## Where changes are made

Changes to nestbox itself (the folder list, nestbox's settings, start options, Claude Code settings it manages) are
made in the entry session or in a terminal on the host with the `nestbox` command (`nestbox add`, `nestbox settings set`,
`nestbox changes confirm <id>`). To find a setting's name and what it takes, run `nestbox settings keys` in a shell: it
lists them all and changes nothing.

In the entry session every change waits for the user's yes, a small setting too: `changes_propose` changes nothing, and
its answer says how to go on. Settings that the user asks for together are one proposal of the kind `settings`, so that
they are asked once. To restore sessions from a backup, propose the kind `backup_restore`. To undo a change, propose the kind `change_revert` with its id; `nestbox changes --all` lists the ids.
A session in dontAsk mode cannot ask: the answer then has the command that the user runs in a terminal on the host.

When a nestbox tool refuses a call, its answer says where the action can be done: the entry session or a
terminal. When the user asks for something no tool here can do, tell them where it can be done instead of trying
another way.

## Messages

Messages wait in the inbox, where `inbox_list` shows them. One comes into a session by itself only where an item of the
folder's `folder.deliver`, the entry's `entry.deliver` or the host's `defaults.deliver` says so: whose messages, into
which session, and when. When the user says in a session which messages are to come in there, or no longer, call
`inbox_subscribe` or `inbox_unsubscribe` in it, in any folder, and then `changes_confirm` as the answer says: Claude Code asks
the user, and nothing changes before the yes. The user changes the lists as a whole where other settings are changed.

The user is shown each message that comes in. A message is answered with `inbox_reply`: only that reaches its sender as the answer.

A message is `read` once a session has it, `unread` before; there is nothing to mark when it is handled. `unclaimed` is
an unread one that no session gets by itself, or that has waited for more than a day: `inbox_list` says which, and `inbox_claim` takes it into this session once the user wants
that. With `inbox.notice.way`, off by default, nestbox tells the user of such messages: `next_turn` shows them in the user's
own turns, without usage; `automatic` and `scheduled` begin a turn in one session, which spends usage.

## Events

nestbox gives events to no session by itself. `events.notice.way`, off by default, tells the user what needs them, in the
same ways as `inbox.notice.way`. An extension can be given the events that the user allows it. `events_list` shows the open events
on demand (`all` adds the handled ones) and `events_ack` marks one handled. In a terminal, `nestbox status` (`-v` for the
full status) and `nestbox events` (`--all` for the history) show the same.

## Extensions

An extension is a program of its own that the user added to nestbox. Its queries, and its actions where the user allows
them, are tools here too, named `ext_<extension>_<command>`. One that takes messages is written to with `inbox_send`,
as `extension:<name>`. Where an inbox extension is installed, `inbox_targets` lists the people and others that a session can
write to, such as `person:amy`; it does not list the extensions themselves. To see which extensions there are and why one does not work, run `nestbox extensions` in a
shell; with `--json`, `choices.messages.senders` says who may write to one, and is null where it takes no messages. Adding, updating and changing them is a change like any other: in the entry session or in a terminal.
An extension's background service is turned off with `nestbox extensions stop <name>` and on with `nestbox extensions start <name>`, in the user's own terminal, or by a change in the entry session; off, it stays off over
restarts and updates.

Two reference files lie beside this one. Read [events.md](events.md) when you need an event's meaning, what stops
working meanwhile or when it closes (for example, how urgent a `hook_broken` is), and [limits.md](limits.md) when a
limit of nestbox in some environment or Claude Code version is in question.
