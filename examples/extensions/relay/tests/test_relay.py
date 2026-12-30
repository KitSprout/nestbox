"""Tests of relay.py as a program of its own, with a stand-in for nestbox that
keeps what it is given:

    python3 tests/test_relay.py
"""

import json
import os
import subprocess
import sys
import tempfile
import unittest

RELAY = os.path.join(os.path.dirname(os.path.abspath(__file__)), "..", "src", "relay.py")

STANDIN = """#!/bin/sh
# Keeps each call as one line of JSON: its words and standard input.
input=$(cat)
code=0
[ -f "$STANDIN/code" ] && code=$(cat "$STANDIN/code")
python3 -c 'import json,sys; print(json.dumps({"args": sys.argv[1:-1], "input": sys.argv[-1]}))' "$@" "$input" >>"$STANDIN/calls"
if printf %s "$input" | grep -q '"to": "gone"'; then exit 3; fi
exit "$code"
"""


class Relay(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        t = self.tmp.name
        self.dir = os.path.join(t, "server")
        os.makedirs(os.path.join(t, "bin"))
        os.makedirs(self.dir)
        with open(os.path.join(t, "bin", "nestbox"), "w") as f:
            f.write(STANDIN)
        os.chmod(os.path.join(t, "bin", "nestbox"), 0o755)
        self.env = dict(os.environ, STANDIN=t, PATH=os.path.join(t, "bin") + os.pathsep + os.environ["PATH"],
                        NESTBOX_EXT_SET_DIR=self.dir, NESTBOX_EXT_NAME="relay",
                        NESTBOX_EXT_DATA=os.path.join(t, "data"))

    def tearDown(self):
        self.tmp.cleanup()

    def run_relay(self, *args, stdin=""):
        return subprocess.run([sys.executable, RELAY, *args], input=stdin, text=True, env=self.env,
                              capture_output=True, check=False)

    def calls(self):
        try:
            with open(os.path.join(self.tmp.name, "calls")) as f:
                return [json.loads(line) for line in f]
        except FileNotFoundError:
            return []

    def write(self, name, data):
        p = os.path.join(self.dir, name)
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w") as f:
            json.dump(data, f)

    def test_an_item_is_kept_at_once_and_a_state_is_noted(self):
        item = {"schema": 1, "id": "msg-1", "kind": "message", "title": "Monday", "text": "lunch?", "to": "person:amy/docs", "from": "box/notes/1"}
        r = self.run_relay("take", stdin=json.dumps(item))
        self.assertEqual(r.returncode, 0, r.stderr)
        with open(os.path.join(self.dir, "out", "msg-1.json")) as f:
            kept = json.load(f)
        self.assertEqual((kept["to"], kept["title"]), ("person:amy/docs", "Monday"))
        state = {"schema": 1, "id": "msg-2", "kind": "state", "reply_to": "msg-9", "state": "read", "source_msg_id": "srv-9"}
        self.assertEqual(self.run_relay("take", stdin=json.dumps(state)).returncode, 0)
        with open(os.path.join(self.dir, "states.log")) as f:
            self.assertEqual(f.read(), "msg-9 read srv-9\n")
        self.assertEqual(self.calls(), [])

    def test_a_folder_that_cannot_be_written_has_the_item_handed_over_later(self):
        os.rmdir(self.dir)
        with open(self.dir, "w") as f:
            f.write("not a folder")
        r = self.run_relay("take", stdin=json.dumps({"id": "msg-1", "kind": "message", "text": "x"}))
        self.assertEqual(r.returncode, 7)

    def test_the_service_registers_reports_and_brings_messages_in(self):
        people = {"people": [{"name": "amy", "title": "Amy"}, {"name": "bob"}]}
        self.write("people.json", people)
        self.write("out/msg-1.json", {"id": "msg-1"})
        self.write("progress/msg-1.json", {"state": "read", "note": "on her phone"})
        self.write("in/1.json", {"person": {"name": "amy", "device": "laptop"}, "title": "Hello", "text": "hi", "to": "notes", "id": "srv-1"})
        self.write("in/2.json", {"person": {"name": "bob"}, "text": "where?", "to": "gone", "id": "srv-2"})
        r = self.run_relay("serve", "--once")
        self.assertEqual(r.returncode, 0, r.stderr)
        calls = self.calls()
        self.assertEqual(calls[0]["args"], ["api", "people"])
        self.assertEqual(json.loads(calls[0]["input"]), people)
        self.assertEqual(calls[1]["args"], ["api", "progress", "--id", "msg-1", "--state", "delivered"])
        self.assertEqual(calls[2]["args"], ["api", "progress", "--id", "msg-1", "--state", "read", "--note", "on her phone"])
        sent = [json.loads(c["input"]) for c in calls[3:]]
        self.assertEqual(sent[0], {"person": {"name": "amy", "device": "laptop"}, "title": "Hello", "text": "hi", "to": "notes", "id": "srv-1"})
        # A folder that is not there: written again without it, with a line saying so.
        self.assertEqual(sent[1]["to"], "gone")
        self.assertNotIn("to", sent[2])
        self.assertTrue(sent[2]["text"].startswith("(Sent to the folder gone, which is not there.)\n"))
        self.assertEqual(sorted(os.listdir(os.path.join(self.dir, "in", "done"))), ["1.json", "2.json"])
        # Nothing changed: the second look registers nobody and reports nothing again.
        self.assertEqual(self.run_relay("serve", "--once").returncode, 0)
        self.assertEqual(len(self.calls()), len(calls))

    def test_a_message_the_inbox_cannot_take_now_waits_for_the_next_look(self):
        with open(os.path.join(self.tmp.name, "code"), "w") as f:
            f.write("7")
        self.write("in/1.json", {"person": {"name": "amy"}, "text": "hi"})
        self.assertEqual(self.run_relay("serve", "--once").returncode, 0)
        self.assertTrue(os.path.exists(os.path.join(self.dir, "in", "1.json")))


if __name__ == "__main__":
    unittest.main()
