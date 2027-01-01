# The data location that 0.4.1 left

`data/` is the whole data location of a stopped host, as 0.4.1 itself made it. `expect.json` is what the conversion
of this version makes of it; the notes below say how the data was made.

`plugin.json` holds what the plugin of 0.4.1 sends to the warden, which it goes on sending in a session that was open during
an update. The program built from the tag `v0.4.1` ran each of its hook events (`nestbox hook <event>`) and each of its tools
(`nestbox mcp`, as in the entry) against a socket that took the requests down and answered them; the input of the hooks and
the arguments of the tools are made up, and the ids are replaced. `renew_login_code` has a code that never was one.

`declared.json` holds what 0.4.1 declared: settings keys, answers, stored formats, operations, events and tools. The program of
the tag `v0.4.1` wrote it from its own declarations, by a test laid over its source for that, since the one that writes it for
later versions (`TestWriteWhatAReleaseDeclared`) is not in that version. The numbers of its answers and formats, all 1, were read
from the constants in the same source. `changed.txt` names what of it went on purpose, and why.

## How it was made

The program is built from the tag `v0.4.1` with the tests' own build switch and run as that release's integration layer
runs it: a host in a temporary home with its own data folder, the stand-in Claude Code, and no network. What the
release's own commands, tools and hooks can bring about was brought about with them:

- the entry and ten folders (`notes`, `web`, `docs`, `api`, `mobile`, `infra`, `data`, `ops`, `blog`, `lab`), `lab` turned off
- settings with every kind of subscription item, `inbox.waiting_notice_after`, `inbox.claim_warn_after`,
  `entry.extra_flags`, `folder.service.extra_flags` of `web`, `log.debug` with `claudever` and `selfupdate`, a backup destination, a
  backup time written as `+3:30`, which 0.4.1 takes, and a Claude Code setting, each confirmed at a terminal, so each is
  an applied change that can be reverted
- hand edits of the settings files: comments added to `host.toml` (taken in at once); a comment and a `capacity` of `ops`
  in `folders.toml`, turned down, which put the file back without both (`config/rejected/` has the edit); one that waits
  (`capacity` of `data`); and a `rules.toml` that does not read
- a change that waits of each kind the entry can propose: a setting, a Claude Code setting, several settings, a folder
  added, disabled, removed and given an expiry, a message deleted and a kept blocked item deleted
- sessions of each service (one ended, one with a turn under way), one opened by hand and ended, a second account with its
  login reads, a usage read, a start option that waits for the turn to end, a backup run
- the sessions' own subscription items, including tables
- messages from nestbox, from sessions and from an extension, in the states `unread`, `read`, `in_progress`, `done` and
  `skipped`, and of the kinds `message`, `reply` and `status`; one that was refused, so there is a blocked entry
- the extension `relay` (manifest `interface` 1, from a local folder): it sends to three ticked folders, takes
  messages, replies and statuses, and is given the report; one item asks to be run again (`inbox_progress`), the report was
  not taken (`reports_progress`, `report.json`), one item waits behind it
- an update that stops all services: a stand-in of 0.5.0 on a release site is found, the notice `nestbox_update_waiting`
  is open, and `nestbox update run` tries the switch once. The conversion ends for want of disk space, so there is the
  journal of a switch that returned (`state/switch.json`, with the extension that would have rested), its mark that it was
  told (`switch_told`) and the event `nestbox_rolled_back`; 0.5.0 still waits (`waiting`)
- a journal that a cut write left, which the keeper moved aside at its start (`state/switch.json.unreadable`)
- the keeper's state as it is left when the host stops, the signals of the sessions that ended with it in `run/spool/`

## Added without the program, in the form 0.4.1 writes

Into the stopped host:

- `holds`: a hold of `claudever` on `infra`
- `claudever_versions`: one version each in the states `verified`, `canary`, `bad`, `held` and `downloading`;
  `claudever_state`: a rollout under way and a previous version
- `selfupdate_versions`: a `bad` and a `refused` version; `selfupdate_state`: a second `nestbox update run`, asked for by a
  session and under way as the host stopped (`forced`, `forced_now`, `forced_by`), with what had been asked before it for
  0.4.1 itself (`before`)
- the host came from 0.4.0: that version placed beside this one and named as the warden before, and the tables that 0.4.1
  did not touch with `written_by` 0.4.0
- in `run/keeper-state.json` the processes as the keeper had written them down before the stop, as a loss of power leaves
  them, each with the name of its start (`run`); that of `docs` has none, as a keeper of 0.4.0 wrote it
- one row of `sessions_history` with the activity `turn`
- one message `expired` and one `failed` (an extension could not take it), which only time brings about; one message that
  carries an event (`evt-9`), which no command of this version writes
- `extensions/relay/failure.json`, written by the release's own function for it
- four more extensions, by the form of their records: `mail`, fetched from an address, with a version before, both with
  an environment, a tick for sessions opened by hand and a live report; `desk`, whose folder is not there, with words of
  the user's for its messages, a choice of who may write to it and no credential; `torn`, whose record is cut off; and
  `undone`, whose `--back` was killed after its first step, so that its data stands in `data.swap/`

Through the release's own test helpers, as its integration layer does: the events `hook_broken` (then acknowledged with
the command), `folder_recovered`, `disk_low`, `memory_low` and `extension_name_clash`, and the rows of `sessions_history`.

Not brought about: a waiting restore (this version refuses one that no `backup restore` planned), rows of
`changes_applies` and `changes_fallen` (they exist only while a change is applied), a failed hand-over of an extension
within the time of a test, a backup set (0.4.1 deletes that of a switch that returned). An extension with a background
service is not there because 0.4.1 has none: it refuses a manifest with `service`, and writes neither `service_off` nor
`service.json`.

## Made up

Names, paths and addresses are the same at each make: host `studio`, home `/Users/you`, the stand-in program at
`/Users/you/bin`, accounts `dana@example.com` and `sam@example.com`, the folders above. The host lived in UTC. The
temporary folders and the computer's name and user are replaced everywhere, in the database too; every file was searched
for them. The key that nestbox made for the extension is `0123456789abcdef`, four times, in its file under `secrets/`, and
its record has the hash of that. The ids, process numbers and times differ at each make, so `expect.json` is written
again with the data (`RELEASES_WRITE_EXPECT=0.4.1 go test ./internal/app -run TestWriteTheExpectationOfARelease`).

The program files under `versions/` hold a line of text; `selfupdate_versions` has the hashes of those that nestbox had
placed. The hashes that name a folder's service (`spec_id` in `run/keeper-state.json`, the number in a service's
settings) were made from the temporary paths and do not match the made-up ones; the keeper does not convert them.
