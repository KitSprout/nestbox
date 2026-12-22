# notes

Short notes, each a text file in a folder you choose.

## Settings

| Setting | Takes | Default | Meaning |
| --- | --- | --- | --- |
| `dir` | a path | `~/notes` | The folder the notes are kept in. It is made with the first note. |

## Commands

### `nestbox notes list`

List the notes by name, with their size and when they were last changed.

Kind: query.

```console
# List the notes.
$ nestbox notes list
NAME             SIZE  MODIFIED
20261222-102813  10 B  2026-12-22 10:28
venue            10 B  2026-12-22 10:28

# List only the names, one per line.
$ nestbox notes list -q
20261222-102813
venue
```

### `nestbox notes show <name>`

Show a note's text.

A name that no note has is an error; `nestbox notes list` shows the names.

Kind: query.

| Argument | Is |
| --- | --- |
| `<name>` | the note's name |

```console
# Show the note named venue.
$ nestbox notes show venue
call Dana
```

### `nestbox notes add <text> [--title <title>]`

Add a note.

A note is never written over: a name that is taken is an error. The note is the file `<name>.txt`, so its name is one line without a slash or a tab, and does not start with a dot.

Kind: action.

| Argument | Is |
| --- | --- |
| `<text>` | what to remember; in quotes when it is more than one word |

| Option | Does |
| --- | --- |
| `--title <title>` | gives the note this name; without it the name is the time, such as `20261222-102813` |

```console
# Add a note named venue.
$ nestbox notes add 'call Dana' --title venue
Added venue.

# Add a note named by the time.
$ nestbox notes add 'buy paper'
Added 20261222-102813.
```
