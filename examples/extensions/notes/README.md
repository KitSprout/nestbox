# notes

An example extension of nestbox: short notes, each a text file in a folder you choose. It is a manifest,
`nestbox-extension.json`, and one shell script, `src/notes.sh`, and a start for an extension of your own.

    nestbox extensions check examples/extensions/notes    # is the manifest right, are its files there
    nestbox extensions add examples/extensions/notes      # shows what it is, asks where to keep the notes
    nestbox notes add 'call Dana' --title venue
    nestbox notes list

It is a program of its own, and runs and is tested without Nestbox too:

    src/notes.sh add --title venue 'call Dana'    # in ~/notes, unless NESTBOX_EXT_SET_DIR names a folder
    sh tests/test.sh

The three commands show the three usual forms: `list` is a query whose rows nestbox lays out as a table and gives as
JSON, `show` a query that prints as it likes, `add` an action, which a Claude Code session can run only where you
allow it.

[docs/commands.md](docs/commands.md) describes its setting and every command; `docs` in the manifest names it, and
`sh tests/test.sh` also checks that it names every command, option and argument of the manifest.

The notes are files in the folder you chose, not in Nestbox's data: they are not in its backups, and neither
`nestbox extensions remove notes` nor `nestbox uninstall --purge` deletes them, unless you chose a folder inside
Nestbox's data.

[Writing an extension](../../../docs/extensions.md) describes every field of the manifest.
