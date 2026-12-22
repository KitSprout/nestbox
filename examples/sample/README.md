# sample

An example extension of nestbox in Python that needs a package: dated text entries in a folder you choose. It shows
how an extension describes its environment, and uses most fields of the manifest.

    nestbox extensions check examples/sample    # the manifest, and the way it will be prepared first
    nestbox extensions add examples/sample      # prepares it with uv, or with pip, then asks its settings
    nestbox sample add call the venue
    nestbox sample list

## Its environment

`environment` lists two ways. Nestbox tries uv first, with `uv.lock`; on a host without uv, pip, with
`requirements.txt`. Both make `.venv` in the extension's folder, and `"path": [".venv/bin"]` puts its `python` first
in PATH, so `run` is `["python", "./main.py", …]`. See [Environment](../../docs/extensions.md#environment).

To change the packages:

    uv add <package>                     # updates pyproject.toml and uv.lock
    uv export --no-dev --no-hashes --no-emit-project --no-header --format requirements-txt -o requirements.txt
    nestbox extensions update sample     # prepares it again, when it was added from this folder

## What it shows

- Settings of every type: a path with a default, a number, choices, a switch, an optional text, and a secret, which
  the program gets as the path of a file (this one does not use it).
- `list`, a query whose JSON rows are under `entries`, with columns in bytes, seconds and time, two options and a
  time limit; `show`, a query that prints as it likes; `add`, an action whose last argument takes every word left;
  `clear`, a change, run only in a terminal.
- `main.py` reads everything from the `NESTBOX_EXT_` variables and reads only `add`'s words after the `--`.

[Writing an extension](../../docs/extensions.md) describes every field, and
[Designing an extension](../../docs/extension-design.md) the choices around them.
