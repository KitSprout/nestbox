"""An example inbox extension: it carries the inbox's messages to people and
brings theirs back, through a shared folder that stands in for a server.

It is one background service with a channel: nestbox writes envelopes to its
standard input, one JSON object to a line, and reads those it prints. What it
writes on standard error is its log.

    nestbox           relay
    hello         ->                 at the start, and again when nestbox has started anew
                  <-  hello          then the people it reaches (targets)
    item          ->                 a message to a person, a reply, a state, an event
                  <-  ack            once the shared folder has it
                  <-  progress       how far a message has come on the other side
                  <-  send           what a person writes
    answer        ->                 to each request, by its id
    notice        ->                 another setting was chosen, or the service is about to end

The shared folder, the setting dir:

    people.json         [{"name", "title"}], kept by the other side
    out/<id>.json       what was handed over, one file each: the other side reads these
    progress/<id>.json  {"state", "note"}: how far a message has come, written by the other side
    in/<file>.json      {"from", "sender", "title", "text", "to", "id", "reply_to"}: a person's message
    states.log          one line for each new state of a person's message
    events.log          one line for each event of nestbox
"""

import json
import os
import queue
import sys
import threading

PROTOCOL = 2


class Relay:
    def __init__(self, out):
        self.out = out
        self.folder = ""
        self.every = None  # seconds between two looks at the folder
        self.asked = {}  # what to do with the answer, by the id of the request
        self.last = 0
        self.health = self.registered = None

    # The channel.

    def say(self, kind, ident, **fields):
        print(json.dumps({"protocol": PROTOCOL, "type": kind, "id": ident, **fields}), file=self.out, flush=True)

    def ask(self, kind, then, **fields):
        """Makes a request; then gets its error, None when it was done."""
        ident = self.new()
        self.asked[ident] = then
        self.say(kind, ident, **fields)

    def new(self):
        self.last += 1
        return "r-%d-%d" % (os.getpid(), self.last)

    def hear(self, e):
        """Deals with one envelope; False when the service is to end."""
        kind = e.get("type")
        if kind == "hello":
            # Whatever was asked before is asked again: its answer can be lost.
            self.asked = {}
            self.say("hello", e["id"])
            self.configured(e["config"])
        elif kind == "item":
            self.take(e)
        elif kind == "answer":
            then = self.asked.pop(e.get("id"), None)
            if then:
                then(e.get("error"))
            elif e.get("error"):
                print("refused: %s" % e["error"].get("message"), file=sys.stderr, flush=True)
        elif kind == "notice" and e.get("what") == "config_changed":
            self.configured(e["config"])
        elif kind == "notice" and e.get("what") == "stopping":
            return False
        return True  # what it does not know it passes over

    def configured(self, config):
        settings = config["choices"]["settings"]
        self.folder, self.every = settings["dir"], settings["every"]
        self.health = self.registered = None  # said anew
        self.look()

    # What nestbox hands over.

    def take(self, item):
        """Keeps an item in the folder and acknowledges it at once: it never waits for the
        other side. An item can come twice, always with the same id."""
        try:
            kind = item["kind"]
            os.stat(self.folder)  # a server that is not there gets nothing
            if kind == "state":
                self.note("states.log", item["id"], item["reply_to"], item["state"], item.get("reason", "-"), item.get("source_msg_id", "-"))
            elif kind == "event":
                self.note("events.log", item["id"], item["event"]["code"], item["event"]["state"], item["text"])
            else:
                keep(self.path("out", item["id"] + ".json"), item)
        except OSError as e:
            self.say("ack", item["id"], outcome="later", reason="the shared folder cannot be written: %s" % e.strerror)
            return
        self.say("ack", item["id"], outcome="done")
        self.look()

    def note(self, log, ident, *words):
        """Adds a line to a log, once for each item."""
        name = self.path(log)
        if os.path.exists(name):
            with open(name, encoding="utf-8") as f:
                if any(line.startswith(ident + " ") for line in f):
                    return
        with open(name, "a", encoding="utf-8") as f:
            f.write(" ".join((ident,) + words).replace("\n", " ") + "\n")

    # What the other side wrote into the folder.

    def path(self, *parts):
        return os.path.join(self.folder, *parts)

    def files(self, folder):
        try:
            return sorted(n for n in os.listdir(self.path(folder)) if n.endswith(".json"))
        except OSError:
            return []

    def look(self):
        """Looks at the folder. What nestbox does not take now is still there at the next look."""
        there = os.path.isdir(self.folder)
        self.stands(("ok", "carries messages by %s" % self.folder) if there else ("problem", "the shared folder %s is not there" % self.folder))
        self.register()
        self.progress()
        self.bring_in()

    def stands(self, health):
        if health != self.health:
            self.health = health
            self.say("health", self.new(), state=health[0], message=health[1])

    def register(self):
        """Registers the people when their list changed: it is always the whole list."""
        people = read(self.path("people.json"))
        if not isinstance(people, list) or people == self.registered:
            return

        def then(error):
            if error:
                self.registered = None  # at the next look again

        self.registered = people
        self.ask("targets", then, scheme="person", targets=people)

    def progress(self):
        """Says how far the messages have come: delivered once the folder has them, then what
        the other side wrote."""
        for name in self.files("out"):
            told = self.path("out", name + ".delivered")
            if not os.path.exists(told):
                self.once(told, "progress", lambda _, told=told: keep(told, True), message_id=name[:-5], state="delivered")
        for name in self.files("progress"):
            p, file = read(self.path("progress", name)), self.path("progress", name)
            if isinstance(p, dict):
                said = {"note": p["note"]} if p.get("note") else {}
                self.once(file, "progress", lambda _, file=file: os.remove(file), message_id=name[:-5], state=p.get("state", ""), **said)

    def bring_in(self):
        """Writes the people's messages into the inbox."""
        for name in self.files("in"):
            m = read(self.path("in", name))
            if isinstance(m, dict):
                self.send(name, m)

    def send(self, name, m):
        fields = {k: m[k] for k in ("sender", "title", "text", "to", "reply_to") if m.get(k)}
        fields.update({"from": "person:%s" % m.get("from", ""), "source_msg_id": m.get("id") or name})
        file = self.path("in", name)

        def then(error):
            # A folder that is not there, or was not chosen: the message is written again
            # without it, so that none is lost.
            if error and m.get("to") and not m.get("reply_to") and error["code"] in ("not_allowed", "target_unknown"):
                text = "(Sent to the folder %s, which it cannot go to.)\n%s" % (m["to"], m.get("text", ""))
                self.send(name, dict(m, to=None, text=text))
                return
            if error:
                print("%s was refused: %s" % (name, error["message"]), file=sys.stderr, flush=True)
            os.makedirs(self.path("in", "done"), exist_ok=True)
            os.replace(file, self.path("in", "done", name))

        self.once(file, "send", then, **fields)

    def once(self, file, kind, then, **fields):
        """Makes the request that a file is about, unless one waits for its answer. One that
        can succeed later is made again at the next look."""
        if any(getattr(t, "file", None) == file for t in self.asked.values()):
            return

        def answered(error):
            if not (error and error.get("retry")):
                then(error)

        answered.file = file
        self.ask(kind, answered, **fields)


def read(name):
    """The JSON of a file; None when it is not there or is not whole yet."""
    try:
        with open(name, encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return None


def keep(name, data):
    """Writes a file whole or not at all."""
    os.makedirs(os.path.dirname(name), exist_ok=True)
    with open(name + ".new", "w", encoding="utf-8") as f:
        json.dump(data, f)
    os.replace(name + ".new", name)


def main():
    lines = queue.Queue()

    def listen():
        for line in sys.stdin:
            lines.put(line)
        lines.put(None)  # nestbox has closed the channel

    threading.Thread(target=listen, daemon=True).start()
    relay = Relay(sys.stdout)
    while True:
        try:
            line = lines.get(timeout=relay.every)
        except queue.Empty:
            relay.look()
            continue
        if line is None or not relay.hear(json.loads(line)):
            return 0


if __name__ == "__main__":
    sys.exit(main())
