# Designing an extension

[Writing an extension](extensions.md) describes every field of the manifest. This page is about the choices around
them: what to make a command and what a message, what to print, and how an extension behaves when Claude Code calls it
as well as when you type it. [`examples/extensions/notes`](../examples/extensions/notes) follows all of it and is the place to start.

## Start small

An extension can be one shell script and one manifest. Copy `examples/extensions/notes`, change the names, and add it
from its folder:

```console
$ nestbox extensions check .   # the manifest, its names and its files
$ nestbox extensions add .     # runs in place: an edit takes effect at the next call
```

Add commands one at a time, and try each from a terminal, with `--json`, and from a Claude Code session before the
next.

## Files

Keep the root for what has to be there, and the program in a folder of its own:

```text
nestbox-extension.json    the manifest; Nestbox reads it at the root
README.md                 what it does, how to add it, what its settings mean
LICENSE                   when you publish it
.gitignore                what a setup or a build makes: .venv/, node_modules/, target/
docs/commands.md          its settings and commands in full
src/                      the program and the files it reads
tests/                    its tests
```

- `run` names the program from the root: `["./src/notes.sh", "list"]`.
- Package files stay at the root, where their tools look for them: `pyproject.toml` with `uv.lock`, `package.json`
  with `package-lock.json`, `Cargo.toml` with `Cargo.lock`.
- Nestbox itself needs only the manifest at the root, the files `run` names and what a `setup` reads, such as the
  package files; the rest is a convention, so that a reader finds the same things in the same places.
- What the program keeps for itself goes to its data folder, never among these files: an update of an extension fetched
  from a repository brings a new copy of them.

## Its documentation

`nestbox help <name> <command>` is made from the manifest: one line for each command, argument and option. What does not
fit there is for a document of your own, which `docs` in the manifest names: what a command prints, when it fails, what
a setting changes. Write it by hand or with a tool, as Markdown or as a page of your site; Nestbox only says where it
is.

