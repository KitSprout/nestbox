# sample

Dated text entries, each a file in a folder you choose, written in Python with a package.

## Settings

| Setting | Takes | Default | Meaning |
| --- | --- | --- | --- |
| `dir` | a path | `~/sample` | The folder the entries are kept in. It is made with the first entry. |
| `keep` | a number | `20` | How many entries `nestbox sample list` shows at most. |
| `sort` | `newest` or `oldest` | `newest` | Which entries come first in the list. |
| `sign` | yes or no | yes | Whether each new entry starts with your name, when `owner` has one. |
| `owner` | text, optional |  | Your name, for `sign`. |
| `token` | a secret, optional |  | A place for a service's token. It shows how a secret is asked for; the program does not use it. |

## Commands

### `nestbox sample list [--since <since>] [--all]`

List the entries with their size, their age and when they were last changed.

At most as many as the setting `keep` says are shown, in the order of the setting `sort`.

Kind: query.

| Option | Does |
| --- | --- |
| `--since <since>` | shows only entries changed from this time on: a date, which begins in the host's time zone, or a time such as `2026-12-01T00:00:00Z` |
| `--all` | shows every entry, however many `keep` says |

```console
# List the last entries.
$ nestbox sample list
NAME             SIZE  AGE    MODIFIED
20261222-102905  22 B  1h     2026-12-22 10:29
20261221-083015  27 B  1d 2h  2026-12-21 08:30

# List only the entries changed since a day.
$ nestbox sample list --since 2026-12-22
NAME             SIZE  AGE  MODIFIED
20261222-102905  22 B  1h   2026-12-22 10:29

# List every entry.
$ nestbox sample list --all
```

### `nestbox sample show <name> [<lines>]`

Show an entry: a first line with its kind, and your name when it was signed, then its text.

Kind: query.

| Argument | Is |
| --- | --- |
| `<name>` | the entry's name, as the list shows it |
| `<lines>` | how many lines to show, the first one included; every line when left out |

```console
# Show an entry.
$ nestbox sample show 20261222-102905
[todo] Dana
buy paper

# Show only its first line.
$ nestbox sample show 20261222-102905 1
[todo] Dana
```

### `nestbox sample add [<text>...] [--kind <kind>] [--file <path>]`

Add an entry, named by the time.

The text is every word given or, with `--file`, a file's content; words given beside `--file` are not used. With neither there is nothing to write, which is an error.

Kind: action.

| Argument | Is |
| --- | --- |
| `<text>` | what to write; quotes are not needed |

| Option | Does |
| --- | --- |
| `--kind <kind>` | the kind of entry: `note` (the default) or `todo` |
| `--file <path>` | takes the text from this file |

```console
# Add a note.
$ nestbox sample add call the venue
Added 20261221-083015.

# Add something to do.
$ nestbox sample add --kind todo buy paper
Added 20261222-102905.

# Add what a file holds.
$ nestbox sample add --file ./note.txt
```

### `nestbox sample clear`

Delete every entry, at once and for good.

An entry is any `.txt` file in the folder of the setting `dir` that is not hidden, so do not keep other texts there.

Kind: change.

```console
# Delete every entry.
$ nestbox sample clear
Cleared.
```
