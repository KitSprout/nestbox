"""A sample nestbox extension: dated text entries in one folder.

It is a program of its own, with its commands and options on the command line,
and runs without nestbox too: python src/main.py --help. nestbox starts it with
the same words and gives the settings in variables that start with
NESTBOX_EXT_SET_; without them the manifest's defaults hold. Exit codes: 0
done, 1 an error, 2 a wrong argument or value. The reason of an error goes to
standard error.
"""

import argparse
import json
import os
import sys
from datetime import datetime, timezone
from pathlib import Path

from dateutil import parser as dateparser  # the package the environment provides

# The settings and their defaults, as in nestbox-extension.json.
SETTINGS = {"dir": "~/sample", "keep": "20", "sort": "newest", "sign": "1", "owner": ""}


def setting(key):
    return os.environ.get("NESTBOX_EXT_SET_" + key.upper(), SETTINGS[key])


def fail(message, code=1):
    print("error: " + message, file=sys.stderr)
    sys.exit(code)


def folder():
    return Path(setting("dir")).expanduser()


def files():
    """The entries' files; a hidden one is none, nor is a link to nothing."""
    return [f for f in folder().glob("*.txt") if f.is_file() and not f.name.startswith(".")]


def entry(name):
    if not name or name.startswith(".") or "/" in name:
        fail(f'"{name}" cannot be an entry\'s name', 2)
    return folder() / (name + ".txt")


def whole(value):
    try:
        n = float(value)
        if n >= 0 and n == int(n):
            return int(n)
    except (ValueError, OverflowError):
        pass
    raise argparse.ArgumentTypeError(f'must be a whole number, 0 or more, not "{value}"')


def moment(value):
    try:
        return dateparser.isoparse(value).astimezone(timezone.utc)
    except (ValueError, OverflowError):
        raise argparse.ArgumentTypeError(f'"{value}" is not a time such as 2026-12-01 or 2026-12-01T00:00:00Z')


def list_entries(args):
    try:
        keep = None if args.all else whole(setting("keep"))
    except argparse.ArgumentTypeError as e:
        fail(f"the setting keep {e}", 2)
    now = datetime.now(timezone.utc)
    rows = []
    for f in files():
        modified = datetime.fromtimestamp(f.stat().st_mtime, timezone.utc)
        if args.since is not None and modified < args.since:
            continue
        rows.append({
            "name": f.stem,
            "size": f.stat().st_size,
            "age": max(0, int((now - modified).total_seconds())),  # a file dated in the future is 0 s old
            "modified": modified.strftime("%Y-%m-%dT%H:%M:%SZ"),
        })
    rows.sort(key=lambda r: (r["modified"], r["name"]), reverse=setting("sort") == "newest")
    print(json.dumps({"entries": rows[:keep]}))


def show(args):
    f = entry(args.name)
    if not f.is_file():
        fail(f'no entry named "{args.name}"; "list" shows them')
    print("\n".join(f.read_text().splitlines()[: args.lines]))


def add(args):
    if args.file:
        try:
            text = Path(args.file).read_text()
        except OSError as e:
            fail(f'cannot read "{args.file}": {e.strerror}')
    else:
        text = " ".join(args.text)
    if not text.strip():
        fail("there is nothing to write", 2)
    stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
    name, n = stamp, 1
    while os.path.lexists(entry(name)):  # two entries in the same second
        n += 1
        name = f"{stamp}-{n}"
    folder().mkdir(parents=True, exist_ok=True)
    signed = setting("sign") == "1" and setting("owner")
    head = f"[{args.kind}]" + (f" {setting('owner')}" if signed else "")
    entry(name).write_text(head + "\n" + text.rstrip("\n") + "\n")
    print(f"Added {name}.")


def clear(args):
    for f in files():
        f.unlink()
    print("Cleared.")


def main():
    p = argparse.ArgumentParser(description="keep dated entries")
    commands = p.add_subparsers(required=True, metavar="command")

    c = commands.add_parser("list", help="list entries, as JSON")
    c.add_argument("--since", type=moment, help="only entries from this date on, as 2026-12-01")
    c.add_argument("--all", action="store_true", help="every entry, not only the last ones")
    c.set_defaults(run=list_entries)

    c = commands.add_parser("show", help="show an entry")
    c.add_argument("name", help="the entry's name")
    c.add_argument("lines", type=whole, nargs="?", help="how many lines to show")
    c.set_defaults(run=show)

    c = commands.add_parser("add", help="add an entry")
    c.add_argument("--kind", choices=["note", "todo"], default="note", help="the kind of entry")
    c.add_argument("--file", help="take the text from this file")
    c.add_argument("text", nargs="*", help="what to write")
    c.set_defaults(run=add)

    c = commands.add_parser("clear", help="delete every entry")
    c.set_defaults(run=clear)

    args = p.parse_args()
    args.run(args)


if __name__ == "__main__":
    main()