`docs/commands.md` of `notes` and `sample` is such a document: what the extension is, a table of its settings, and for
each command its form, its kind, its arguments and options, and examples with what they print. So that neither falls
behind the other, the test of `sample` compares it with the manifest; that of `notes`, a few lines of shell, checks that it has
every name of the manifest. An extension on [the list](extensions.md#the-list-of-extensions) that has a page of its own
names it there as `homepage`; Nestbox's website leads to it, or to the repository, and makes none itself.

## A program of its own

An extension is a program that runs without Nestbox too; the manifest only tells Nestbox how to call it. So it can be
tried, tested and debugged by itself:

- **Read the command line** as any program does: a command, its options, `--`, its arguments. That is how Nestbox calls
  it ([Running](extensions.md#running)), and how you type it: `src/notes.sh add --title venue 'call Dana'`.
- **Take the settings from their variables**, and without them use the manifest's defaults. The other variables are
  there only when Nestbox calls it.
- **Test it as a program**, in `tests/`: start it with words and settings, and look at its output and exit code. The
  examples do, `notes` with `sh tests/test.sh` and `sample` with `uv run python -m unittest discover tests`; that of
  `sample` also compares the program's defaults and columns with the manifest's.
- `nestbox extensions check` tests the other half: the manifest, and that the files it names are there.

## Commands

**Pick the kind by what the command does, not by who calls it.**

- A `query` only reads. Every session may call it without asking anyone, so it must change nothing, and it should
  answer within its time limit (two minutes unless `timeout` says otherwise).
- An `action` changes something outside the extension: writes a file, sends a message, switches a device. The user
  decides where Claude may run it. Keep each action one step whose result is clear, so the user can allow it with
  confidence.
- A `change` changes the extension itself and needs a person: logging in, a setup that asks questions. It runs only
  in a terminal and is never a tool.

**Arguments and options.** What the command cannot do without is an argument; what refines it is an option. Give
`type: "path"` to anything that names a file, so a relative path is resolved against the caller's folder, and
`choices` to anything with a fixed set of values: Claude sees them in the tool's fields and the terminal checks them.

**Briefs are read by Claude.** A tool's description is the command's brief, then the extension's brief, then its
`help`. A session picks a tool by that text alone, so say what the command does and what it returns, in plain words:
`list notes, newest first` rather than `notes`. Put conditions and limits in `help`.

**Names** are short and plain: `list`, `show <name>`, `add <text>`. A second word groups commands of one kind:
`device list`, `device on`.

## Output

- Give a command that returns rows an `output`. One declaration gives a table at the terminal, `--json` for scripts
  and the same rows to Claude, and `-q` the first column for a shell pipe.
- `tab` is the easiest from a shell script. Use `json` when a value may hold a tab or a line break.
- Show few columns. Mark sizes, durations and times with `as`, so they print readably; in JSON sizes and durations
  stay numbers and times are RFC 3339 in UTC.
- Write times as RFC 3339 with an offset; UTC (`2026-12-01T08:00:00Z`) is the plainest.
- A command whose answer is free text, such as a file's content, leaves `output` out.
- Standard output holds the result only. Messages go to standard error. It is shown at a terminal; in a tool call or
  with `--json` it is kept back, and only when the command fails does all of it become the reason. Print progress only
  when standard error is a terminal.

## When Claude calls it

The same program runs from a terminal and from a session. In a session:

- **There is no input.** A program that asks a question gets nothing and must not wait for an answer. Take what it
  needs as arguments or settings, and leave questions to a `change`. `NESTBOX_EXT_CALLER` is `user` or `session`,
  and `nestbox` when Nestbox runs the program by itself, as for a message, a report or a background service.
- **The working folder is the caller's.** Find your own files through `NESTBOX_EXT_DIR` and keep data in
  `NESTBOX_EXT_DATA`; never rely on the current folder.
- **The environment is the caller's**, the session's or the shell's, with Nestbox's variables added. Do not depend on
  what a user happens to have set, and in Python run with `-I` when the script uses only the standard library.
- **A failure is read from standard error.** In a tool call Claude gets only that text, not the code, so say there
  what went wrong and what to do: which value is wrong, or to try later. Scripts and a session's shell also get the
  code: `2` for a wrong argument or value, `6` when the outside cannot be reached, `7` to try later, `1` for any other
  error.
- **A number comes without its unit.** A tool's answer is the rows as JSON, so `"age": 85` is all Claude sees. For a
  column that is `as` `seconds` or `bytes` Nestbox adds the unit to the tool's description, and says of a `time` that it
  is in UTC; any other number's unit belongs in the command's `brief` or `help`, or in the field's name.
- **A call can be cancelled.** Ctrl+C at a terminal, or a cancelled tool call, interrupts the program; leave nothing
  half-written.

## Messages or a command

- **A quick result is a command's.** Claude calls the tool and has the answer in the same turn, a failure included.
- **What takes long, or happens by itself, is a message's.** A session sends a message and goes on; the answer comes in
  as the user's [delivery list](extensions.md#words) says. A script that runs at night sends one when it has something to
  say.
- **Begin with a program for each item**, an entry of `messages.subscribe` with `run`: nothing of yours runs in between,
  and its exit code is the whole answer to Nestbox. A service with a [channel](extensions.md#what-crosses) is for what
  keeps a connection open; `nestbox api poll` for a program that you start and end yourself; `fetch` for looking
  somewhere else at set times.
- **Send what somebody has to know**, and put it into the first line. Give what is only good for a while, as a backup
  that went well, an end with `--expires-at`.
- **Say in the `brief` what a message to it should hold.** It is all Claude sees before it sends one.
- **Answer every message, also one you cannot use**, and say what you expected. Without an answer the session can only
  look up that the message was taken, or that it failed.
  Keep the exit codes for the program's own trouble: a script that failed is an answer, not a failed item.
- **Take a message's text as data.** Whoever may send can write anything into it: compare it with what you know, as
  `jobs` does with the names of its scripts, and never hand it to a shell.
- **Expect the same item twice** ([Taking messages](extensions.md#taking-messages)).

## Events

- **Name the few codes you do something with.** The user reads each in the menu before adding the extension.
- **Take the end too**, `"state": ["open", "closed"]`, where you tell a person: its text says what has ended and
  since when it had been open. Both have the same `event.id`.
- **Pass on `text` as it is.** It names the computer and the folder and stands on its own.

## Settings and secrets

- Ask only what cannot have a default, and give every other setting one, so a single Enter adds the extension. One that
  sends messages always asks once: which folders it sends to has no default.
- A folder of the user's own, like the notes' folder, is a `path` setting. What only the extension reads belongs in
  its data folder, which is kept across updates and copied before each one.
- Passwords and tokens are `secret`. The program reads the file named by `NESTBOX_EXT_SECRET_<KEY>`, may write a
  token it obtains there, and never prints it.

## Programs and packages

- A shell script needs nothing more. Any other program the commands use is named in `needs.programs`, and an
  interpreter is called in `run`: `["python", "./src/main.py"]`. Only the first item must be executable.
- A program that needs packages, or a build, names how to prepare them in `environment`
  ([Environment](extensions.md#environment)). List more than one way when you can, as
  [`examples/extensions/sample`](../examples/extensions/sample) lists uv, then pip, so it installs on a host without uv.
- Lock the versions (`uv.lock`, `package-lock.json`, `Cargo.lock`) and use the tool's locked install, so every host
  gets what you tested.
- In your own folder, `setup` runs in it: choose options that keep your development packages, such as uv's
  `--inexact`.

## Versions and updates

- Tag each version `vX.Y.Z`, equal to the manifest's `version`, and set `needs.nestbox` to the lowest Nestbox it
  needs.
- An update keeps the settings and the user's choices for actions. A new action or a new setting without a default is
  asked, and so is an action or a change that became a query, since Claude can run that in every conversation; an update
  that Nestbox makes by itself waits for the user there. A command renamed or turned into another kind loses its choice. Keep
  command names stable.
- The data folder is copied before an update, and `--back` brings the copy back with the previous version. A new
  version that changes its data's form should still read the old form, or convert it on its first run.

## What an extension cannot do

An extension adds to Nestbox and changes nothing of Nestbox's own: no command, no setting and no folder. Of itself it can
say whether it works (`health`), which `nestbox extensions` shows with its state and that of its background service.
Whether a message of it starts a turn is the user's choice, not the extension's: without an item for it in a delivery
list it waits until the user asks for it.
