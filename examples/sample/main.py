"""A sample nestbox extension: dated text entries in one folder.

nestbox starts this program with the command as its first word and gives the
settings, arguments and options in variables that start with NESTBOX_EXT_, so
it reads no options itself. Exit codes: 0 done, 1 an error, 2 a wrong argument
or value. The reason of an error goes to standard error.
"""

import json
import os
import sys
from datetime import datetime, timezone
from pathlib import Path

from dateutil import parser as dateparser  # the package the environment provides


def env(name, default=None):
    return os.environ.get("NESTBOX_EXT_" + name, default)


def fail(message, code=1):
    print("error: " + message, file=sys.stderr)
    sys.exit(code)


def folder():
    return Path(env("SET_DIR"))


def entry(name):
    if not name or name.startswith(".") or "/" in name:
        fail(f'"{name}" cannot be an entry\'s name', 2)
    return folder() / (name + ".txt")


def whole(value, what):
    # nestbox checks that a number is one; that it is whole and not below 0 is checked here
    try:
        n = float(value)
        if n >= 0 and n == int(n):
            return int(n)
    except (ValueError, OverflowError):
        pass
    fail(f'{what} must be a whole number, 0 or more, not "{value}"', 2)


def list_entries():
    since = env("ARG_SINCE")
    if since is not None:
        try:
            # nestbox has already turned 2026-12-01 or 7d into RFC 3339 in UTC
            since = dateparser.isoparse(since).astimezone(timezone.utc)
        except ValueError:
            fail(f'"{since}" is not a time such as 2026-12-01T00:00:00Z', 2)
    now = datetime.now(timezone.utc)
    rows = []
    for f in folder().glob("*.txt") if folder().is_dir() else []:
        modified = datetime.fromtimestamp(f.stat().st_mtime, timezone.utc)
        if since is not None and modified < since:
            continue
        rows.append({
            "name": f.stem,
            "size": f.stat().st_size,
            "age": max(0, int((now - modified).total_seconds())),  # a file dated in the future is 0 s old
            "modified": modified.strftime("%Y-%m-%dT%H:%M:%SZ"),
        })
    rows.sort(key=lambda r: (r["modified"], r["name"]), reverse=env("SET_SORT", "newest") == "newest")
    if env("ARG_ALL") != "1":
        rows = rows[: whole(env("SET_KEEP", "20"), "the setting keep")]
    print(json.dumps({"entries": rows}))


def show():
    f = entry(env("ARG_NAME"))
    if not f.is_file():
        fail(f'no entry named "{env("ARG_NAME")}"; run "nestbox {env("NAME")} list" to list them')
    lines = f.read_text().splitlines()
    if env("ARG_LINES") is not None:
        lines = lines[: whole(env("ARG_LINES"), "lines")]
    print("\n".join(lines))


def add(words):
    if env("ARG_FILE"):
        try:
            text = Path(env("ARG_FILE")).read_text()
        except OSError as e:
            fail(f'cannot read "{env("ARG_FILE")}": {e.strerror}')
    else:
        text = " ".join(words)
    if not text.strip():
        fail("there is nothing to write", 2)
    stamp = datetime.now().strftime("%Y%m%d-%H%M%S")
    name, n = stamp, 1
    while entry(name).exists():  # two entries in the same second
        n += 1
        name = f"{stamp}-{n}"
    f = entry(name)
    folder().mkdir(parents=True, exist_ok=True)
    signed = env("SET_SIGN") == "1" and env("SET_OWNER")
    head = f"[{env('ARG_KIND', 'note')}]" + (f" {env('SET_OWNER')}" if signed else "")
    f.write_text(head + "\n" + text.rstrip("\n") + "\n")
    print(f"Added {name}.")


def clear():
    for f in folder().glob("*.txt") if folder().is_dir() else []:
        f.unlink()
    print("Cleared.")


def main():
    # nestbox appends the options as --name value, then --, then the
    # arguments; everything is also in the variables, except a many argument,
    # which is read here after the --.
    command, rest = sys.argv[1], sys.argv[2:]
    words = rest[rest.index("--") + 1:] if "--" in rest else []
    if command == "list":
        list_entries()
    elif command == "show":
        show()
    elif command == "add":
        add(words)
    elif command == "clear":
        clear()
    else:
        fail(f'unknown command "{command}"')


main()
