<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Warden operations

Every operation the warden serves over its local socket. nestbox runs as two background processes: the keeper, which starts the folders' services and keeps them running, and the warden, which answers commands and tools and does the rest of the work.

| Operation | Kind | Module | Does |
| --- | --- | --- | --- |
| `changes_propose` | change | core | Propose a nestbox change, or apply one that needs no confirmation. |
| `changes_confirm` | change | core | Confirm a pending change: with its description from the entry, with the code from a terminal. |
| `changes_reject` | change | core | Withdraw or reject a pending change. |
| `changes_revert` | change | core | Undo a recorded change, by proposing the previous version. |
| `changes_statement` | change | core | Show a pending change to a terminal that asks the yes/no question about it. |
| `changes_list` | query | core | List the changes waiting for the user, or with all every recorded change, newest first. |
| `changes_show` | query | core | Show one recorded change. |
| `changes_status` | query | core | Read a change's state, as recorded, without asking again. |
| `version_show` | query | core | Show the versions, the channel and the update state of Claude Code and nestbox. |
| `update_run` | action | core | Check for and start updates of Claude Code and nestbox now. |
| `tool_call` | tool | core | Carry out one call of a session tool. |
| `hook_signal` | hook | core | Take one hook signal; it is acknowledged when it is queued. |
| `status_show` | query | status | Make the status: the host, each folder, the open events, each value with its source and time. Without verbose the reply also carries the default text, a short form of the same data; a session's tool call gets that text, or with verbose the full text. |
| `events_list` | query | status | List the open events, or with all every event. A session's tool call gets them as text. |
| `events_ack` | action | status | Acknowledge an open event; who acknowledged it is recorded. |
| `setting_set` | change | changes | Propose one nestbox setting or start option, or apply one that needs no confirmation. |
| `claude_set` | change | changes | Propose writing one Claude Code setting into the file it belongs in. |
| `settings_save` | change | changes | Propose several settings, nestbox's own and Claude Code's, as one change. |
| `settings_show` | query | changes | Show a service's nestbox settings, start options and Claude Code settings by file, or in effect. |
| `settings_menu` | query | changes | Give the settings as the settings menu shows them: each with its value, where that comes from and how it is given. |
| `folders_list` | query | folders | List the host entry and each listed folder: short name, path, enabled or disabled, and expiry. |
| `folder_add` | change | folders | Propose adding a folder to the list: its path, a short name and an expiry. |
| `folder_disable` | change | folders | Propose disabling a folder: its service stops and stays stopped. |
| `folder_enable` | change | folders | Propose enabling a disabled folder. |
| `folder_remove` | change | folders | Propose removing a folder from the list; nothing on disk is deleted. Its service stops when the folder is idle, or at once when now is set. |
| `folder_expire` | change | folders | Propose setting, changing or cancelling a folder's expiry. |
| `sessions_list` | query | sessions | List the sessions in state active, or one by address or id; with a search filter, search every session of the host, earlier ones included, newest first. |
| `sessions_history` | query | sessions | List the sessions history, newest first: a row per session and look whose turns, context, state, title or model changed, by session, folder and time range. |
| `whoami` | query | sessions | Give the calling session its id, address, title, host, folder, model, start, turns, context use, transcript path and the host's date, time and time zone. |
| `sessions_open` | action | sessions | List the session the calling nestbox claude is about to open, known by its process until that ends. |
| `claude_here` | query | claudever | Say which listed folder holds a place and which Claude Code nestbox claude opens there. |
| `switch_begin` | action | selfupdate | Hand the switch of nestbox's version that 'nestbox install' has prepared to the keeper; only install asks for it. While a job runs that may not be cut short nothing is done, and the answer names it (waiting_for). |
| `update_follow` | action | selfupdate | Say where the update asked for last stands, once there is something new or after a wait. |
| `update_cancel` | action | selfupdate | End the update asked for while no service was stopped for it. |
| `folder_restart` | action | online | Restart a folder's service once the folder is idle, or at once; recorded with the time and who asked. With all, the warden restarts first, which stops no service, then every enabled folder's service. A session's tool call gets the answer as text. |
| `folders_history` | query | online | List the daily record per folder, newest first: restarts, those not planned, time not online, time not observed and Claude Code versions. |
| `folders_states` | query | online | List when each folder's state changed, newest first: the state, its reason, from when and until when; a time nobody watched is listed as unobserved. |
| `hook_session_start` | hook | plugin | Give the text a new session starts with: its address, the open events and what else is due. |
| `hook_turn` | hook | plugin | Give the text a turn starts with: the messages that arrived for the session. |
| `hook_answer` | hook | plugin | Give the text that follows the answer to a question: the messages that wait, where the answer to nestbox's own question brings them in. |
| `login_show` | query | login | Give the state of each login nestbox's services use, with its account and the window in which it ends. |
| `login_renew` | action | login | Start renewing the login: Claude Code's login runs on the host and its login URL is returned. A session's tool call gets the answer as text. |
| `login_renew_code` | action | login | Hand the code the login page showed to the renewal under way and answer how it ended. A session's tool call gets the answer as text. |
| `login_renew_cancel` | action | login | End the renewal that waits for its code, when whoever started it gives none; the earlier login stays. |
| `usage_show` | query | usage | Read the account's usage through Claude Code, or reuse a reading under thirty seconds old; spends no usage. |
| `usage_history` | query | usage | List recorded usage readings, newest first, by time range, login and quota kind. |
| `time_show` | query | usage | Give the host's current date, time and time zone. |
| `logs_debug` | query | resources | Turn debug records on for a selector for a time, beside the log.debug setting; unconfirmed. Reading the logs needs no warden and is the command line's own. |
| `backup_show` | query | backup | Show the backup destination, schedule, retention and the last run. |
| `backup_run` | action | backup | Run a backup now, without confirmation; a session's call answers once it started. |
| `backup_restore` | change | backup | Propose restoring a session or a folder from the backups, to its place or under another path. |
| `blocked_list` | query | blocked | List kept blocked items, newest first, without their content. |
| `blocked_read` | read | blocked | Read one kept blocked item; from a terminal with a real terminal, or by a tool Claude Code asks the user about. |
| `blocked_delete` | change | blocked | Propose deleting one kept blocked item. |
| `inbox_list` | query | inbox | List the inbox's unhandled messages and the open action events, or with all the ended messages too; a session's tool call sees its own folder's unless it names another, and gets text. |
| `inbox_read` | query | inbox | Give one message in full; a session that reads an unread message marks it read, a terminal changes nothing. |
| `inbox_mark` | action | inbox | Mark a message done, skipped or unread. |
| `inbox_claim` | action | inbox | Claim a message for the calling session, which handles it; it returns to unread if the session ends unfinished. |
| `inbox_reassign` | action | inbox | Hand a message over to another folder or session, within the sending scope; it becomes unread there. |
| `inbox_subscribe` | action | inbox | Add items to the calling session's own subscription; they outlast a restart of its service and end when the session is archived or can no longer be resumed. |
| `inbox_unsubscribe` | action | inbox | Remove items of the calling session's own subscription, or all of them. |
| `inbox_delete` | change | inbox | Propose deleting a message from the inbox; it is deleted once confirmed. |
| `hook_delivered` | hook | inbox | The hook program's report that the turn's text reached Claude Code: the messages it carried are read. |
| `inbox_send` | action | inbox | Send a message to a folder, a session, an extension, a person through an inbox extension or the host, or one to each of several; the answer gives its id and whether the receiver subscribes. |
| `inbox_reply` | action | inbox | Reply to a message this session was sent or handled; the reply goes to the sender's inbox, linked to it. |
| `inbox_sent_status` | query | inbox | Give the state of the messages this session sent. |
| `api_send` | query | inbox | Take a message from an installed extension, proven by its credential, for a folder the user chose for it, a session of one, an open session that called one of its tools, or the session whose message it answers. |
| `extension_delivery` | query | inbox | Say which folders' subscriptions bring an extension's messages into conversations, and which settings would make that as asked. |
| `api_people` | query | inbox | Take an inbox extension's whole list of the people it carries messages to, in place of its earlier one. |
| `api_progress` | query | inbox | Keep how far a message an inbox extension carries to a person has come. |
| `extension_changed` | query | inbox | Take note that an extension was added, set, updated or removed: what waits for it is tried at once, or taken back. |
| `inbox_targets` | query | inbox | List whom a session can write to: this host's folders, then each inbox extension's people. |
| `extension_run` | tool | extensions | Tell the tool process its session's folder and address, and whether the user lets the folder run an extension's action. |
| `tools_list` | tool | extensions | Give the tool process the list of tools its session is offered; with the mark of the list it has, once the list is another. |
| `extension_service_stop` | action | extensions | Stop an extension's background service and answer once it has ended, before an update copies or swaps its data; the update's end starts it again. |
| `extension_service_lines` | query | extensions | Answer the last lines an extension's running background service printed. |
| `report_show` | query | reports | Make the report of this host from a time on, as an extension is given it. |
| `report_send` | action | reports | Give an extension whose report is on the report of a period once, and answer how that ended; its interval goes on as it was. |
| `report_tried` | query | reports | Answer how the last try to give an extension its report ended, once none is under way. |

