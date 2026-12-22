"""Tests of the program as one of its own, without nestbox.

    uv run python -m unittest discover tests
"""

import json
import os
import re
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
sys.path.insert(0, str(ROOT / "src"))

import main  # noqa: E402

MANIFEST = json.loads((ROOT / "nestbox-extension.json").read_text())


class Sample(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.home = Path(tmp.name)
        self.dir = self.home / "entries"

    def run_it(self, *words, code=0, **settings):
        """Runs the program with words and gives its output, or its error output when it fails."""
        env = {k: v for k, v in os.environ.items() if not k.startswith("NESTBOX_EXT_")}
        env["HOME"] = str(self.home)
        env.update({"NESTBOX_EXT_SET_" + k.upper(): v for k, v in {"dir": str(self.dir), **settings}.items() if v is not None})
        r = subprocess.run([sys.executable, str(ROOT / "src" / "main.py"), *words], env=env, capture_output=True, text=True)
        self.assertEqual(r.returncode, code, r.stderr)
        return r.stderr if code else r.stdout

    def entries(self, *words, **settings):
        return json.loads(self.run_it("list", *words, **settings))["entries"]

    def add(self, *words, **settings):
        return self.run_it("add", *words, **settings).removeprefix("Added ").removesuffix(".\n")

    def test_an_entry_is_added_listed_shown_and_cleared(self):
        self.assertEqual(self.entries(), [])
        name = self.add("call", "the", "venue")
        self.assertEqual([e["name"] for e in self.entries()], [name])
        self.assertEqual(self.run_it("show", name), "[note]\ncall the venue\n")
        self.assertEqual(self.run_it("show", name, "1"), "[note]\n")
        self.run_it("clear")
        self.assertEqual(self.entries(), [])

    def test_a_hidden_file_and_a_link_to_nothing_are_no_entries(self):
        self.add("x")
        (self.dir / ".kept.txt").write_text("y")
        (self.dir / "gone.txt").symlink_to(self.dir / "nothing")
        self.assertEqual(len(self.entries()), 1)
        self.run_it("clear")
        self.assertTrue((self.dir / ".kept.txt").exists())
        self.assertTrue((self.dir / "gone.txt").is_symlink())

    def test_the_words_as_nestbox_gives_them(self):
        name = self.add("--kind", "todo", "--", "--all", "of", "it", owner="Dana")
        self.assertEqual(self.run_it("show", "--", name, "2"), "[todo] Dana\n--all of it\n")
        self.assertEqual(len(self.entries("--since", "2026-12-01T00:00:00Z", "--all")), 1)

    def test_the_settings_hold(self):
        for text in "abc":
            self.add(text)
        self.assertEqual(len(self.entries(keep="2")), 2)
        self.assertEqual(len(self.entries("--all", keep="2")), 3)
        names = [e["name"] for e in self.entries()]
        self.assertEqual([e["name"] for e in self.entries(sort="oldest")], names[::-1])
        self.assertNotIn("Dana", self.run_it("show", self.add("x", owner="Dana", sign="0")))

    def test_a_wrong_value_is_refused_with_2(self):
        name = self.add("x")
        for lines in "-3", "2.5", "nan", "many":
            self.assertIn("whole number", self.run_it("show", "--", name, lines, code=2))
        self.assertIn("the setting keep must be a whole number", self.run_it("list", code=2, keep="-3"))
        self.assertEqual(len(self.entries("--all", keep="-3")), 1)  # which does not use the setting
        for since in "soon", "9999-12-31T23:59:59-01:00":
            self.assertIn("is not a time", self.run_it("list", "--since", since, code=2))
        self.assertIn("cannot be an entry's name", self.run_it("show", "../x", code=2))
        self.assertIn("nothing to write", self.run_it("add", code=2))
        self.assertIn("no entry named", self.run_it("show", "none", code=1))

    def test_without_settings_the_manifests_defaults_hold(self):
        self.add("x", dir=None)
        self.assertEqual(len(list((self.home / "sample").glob("*.txt"))), 1)
        declared = {}
        for s in MANIFEST["settings"]:
            if not s.get("secret"):
                d = s.get("default", "")
                declared[s["key"]] = str(int(d)) if isinstance(d, bool) else str(d)
        self.assertEqual(main.SETTINGS, declared)

    def test_the_rows_have_the_manifests_columns(self):
        self.add("x")
        columns = next(c for c in MANIFEST["commands"] if c["name"] == "list")["output"]["columns"]
        self.assertEqual(list(self.entries()[0]), [c if isinstance(c, str) else c["field"] for c in columns])

    def test_the_document_has_what_the_manifest_declares(self):
        text = (ROOT / MANIFEST["docs"]).read_text()
        settings, *commands = text.split("\n### `nestbox sample ")
        self.assertEqual(re.findall(r"^\| `([a-z-]+)` \|", settings, re.M), [s["key"] for s in MANIFEST["settings"]])
        self.assertEqual(len(commands), len(MANIFEST["commands"]))
        for shown, c in zip(commands, MANIFEST["commands"]):
            self.assertRegex(shown, rf"^{c['name']}[ `]")
            self.assertIn(f"\nKind: {c['kind']}.\n", shown)
            self.assertEqual(re.findall(r"^\| `(?:<([a-z-]+)>|--([a-z-]+)[^`]*)` \|", shown, re.M),
                             [(a["name"], "") for a in c.get("args", [])] + [("", f["name"]) for f in c.get("flags", [])])


if __name__ == "__main__":
    unittest.main()
