#!/usr/bin/env python3
"""Build the Nestbox product page and its reference pages, in English and Traditional Chinese.

    python3 site/build.py --output <new or empty directory>

writes index.html and the references commands/, events/, settings/ and mcp/ (English), the same under zh-TW/
(Traditional Chinese), and assets/. The text of each language is in content.json and content.zh-TW.json under the same keys; the
templates and the drawings in drawings/ hold {key} tokens, {svg:name} puts drawings/name.svg inline and {part:name}
parts/name.html. The reference pages are made from docs/commands.md, docs/events.md, docs/settings.md and docs/mcp.md,
which the program's tests write from its declarations. Their Chinese is in commands.zh-TW.json, events.zh-TW.json,
settings.zh-TW.json and mcp.zh-TW.json: each sentence by its place, with the English it was made from. A sentence whose
English changed since, or that has no Chinese, is shown in English, and the build names it. The documents are served
beside the pages as they are, llms-full.txt holds all of them in one, and llms.txt lists them for a program that reads
the site.

The list of extensions (go/internal/extension/available.json, or --list) gives extensions/, the list, and
extensions/<name>/, a page for each entry, made from the manifest and docs/commands.md in the extension's own repository
at its highest version tag, which git fetches (or from the folder <name> under --extensions). What an extension's own
document says is shown in English in both languages. An entry whose files cannot be had or read is named and shown
with what the list holds only; with an empty list there are no such pages and no link to them.
Only the Python standard library is used, and git for an extension's repository."""

import argparse
import html
import json
import os
import posixpath
import re
import shutil
import subprocess
import sys
import tempfile
from html.parser import HTMLParser
from pathlib import Path

import references

SOURCE = Path(__file__).resolve().parent
ROOT = SOURCE.parent
LANGUAGES = (
    # (locale file, output folder, html lang, path to the site's root)
    ("content.json", "", "en", ""),
    ("content.zh-TW.json", "zh-TW", "zh-Hant", "../"),
)
PAGES = (
    # (template, its folder under the language's own)
    ("index.html.tmpl", ""),
    ("commands.html.tmpl", "commands"),
    ("events.html.tmpl", "events"),
    ("settings.html.tmpl", "settings"),
    ("mcp.html.tmpl", "mcp"),
)
REFERENCES = tuple(folder for _, folder in PAGES if folder)
EXTENSIONS = "extensions"  # the folder of the list of extensions and of each one's page
LIST = ROOT / "go" / "internal" / "extension" / "available.json"
MANIFEST = "nestbox-extension.json"
VERSION_TAG = re.compile(r"refs/tags/v(\d+)\.(\d+)\.(\d+)$", re.M)
SITE = "https://kitsprout.github.io/nestbox/"
README = "https://raw.githubusercontent.com/KitSprout/nestbox/main/README.md"
# Claude Code's own documentation, by page language; a setting's anchor there is its name in lower case, dots as hyphens.
CLAUDE_DOCS = {"en": "https://code.claude.com/docs/en/", "zh-Hant": "https://code.claude.com/docs/zh-TW/"}
CLAUDE_PAGES = ("settings-reference", "permissions", "permission-modes", "sandboxing", "hooks", "env-vars")
# Served files: site/assets/ as it is, and the logo and icons from the brand kit.
BRAND_ASSETS = {
    "nestbox-logo.svg": "brand/svg/nestbox-logo.svg",
    "nestbox-mark.svg": "brand/svg/nestbox-mark.svg",
    "favicon.ico": "brand/web/favicon.ico",
    "apple-touch-icon.png": "brand/web/apple-touch-icon.png",
}
TOKEN = re.compile(r"\{(svg:|part:)?([A-Za-z0-9_.-]+)\}")
# A value that starts with full-width punctuation or a space takes no space before it.
NO_SPACE_BEFORE = ("\uff0c", "\u3002", "\uff1b", "\u3001", "\uff1f", " ")

