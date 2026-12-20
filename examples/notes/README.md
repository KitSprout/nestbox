# notes

An example extension of nestbox: short notes, each a text file in a folder you choose. It is a manifest,
`nestbox-extension.json`, and one shell script, and a start for an extension of your own.

    nestbox extensions check examples/notes    # is the manifest right, are its files there
    nestbox extensions add examples/notes      # shows what it is, asks where to keep the notes
    nestbox notes add 'call Dana' --title venue
    nestbox notes list

The three commands show the three usual forms: `list` is a query whose rows nestbox lays out as a table and gives as
JSON, `show` a query that prints as it likes, `add` an action, which a Claude Code session can run only where you
allow it.
