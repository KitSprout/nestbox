<div align="center">

<img alt="Nestbox" src="brand/svg/nestbox-logo-light.svg#gh-light-mode-only" width="420">
<img alt="Nestbox" src="brand/svg/nestbox-logo-dark.svg#gh-dark-mode-only" width="420">

<br><br>

[![Release](https://img.shields.io/github/v/release/KitSprout/nestbox?label=release)](https://github.com/KitSprout/nestbox/releases/latest)
[![License: MIT](https://img.shields.io/github/license/KitSprout/nestbox?label=license)](LICENSE)
[![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux-B9582B)](#install)
[![Claude Code](https://img.shields.io/badge/Claude%20Code-Remote%20Control-4A4540)](#in-a-session)

**English** | [繁體中文](README.zh-TW.md)

</div>

**Keeps Claude Code Remote Control running for every folder you list.**

Remote Control lets you use a Claude Code session on your computer from the Claude app; Nestbox keeps it running for each folder, through crashes, lost networks and reboots.

<p align="center">
  🌐 <a href="https://kitsprout.github.io/nestbox/">Website</a> ·
  🚀 <a href="#quick-start">Quick start</a> ·
  📦 <a href="https://github.com/KitSprout/nestbox/releases/latest">Download</a> ·
  📖 <a href="docs/commands.md">Commands</a> ·
  ⚙️ <a href="docs/settings.md">Settings</a> ·
  🔔 <a href="docs/events.md">Events</a>
</p>

## How it works

- A folder you list runs as a service, started again whenever it stops, unless it needs you.
- It appears in the Claude app on your phone under Code, Devices, your computer, in your own Claude account.
- The entry, Nestbox's own folder on each host, sets up the other folders; changes that need your approval wait for it, the rest are applied and recorded.

## Highlights

- **Back by itself** after a crash, a lost network or a reboot; when it needs you, `status` says why.
- **Login reminders** in the login's last week, and renewal from your phone before it runs out.
- **Checked updates**: each Claude Code version is checked, switched one service at a time, rolled back on failure.
- **The entry sets up the other folders**: add, disable, expire or remove them from your phone.
- **One command each for the whole host**: settings in effect, usage, sessions and their context use.
- **One inbox on the host**: a task sent to a folder waits there until a session reads it, and you choose which messages come in by themselves.
- **Commands of your own**: an [extension](docs/extensions.md) adds commands to Nestbox and tools to its sessions, exchanges messages with them, and can be given Nestbox's events.

## What it is not

- **Not a replacement for Claude Code.** Its sessions are full Claude Code, with your own permission mode and sandbox.
- **Not a change behind your back.** The folder list, start options and Claude Code settings it writes change after you approve; an update that renames its tools only adds the new names beside the old ones in your permission rules.
- **Not a notifier.** It has no push or mail of its own: you learn from status and events. An extension can be given the [events](docs/extensions.md#events-of-nestbox) you allow it, and pass them on.

It does add its tools, a settings file and start options to each folder's service, with Claude Code's own updater off there; [Limits](docs/limits.md) lists what that means.

## Why not just `claude remote-control`?

- **It stops with its terminal.** It serves one folder while its terminal stays open, and nothing starts it again.
- **Nestbox keeps it running.** Each folder you list runs as a service, started again whenever it stops.

## Install

```
curl -fsSL https://kitsprout.github.io/nestbox/install.sh | sh
```

Run it in a terminal. It downloads this host's binary, checks it against `SHA256SUMS` and runs `nestbox install`, which downloads Claude Code and asks for your Claude login.
If `~/.local/bin` is not on your `PATH`, install says whether a new terminal (on Linux, a new log-in) will find `nestbox`, or which line to add to which startup file.

- **Needs** macOS, or Linux with systemd (amd64 or arm64), and a Claude account that can use Remote Control. A host that is asleep is not served.
- **On a Mac**, folders start at boot only after `nestbox autostart on`; on Linux, install sets this up, or names the command to run where your account may not.

<details>
<summary><b>By hand</b>: download the binary for your system from Releases</summary>

1. From the [latest release](https://github.com/KitSprout/nestbox/releases/latest), download `nestbox_<version>_<os>_<arch>` for this host (`darwin_arm64`, `darwin_amd64`, `linux_arm64` or `linux_amd64`) and `SHA256SUMS`.
2. Check the binary: `awk '$2 == "nestbox_<version>_<os>_<arch>"' SHA256SUMS` must print the same hash as `shasum -a 256 nestbox_<version>_<os>_<arch>` (or `sha256sum`).
3. `chmod +x nestbox_<version>_<os>_<arch>`. On macOS, a file downloaded with a browser carries a quarantine mark that Gatekeeper refuses for an unsigned binary: remove it with `xattr -d com.apple.quarantine nestbox_<version>_<os>_<arch>`.
4. Run `./nestbox_<version>_<os>_<arch> install` once, in a real terminal. The downloaded file may be deleted afterwards.

</details>

The entry's folder and other install options are in [`nestbox install`](docs/commands.md#nestbox-install---entry-path---version-xyz).

## Quick start

1. Install with the command above; it runs `nestbox install`:

   ```console
   $ nestbox install
   Downloading Claude Code 2.1.345...
   nestbox is installed. Its own folder, the entry, is online in the Claude app: Code, Devices, this computer, nestbox-entry.
   Next: nestbox add <path>
   ```

2. Add a folder. Adding trusts the folder and everything under it, so it asks once:

   ```console
   $ nestbox add ~/git/journal
   Add ~/git/journal as journal, start its service and trust everything under it.

   Trust: the folder and everything under it, except git repositories nested in it. Sessions there can
     read, edit and run files; its hooks, MCP servers, permission rules and helper commands apply
     without asking
   Continue? [y/N] y
   journal is online in the Claude app: Code, Devices, this computer, journal.
   ```

3. Open the Claude app on your phone: under Code, Devices, this computer, choose `journal` and write the first message.

4. Check the host. Every folder should be online; when one is not, `REASON` says why:

   ```console
   $ nestbox status
   studio  online  nestbox 0.2.0  Claude Code 2.1.345  login valid  zone +08:00

   FOLDER   STATE   SESSIONS  LAST ACTIVE       EVENTS  REASON
   entry    online  0         -                 -       -
   journal  online  1         2026-12-16 20:41  -       -
   ```

5. List the sessions, with the context each one uses:

   ```console
   $ nestbox sessions
   ADDRESS    TITLE            STATE  CONTEXT  CACHE  LAST ACTIVE
   journal/1  journal/1 hello  idle   45k      -      2026-12-16 20:41
   ```

   `journal/1` is the first session of `journal`: the address by which commands, tools and other sessions name it.

| Command | What it does |
| --- | --- |
| [`nestbox status`](docs/commands.md#nestbox-status-name--v) | every folder, whether it is online, and why not |
| [`nestbox add <path>`](docs/commands.md#nestbox-add-path---name-name---expires-time---expire-action-action---yes) | list a folder and start its service |
| [`nestbox remove <name>`](docs/commands.md#nestbox-remove-name---now) | take a folder off the list; its files stay |
| [`nestbox restart <name>`](docs/commands.md#nestbox-restart-name----all---now) | restart a folder's service once it is idle |
| [`nestbox sessions`](docs/commands.md#sessions) | every active session of the account in use, with its context use |
| [`nestbox claude`](docs/commands.md#claude) | open Claude Code in this terminal, in a listed folder, with Remote Control on |
| [`nestbox inbox`](docs/commands.md#inbox) | the messages that wait, and what happens next with each |
| [`nestbox events`](docs/commands.md#nestbox-events---all) | what needs you |
| [`nestbox changes`](docs/commands.md#nestbox-changes---all) | changes waiting for your answer |
| [`nestbox settings`](docs/commands.md#settings) | the settings, and `settings set` to change them in a menu |
| [`nestbox extensions`](docs/commands.md#extensions) | the installed extensions, and `extensions add` to add one |
| [`nestbox update`](docs/commands.md#update) | update Claude Code and Nestbox now; `nestbox version` shows both versions and how their updates stand |

Every command takes `--help`, and all but `nestbox claude` take `--json`; `nestbox help` lists the everyday commands and `nestbox help all` the others.

## In a session

- Every session Nestbox starts has its [MCP tools](https://kitsprout.github.io/nestbox/mcp/): status, events, settings, sessions, usage and the inbox.
- Sessions you open yourself, outside Nestbox, have most of these tools in a listed folder, and only the queries elsewhere, once `nestbox settings set plugin.by_hand on` is confirmed.
- Say in a session which messages are to come in there, such as "bring in what docs sends"; Claude Code asks you before that changes.
- Which messages nobody has, and which events need you, can be shown in your own turns: the settings [`inbox.notice.way`](docs/settings.md#inboxnoticeway) and [`events.notice.way`](docs/settings.md#eventsnoticeway), off by default.
- An extension's queries are tools there too, and its actions where you allow them; one that takes messages is asked with the tool `inbox_send`.
- Any other change to the setup can be proposed only in the entry or at a terminal; in a session, Claude Code asks you before anything is changed or undone.
- At a terminal, `nestbox changes confirm <id>` confirms a change and `nestbox changes revert <id>` undoes an applied one.

## Uninstall

[`nestbox uninstall`](docs/commands.md#nestbox-uninstall---purge) stops every service, takes back the Remote Control consent and entry trust it wrote, and keeps Nestbox's data, its extensions included; `--purge` also deletes it and the entry's folder (one that existed before keeps all but Nestbox's files).
Your folders, their trust, your Claude Code settings and your login stay.

## Documentation

The commands, settings, events and MCP tools are also on the [website](https://kitsprout.github.io/nestbox/commands/), with a filter, and so are the [extensions that can be added by name](https://kitsprout.github.io/nestbox/extensions/).

- [Commands](docs/commands.md): every terminal command, with its options and examples.
- [Settings](docs/settings.md): every settings key, with its default, values and meaning.
- [JSON](docs/json.md): what another program can read from Nestbox with `--json`, field by field.
- [MCP](docs/mcp.md): every MCP tool a session can call, with its confirmation and parameters.
- [Events](docs/events.md): every event code, and what to do about those that need you.
- [Extensions](docs/extensions.md): writing an extension of your own: its manifest, how it runs and how to publish it.
- [Designing an extension](docs/extension-design.md): what to make a command, what to print, and how it behaves when Claude calls it.
- [Limits](docs/limits.md): what cannot hold in some environments or Claude Code versions, and what holds instead.
- [Operations](docs/operations.md): every operation behind the commands and tools.
- [Development](docs/development.md): installing by hand, building from source, the layout and releases.
- [Contributing](CONTRIBUTING.md): how to propose a change and what a pull request must hold.
- [Security](SECURITY.md): which versions get fixes and how to report a vulnerability privately.

## License

MIT; see [LICENSE](LICENSE). Nestbox is an independent tool, not made by Anthropic.
