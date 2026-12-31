<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Warden operations

Every operation the warden serves over its local socket. nestbox runs as two background processes: the keeper, which starts the folders' services and keeps them running, and the warden, which answers commands and tools and does the rest of the work.

| Operation | Kind | Module | Does |
| --- | --- | --- | --- |
| `changes_propose` | change | core | Propose a nestbox change, of any kind that a session can ask for. |
| `changes_confirm` | change | core | Confirm a pending change: from the session that asked for it, or one of the entry, with its text, which Claude Code's question showed, from a terminal after the yes. |
| `changes_reject` | change | core | Withdraw or reject a pending change. |
| `changes_statement` | change | core | Show a pending change to a terminal that asks the yes/no question about it. |
| `changes_list` | query | core | List the changes waiting for the user, or with all every recorded change, newest first. |
| `changes_show` | query | core | Show one recorded change. |
| `changes_status` | query | core | Read a change's state, as recorded, without asking again. |
| `tool_call` | tool | core | Carry out one call of a session tool. |
| `hook_signal` | hook | core | Take one hook signal; it is acknowledged when it is queued. |
| `hook_confirm` | hook | core | Give the text of a pending change for the question that Claude Code asks before changes_confirm runs. |
| `change_revert` | change | core | Undoes a recorded change, as a change of the same kind that names the one it undoes. |
| `status_show` | query | status | Make the status: the host, each folder, the open events, each value with its source and time. Without verbose the reply also carries the default text, a short form of the same data; a session's tool call gets that text, or with verbose the full text. |
| `events_list` | query | status | List the open events, or with all every event. A session's tool call gets them as text. |
| `events_ack` | action | status | Acknowledge an open event; who acknowledged it is recorded. |
| `settings_show` | query | changes | Show a service's nestbox settings, start options and Claude Code settings by file, or in effect. |
| `settings_menu` | query | changes | Give the settings as the settings menu shows them: each with its value, where that comes from and how it is given. |
| `settings_look` | query | changes | Say what a change of several settings would do, and change and propose nothing. |
| `setting` | change | changes | Changes one nestbox setting or start option. |
| `claude_setting` | change | changes | Writes one Claude Code setting into the file it belongs in. |
| `settings` | change | changes | Changes several settings, nestbox's own and Claude Code's, as one change. |
| `folders_list` | query | folders | List the host entry and each listed folder: short name, path, enabled or disabled, and expiry. |
| `folder_add` | change | folders | Adds a folder to the list and starts its service. |
| `folder_state` | change | folders | Enables a folder, whose service then starts, or disables it, whose service stops and stays stopped. |
| `folder_remove` | change | folders | Takes a folder off the list; nothing on disk is deleted. |
| `folder_expiry` | change | folders | Sets, changes or cancels a folder's expiry. |
| `sessions_list` | query | sessions | List the sessions in state active, or one by address or id; with a search filter, search every session of the host, earlier ones included, newest first. |
| `sessions_history` | query | sessions | List the sessions history, newest first: a row per session and look whose turns, context, state, title or model changed, by session, folder and time range. |
| `whoami` | query | sessions | Give the calling session its id, address, title, host, folder, model, start, context use, transcript path and the host's date, time and time zone. |
| `sessions_open` | action | sessions | List the session the calling nestbox claude is about to open, known by its process until that ends. |
| `version_show` | query | versions | Show how the versions of nestbox and Claude Code stand; with check once new ones were looked for, of which none is fetched. |
| `update_run` | action | versions | Check both programs for newer versions and update to them at once. |
| `claude_here` | query | versions | Say which listed folder holds a place and which Claude Code nestbox claude opens there. |
| `switch_begin` | action | versions | Hand the switch of nestbox's version that 'nestbox install' has prepared to the keeper; only install asks for it. While a job runs that may not be cut short nothing is done, and the answer names it (waiting_for). |
| `update_follow` | action | versions | Say where the update asked for last stands, once there is something new or after a wait. |
| `update_cancel` | action | versions | End the update asked for while no service was stopped for it. |
| `folder_restart` | action | online | Restart a folder's service once the folder is idle, or at once; recorded with the time and who asked. With all, the warden restarts first, which stops no service, then every enabled folder's service. A session's tool call gets the answer as text. |
| `folders_history` | query | online | List the daily record per folder, newest first: restarts, those not planned, time not online, time not observed and Claude Code versions. |
| `folders_states` | query | online | List when each folder's state changed, newest first: the state, its reason, from when and until when; a time nobody watched is listed as unobserved. |
| `hook_session_start` | hook | plugin | Give the text a new session starts with: its address and what else is due. |
| `hook_turn` | hook | plugin | Give the text a turn starts with: the messages that arrived for the session. |
| `hook_answer` | hook | plugin | Give the text that follows the answer to a question: the messages that wait, where the answer to nestbox's own question brings them in. |
| `login_show` | query | login | Give the state of each login nestbox's services use, with its account and the window in which it ends. |
| `login_renew` | action | login | Start renewing the login: Claude Code's login runs on the host and its login URL is returned. A session's tool call gets the answer as text. |
| `login_renew_code` | action | login | Hand the code the login page showed to the renewal under way and answer how it ended. A session's tool call gets the answer as text. |
| `login_renew_cancel` | action | login | End the renewal that waits for its code, when whoever started it gives none; the earlier login stays. |
| `usage_show` | query | usage | Read the account's usage through Claude Code, or reuse a reading under thirty seconds old; spends no usage. |
| `usage_history` | query | usage | List recorded usage readings, newest first, by time range and quota kind. |
| `time_show` | query | usage | Give the host's current date, time and time zone. |
| `logs_debug` | query | resources | Turn debug records on for a selector for a time, beside the log.debug setting; unconfirmed. Reading the logs needs no warden and is the command line's own. |
| `backup_restore` | change | backup | Restores a session or a folder from the backups, to its place or under another path. |
| `backup_show` | query | backup | Show the backup destination, schedule, retention and the last run. |
| `backup_run` | action | backup | Run a backup now, without confirmation; a session's call answers once it started. |
| `blocked_delete` | change | blocked | Deletes the kept content of one blocked item. |
| `blocked_list` | query | blocked | List kept blocked items, newest first, without their content. |
| `blocked_read` | read | blocked | Read one kept blocked item; from a terminal with a real terminal, or by a tool Claude Code asks the user about. |
| `hook_delivered` | hook | claudeway | The hook program's report that the text it was given reached Claude Code: the messages it carried are read, or what a notice told of was told. |
| `hook_notice` | hook | claudeway | Give what the user is shown in a turn: the messages that came in, above Claude's next text, and the notices of unclaimed messages and of open events, below the first one or at the end of a turn that the user began. Claude is not given it. |
| `hook_wait` | hook | claudeway | The hook that waits in a session asks for the line to wake it with; the answer comes once something is to begin a turn there. |
| `inbox_delete` | change | inbox | Deletes a message from the inbox. |
| `inbox_list` | query | inbox | List the inbox's unread and failed messages, or with all the ended messages too; a session's tool call sees its own folder's and those of no folder unless it names another, and gets text. |
| `inbox_read` | query | inbox | Give one message in full; the session it belongs to has it from then on, any other is noted as having looked, a terminal changes nothing. |
| `delivery_page` | query | inbox | Show a delivery list as the settings menu holds it, in words, with one change made of it; nothing is stored. |
| `inbox_mark` | action | inbox | Mark a message read or unread. |
| `inbox_claim` | action | inbox | Take a message into the calling session, which has it from then on, whichever session it was for; it is unread again if the session is archived before that turn ended. |
| `inbox_reassign` | action | inbox | Hand a message over to another folder or session, within the sending scope, or to an extension that takes it or a target of one; it becomes unread there. |
| `inbox_subscribe` | action | inbox | Ask for a change of the delivery lists that has messages come into the calling session; it waits for the user's yes. |
| `inbox_unsubscribe` | action | inbox | Ask for a change of the delivery lists that takes out the items which name the calling session, all or some; it waits for the user's yes. |
| `inbox_send` | action | inbox | Send a message to a folder, a session, an extension, a person through an inbox extension or the host, or one to each of several; the answer gives its id and what nestbox does next with it. |
| `inbox_reply` | action | inbox | Reply to a message this session was sent, has or looked at; the reply goes to the sender's inbox, linked to it. |
| `inbox_sent_status` | query | inbox | Give the state of the messages this session sent. |
| `api_send` | query | inbox | Take a message from an installed extension, proven by its credential, for a folder the user chose for it, a session of one, an open session that called one of its tools, the session whose message it answers, or no folder. |
| `extension_delivery` | query | inbox | Say how an extension's messages come into each folder's sessions, and which settings would make that as asked. |
| `api_people` | query | inbox | Take an inbox extension's whole list of the people it carries messages to, in place of its earlier one. |
| `api_progress` | query | inbox | Keep how far a message an inbox extension carries to a person has come. |
| `inbox_targets` | query | inbox | List whom a session can write to: this host's folders, then the targets that extensions registered. |
| `api_request` | query | extensions | Answer one request of an installed extension, proven by its credential: an envelope of the contract, which is answered by one, a refusal too. |
| `extension_set` | change | extensions | Changes the settings of an extension and what Claude may run of it. |
| `extension_remove` | change | extensions | Removes an extension and keeps its data. |
| `extension_add` | change | extensions | Adds an extension from a folder, an address or the list of extensions. |
| `extension_update` | change | extensions | Updates an extension to its latest version, or takes it back to the version before. |
| `extension_look` | action | extensions | Give the command that changes an extension what its menu shows: what is chosen now, and for an add or an update the version fetched and checked; nothing of it is run. |
| `extension_look_end` | action | extensions | Delete what was fetched for a menu that was left. |
| `extension_after_switch` | query | extensions | Say what became of the extensions that the version in use did not run after the last switch that was asked for, and which are being changed now. |
| `extension_secrets` | action | extensions | Give a change of an extension that waits for its yes the secret settings typed for it; they are kept apart from the change. |
| `extension_run` | tool | extensions | Give the tool process, or the command line, the run of an extension's command, which it then starts: refused where the caller may not run it, or the extension cannot be used. |
| `extensions_list` | query | extensions | List the installed extensions as they are kept and as their folders say now, with what the user chose for each and how each stands. |
| `tools_list` | tool | extensions | Give the tool process the list of tools its session is offered; with the mark of the list it has, once the list is another. |
| `extension_run_ended` | tool | extensions | Take note that a run which the tool process started is over; an update of the extension waits for it. |
| `extension_service_lines` | query | extensions | Answer the last lines an extension's background service printed: those of the run under way, or of the last one that ended by itself. |
| `report_show` | query | reports | Make the report of this host from a time on, as an extension is given it. |
| `report_send` | action | reports | Give an extension whose report is on the report of a period once, and answer how that ended; its interval goes on as it was. |
| `report_tried` | query | reports | Answer how the last try to give an extension its report ended, once none is under way. |


