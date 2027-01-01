<!-- This file is generated from the program's declarations; change the declaration, not this file. -->

# Events

Every event code: what it means, the messages it can show, with what to do after the colon, and the few words `nestbox status` has for it while it is open. `<name>` stands for a value of the event. In a session the tool `events_list` lists the open events and `events_ack` acknowledges one. nestbox runs as two background processes: the keeper, which starts the folders' services and keeps them running, and the warden, which answers commands and tools and does the rest of the work.

## action

These need you. Each stays in `nestbox events` until its cause is gone or you acknowledge it with `nestbox events ack`.

### `account_changed`

The logged-in account differs from the one recorded; the services use the new account from their next start, and nothing stops now. Acknowledge it if the change is intended, which records the new account; otherwise run nestbox login renew. It closes when acknowledged, or once the recorded account is logged in again and no service runs under another one.

- Message: `Logged in to a different account; the services use it from their next start: if intended, acknowledge this; otherwise run 'nestbox login renew' to log in again.`
- Message: `Logged in to a different account, not yet used in <folders>: if intended, acknowledge this and run '<command>'; otherwise run 'nestbox login renew' to log in again.`
- Message: `The earlier account is logged in again, but not yet used in <folders>: run '<command>'.`
- In status: `account changed`
- Module: login

### `backup_destination_unusable`

The backup destination cannot be used, so a backup was skipped; the next backup goes on by itself and a working one closes the event, and the error is in its error field. If this host's earlier backups there were removed on purpose, create the folder \<destination>/\<host> again.

- Message: `Backup skipped, <destination> cannot be used: check that it exists, is mounted and can be written.`
- In status: `backup destination unusable`
- Module: backup

### `backup_retention_failed`

A backup run's manifest cannot be read, so that run is no restore point and its folder is left as it is; do not delete or move it, because newer runs may name copies in it. Repair the manifest, for example from a copy kept elsewhere; the event closes once it reads again or the folder is gone.

- Message: `Backup run <run_folder> has an unreadable manifest and cannot be restored: repair its manifest, and keep its folder, since newer runs may name copies in it.`
- In status: `backup run unreadable`
- Module: backup

### `boot_file_changed`

A start-at-boot file is missing or differs from what install wrote; the event says whether it was put back (it closes at once), left (system_service.restore is off) or could not be put back (the error is in its error field). While it is left or not put back, the host may not start its services after a reboot. When the system service of this install's name is loaded from another install's definition file, nothing is checked or put back and the event says so. It closes when the file is right again, after nestbox autostart on (the macOS boot system service), nestbox install or with system_service.restore on.

- Message: `The start-at-boot file <path> was <how>; nestbox put it back.`
- Message: `The start-at-boot file <path> is <how>; system_service.restore is off: turn system_service.restore on to have nestbox put it back, or run 'nestbox install' to put it back now.`
- Message: `The start-at-boot file <path> is <how> and could not be put back: run 'nestbox install' to put it back.`
- Message: `The start-at-boot file <path> is <how> and could not be put back: run 'nestbox autostart on' to put it back.`
- Message: `<name> belongs to another nestbox install (<other>); nothing was put back.`
- In status: `boot file changed`
- Module: bootfile

### `change_apply_stalled`

A confirmed change failed to apply several times, so it is not in effect yet; nestbox keeps retrying from the failed step, and the error of the last try is in the event's error field. It closes once the change is applied; nestbox changes reject ends the change instead.

- Message: `<change> failed to apply <failures> times: run 'nestbox changes show <change>' to see why.`
- In status: `change <change> stalled`
- Module: core

### `claude_check_failed`

A Claude Code release could not be used (its signature, size or SHA-256 is wrong, or its program names another version), or no update check has succeeded for a long time; nestbox keeps checking. The first kind is told once for a release and closes when acknowledged, or once that release has been put right; the second closes with a successful check.

- Message: `No successful Claude Code update check since <since>: check the connection to downloads.claude.ai.`
- Message: `Claude Code <version> was not used because its release content is wrong: acknowledge this; nestbox keeps checking for a newer one.`
- In status: `Claude Code update failing`
- Module: versions

### `claude_unavailable`

No usable Claude Code executable, or the one in use is below the minimum version, so the services on it do not start. A damaged or missing one is repaired by nestbox, which keeps trying; one below the minimum is not repaired and needs a newer version, which the next update check installs when updates are automatic and nestbox update installs at once. It closes when a usable executable is in place.