OPTION = re.compile(r"(?<![\w-])(--[a-z][a-z-]*)")
# Parts of a declared text that are more than words: code in backquotes, a command in single quotes, a settings key and
# an option's name.
MARKED = re.compile(r"`([^`]+)`|&#x27;(nestbox [^&]+(?:&lt;[^&]+&gt;[^&]*)*)&#x27;"
                    r"|(?<![\w.-])([a-z]+(?:[._][a-z]+)+)(?![\w/-])|(?<![\w-])(--[a-z][a-z-]*)")


class PageAnchors(HTMLParser):
    def __init__(self):
        super().__init__()
        self.ids = set()
        self.links = set()
        self.others = set()  # links to the site's other pages

    def handle_starttag(self, tag, attrs):
        attributes = dict(attrs)
        anchor = attributes.get("id")
        if anchor:
            if anchor in self.ids:
                raise ValueError(f"duplicate anchor: {anchor}")
            self.ids.add(anchor)
        href = attributes.get("href") or ""
        if tag == "a" and href.startswith("#"):
            self.links.add(href[1:])
        elif tag == "a" and "://" not in href:
            self.others.add(href)


def load_text():
    """The locale files, which hold the same keys."""
    texts = []
    for name, *_ in LANGUAGES:
        text = json.loads((SOURCE / name).read_text(encoding="utf-8"))
        for key, value in text.items():
            if not isinstance(value, str) or '"' in value:
                raise ValueError(f"{name}: {key}: a value is a string without double quotes")
        texts.append(text)
    first = set(texts[0])
    for (name, *_), text in zip(LANGUAGES[1:], texts[1:]):
        if set(text) != first:
            only = sorted(first ^ set(text))
            raise ValueError(f"{LANGUAGES[0][0]} and {name} differ in keys: {', '.join(only)}")
    return texts


class Translation:
    """The sentences of one reference page in another language: {place: {"en": the English it was made from, "to": it}}."""

    def __init__(self, page, folder, lang):
        self.name, self.lang = f"{page}.{folder}.json", lang
        self.held = json.loads((SOURCE / self.name).read_text(encoding="utf-8"))
        self.missing, self.places = [], set()

    def of(self, place, english):
        """The sentence at the place, or None while it has no translation of this very English."""
        self.places.add(place)
        held = self.held.get(place)
        if held and held["en"] == english:
            return held["to"]
        if place not in self.missing:
            self.missing.append(place)
        return None

    def report(self):
        for place in self.missing:
            print(f"{self.name}: {'the English changed' if place in self.held else 'no translation'}: {place}", file=sys.stderr)
        for place in sorted(set(self.held) - self.places):
            print(f"{self.name}: not used any more: {place}", file=sys.stderr)


def render(template, text, fixed, used):
    def inline(kind, name):
        path = SOURCE / ("drawings" if kind == "svg:" else "parts") / (name + (".svg" if kind == "svg:" else ".html"))
        if not path.is_file():
            raise ValueError(f"no file for {kind}{name}")
        return fill(path.read_text(encoding="utf-8").strip())

    def fill(source):
        out, last = [], 0
        for match in TOKEN.finditer(source):
            before = source[last:match.start()]
            kind, key = match.groups()
            if kind:
                value = inline(kind, key)
            elif key in fixed:
                value = fixed[key]
            elif key in text:
                value = text[key]
                used.add(key)
                if value.startswith(NO_SPACE_BEFORE):
                    before = before.rstrip(" ")
            else:
                raise ValueError(f"no text for the token {{{key}}}")
            out.append(before + value)
            last = match.end()
        return "".join(out) + source[last:]

    page = fill(template)
    left = re.findall(r"\{[A-Za-z0-9_.:-]+\}", page)
    if left:
        raise ValueError(f"tokens left unfilled: {', '.join(sorted(set(left)))}")
    anchors = PageAnchors()
    anchors.feed(page)
    anchors.close()
    missing = anchors.links - anchors.ids
    if missing:
        raise ValueError(f"missing anchor targets: {', '.join(sorted(missing))}")
    return page, anchors