## Kinds of change

What nestbox changes for good is a change of one of these kinds, whoever asks for it: a command, the settings menu, a session of the entry or a hand edit. Each but the hand edit has the operation of its name.

| Kind | Does | Asked for by | Confirmed | Undone by a revert |
| --- | --- | --- | --- | --- |
| `change_revert` | Undoes a recorded change, as a change of the same kind that names the one it undoes. | `nestbox changes revert`, a session of the entry | as the change it undoes, and whenever a session asks | by a revert of its own |
| `setting` | Changes one nestbox setting or start option. | `nestbox settings set`, a session of the entry | where the setting asks for it, and whenever a session asks | the value before |
| `claude_setting` | Writes one Claude Code setting into the file it belongs in. | `nestbox settings set --claude`, a session of the entry | always | the value before |
| `settings` | Changes several settings, nestbox's own and Claude Code's, as one change. | the settings menu, the `nestbox extensions` commands for an extension's messages, a session of the entry | where one of the settings asks for it, and whenever a session asks | all of them together |
| `direct_edit` | Takes up what was changed by hand in one of nestbox's settings files. | a hand edit of one of nestbox's settings files | where one of the settings it changes asks for it | the values before |
| `folder_add` | Adds a folder to the list and starts its service. | `nestbox add`, a session of the entry | always | no; `nestbox remove <name>` takes it off the list again |
| `folder_state` | Enables a folder, whose service then starts, or disables it, whose service stops and stays stopped. | `nestbox disable`, `nestbox enable`, a session of the entry | always | the state before |
| `folder_remove` | Takes a folder off the list; nothing on disk is deleted. | `nestbox remove`, a session of the entry | always | no; `nestbox add <path>` adds it as a new folder |
| `folder_expiry` | Sets, changes or cancels a folder's expiry. | `nestbox expire`, a session of the entry | always | the expiry before |
| `backup_restore` | Restores a session or a folder from the backups, to its place or under another path. | `nestbox backup restore`, a session of the entry | always | no; a file that was replaced is kept beside the restored one |
| `blocked_delete` | Deletes the kept content of one blocked item. | `nestbox blocked delete`, a session of the entry | always | no; the content is gone |
| `inbox_delete` | Deletes a message from the inbox. | `nestbox inbox delete`, a session of the entry | always | no; the message is gone |
| `extension_set` | Changes the settings of an extension and what Claude may run of it. | `nestbox extensions set`, a session of the entry | always | the choices before; of a secret setting nestbox keeps no former value |
| `extension_remove` | Removes an extension and keeps its data. | `nestbox extensions remove`, a session of the entry | always | no; `nestbox extensions add` adds it again, and it takes up its data |
| `extension_add` | Adds an extension from a folder, an address or the list of extensions. | `nestbox extensions add`, a session of the entry | always | no; `nestbox extensions remove` removes it again |
| `extension_update` | Updates an extension to its latest version, or takes it back to the version before. | `nestbox extensions update`, a session of the entry | always; at a terminal the command itself is the yes where nothing new is asked, and after a switch of versions that was asked for, that was | the version before with its data as it was, while it is kept |


## Kinds of version

What has versions on the host is one of these kinds. All of them stand in the same states, and one set of words says how the updates of each stand.

| Kind | Versions | Looked for by itself | Tried first | Goes back to |
| --- | --- | --- | --- | --- |
| `claude` | The versions of Claude Code, from the channel that its own setting names, verified by the signature, the size and the SHA-256 of the release. | yes | yes, the canary | the last usable version |
| `nestbox` | The versions of nestbox itself, from its published releases, verified by the signature and the signed SHA-256. | yes | yes, the trial | the version before |
| `extension` | The versions of an installed extension, from the repository that it was added from, held against its manifest and prepared. | no | no | the version before, by `nestbox extensions update <name> --back` |