- Message: `Claude Code <version> is below the minimum <minimum>, so no service starts: run 'nestbox update' to take a newer version.`
- Message: `Claude Code <version> cannot run and its repair is retried: run 'nestbox update' to take a newer version, or wait.`
- In status: `no usable Claude Code`
- Module: versions

### `config_invalid`

A nestbox settings file does not read; the last confirmed copy stays in force, so the edit is ignored. Fix the file, or put the confirmed copy back over it (the copy is the file of the same name in state/confirmed under the data location). Or the settings as last confirmed hold something this version cannot use, as after going back to an earlier version: a value counts as not set and the rest applies; when the file cannot be used at all, every setting takes its default and only the entry is served. Correct the value or the file, or go back to the version that wrote it. It closes when all of it can be used again.

- Message: `<file> cannot be read (<problems>); the last good copy stays in force: fix <path>.`
- Message: `<file> has a value this version cannot use (<problems>); it counts as not set, the rest applies: correct it in <path>.`
- Message: `<file> cannot be used by this version (<problems>); no setting applies and no folder is served: fix <path>.`
- In status: `settings file invalid`
- Module: changes

### `disk_low`

Free disk on the data location's partition is below limits.disk_free_pct; nestbox goes on, and the oldest logs are deleted by their caps meanwhile. It closes by itself once free disk is back above the limit.

- Message: `Free disk <free_pct>% (limit <limit_pct>%): free some space.`
- In status: `<free_pct>% free (limit <limit_pct>%)`
- Module: resources

### `extension_name_clash`

The nestbox in use has a top-level word that an installed extension is named, as after an update that the user asked for: nestbox's own command has the word, and the extension cannot run; its settings and its data stay. It closes once no installed extension has such a name.

- Message: `nestbox now has commands with the same name as these extensions, so they cannot run (<extension>): for each, run 'nestbox extensions remove <name>', then add it again with --as <another name>.`
- In status: `nestbox has a command named <extension>`
- Module: extensions

### `folder_down`

A folder has not been online for longer than online.down_event_after; nestbox keeps trying, and the event closes once it is online again.

- Message: `Not online since <since> (<how>); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder <folder>'.`
- Message: `Not online since <since> (<how>, last output "<output>"); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder <folder>'.`
- Message: `Not online since <since> (<how>, no output); nestbox keeps restarting it: if it stays so, see 'nestbox logs --folder <folder>'.`
- Message: `Not online since <since> (no network); nestbox restarts it once the network is back.`
- In status: `down: <how>`
- Module: online

### `folder_missing`

A folder's path does not exist; its service waits and starts again by itself once the path returns, so nothing is needed in that case.

- Message: `<path> does not exist: restore it, or run 'nestbox remove <folder>'.`
- In status: `path missing`
- Module: folders

### `folder_needs_action`

A folder's service needs a person: a cause nestbox cannot clear by itself (login, Remote Control, trust, an expiry that cannot be carried out, an unusable Claude Code). The folder comes back online by itself once the cause is gone, except that a refused trust and a variable in the environment need nestbox restart \<name>; an expiry that cannot be carried out is tried again every minute, so nothing more is needed after fixing its cause; the event's fields name the cause.

- Message: `The folder needs you (<reason>): see 'nestbox status <folder>'.`
- Message: `Remote Control is turned off for this account: turn it on for the account, or ask its administrator.`
- Message: `disableRemoteControl is true in <detail>: remove it from that file or set it to false.`
- Message: `The Remote Control sign-in was refused (<detail>): run 'nestbox login renew' from a trusted device, or ask the organization's administrator.`
- Message: `The service did not register; <variable> in its environment is the likely cause: remove <variable>, or add it to env.exclude, then run 'nestbox restart <folder>'.`
- Message: `The service did not register; <variable>, set in <source>, is the likely cause: remove <variable> there, or add it to env.exclude if the login shell sets it, then run 'nestbox restart <folder>'.`
- Message: `Claude Code refuses Remote Control for something in the folder's environment or settings, and nestbox finds no variable that does it: look in the folder's Claude Code settings for another way to sign in, such as an apiKeyHelper, and remove it there; the service is tried again every few minutes, or at once with 'nestbox restart <folder>'.`
- Message: `Claude Code refused the trust nestbox wrote for the folder: run 'claude' in the folder once to accept it, then 'nestbox restart <folder>'.`
- Message: `Its expiry has passed, but it cannot be <action> (<error>): fix that, or run 'nestbox expire <folder> --cancel'.`
- Message: `Claude Code <version> cannot run here and its repair is retried: run 'nestbox update' to take a newer version, or wait.`
- In status: `<reason>`
- Module: shared (events)