def check_links(pages, files):
    """Every link from one page of the site to another names a page, or one of the other files served, that exists, and an
    anchor it has."""
    ids = {folder.as_posix(): anchors.ids for folder, _, anchors in pages} | {name + ".md": set() for name in REFERENCES}
    ids |= {name: set() for name in files}
    for folder, _, anchors in pages:
        for href in anchors.others:
            path, _, target = href.partition("#")
            page = posixpath.normpath(posixpath.join(folder.as_posix(), path))
            if page not in ids or target and target not in ids[page]:
                raise ValueError(f"{folder.as_posix()}: a link to nothing: {href}")


def escaped(text):
    """Text as HTML; a brace is written so that it is never taken for a token."""
    return html.escape(text).replace("{", "&#123;").replace("}", "&#125;")


def anchor(name):
    return name.replace(" ", "-")


class Reference:
    """One reference page in one language: the entries as declared, marked English where they have no translation, and the
    frame's words around them."""

    def __init__(self, data, page, text, lang, used, translation=None, up="../"):
        self.translation, self.also, self.up = translation, [], up
        self.data, self.page, self.text, self.lang, self.used = data, page, text, lang, used
        self.icon = (SOURCE / "drawings" / "copy-icon.svg").read_text(encoding="utf-8").strip()
        self.commands = {c["name"] for g in data["commands"] for c in g["commands"]}
        self.events = {e["code"] for g in data["events"] for e in g["events"]}
        self.settings = {k["key"] for g in data["settings"] for k in g["settings"]}
        self.own = {c["name"] for x in data.get(EXTENSIONS, []) for c in x[EXTENSIONS]}  # an extension's page: its commands
        self.claude = {c["key"] for c in data["claude"]["settings"]}
        self.entry = None  # the name of the entry being written, which does not link to itself

    def word(self, key):
        self.used.add(key)
        return self.text[key]

    def frame(self, key):
        return f'<span lang="{self.lang}">{self.word(key)}</span>'

    def link(self, page, name, shown):
        if page == self.page and name == self.entry:
            return shown
        return f'<a href="{"" if page == self.page else self.up + page + "/"}#{anchor(name)}">{shown}</a>'

    def code(self, shown):
        """Code words, linked to the entry of the command, event or setting they name."""
        plain = html.unescape(shown)
        if plain.startswith("nestbox "):
            words = plain.split(" ")[1:]
            for n in range(len(words), 0, -1):
                if " ".join(words[:n]) in self.commands:
                    return self.link("commands", " ".join(words[:n]), shown)
            if " ".join(words[:2]) in self.own:
                return self.link(self.page, " ".join(words[:2]), shown)
        if plain in self.settings or plain in self.claude:
            return self.link("settings", plain, shown)
        if plain in self.events:
            return self.link("events", plain, shown)
        return shown

    def prose(self, text):
        """A declared text as HTML; an option's name is never broken over two lines."""
        def mark(match):
            code, command, name, option = match.groups()
            if code:
                return f"<code>{self.code(code)}</code>"
            if command:
                return f"&#x27;{self.code(command)}&#x27;"
            if name:
                return f"<code>{self.code(name)}</code>" if name in self.settings | self.events else name
            return f'<span class="name">{option}</span>'
        return MARKED.sub(mark, escaped(text))

    def told(self, place, english, tag="p", attributes="", also=True):
        """A declared text in an element, in the page's language when it is translated. A translated page's filter finds
        the English words too, except where also is false."""
        shown = self.translation and self.translation.of(place, english)
        if shown and also:
            self.also.append(english)
        lang = f' lang="{self.lang}"' if shown else ""
        return f"<{tag}{attributes}{lang}>{self.prose(shown or english)}</{tag}>"

    def both(self, place, english):
        """What the program prints, with its translation below it."""
        shown = self.translation and self.translation.of(place, english)
        return f"<p>{self.prose(english)}</p>" + (f'<p class="in" lang="{self.lang}">{self.prose(shown)}</p>' if shown else "")

    def head(self, name, shown, tag):
        self.entry, self.also = name, []
        return [f'<article class="entry" id="{anchor(name)}">',
                f'<h3><a href="#{anchor(name)}">{escaped(shown)}</a><span class="kind">{escaped(tag)}</span></h3>']

    def command(self, c):
        out = self.head(c["name"], "nestbox " + c["name"], c["kind"])
        out += [f'<p class="syn">{escaped(c["synopsis"])}</p>', self.told(c["name"] + "/help", c["help"], attributes=' class="does"')]
        out += self.details(c["name"], c)
        if "list" in c:
            out.append(self.told(c["name"] + "/list", c["list"], attributes=' class="more-on"', also=False))
        for part in ("arguments", "options"):
            if part in c:
                rows = "".join(f'<dt>{escaped(o["form"])}</dt>{self.told("/".join((c["name"], part, o["form"])), o["doc"], "dd")}'
                               for o in c[part])
                out.append(f'<h4>{self.frame("commands-page." + part)}</h4><dl class="opts">{rows}</dl>')
        out.append(f'<h4>{self.frame("reference.examples")}</h4>')
        return out + self.examples(c["name"], c)

    def details(self, name, entry):
        return [self.told(f"{name}/details/{n}", p, attributes=' class="more-on"', also=False)
                for n, p in enumerate(entry.get("details", []), 1)]

    def examples(self, name, entry):
        return [self.example(f"{name}/examples/{n}", e) for n, e in enumerate(entry.get("examples", []), 1)]

    def example(self, place, e):
        shown = f'<pre class="out" tabindex="0">{escaped(e["output"])}</pre>' if "output" in e else ""
        return f'<div class="ex">{self.told(place, e["doc"])}{self.line(e["line"])}{shown}</div>'

    def line(self, text):
        """A command line with its copy button."""
        shown = OPTION.sub(r'<span class="name">\1</span>', escaped(text))
        return (f'<div class="cmd"><span>{shown}</span>'
                f'<button type="button" hidden aria-label="{self.word("aria.copy-command")}">{self.icon}</button></div>')

    def extension_settings(self, x):
        """An extension's version and links, how it is added, and its settings."""
        name, rows = x["name"], []
        for k in x["settings"]:
            facts = [self.told("values/" + k["takes"], k["takes"], "span")]
            if k["default"]:
                facts.append(f'{self.frame("extension-page.default")} {self.told("values/" + k["default"], k["default"], "span")}')
            rows.append(f'<dt>{escaped(k["key"])}</dt><dd>{self.told("/".join((name, "settings", k["key"])), k["doc"], "span")}'
                        f'<br><small>{self.word("extension-page.separator").join(facts)}</small></dd>')
        links = [f'{self.word("extension-page.version")} {escaped(x["version"])}',
                 f'<a href="{escaped(x["repository"])}">{self.word("extensions-page.repository")}</a>']
        if x["docs"]:
            links.append(f'<a href="{escaped(x["docs"])}">{self.word("extension-page.docs")}</a>')
        out = [f'<p class="about meta" lang="{self.lang}">{" · ".join(links)}</p>',
               f'<div class="asks">{self.line("nestbox extensions add " + name)}']
        if rows:
            out.append(f'<h3>{self.frame("extension-page.settings")}</h3><dl class="opts">{"".join(rows)}</dl>')
        return out + ["</div>"]

    def event(self, e, kind):
        out = self.head(e["code"], e["code"], kind)
        out.append(self.told(e["code"] + "/doc", e["doc"], attributes=' class="does"'))
        rows = []
        if "messages" in e:
            shown = "".join(self.both(f'{e["code"]}/messages/{n}', m) for n, m in enumerate(e["messages"], 1))
            rows.append(f'<dt>nestbox events{"" if kind == "action" else " --all"}</dt><dd>{shown}</dd>')
        if "status" in e:
            rows.append(f'<dt>nestbox status</dt><dd>{self.both(e["code"] + "/status", e["status"])}</dd>')
        return out + [f'<dl class="opts says">{"".join(rows)}</dl>']

    def tool(self, t):
        self.entry, self.also = t["name"], []
        tags = f'<span class="kind">{self.frame("mcp-page.confirm-" + t["confirm"])}</span>'
        if t["entry_only"]:
            tags += f'<span class="kind only">{self.frame("mcp-page.entry-only")}</span>'
        out = [f'<article class="entry" id="{anchor(t["name"])}">',
               f'<h3><a href="#{anchor(t["name"])}">{escaped(t["name"])}</a>{tags}</h3>',
               self.told(t["name"] + "/doc", t["doc"], attributes=' class="does"')]
        if t["params"]:
            required = f'<span class="req">{self.frame("mcp-page.required")}</span>'
            shown = self.word("mcp-page.separator").join(
                f'<code>{escaped(p["name"])}</code>{required if p["required"] else ""}' for p in t["params"])
            out.append(f'<p class="params">{self.frame("mcp-page.parameters")}{shown}</p>')
        else:
            out.append(f'<p class="params">{self.frame("mcp-page.no-parameters")}</p>')
        if "kinds" in t:
            rows = "".join(f'<dt>{escaped(k["kind"])}</dt>{self.told(t["name"] + "/kinds/" + k["kind"], k["fields"], "dd")}'
                           for k in t["kinds"])
            out.append(f'<p class="sub">{self.frame("mcp-page.kinds")}</p><dl class="opts kinds">{rows}</dl>')
        return out

    def setting(self, k):
        out = self.head(k["key"], k["key"], k["scope"])
        out.append(self.told(k["key"] + "/doc", k["doc"], attributes=' class="does"'))
        out += self.details(k["key"], k)
        # What keys take is worded from their types, so one translation serves every key with the same words.
        rows = [("default", f'<dd><code>{escaped(k["default"])}</code></dd>'),
                ("takes", self.told("values/" + k["values"], k["values"], "dd"))]
        if "examples" in k:  # the others are set by their own commands, as their details say
            rows += [("change", f'<dd>{self.frame("settings-page.confirm-" + k["confirm"])}</dd>'),
                     ("takes-effect", f'<dd>{self.frame("settings-page.effect-" + k["effect"])}</dd>')]
        out.append('<dl class="opts facts">' + "".join(
            f'<dt>{self.frame("settings-page." + t)}</dt>{v}' for t, v in rows) + "</dl>")
        if "examples" in k:
            out.append(f'<h4>{self.frame("reference.examples")}</h4>')
        return out + self.examples(k["key"], k)

    def claude_settings(self):
        """The group of Claude Code's own settings: the important ones in short, the rest as links."""
        docs = CLAUDE_DOCS[self.lang]
        links = " ".join(f'<a href="{docs}{page}">{self.word("claude-docs." + page)}</a>' for page in CLAUDE_PAGES)
        out = [f'<section class="group" id="group-claude-code"><h2>Claude Code</h2>',
               self.told("Claude Code/about", self.data["claude"]["about"], attributes=' class="about"'),
               f'<p class="about docs" lang="{self.lang}">{self.word("claude-settings.more")} {links}</p>']
        for c in self.data["claude"]["settings"]:
            key = c["key"]
            item = self.head(key, key, "Claude Code")
            item.append(self.told(key + "/doc", c["doc"], attributes=' class="does"').removesuffix("</p>") +
                        f' <a href="{docs}settings-reference#{key.lower().replace(".", "-")}" lang="{self.lang}">'
                        f'{self.word("claude-settings.official")}</a></p>')
            out += self.closed(item + [self.line(c["line"])])
        return out + ["</section>"]

    def closed(self, item):
        """An entry's parts, ended, with the English words its filter finds beside the shown ones."""
        if self.also:
            item[0] = item[0].removesuffix(">") + f' data-also="{escaped(" ".join(self.also))}">'
        return item + ["</article>"]

    def render(self):
        """The index of the page's entries and the entries themselves, both by group."""
        index, entries = [], []
        for g in self.data[self.page]:
            name, names = g["name"], []
            self.entry = None
            if self.page == EXTENSIONS:  # the page is the extension's own: its name and what it is stand at its top
                entries.append(f'<section class="group own" id="group-{name}">')
                entries += self.extension_settings(g)
            else:
                entries.append(f'<section class="group" id="group-{name}"><h2>{escaped(name)}</h2>')
                if "about" in g:
                    entries.append(self.told(name + "/about", g["about"], attributes=' class="about"'))
            for item in g[self.page]:
                if self.page in ("commands", EXTENSIONS):
                    item = self.command(item)
                elif self.page == "events":
                    item = self.event(item, name)
                elif self.page == "mcp":
                    item = self.tool(item)
                else:
                    item = self.setting(item)
                entries += self.closed(item)
                names.append(self.entry)
            entries.append("</section>")
            # Under its group a key, or an extension's command, is listed without the group's word, which would push
            # long names over the line.
            word = name + (" " if self.page == EXTENSIONS else ".")
            links = "".join(f'<li><a href="#{anchor(n)}" title="{escaped(n)}">{escaped(n.removeprefix(word))}</a></li>'
                            for n in names)
            top = f'<a class="gn" href="#group-{name}">{escaped(name)}</a>'
            if self.page == EXTENSIONS:
                top = f'<a class="gn" href="../" lang="{self.lang}">← {self.word("extensions-page.heading")}</a>'
            index.append(f'<div class="ig">{top}<ul>{links}</ul></div>')
        if self.page == "settings":
            entries += self.claude_settings()
            links = "".join(f'<li><a href="#{c["key"]}">{c["key"]}</a></li>' for c in self.data["claude"]["settings"])
            index.append(f'<div class="ig"><a class="gn" href="#group-claude-code">Claude Code</a><ul>{links}</ul></div>')
        return "\n".join(index), "\n".join(entries)


