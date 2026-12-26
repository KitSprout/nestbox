# The data location that 0.4.0 left

`data/` is the whole data location of a stopped host, as 0.4.0 itself made it. `expect.json` is what the conversion
of this version makes of it; the notes below say how the data was made.

## How it was made

The program is built from the tag `v0.4.0` with the tests' own build switch and run as that release's integration layer
runs it: a host in a temporary home with its own data folder, the stand-in Claude Code, and no network. What the
release's own commands, tools and hooks can bring about was brought about with them:

- the entry and ten folders (`notes`, `web`, `docs`, `api`, `mobile`, `infra`, `data`, `ops`, `blog`, `lab`), `lab` turned off
- settings with every kind of subscription item, `inbox.waiting_notice_after`, `inbox.claim_warn_after`,
  `entry.extra_flags`, `folder.service.extra_flags` of `web`, `log.debug` with `claudever`, a backup destination and a
  Claude Code setting, each confirmed at a terminal, so each is an applied change that can be reverted
- hand edits of the settings files: comments added to `host.toml` and `folders.toml` (taken in at once), one edit
  turned down (`config/rejected/`), one that waits (`capacity` of `data`), and a `rules.toml` that does not read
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
- the keeper's state as it is left when the host stops, the signals of the sessions that ended with it in `run/spool/`

## Added without the program, in the form 0.4.0 writes

Into the stopped host:

- `holds`: a hold of `claudever` on `infra`
- `claudever_versions`: one version each in the states `verified`, `canary`, `bad`, `held` and `downloading`;
  `claudever_state`: a rollout under way and a previous version
- `selfupdate_versions`: a `bad` and a `refused` version; `selfupdate_state`: a request for an update (`forced`, `forced_now`,
  `forced_no_trial`) and a previous warden
- one message `expired` and one `failed` (an extension could not take it), which only time brings about; one message that
  carries an event (`evt-9`), which no command of this version writes
- `extensions/relay/failure.json`, written by the release's own function for it

Through the release's own test helpers, as its integration layer does: the events `memory_low`, `hook_broken` (then
acknowledged with the command) and `folder_recovered`, and the rows of `sessions_history`.

Not brought about: a waiting restore (this version refuses one that no `backup restore` planned), rows of
`changes_applies` and `changes_fallen` (they exist only while a change is applied), a failed hand-over of an extension
within the time of a test.

## Made up

Names, paths and addresses are the same at each make: host `studio`, home `/Users/you`, the stand-in program at
`/Users/you/bin`, accounts `dana@example.com` and `sam@example.com`, the folders above. Times are in UTC. The temporary
folders and the computer's name, user and time zone are replaced everywhere, in the database too; every
file was searched for them. The ids, process numbers and times differ at each make, so `expect.json` is written again
with the data (`RELEASES_WRITE_EXPECT=0.4.0 go test ./internal/app -run TestWriteTheExpectationOfARelease`).

The program files under `versions/` hold a line of text. The hashes that name a folder's service (`spec_id` in
`run/keeper-state.json`, the number in a service's settings) were made from the temporary paths and do not match the
made-up ones; the keeper does not convert them.

`disk_low` is an open event that this computer's own disk made while the data was made; it is kept as it came.