### `folder_new_computer`

A folder's service registered as a different computer; its old sessions stay under the old one in the app and the new one starts empty. Archive the old ones in the Claude app if they are not wanted; it closes when acknowledged or when the folder is removed.

- Message: `The service registered as a different computer; its earlier sessions stay under the old one in the app: archive them there if they are not wanted, then acknowledge this.`
- In status: `new computer`
- Module: online

### `hook_broken`

A service's hook program does not run; its sessions keep working as plain Claude Code, but nestbox's events, messages and busy tracking do not reach them. nestbox checks every minute and closes it when the hook program runs again; restarting the folder loads its plugin anew.

- Message: `The hook program does not run (<why>), so events and messages do not reach its sessions: run 'nestbox restart <folder>' to start it again.`
- In status: `hook broken`
- Module: plugin

### `inbox_full`

The inbox holds inbox.capacity messages and refuses new ones from sessions, so sessions cannot send until room is made; it closes once the inbox holds fewer.

- Message: `The inbox is full (<capacity> messages) and refuses new ones from sessions: mark some read or delete them ('nestbox inbox' lists them), or raise inbox.capacity.`
- In status: `inbox full`
- Module: inbox

### `keeper_unresponsive`

The keeper does not answer the warden's health checks, so nothing restarts the warden if it fails; nestbox restarts the keeper once every folder is idle.

- Message: `The keeper is not answering: if this stays, restart nestbox's system service, which 'nestbox status -v' names.`
- In status: `keeper not answering`
- Module: core

### `keeper_update_delayed`

A new keeper has waited long for every folder to be idle. Only the update waits, and nothing else stops; the old keeper keeps running and is switched once every folder is idle (or the system service is restarted), which closes it.

- Message: `The rest of the update to nestbox <version> has waited since <since> for every folder to be idle: leave them idle a moment, or run 'nestbox update' to finish it now, which interrupts running turns.`
- In status: `keeper update waiting`
- Module: versions

### `login_expiring`

The login nestbox's services use ends soon; one event, updated at each of login.remind_days, closed once renewed; logins on other hosts are reminded separately.

- Message: `The login ends between <earlier> and <later>: run 'nestbox login renew' to renew it.`
- In status: `login ends soon`
- Module: login

### `login_invalid`

The login cannot be used for Remote Control; every service is held and comes back online by itself once the login is valid again, which nestbox login renew does.

- Message: `The login cannot be used for Remote Control (<why>), so no folder can come online: run 'nestbox login renew' to log in again.`
- In status: `login invalid`
- Module: login

### `memory_low`

Free memory has been below limits.memory_free_pct for limits.memory_free_window; nothing is stopped, and nestbox status -v shows each folder's memory use. It closes by itself once free memory is back above the limit.

- Message: `Free memory <free_pct>% for <window> (limit <limit_pct>%): close sessions or programs you do not use.`
- In status: `memory <free_pct>% free (limit <limit_pct>%)`
- Module: resources

### `nestbox_check_failed`

No check for a new nestbox version has succeeded for update.check_failed_after; a success closes it.

- Message: `No successful nestbox update check since <since>: check the connection to github.com.`
- In status: `update check failing`
- Module: versions

### `nestbox_damaged`

A nestbox version the host relies on is damaged and could not be repaired yet; nestbox tries again and closes the event once it is repaired.

- Message: `nestbox <version>'s executable is damaged (<why>) and its repair is retried: if this stays, download nestbox again and run its 'install'.`
- In status: `nestbox <version> damaged`
- Module: versions

### `nestbox_update_waiting`

A new nestbox version is there that an update by itself does not take. One is open for the host, for the highest such version. The field `reason` is one of three. `conversion`: it can only be switched to with all services stopped. Where the services of some folders alone are too old for more, the event names these folders. Where neither the new version nor a release between converts this host's data, or one between was refused, it says so and names the version to install first. No executable is fetched, and a version below it that needs no stop is still taken meanwhile. `extension`: an installed extension that runs now does not run on it, or has the name of one of its commands, so that a script's 'nestbox \<name> ...' never runs another command; one that does not run now either holds nothing up. `claude_minimum`: it needs a newer Claude Code than is used, and none comes along. No executable is fetched. It closes once that version or a newer one runs, once it did not run here, when a later check no longer finds it, or once the reason is gone; the version is then taken with the services running. It also closes when update.nestbox is turned off; once that is turned on again, the next check opens it anew if the version still waits.