def header_links(text, page, home, used, listed):
    """The reference pages, and the extensions when one is listed, as the header of every page lists them, the page itself
    marked."""
    used |= {p + "-page.heading" for p in REFERENCES + (EXTENSIONS,)}
    here = ' aria-current="page"'
    return "".join(f'<a href="{home}{p}/"{here if p == page else ""}>{text[p + "-page.heading"]}</a>'
                   for p in REFERENCES + ((EXTENSIONS,) if listed else ()))


def plain_text(page):
    """The document a reference page is made from."""
    return (ROOT / "docs" / f"{page}.md").read_text(encoding="utf-8")


def listed(path):
    """The entries of the list of extensions, the file the program is built with."""
    held = json.loads(path.read_text(encoding="utf-8"))
    if held.get("format") != 1:
        raise ValueError(f"{path.name}: format {held.get('format')} is not known")
    return [{"name": e["name"], "repository": e["repository"], "brief": e["brief"]} for e in held["extensions"]]


def fetched(entry, into):
    """An extension's files at its highest version tag, the one nestbox extensions add takes, in the folder into."""
    env = os.environ | {"GIT_TERMINAL_PROMPT": "0"}
    tags = subprocess.run(["git", "ls-remote", "--tags", "--refs", entry["repository"]], capture_output=True, text=True,
                          env=env, timeout=60, check=True).stdout
    versions = sorted(tuple(int(n) for n in found.groups()) for found in VERSION_TAG.finditer(tags))
    if not versions:
        raise ValueError("it has no version tag")
    subprocess.run(["git", "-c", "advice.detachedHead=false", "clone", "--quiet", "--depth", "1", "--branch",
                    "v%d.%d.%d" % versions[-1], entry["repository"], str(into)], capture_output=True, env=env, timeout=120, check=True)
    return into


