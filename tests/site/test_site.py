#!/usr/bin/env python3
"""Tests of the site's build (site/build.py). Run from anywhere, with the standard library only:

    python3 tests/site/test_site.py

Each test builds the site, some of them from a changed copy, into a temporary folder. A sentence without a current
translation fails nothing: the build shows it in English and names it."""

import json
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
sys.dont_write_bytecode = True
sys.path.insert(0, str(ROOT / "site"))
import build as site  # noqa: E402  the build's own list of pages

REFERENCES = site.REFERENCES
PAGES = [lang + page for lang in ("", "zh-TW/") for page in ("",) + tuple(name + "/" for name in REFERENCES)]


def build(root, out):
    return subprocess.run([sys.executable, "-B", root / "site" / "build.py", "--output", out], capture_output=True, text=True)


def header(page):
    return re.search(r"<header>.*?</header>", page, re.S)[0]


class Built(unittest.TestCase):
    """The site as it is in the repository."""

    @classmethod
    def setUpClass(cls):
        cls.folder = tempfile.TemporaryDirectory()
        cls.addClassCleanup(cls.folder.cleanup)
        out = Path(cls.folder.name) / "site"
        done = build(ROOT, out)
        if done.returncode:
            raise AssertionError(done.stderr)
        print(done.stderr, end="", file=sys.stderr)  # the sentences to translate
        cls.out = out
        cls.pages = {name: (out / name / "index.html").read_text(encoding="utf-8") for name in PAGES}

    def test_every_page_of_a_language_has_the_same_header(self):
        for lang in ("", "zh-TW/"):
            shown = {}
            for name in PAGES:
                if name.startswith("zh-TW/") == bool(lang):
                    top = header(self.pages[name]).replace(' aria-current="page"', "")
                    self.assertRegex(top, r'<a href="[./]+"><img [^>]*nestbox-logo', name)
                    shown[re.sub(r'(href|src)="[^"]*"', r"\1", top)] = name
            self.assertEqual(len(shown), 1, f"headers differ: {sorted(shown.values())}")

    def test_a_reference_marks_itself_in_the_header(self):
        for name in PAGES:
            marked = re.findall(r'<a href="[^"]*?([a-z]+)/" aria-current="page">', header(self.pages[name]))
            page = name.removeprefix("zh-TW/").rstrip("/")
            self.assertEqual(marked, [page] if page else [], name)

    def test_the_plain_text_is_served_beside_the_pages(self):
        whole = (self.out / "llms-full.txt").read_text(encoding="utf-8")
        for name in REFERENCES:
            text = (ROOT / "docs" / f"{name}.md").read_text(encoding="utf-8")
            self.assertEqual((self.out / f"{name}.md").read_text(encoding="utf-8"), text)
            self.assertIn(text.strip(), whole)


    def test_the_mcp_page_shows_each_tool_with_its_confirmation_parameters_and_kinds(self):
        keys = ("mcp-page.confirm-propose", "mcp-page.entry-only", "mcp-page.required", "mcp-page.no-parameters")
        for lang, text in (("", "content.json"), ("zh-TW/", "content.zh-TW.json")):
            held = json.loads((ROOT / "site" / text).read_text(encoding="utf-8"))
            words = [held[key] for key in keys]
            page = self.pages[lang + "mcp/"]
            tools = (ROOT / "docs" / "mcp.md").read_text(encoding="utf-8").count("\n### `")
            self.assertEqual(page.count('<article class="entry"'), tools, lang)
            propose = re.search(r'<article class="entry" id="propose_change".*?</article>', page, re.S)[0]
            for word in words[:3]:
                self.assertIn(word, propose, lang)
            self.assertIn("<code>kind</code>", propose)
            self.assertIn("<dt>blocked_delete</dt>", propose)
            backup = re.search(r'<article class="entry" id="backup_now".*?</article>', page, re.S)[0]
            self.assertIn(words[3], backup, lang)
        self.assertIn("mcp/", (self.out / "index.html").read_text(encoding="utf-8"))