- Message: `nestbox <version> is available and needs all services to stop briefly: run 'nestbox update' to update.`
- Message: `nestbox <version> is available and needs all services to stop briefly: run 'nestbox update' to update. Extensions that do not run on it stay stopped until they are updated; the command lists them.`
- Message: `nestbox <version> is available and needs all services to stop briefly: run 'nestbox update' to update, or restart the services of <folders>, which still run an older nestbox; the update then needs no stop.`
- Message: `nestbox <version> is available, needs all services to stop briefly and does not convert this host's data: download nestbox <first> from <address> and run its 'install' first.`
- Message: `nestbox <version> is available, needs all services to stop briefly and does not convert this host's data: download nestbox <first> from <address> and run its 'install' first. Extensions that do not run on it stay stopped until they are updated; install names them.`
- Message: `nestbox <version> is available and needs all services to stop briefly, and the way to it goes by a release that was refused (<code>): run 'nestbox install --version <first>' first.`
- Message: `nestbox <version> is available and needs all services to stop briefly, and the way to it goes by a release that was refused (<code>): run 'nestbox install --version <first>' first. Extensions that do not run on it stay stopped until they are updated; install names them.`
- Message: `nestbox <version> is available; <extension> does not run on it: run 'nestbox update' to update anyway. nestbox then updates it, if a version that fits is out; else it cannot run until it is changed, and the command says how.`
- Message: `nestbox <version> is available; <extension> do not run on it: run 'nestbox update' to update anyway. nestbox then updates each for which a version that fits is out; the others cannot run until they are changed, and the command says how.`
- Message: `nestbox <version> is available, but it has commands with the same name as these extensions (<extension>): for each, run 'nestbox extensions remove <name>', then add it again with --as <another name>.`
- Message: `nestbox <version> is available and needs Claude Code <claude> or newer, and update.claude is off: run 'nestbox update' to update both.`
- Message: `nestbox <version> is available and needs Claude Code <claude> or newer, and none comes along (<why>): it is taken once there is one; 'nestbox update' tries at once.`
- In status: `<version> <waits>`
- Module: versions

### `rules_disabled`

An inbox rule names a folder that is not listed, so it is skipped; acknowledge it once the rules are changed.

- Message: `Inbox rule <rule> names folder <folder>, which is not listed, so it is skipped: change it in config/rules.toml, then acknowledge this.`
- In status: `rule <rule> off`
- Module: inbox

### `session_open_failed`

A new session could not open or failed after starting (service full, cannot start); the text gives the cause, the session's own last error where its debug log has one, else the service's line; the log line is in the event's line field and the debug log in its log field; for a full service the to-do names the longest-idle sessions. The exit of a session the backend archived, such as an earlier one it refused to resume, is not one. nestbox closes no session itself; the event closes once a new session of the folder opens, and none is raised when one opened after the failure.

- Message: `A new session could not start (<cause>).`
- Message: `A new session could not start (workspace not trusted): run 'claude' in the folder once to accept it.`
- Message: `Service full, a new session could not open: close idle sessions, such as <idle>.`
- Message: `Service full, a new session could not open: close idle sessions in the Claude app.`
- In status: `<state>`
- Module: sessions

### `state_restored`

The database was damaged, empty or missing at start; nestbox went on with the newest copy it could read, or with an empty one. Folders, settings changes or events recorded since that copy (all of them with an empty one) may be missing, so the folder list and recent changes are worth a look; it closes when acknowledged.

- Message: `Database missing, started empty: check the folder list and recent changes.`
- Message: `Database damaged, started empty: check the folder list and recent changes.`
- Message: `Database damaged (<reason>), started empty: check the folder list and recent changes.`
- Message: `Database <cause>, restored from the copy <from>: check the folder list and recent changes.`
- In status: `database restored`
- Module: core

### `trust_revoke_failed`

The trust nestbox wrote for a removed folder could not be taken back; nestbox tries again at each start, and the error is in the event's error field. What is left is a trust entry in Claude Code's global file, which does no harm. It closes when the entry is taken back or when acknowledged.

