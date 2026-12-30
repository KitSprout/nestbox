"""An example inbox extension: it carries the inbox's messages to people and
brings theirs back, through a shared folder that stands in for a server.

nestbox runs `relay.py take` for each item it hands over: a message a session
wrote to person:<name>, a session's reply to a person, or the new state of a
message the extension brought in. The item is kept at once in the folder and
the program ends; it never waits for the other side.

The background service, `relay.py serve`, looks at the folder every 30
seconds: it registers the people listed there when the list changed, says
how far the messages it carries have come, and writes the people's messages
into the inbox.

The shared folder, the setting dir:

    people.json         {"people": [{"name", "title", "folders"}]}, kept by the other side
    out/<id>.json       what was handed over, one file each: the other side reads these
    progress/<id>.json  {"state", "note"}: how far a message has come, written by the other side
    in/<file>.json      {"person": {"name", ...}, "title", "text", "to", "id", "reply_to"}: a person's message
    states.log          one line for each state handed back
"""

import json
import os
import subprocess
import sys
import time

EVERY = 30  # seconds between two looks at the folder
LATER = 7  # the exit code that has nestbox hand the item over again later


def folder():
    return os.environ["NESTBOX_EXT_SET_DIR"]


def path(*parts):
    return os.path.join(folder(), *parts)


def keep(name, data):
    """Writes a file whole or not at all."""
    os.makedirs(os.path.dirname(name), exist_ok=True)
    with open(name + ".new", "w", encoding="utf-8") as f:
        json.dump(data, f)
    os.replace(name + ".new", name)


def nestbox(*args, data=None):
    """Runs a nestbox api command; its exit code."""
    text = json.dumps(data) if data is not None else ""
    return subprocess.run(["nestbox", "api", *args], input=text, text=True, check=False).returncode


def take():
    """Keeps the item nestbox hands over and ends at once."""
    item = json.load(sys.stdin)
    try:
        if item["kind"] == "state":
            with open(path("states.log"), "a", encoding="utf-8") as f:
                f.write("%s %s %s\n" % (item["reply_to"], item["state"], item.get("source_msg_id", "")))
        else:
            keep(path("out", item["id"] + ".json"), item)
    except OSError as e:
        print("the shared folder cannot be written: %s" % e, file=sys.stderr)
        return LATER
    return 0


def register():
    """Registers the people when their list changed since the last time,
    which the extension's data folder keeps."""
    kept = os.path.join(os.environ.get("NESTBOX_EXT_DATA", folder()), "registered.json")
    try:
        with open(path("people.json"), encoding="utf-8") as f:
            people = json.load(f)
    except (OSError, ValueError):
        return
    try:
        with open(kept, encoding="utf-8") as f:
            if json.load(f) == people:
                return
    except (OSError, ValueError):
        pass
    if nestbox("people", data=people) == 0:
        keep(kept, people)


def report():
    """Says how far the messages have come: delivered once the folder holds
    them, then what the other side wrote."""
    for name in sorted(os.listdir(path("out")) if os.path.isdir(path("out")) else []):
        if name.endswith(".json") and not os.path.exists(path("out", name + ".delivered")):
            if nestbox("progress", "--id", name[:-5], "--state", "delivered") in (0, 3):
                open(path("out", name + ".delivered"), "w").close()
    for name in sorted(os.listdir(path("progress")) if os.path.isdir(path("progress")) else []):
        try:
            with open(path("progress", name), encoding="utf-8") as f:
                p = json.load(f)
        except (OSError, ValueError):
            continue
        args = ["progress", "--id", name[:-5], "--state", p.get("state", "")]
        if p.get("note"):
            args += ["--note", p["note"]]
        if nestbox(*args) != LATER:
            os.remove(path("progress", name))


def bring_in():
    """Writes the people's messages into the inbox. One for a folder that is
    not there is written again without it, so that no message is lost."""
    for name in sorted(os.listdir(path("in")) if os.path.isdir(path("in")) else []):
        if not name.endswith(".json"):
            continue
        try:
            with open(path("in", name), encoding="utf-8") as f:
                m = json.load(f)
        except (OSError, ValueError):
            continue
        sent = {k: m[k] for k in ("person", "title", "text", "to", "id", "reply_to") if m.get(k)}
        code = nestbox("send", data=sent)
        if code == 3 and sent.get("to") and not sent.get("reply_to"):
            sent["text"] = "(Sent to the folder %s, which is not there.)\n%s" % (sent.pop("to"), sent["text"])
            code = nestbox("send", data=sent)
        if code != LATER:
            os.makedirs(path("in", "done"), exist_ok=True)
            os.replace(path("in", name), path("in", "done", name))


def serve(once):
    while True:
        register()
        report()
        bring_in()
        if once:
            return 0
        time.sleep(EVERY)


def main(argv):
    if argv[1:2] == ["take"]:
        return take()
    if argv[1:2] == ["serve"]:
        return serve("--once" in argv)
    print("usage: relay.py take | serve [--once]", file=sys.stderr)
    return 2


if __name__ == "__main__":
    sys.exit(main(sys.argv))
