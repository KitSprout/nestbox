"""Tests of relay.py as a program of its own, with a stand-in for nestbox at the other end
of its channel:

    python3 tests/test_relay.py
"""

import json
import os
import queue
import subprocess
import sys
import tempfile
import threading
import unittest

RELAY = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src", "relay.py")


class Relay(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = os.path.join(self.tmp.name, "server")
        os.makedirs(self.dir)
        self.write("people.json", [{"name": "amy", "title": "Amy"}, {"name": "bob"}])

    def start(self, every=30):
        """Starts it and opens the channel; gives what it says after its hello."""
        self.p = subprocess.Popen([sys.executable, RELAY], stdin=subprocess.PIPE, stdout=subprocess.PIPE, text=True)
        self.addCleanup(self.end)
        self.said = queue.Queue()
        threading.Thread(target=lambda: [self.said.put(json.loads(line)) for line in self.p.stdout], daemon=True).start()
        self.every = every
        return self.hello()

    def end(self):
        self.p.stdin.close()  # as when nestbox closes the channel
        self.assertEqual(self.p.wait(timeout=20), 0)
        self.p.stdout.close()

    def hello(self):
        self.tell("hello", "h-1", nestbox="0.5.0", window=4, config=self.config())
        e = self.hear("hello")
        self.assertEqual((e["protocol"], e["id"]), (2, "h-1"))

    def config(self, folder=None):
        return {"name": "relay", "choices": {"settings": {"dir": folder or self.dir, "every": self.every}}}

    def tell(self, typ, ident, **fields):
        self.p.stdin.write(json.dumps({"protocol": 2, "type": typ, "id": ident, **fields}) + "\n")
        self.p.stdin.flush()

    def hear(self, kind):
        e = self.said.get(timeout=20)
        self.assertEqual(e["type"], kind, e)
        return e

    def done(self, e, code=None, retry=False):
        self.tell("answer", e["id"], error=code and {"code": code, "message": "as told", "retry": retry})

    def opened(self):
        """What it says first, each time the channel is opened."""
        self.assertEqual(self.hear("health")["state"], "ok")
        e = self.hear("targets")
        self.assertEqual((e["scheme"], [t["name"] for t in e["targets"]]), ("person", ["amy", "bob"]))
        self.done(e)

    def write(self, name, data):
        p = os.path.join(self.dir, name)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w") as f:
            json.dump(data, f)

    def lines(self, name):
        with open(os.path.join(self.dir, name)) as f:
            return f.read().splitlines()

    def test_an_item_of_each_kind_is_kept_once_and_acknowledged(self):
        self.start()
        self.opened()
        self.tell("item", "msg-1", kind="message", created_at="2026-12-31T09:00:00Z", title="Monday", text="lunch?", to="person:amy")
        self.assertEqual(self.hear("ack")["outcome"], "done")
        e = self.hear("progress")
        self.assertEqual((e["message_id"], e["state"]), ("msg-1", "delivered"))
        self.done(e)
        with open(os.path.join(self.dir, "out", "msg-1.json")) as f:
            kept = json.load(f)
        self.assertEqual((kept["to"], kept["title"]), ("person:amy", "Monday"))
        for _ in range(2):  # each can come twice
            self.tell("item", "msg-2", kind="state", created_at="2026-12-31T09:00:00Z", reply_to="msg-9", state="read", source_msg_id="srv-9")
            self.assertEqual(self.hear("ack")["id"], "msg-2")
            self.tell("item", "msg-3", kind="event", created_at="2026-12-31T09:00:00Z", text="studio, folder docs: Not online.",
                      event={"id": "evt-1", "code": "folder_down", "state": "open"})
            self.assertEqual(self.hear("ack")["id"], "msg-3")
        self.assertEqual(self.lines("states.log"), ["msg-2 msg-9 read - srv-9"])
        self.assertEqual(self.lines("events.log"), ["msg-3 folder_down open studio, folder docs: Not online."])

    def test_without_the_folder_an_item_is_to_come_later(self):
        self.start()
        self.opened()
        missing = os.path.join(self.tmp.name, "none")
        self.tell("notice", "n-1", what="config_changed", config=self.config(missing))
        e = self.hear("health")
        self.assertEqual((e["state"], e["message"]), ("problem", "the shared folder %s is not there" % missing))
        self.tell("item", "msg-1", kind="message", created_at="2026-12-31T09:00:00Z", text="x", to="person:amy")
        e = self.hear("ack")
        self.assertEqual(e["outcome"], "later")
        self.assertIn("cannot be written", e["reason"])
        self.assertFalse(os.path.exists(missing))

    def test_what_the_other_side_writes_goes_into_the_inbox_and_none_is_lost(self):
        self.write("in/1.json", {"from": "amy", "sender": {"title": "Amy", "device": "laptop"}, "title": "Hello", "text": "hi", "to": "notes", "id": "srv-1"})
        self.write("in/2.json", {"from": "bob", "text": "where?", "to": "gone", "id": "srv-2"})
        self.write("progress/msg-1.json", {"state": "read", "note": "on her phone"})
        self.start()
        self.opened()
        e = self.hear("progress")
        self.assertEqual((e["message_id"], e["state"], e["note"]), ("msg-1", "read", "on her phone"))
        self.done(e)
        one, two = self.hear("send"), self.hear("send")
        self.assertEqual({k: v for k, v in one.items() if k not in ("protocol", "type", "id")},
                         {"from": "person:amy", "sender": {"title": "Amy", "device": "laptop"}, "title": "Hello", "text": "hi", "to": "notes", "source_msg_id": "srv-1"})
        self.done(one)
        # A folder that is not there: written again without it, with a line saying so.
        self.assertEqual(two["to"], "gone")
        self.done(two, "not_allowed")
        two = self.hear("send")
        self.assertNotIn("to", two)
        self.assertTrue(two["text"].startswith("(Sent to the folder gone, which it cannot go to.)\n"))
        self.assertEqual(two["source_msg_id"], "srv-2")
        self.done(two)
        # Opened anew it registers its people again and says nothing twice.
        self.hello()
        self.opened()
        self.assertEqual(sorted(os.listdir(os.path.join(self.dir, "in", "done"))), ["1.json", "2.json"])
        self.assertEqual(os.listdir(os.path.join(self.dir, "progress")), [])

    def test_what_nestbox_cannot_take_now_or_did_not_answer_comes_again(self):
        self.write("in/1.json", {"from": "amy", "text": "hi", "id": "srv-1"})
        self.start(every=0.1)
        self.opened()
        self.done(self.hear("send"), "rate", retry=True)
        self.hear("send")  # at the next look; nestbox starts anew and does not answer
        self.hello()
        self.opened()
        self.done(self.hear("send"))
        self.tell("notice", "n-2", what="stopping")
        self.assertEqual(self.p.wait(timeout=20), 0)
        self.assertTrue(os.path.exists(os.path.join(self.dir, "in", "done", "1.json")))


if __name__ == "__main__":
    unittest.main()