- Message: `The trust for <key> was not taken back (<path> is not valid JSON): fix the file, or acknowledge this to leave the trust.`
- Message: `The trust for <key> was not taken back (<path> could not be changed): fix the file, or acknowledge this to leave the trust.`
- In status: `trust not taken back`
- Module: folders

### `unconfirmed_change_detected`

A nestbox config file was edited directly with a change that needs confirmation: it is not applied and waits as a change, which closes when confirmed or rejected. The event closes with it, when acknowledged, or when the file is put back by hand.

- Message: `<file> was edited by hand and waits as <change>: run 'nestbox changes confirm <change>' to keep the edit, or 'nestbox changes reject <change>' to put the file back.`
- In status: `edit waits as <change>`
- Module: shared (events)

### `usage_read_spent`

A usage read ran a model turn or cost something, so reading stopped; it resumes with a new Claude Code version or once the event is acknowledged.

- Message: `Reading your usage used some of it (Claude Code <claude_version>), so nestbox stopped reading it: acknowledge this to read again.`
- In status: `usage read spent usage`
- Module: usage

### `version_switch_delayed`

A folder has been busy, or its service could not be restarted, for so long that its switch to a new Claude Code version or to the plugin of a new nestbox version still waits; it closes once switched. nestbox restart \<name> alone waits for the folder to be idle again, so use --now when the work can stop.

- Message: `Busy, so its switch to Claude Code <version> waits: if its work can stop, run 'nestbox restart <folder> --now' to switch now.`
- Message: `Busy, so its restart onto the new nestbox version waits: if its work can stop, run 'nestbox restart <folder> --now' to switch now.`
- Message: `Busy, so its switch to Claude Code <version> and its restart onto the new nestbox version wait: if its work can stop, run 'nestbox restart <folder> --now' to switch now.`
- Message: `Its switch to Claude Code <version> waits, since its service could not be restarted: see 'nestbox status <folder>'.`
- In status: `switch waiting`
- Module: versions

### `warden_file_refused`

The keeper refused a new warden file and kept another executable running meanwhile, so nothing stops and the update does not proceed; the event names the failed check. It closes once that version is the one running.

- Message: `The keeper refused nestbox <version>'s warden file (<detail>): check its owner and mode under versions/nestbox.`
- In status: `<version> refused: <check>`
- Module: versions

## record

These only tell what happened and need nothing. `nestbox events --all` lists them.

### `blocked_access_refused`

A read of kept blocked content was refused because it did not come from a terminal.

- Message: `A read of kept blocked content was refused: not from a terminal of your own.`
- Module: blocked

### `blocked_cap_reached`

The total cap of kept blocked content was reached, so the oldest items were deleted.

- Message: `Kept blocked content reached its cap of <cap_mb> MB; the oldest items were deleted.`
- Module: blocked

### `change_refused`

A request for a nestbox change was refused, for its caller or for its content; the reason code is in the text and the refusal message in the event's message field.

- Message: `<subject> refused for session <session> (<reason>).`
- Message: `<subject> refused for session <session>: a session may not do this.`
- Message: `<subject> refused at a terminal (<reason>).`
- Message: `<subject> refused: not from a terminal of your own.`
- Message: `<subject> refused: not from a terminal of your own (<reason>).`
- Module: shared (events)

### `claude_capability_lost`

A Claude Code version lacks something that nestbox uses. Where the services can do without it, the version is used and the event says what holds instead; nestbox status --verbose lists what the version in use lacks. Where the services need it, a new version is then not used, unless there is no other to go back to, and the services stay on the one they have; it is tried again once the settings no longer need what it lacks, or with another nestbox version; when updates are off, once you run nestbox update. The version in use stays in use, and only a service whose setting needs what is lacking starts without it.

- Message: `Claude Code <version> is not used: it lacks <what>, which <setting> needs.`
- Message: `Claude Code <version> stays in use, though it lacks <what>, which <setting> needs, so <instead>.`
- Message: `Claude Code <version> is not used: it lacks <what>, which <setting> needs; <in_use> is below the minimum, so no service starts: change <setting> so that the services can start.`
- Message: `Claude Code <version> no longer gives <what>, so <instead>.`
- Module: capabilities

### `claude_repaired`

A missing or damaged Claude Code executable was repaired, and how. When it could not be repaired, the record says so and that the services move to another version, each once it is idle.