class Translations(unittest.TestCase):
    # A status line that is only a value: its translation says what the value is.
    ONLY_A_VALUE = {"folder_needs_action/status", "session_open_failed/status"}
    KEPT = re.compile(r"`[^`]+`|(?<![\w-])--[a-z][a-z-]*|<[a-z_-]+>")

    def test_what_is_typed_or_filled_in_is_kept(self):
        for name in REFERENCES:
            held = json.loads((ROOT / "site" / f"{name}.zh-TW.json").read_text(encoding="utf-8"))
            for place, text in held.items():
                with self.subTest(file=name, place=place):
                    self.assertEqual(set(text), {"en", "to"})
                    self.assertTrue(text["to"].strip())
                    if place not in self.ONLY_A_VALUE:
                        lost = [w for w in self.KEPT.findall(text["en"]) if w.strip("`") not in text["to"]]
                        self.assertEqual(lost, [])


class Changed(unittest.TestCase):
    """Copies of the site with one thing changed."""

    def setUp(self):
        folder = tempfile.TemporaryDirectory()
        self.addCleanup(folder.cleanup)
        self.root, self.out = Path(folder.name) / "repository", Path(folder.name) / "site"
        for name in ("site", "docs", "brand"):
            shutil.copytree(ROOT / name, self.root / name)

    def change(self, path, old, new):
        path = self.root / path
        text = path.read_text(encoding="utf-8")
        self.assertIn(old, text)
        path.write_text(text.replace(old, new, 1), encoding="utf-8")

    def entry(self, page, name):
        return re.search(rf'<article class="entry" id="{name}".*?</article>', page, re.S)[0]

    def test_a_sentence_whose_translation_is_not_current_is_shown_in_english_and_named(self):
        path = self.root / "site" / "events.zh-TW.json"
        held = json.loads(path.read_text(encoding="utf-8"))
        held["disk_low/doc"]["en"] = "What it said before."
        english = held["folder_missing/status"]["en"]
        translated = held.pop("folder_missing/status")["to"]
        held["gone/doc"] = {"en": "x", "to": "y"}
        path.write_text(json.dumps(held), encoding="utf-8")
        done = build(self.root, self.out)
        self.assertEqual(done.returncode, 0, done.stderr)
        for line in ("the English changed: disk_low/doc", "no translation: folder_missing/status", "not used any more: gone/doc"):
            self.assertIn(f"events.zh-TW.json: {line}\n", done.stderr)
        page = (self.out / "zh-TW" / "events" / "index.html").read_text(encoding="utf-8")
        entry = self.entry(page, "folder_missing")
        self.assertIn(f"<p>{english}</p>", entry)
        self.assertNotIn(f">{translated}</p></dd>", entry)
        self.assertIn('<p class="does">Free disk ', self.entry(page, "disk_low"))

    def test_the_build_stops_at_a_part_of_a_document_it_does_not_know(self):
        self.change("docs/events.md", "- In status: ", "- Seen in: ")
        done = build(self.root, self.out)
        self.assertEqual(done.returncode, 1)
        self.assertIn("a part of no known form", done.stderr)
        self.assertFalse(self.out.exists())

    def test_the_build_stops_at_a_part_of_the_mcp_document_it_does_not_know(self):
        self.change("docs/mcp.md", "- Operation: ", "- Calls: ")
        done = build(self.root, self.out)
        self.assertEqual(done.returncode, 1)
        self.assertIn("a part of no known form", done.stderr)

    def test_the_build_stops_at_a_link_to_nothing(self):
        self.change("site/index.html.tmpl", "commands/#status", "commands/#no-such-command")
        done = build(self.root, self.out)
        self.assertEqual(done.returncode, 1)
        self.assertIn("a link to nothing", done.stderr)


if __name__ == "__main__":
    unittest.main()