def extension(entry, folder):
    """What an extension's page shows, from the manifest and the document in its folder."""
    manifest = json.loads((folder / MANIFEST).read_text(encoding="utf-8"))
    if manifest.get("name") != entry["name"]:
        raise ValueError(f"its manifest names it {manifest.get('name')}")
    docs = manifest.get("docs", "")
    return entry | references.extension(folder, entry["name"]) | {
        "version": str(manifest["version"]), "docs": docs if re.match(r"https?://", docs) else ""}


def extensions(entries, local):
    """Each entry of the list with what its page shows; an entry whose files cannot be had or read keeps what the list
    holds, and is named."""
    out = []
    with tempfile.TemporaryDirectory() as work:
        for entry in entries:
            try:
                folder = local / entry["name"] if local else fetched(entry, Path(work) / entry["name"])
                out.append(extension(entry, folder))
            except (KeyError, OSError, ValueError, subprocess.SubprocessError) as error:
                print(f"{entry['name']}: shown without its page: {error}", file=sys.stderr)
                out.append(entry)
    return out


def llms_txt(text):
    """The index of the plain-text references, in the llms.txt form: a title, a summary and links with a description."""
    lines = ["# Nestbox", "", "> " + text["llms.summary"], "", "## Reference", ""]
    lines += [f'- [{text[name + "-page.heading"]}]({SITE}{name}.md): {text[name + "-page.description"]}' for name in REFERENCES]
    lines.append(f'- [{text["llms.full"]}]({SITE}llms-full.txt): {text["llms.full-about"]}')
    return "\n".join(lines + ["", "## Project", "", f'- [README]({README}): {text["llms.readme"]}', ""])