- Message: `Claude Code <version> was repaired (<how>).`
- Message: `Claude Code <version> could not be repaired; the services move to <to>, each once idle.`
- Module: versions

### `first_enable_done`

Setup is complete: the host entry is online for the first time.

- Message: `Setup complete.`
- Module: online

### `folder_expired`

A folder's expiry passed and its disable or removal was carried out; this is a record, nothing is needed.

- Message: `Expired and removed; nothing on disk was deleted.`
- Message: `Expired and removed; nothing on disk was deleted; affected: <affected>.`
- Message: `Expired and disabled; nothing on disk was changed.`
- Module: folders

### `folder_recovered`

A folder that was down is online again.

- Message: `Online again.`
- Module: online

### `hook_recovered`

A service's hook program runs again.

- Message: `The hook program runs again (<how>).`
- Module: plugin

### `log_cap_reached`

The logs reached their total cap and the oldest files were deleted; told at most once a day.

- Message: `The logs reached their total cap; the oldest <deleted> files were deleted and <emptied> emptied.`
- Module: resources

### `message_rejected`

A message was refused at the inbox: out of scope, over the rate or size cap, the inbox full, or an unknown target. Of one sender the first 20 in a minute are recorded one by one, with their text kept for `nestbox blocked`; one more event at its end says how many followed.

- Message: `Message from <sender> to <target> refused (<reason>).`
- Message: `<more> more messages from <sender> were refused within that minute; they were only counted.`
- Message: `One more message from <sender> was refused within that minute; it was only counted.`
- Module: inbox

### `nestbox_rolled_back`

A new nestbox version failed its trial, or the switch to it failed, and the previous one runs again; the stage and the code of the reason are in the event's fields. A switch that was refused before anything stopped is told here too.

- Message: `nestbox <version> failed its trial (<detail>); the previous version runs again.`
- Message: `The switch to nestbox <version> failed <stage> (<code>); the previous version runs again.`
- Message: `The switch to nestbox <version> was cut off <stage>; the previous version runs again: run 'nestbox update' to try again.`
- Message: `The switch to nestbox <version> was cut off twice, by the end of the host or of nestbox; the previous version runs again: run 'nestbox update' to try it again.`
- Message: `The switch to nestbox <version> failed <stage> (<code>); the previous version runs again: check the disk's free space, then run 'nestbox update' to try again.`
- Message: `nestbox <version> was not switched to (<detail>); nestbox <from> goes on.`
- Module: versions

### `nestbox_update_refused`

A nestbox release failed verification (signature, checksum, size, version or release.json) and was not used, and the version in use stays. It is recorded once for each release and reason, and once more when another version of nestbox reads the release.

- Message: `nestbox <version> was not used (<reason>).`
- Module: versions

### `service_settings_restored`

A folder's service settings file was changed, probably by a command in a session, and nestbox put the written file back; the service restarts when its folder is idle.

- Message: `The service settings file was changed; nestbox put it back.`
- Module: launch

### `settings_rolled_back`

A service did not come online with its new start options and the last ones that worked were put back; the reason, the settings put back and the end of the service's output are in the event's fields. Or a service did not start with an option that the Claude Code version in use lacks, and that option was taken out. Where an edit by hand of the same option was not confirmed yet, it is overwritten, and the event names it.

- Message: `Failed to start with the options of <change> (<reason>); the previous ones were restored: run 'nestbox changes show <change>' to see what it set.`
- Message: `Failed to start with the options of <change> (<reason>, last output "<last_output>"); the previous ones were restored: run 'nestbox changes show <change>' to see what it set.`
- Message: `Failed to start (<reason>): Claude Code <version> lacks <what>, which was taken out of the start options.`
- Message: `Failed to start with the options of <change> (<reason>); the previous ones were restored, over an edit by hand that was not confirmed yet (<edited>): run 'nestbox changes show <change>' to see what it set.`
- Message: `Failed to start (<reason>): Claude Code <version> lacks <what>, which was taken out of the start options, over an edit by hand that was not confirmed yet (<edited>).`
- Module: changes

### `version_rolled_back`

A switch to a new Claude Code version failed and the services went back to the version before; the failed version is not tried again by itself, but nestbox update tries it once more.

- Message: `Claude Code <version> failed (<reason>); the services went back to <to>.`
- Message: `Claude Code <version> failed (<reason>), and <to>, used before, is below the minimum, so no service starts.`
- Module: versions

