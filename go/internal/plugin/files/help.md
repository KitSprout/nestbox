# nestbox help

nestbox keeps a Claude Code Remote Control service running for each folder on this host, and starts the
sessions opened from the phone or the web in that folder. This session runs in one of those services, or was
opened by hand with `nestbox plugin full` on: then, outside the listed folders, it can only read and query, and
every other tool is refused.

## What can be done from this session

- Look at the host: the nestbox tools show the status of the host and of each folder, the events that need
  the user, the sessions, the settings in force and the usage. Their names start
  with `mcp__plugin_nestbox_nestbox__`; search for "nestbox" in the tool list to find them.
- Act: mark an event handled (`event_ack`), restart a folder's service when it is idle (`restart_folder`), check for
  updates of Claude Code and nestbox (`check_update`), renew the login (`renew_login_start`, `renew_login_code`).
- Know this session: `whoami` gives its address, title, folder, host, context use and the host's time;
  `list_sessions` lists the sessions that are active (`address_or_id` shows one, with its context use read
  now), and `search_sessions` finds earlier ones, ended or in removed folders, by folder, time, state and title words.

Which tools are offered depends on where you are. Every session offers the same tools, except that the three
that propose, confirm and reject changes (`propose_change`, `confirm_change`, `reject_change`) are offered only in the
entry session, the one of the host's entry folder. A deny rule in a folder's Claude Code settings can turn
some or all nestbox tools off in that folder; the settings query shows which.

## Where changes are made

Changes to nestbox itself (the folder list, nestbox's settings, start options, Claude Code settings it manages) are
made in the entry session, which proposes the change and asks the user to confirm it, or in a terminal on the
host with the `nestbox` command (`nestbox add`, `nestbox settings set`, `nestbox settings claude-set`, `nestbox changes confirm <id>`).
A change is never applied without the user's confirmation, unless it is one that needs none.

When a nestbox tool refuses a call, its answer says where the action can be done: the entry session or a
terminal. When the user asks for something no tool here can do, tell them where it can be done instead of trying
another way.

## Events

nestbox reminds only of what needs the user. Nothing is put into a session by default: events are listed at the
start of a new session only where the folder's or the entry's `subscribe` setting holds `events` (set
`folder.subscribe` or `entry.subscribe`, or `defaults.subscribe` for every folder). `events_list` shows the open events
on demand (`all` adds the handled ones) and `event_ack` marks one handled. In a terminal, `nestbox status` (`-v` for the
full status) and `nestbox events` (`--all` for the history) show the same.

Two reference files lie beside this one. Read [events.md](events.md) when you need an event's meaning, what stops
working meanwhile or when it closes (for example, how urgent a `hook_broken` is), and [limits.md](limits.md) when a
limit of nestbox in some environment or Claude Code version is in question.
