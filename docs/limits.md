<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Limits

Rules that cannot be met in some environments or with some Claude Code versions, and what holds instead. nestbox runs as two background processes: the keeper, which starts the folders' services and keeps them running, and the warden, which answers commands and tools and does the rest of the work.

| Limit | Where | Text |
| --- | --- | --- |
| `commands_bypass_confirmation` | everywhere | Without a sandbox in effect, or where nestbox runs as root (as with its Home Assistant and Unraid service backends), a session's commands can edit nestbox's files or pose as another caller; such an edit is held as a pending change, and status shows the bypass mark. |
| `dontask_entry_confirms_by_terminal` | everywhere | An entry started in dontAsk mode cannot use changes_confirm, which Claude Code denies in that mode; such an entry's changes are confirmed only at a terminal. |
| `no_active_notification` | everywhere | nestbox has no channel of its own, such as push or mail, that notifies you; you learn by status, events, the inbox and new sessions, and a session may still notify through Claude Code's own push. |
| `changes_messaging_deny_rule` | everywhere | A deny rule for Claude Code's messaging tool has no recipient, so it also stops messages to the session's own subagents. |
| `changes_ask_in_dontask` | everywhere | In dontAsk mode a call an ask rule covers is refused. |
| `changes_remote_control_tools_by_name` | everywhere | Rules on Remote Control's tools match by tool name only. |
| `changes_managed_unreadable` | everywhere | Where managed settings cannot be read, the settings in effect show the managed level as unknown: any value shown may be overridden. |
| `changes_claude_settings_reach_hand_started` | everywhere | A Claude Code setting written to the user or project settings file also applies to sessions started by hand, not only to nestbox's. |
| `changes_no_temporary_mode` | everywhere | The settings in effect do not show a mode a running session was switched to. |
| `folders_one_service_each` | everywhere | Each listed folder has one service that always runs, and the entry has one more. |
| `two_installs_folder_in_both` | everywhere | When two installs share one login and both list the same folder, each runs its own service there and acts on it, unaware of the other. |
| `folders_hooks_and_mcp_run` | everywhere | A folder's hooks (.claude/settings*.json) and the MCP servers in its .mcp.json run with the user's rights when Claude Code starts there; nestbox does not check them. |
| `folders_removed_sessions_stay` | everywhere | A removed folder's sessions are not archived: Claude Code has no command that archives a Remote Control session, so they stay listed in the Claude app until archived there by hand. |
| `folders_trust_asked_again` | everywhere | After a removed folder's trust is revoked, Claude Code asks again when the user opens that path by hand. |
| `folders_home_directory` | everywhere | The home directory can be listed, but its recorded trust stays: Claude Code started there or in a folder under it asks no trust question, and that folder's hook and environment settings take effect at once. Everything under it, the other listed folders, the config folder and the data location, is inside its working folder, with a sandbox in effect commands can still write the whole home directory, and its sessions can read the login file and nestbox's stored sensitive content with commands. It is refused where it is the file system root or cannot be listed. |
| `folders_protected_by_macos` | macos | A service's sessions cannot read a folder that macOS protects, such as ~/Documents, unless macOS allows their program to: a command there ends with "Operation not permitted", and macOS asks nothing. A listed folder in such a place comes online all the same; whether its sessions can read its files was not tried. |
| `folders_trust_above_home` | everywhere | When the home directory, or a folder above it, is the root of the git repository that holds a listed folder, adding that folder may record trust on or above the home directory, which Claude Code then extends to everything under it except git repositories nested in it. |
| `folders_prewritten_answers_refused` | everywhere | If a Claude Code version stops accepting the trust or consent that nestbox writes ahead of time, the user answers once in a terminal; status marks the folder that needs it. |
| `folders_home_trust_not_accepted` | everywhere | If a Claude Code version stops accepting the trust nestbox writes for the home directory, its service is handled like a folder that needs a person. |
| `boot_encrypted_mac_needs_unlock` | macos | On a Mac with an encrypted disk and no automatic login, someone must unlock it after a reboot before nestbox can run. |
| `boot_mac_needs_autostart` | macos | On macOS nestbox starts at boot only after nestbox autostart on has installed its start-at-boot system service; without it, nestbox runs again after a reboot only once nestbox install or nestbox autostart on is run. |
| `folder_offline_while_switching` | everywhere | Each folder's service restarts to switch Claude Code versions, so the folder is briefly offline while it switches; a host with a single folder is unreachable for that moment. |
| `claude_nothing_usable` | everywhere | When no Claude Code version can be used and the fallback version fails too, no service starts until a person acts; status shows each folder as needs_action (claude_unavailable). |
| `claude_minimum_version` | everywhere | Claude Code below 2.1.339 runs no service: status shows each folder as needs_action (claude_unavailable), an event is recorded, and a rollback never goes below that version. |
| `release_signature_relies_on_repository_host` | everywhere | A release is signed by the release workflow of the repository host, so anyone who can write to the repository can have a version signed; a signed bad version stays valid until a newer one replaces it, and a host can be held on an old version when nothing new is published. The first install relies on where nestbox was obtained. |
| `keeper_update_all_offline` | everywhere | A new keeper takes every folder briefly offline together: it waits until every folder is idle, or goes at once when update.restart is now, when update run says --now, and when update run or the tool update_run switches to a version that needs all services stopped. |
| `platform_restarts_everything` | ha-addon | In the Home Assistant add-on the platform installs nestbox's updates and decides when; each update restarts everything, so every folder goes briefly offline together. |
| `claude_text_silent` | everywhere, while the status lists it | A line that nestbox reads in Claude Code's logs or output, and that an earlier version wrote, has not come from the version in use for a day of running services; the status names the line and what holds instead, until it comes again. |
| `launch_plugins_update_by_marketplace` | everywhere | In the services Claude Code's own updates are off; plugins still update by themselves only from a marketplace that has autoUpdate on, and others are not updated there. |
| `launch_settings_file_changeable` | everywhere | Without a sandbox in effect a session's command can change its service's settings file; nestbox puts it back within a minute and records it, and sessions opened before that use the changed file until their service restarts. |
| `launch_other_folders_records_readable` | everywhere | Other folders' session records are readable by file tools and commands unless Claude Code's rules or a sandbox deny it. |
| `launch_start_mode_by_restart` | everywhere | A start mode applies by restart: sessions that existed keep their mode, and a re-adopted session runs in the mode recorded on the backend. A model changed in the app returns to the folder's model when a pre-created session is re-adopted, while the switched mode is kept. After a plan is approved, the mode recorded on the backend may stay "plan" until the next switch in the app. |
| `launch_login_values` | everywhere | Variables such as SSH_AUTH_SOCK are whatever the login shell gives when it is read; when it cannot be read, the system service manager's environment with the install shell's PATH is used. |
| `launch_project_session_settings` | everywhere | With a service settings file given, Claude Code lets the computer's settings decide the auto-compact and the mode of sessions started from a claude.ai project; nestbox writes nothing for them. |
| `online_no_network` | everywhere | Without a network no folder is online; status shows unreachable. |
| `online_slow_retry` | everywhere | A folder that keeps failing with no known cause is retried every five minutes; it is then not back within five minutes of the cause clearing. |
| `online_unseen_failures` | everywhere | Failures only session heartbeats show, a cut on a service with no session, a gap on the phone's side, a service with a running turn and a service whose hook program is not running are not guaranteed back within five minutes. |
| `online_new_computer_after_long_stop` | everywhere | A service stopped for 30 days or more may come back as a new computer in the app. |
| `online_old_sessions_after_four_hours` | everywhere | A folder down for more than about four hours keeps its old sessions, but they cannot be continued. |
| `text_relay_depends_on_model` | everywhere | The events listed at the start of a session reach the user only when the model relays them in its first reply, which the phone app does not show by itself; the events stay findable by status and the events tool. |
| `two_installs_consent_shared` | everywhere | Two installs under one login share Claude Code's Remote Control consent: uninstalling the one that wrote it takes it back, though the other still relies on it. |
| `two_installs_locks_separate` | everywhere | Two installs under one login each keep their own lock for login renewal and usage reads, so one may renew the login or read usage while the other renews it. |
| `login_keychain_no_backup` | macos | A login kept only in the macOS keychain cannot be copied before a renewal, so a failed renewal may not keep the old login. |
| `login_keychain_locked` | macos | While nobody is logged in to the desktop the keychain login cannot be read; the login then shows as unknown. |
| `login_first_at_host` | everywhere | The first login needs the host: its terminal, local or over SSH. |
| `login_renew_at_host` | everywhere | After the login has expired, sessions cannot reach the host; renew at the host. |
| `login_one_at_a_time` | everywhere | Each login needs its own browser login; several logins are renewed one after another. |
| `login_hosts_separate` | everywhere | Logins on different hosts are reminded and renewed separately. |
| `login_commands_read_login` | everywhere | Without a sandbox in effect, commands can read the login data; status marks such services. |
| `usage_experimental` | everywhere | Claude Code's /usage result is experimental and may change; other kinds of login than claude.ai cannot be read. |
| `usage_figures_old` | everywhere | A usage figure may be up to about a minute old; when the usage backend gives Claude Code none, nestbox shows none rather than an older one. |
| `usage_read_starts_claude` | everywhere | Each usage read starts Claude Code twice, for the login and for the figures; it may leave an empty folder in the config folder and runs none of your hooks and plugins. |
| `usage_whole_account` | everywhere | Usage is the whole account's; several hosts that record read separately. |
| `usage_gaps_while_down` | everywhere | While the host sleeps or nestbox is down nothing is recorded; the history shows the gap. |
| `usage_read_spent_stops_reading` | everywhere | A read that spent usage stops the reading: an event that needs you is recorded, and reading resumes when it is acknowledged or another Claude Code version is in use. |
| `backup_files_as_they_are` | everywhere | A backup copies each file as it is at that moment; a session writing meanwhile may leave its newest lines for the next run. |
| `backup_unusable_only_an_event` | everywhere | An unusable backup destination shows only as the event backup_destination_unusable; nothing notifies you of it. |
| `blocked_reachable_as_root` | only while running as root | Running as root, commands can open the stored blocked content or run the reading command. |
| `blocked_not_recorded_while_down` | everywhere | What is refused while the warden is not running is not recorded. |
| `inbox_prompts_that_look_like_the_users` | everywhere | A prompt scheduled inside a session, the first prompt of a session that another session opened, or a line a local program writes to one looks like the user's: messages that wait for the user's next turn come in with it. |
| `messaging_label_is_a_hint` | everywhere | Whether a message is a request or data is a hint to the model; a session may still act on a message labelled data. |
| `inbox_no_delivery_without_hook` | everywhere | Where the hook cannot bring text into a session, or in a session not opened by a nestbox service, the inbox brings nothing in; messages stay unread and are found by query. |

