# sample

An example extension of nestbox in Python that needs a package: dated text entries in a folder you choose. It shows
how an extension describes its environment, and uses most fields of the manifest.

    nestbox extensions check examples/extensions/sample    # the manifest, and the way it will be prepared first
    nestbox extensions add examples/extensions/sample      # asks its settings, then prepares it with uv, or with pip
    nestbox sample add call the venue
    nestbox sample list

## Its files

    nestbox-extension.json              the manifest
    docs/commands.md                    its settings and commands in full, named by docs in the manifest
    src/main.py                         the program
    pyproject.toml, uv.lock             the packages, for uv
    requirements.txt                    the same packages, for pip
    tests/test_main.py                  its tests

The manifest and the package files are at the root, where Nestbox, uv and pip look for them; the program is in `src/`.

## On its own

It is a program of its own, and runs and is tested without Nestbox too:

    uv run python src/main.py --help
    uv run python src/main.py add call the venue    # in ~/sample, unless NESTBOX_EXT_SET_DIR names a folder
    uv run python -m unittest discover tests

## Its environment

`environment` lists two ways. Nestbox tries uv first, with `uv.lock`; on a host without uv, pip, with
`requirements.txt`. Both make `.venv` in the extension's folder, and `"path": [".venv/bin"]` puts its `python` first
in PATH, so `run` is `["python", "./src/main.py", …]`. See [Environment](../../../docs/extensions.md#environment).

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
- `src/main.py` reads its commands, options and arguments from the command line, and the settings from the
  `NESTBOX_EXT_SET_` variables, with the manifest's defaults without them.

[Writing an extension](../../../docs/extensions.md) describes every field, and
[Designing an extension](../../../docs/extension-design.md) the choices around them.