def list_page(found, text, lang, icon, used):
    """The list of extensions: its index and one card for each."""
    def word(key):
        used.add(key)
        return text[key]
    index, cards = [], []
    for x in found:
        name, about = escaped(x["name"]), escaped(x["brief"])
        add = (f'<div class="cmd"><span>nestbox extensions add {name}</span>'
               f'<button type="button" hidden aria-label="{word("aria.copy-command")}">{icon}</button></div>')
        links = [f'<a href="{escaped(x["repository"])}" lang="{lang}">{word("extensions-page.repository")}</a>']
        shown = name
        if "version" in x:  # it has a page of its own
            shown = f'<a href="{name}/">{name}</a><small>{escaped(x["version"])}</small>'
            links.insert(0, f'<a href="{name}/" lang="{lang}">{word("extensions-page.commands")}</a>')
            index.append(f'<li><a href="{name}/">{name}</a></li>')
        else:
            index.append(f'<li><a href="#{name}">{name}</a></li>')
        cards.append(f'<li id="{name}"><h2>{shown}</h2><p>{about}</p>{add}<p class="links">{" · ".join(links)}</p></li>')
    return "".join(index), "\n".join(cards)


def build(out, list_file=LIST, local=None):
    data = references.read(ROOT / "docs")
    found = extensions(listed(list_file), local)
    texts = load_text()
    icon = (SOURCE / "drawings" / "copy-icon.svg").read_text(encoding="utf-8").strip()
    pages, used = [], {"llms.summary", "llms.readme", "llms.full", "llms.full-about"}
    # The extensions' pages are made only when one is listed, and their words are kept for then.
    used |= {key for key in texts[0] if key.startswith(("extensions-page.", "extension-page."))} | {"commands-page.arguments"}

    def frame(folder, lang, root, page_folder, marked):
        """The tokens every page fills: where it is, its other language and the header's links."""
        depth = page_folder.count("/") + 1 if page_folder else 0
        other = LANGUAGES[1] if folder == "" else LANGUAGES[0]
        root += "../" * depth
        path = "/".join(p for p in (other[1], page_folder) if p)
        home = "../" * depth or "./"
        return {"_lang": lang, "_root": root, "_other": root + (path + "/" if path else ""), "_other_lang": other[2],
                "_home": home, "_pages": header_links(texts[0 if folder == "" else 1], marked, home, used, found)}

    for template_name, page_folder in PAGES:
        template = (SOURCE / template_name).read_text(encoding="utf-8")
        for (_, folder, lang, root), text in zip(LANGUAGES, texts):
            fixed = frame(folder, lang, root, page_folder, page_folder)
            if page_folder:
                translation = Translation(page_folder, folder, lang) if folder else None
                reference = Reference(data, page_folder, text, lang, used, translation)
                fixed |= {"_page": page_folder + "/", "_text": f"{fixed['_root']}{page_folder}.md"}
                fixed |= {f"_{part}": reference.word(f"{page_folder}-page.{part}")
                          for part in ("title", "description", "heading", "lead")}
                fixed["_index"], fixed["_entries"] = reference.render()
                if translation:
                    translation.report()
            page, anchors = render(template, text, fixed, used)
            pages.append((Path(folder) / page_folder, page, anchors))
    own = [x for x in found if "version" in x]
    if found:
        template = (SOURCE / "extensions.html.tmpl").read_text(encoding="utf-8")
        for (_, folder, lang, root), text in zip(LANGUAGES, texts):
            fixed = frame(folder, lang, root, EXTENSIONS, EXTENSIONS) | {"_page": EXTENSIONS + "/"}
            fixed["_index"], fixed["_cards"] = list_page(found, text, lang, icon, used)
            page, anchors = render(template, text, fixed, used)
            pages.append((Path(folder) / EXTENSIONS, page, anchors))
    template = (SOURCE / "extension.html.tmpl").read_text(encoding="utf-8")
    for x in own:
        page_folder = f"{EXTENSIONS}/{x['name']}"
        for (_, folder, lang, root), text in zip(LANGUAGES, texts):
            fixed = frame(folder, lang, root, page_folder, EXTENSIONS)
            reference = Reference(data | {EXTENSIONS: [x]}, EXTENSIONS, text, lang, used, up="../../")
            fixed |= {"_page": page_folder + "/", "_text": f"{fixed['_root']}{page_folder}.md", "_heading": escaped(x["name"]),
                      "_title": escaped(x["name"]) + text["extension-page.title-after"],
                      "_description": html.escape(x["about"], quote=True).replace("{", "&#123;").replace("}", "&#125;"),
                      "_lead": reference.prose(x["about"])}
            fixed["_index"], fixed["_entries"] = reference.render()
            page, anchors = render(template, text, fixed, used)
            pages.append((Path(folder) / page_folder, page, anchors))
    check_links(pages, {f"{EXTENSIONS}/{x['name']}.md" for x in own})
    unused = set(texts[0]) - used
    if unused:
        raise ValueError(f"keys no page uses: {', '.join(sorted(unused))}")
    out.mkdir(parents=True, exist_ok=True)
    shutil.copytree(SOURCE / "assets", out / "assets")
    for name, path in BRAND_ASSETS.items():
        shutil.copyfile(ROOT / path, out / "assets" / name)
    whole = [plain_text(name) for name in REFERENCES]
    for name, text in zip(REFERENCES, whole):
        (out / f"{name}.md").write_text(text, encoding="utf-8")
    (out / "llms-full.txt").write_text("\n\n".join(text.strip() for text in whole) + "\n", encoding="utf-8")
    (out / "llms.txt").write_text(llms_txt(texts[0]), encoding="utf-8")
    for folder, page, _ in pages:
        (out / folder).mkdir(parents=True, exist_ok=True)
        (out / folder / "index.html").write_text(page, encoding="utf-8")
    for x in own:
        (out / EXTENSIONS / f"{x['name']}.md").write_text(x["text"], encoding="utf-8")


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--output", required=True, type=Path, help="new or empty output directory")
    parser.add_argument("--list", type=Path, default=LIST, help="the list of extensions, in place of the program's own")
    parser.add_argument("--extensions", type=Path, help="a folder that holds each listed extension under its name, "
                        "read in place of its repository")
    args = parser.parse_args()
    out = args.output
    try:
        if out.exists() and (not out.is_dir() or any(out.iterdir())):
            raise ValueError("output must be a new or empty directory")
        build(out, args.list, args.extensions)
    except (KeyError, OSError, ValueError) as error:
        parser.exit(1, f"build: {error}\n")
    print(out.resolve() / "index.html")


if __name__ == "__main__":
    main()
