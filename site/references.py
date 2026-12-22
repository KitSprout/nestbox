"""Read the reference documents, docs/commands.md, docs/events.md, docs/settings.md and docs/mcp.md, and the example
extensions' documents, examples/extensions/<name>/docs/commands.md, for the pages made from them.

The program's tests write the first four in one fixed form; the examples' are written by hand in the form of
docs/commands.md. A part this reader does not know is an error, so nothing a document says can be missing from its page
without the build saying so."""

import re

ENTRY = re.compile(r"### `(.+)`")
EXAMPLE = re.compile(r"(?:\A|\n\n)# ([^\n]+)\n\$ (nestbox [^\n]+)")
CELLS = re.compile(r"(?<!\\)\|")
CLAUDE = "Claude Code"
# What leads a tool's table of kinds, and one parameter as the list of a tool's parameters writes it.
TOOL_KINDS = "Each kind takes these fields in `content`; another field is refused."
PARAM = re.compile(r"`([a-z_]+)`( \(required\))?")


def plain(text):
    """A text of the document without the marks Markdown needs."""
    return re.sub(r"\\([<|])", r"\1", text)


def blocks(text):
    """The document's paragraphs, headings, tables, lists and code, each one block, without comments."""
    out, code = [], None
    for part in re.sub(r"<!--.*?-->\n", "", text).strip().split("\n\n"):
        if code is not None:
            code.append(part)
        elif part.startswith("```"):
            code = [part]
        else:
            out.append(part.strip("\n"))
            continue
        if code[-1].rstrip().endswith("\n```"):
            out.append("\n\n".join(code).rstrip())
            code = None
    if code is not None:
        raise ValueError("a code block is not closed")
    return out


def sections(text):
    """(group name, the blocks before its first entry, [(entry heading, its blocks)]) for each group."""
    out = []
    for block in blocks(text)[2:]:  # after the title and the introduction, which the page's own frame text replaces
        entry = ENTRY.fullmatch(block)
        if block.startswith("## "):
            out.append((block[3:], [], []))
        elif entry:
            out[-1][2].append((entry[1], []))
        elif out and out[-1][2]:
            out[-1][2][-1][1].append(block)
        elif out:
            out[-1][1].append(block)
        else:
            raise ValueError(f"a text outside any group: {block[:60]}")
    return out


def table(block, header):
    """A table's rows as lists of cells."""
    rows = [[plain(c.strip()) for c in CELLS.split(line)[1:-1]] for line in block.split("\n")]
    if rows[0] != header:
        raise ValueError(f"a table with the columns {rows[0]}, not {header}")
    return rows[2:]


def code_word(cell):
    return cell[1:-1] if cell else ""


def examples(block):
    """A code block's command lines, each with its description and what it prints."""
    body = block.removeprefix("```console\n").removesuffix("\n```")
    found = list(EXAMPLE.finditer(body))
    if not found or found[0].start() != 0:
        raise ValueError(f"examples of another form: {block[:60]}")
    out = []
    for match, after in zip(found, found[1:] + [None]):
        example = {"line": match[2], "doc": match[1]}
        output = body[match.end():after.start() if after else len(body)].strip("\n")
        if output:
            example["output"] = output
        out.append(example)
    return out


def unknown(heading, block):
    return ValueError(f"{heading}: a part of no known form: {block[:60]}")


def command(synopsis, parts):
    name = re.match(r"nestbox ([a-z-]+(?: [a-z][a-z-]*)*)", synopsis)[1]
    kind = next((i for i, p in enumerate(parts) if p.startswith("Kind: ")), 0)
    if not kind:
        raise ValueError(f"{synopsis}: no help or no kind")
    texts = [plain(p) for p in parts[:kind]]
    out = {"name": name, "synopsis": synopsis, "help": texts[0], "kind": parts[kind][len("Kind: "):-1], "examples": []}
    if texts[1:]:
        out["details"] = texts[1:]
    for part in parts[kind + 1:]:
        if part.startswith("| Argument"):
            out["arguments"] = [{"form": code_word(form), "doc": doc} for form, doc in table(part, ["Argument", "Is"])]
        elif part.startswith("| Option"):
            out["options"] = [{"form": code_word(form), "doc": doc} for form, doc in table(part, ["Option", "Does"])]
        elif part.startswith("```"):
            out["examples"] = examples(part)
        elif part.startswith("A list ") or part.startswith("A list,"):
            out["list"] = part
        else:
            raise unknown(synopsis, part)
    return out


def event(code, parts):
    if len(parts) != 2:
        raise ValueError(f"{code}: {len(parts)} parts, not its meaning and its messages")
    out = {"code": code, "doc": plain(parts[0])}
    for line in parts[1].split("\n"):
        label, _, value = line.removeprefix("- ").partition(": ")
        if label == "Message":
            out.setdefault("messages", []).append(code_word(value))
        elif label == "In status":
            out["status"] = code_word(value)
        elif label != "Module":
            raise unknown(code, line)
    return out


def setting(row, parts):
    key, default, values, scope, confirmation, doc = row
    out = {"key": code_word(key), "default": code_word(default), "values": values, "scope": scope,
           "confirm": confirmation[0], "effect": confirmation[1:] or "now", "doc": doc}
    for part in parts:
        if part.startswith("```"):
            out["examples"] = examples(part)
        elif part.startswith(("|", "- ", "#")):
            raise unknown(out["key"], part)
        else:
            out.setdefault("details", []).append(plain(part))
    return out


def settings(text):
    """The groups of nestbox's keys without the reserved ones, and Claude Code's own settings."""
    groups, claude = [], None
    for name, before, entries in sections(text):
        if name == CLAUDE:
            claude = {"about": before[0].split(" Claude Code's documentation has all of them: ")[0], "settings": [
                {"key": key, "doc": plain(doc), "line": line.removeprefix("```console\n$ ").removesuffix("\n```")}
                for key, (doc, line) in entries]}
            continue
        about, rows = before
        rows = table(rows, ["Key", "Default", "Values", "Scope", "Confirmation", "Meaning"])
        parts = dict(entries)
        left = set(parts) - {code_word(row[0]) for row in rows}
        if left:
            raise ValueError(f"settings described and not listed: {', '.join(sorted(left))}")
        keys = [setting(row, parts.get(code_word(row[0]), [])) for row in rows if " Reserved: " not in row[-1]]
        if keys:
            groups.append({"name": name, "about": about, "settings": keys})
    if claude is None:
        raise ValueError(f"no group {CLAUDE}")
    return groups, claude


def tool(name, parts):
    if not parts or parts[0].startswith("- "):
        raise ValueError(f"{name}: no description")
    out = {"name": name, "doc": plain(parts[0]), "confirm": "", "entry_only": False, "params": []}
    for part in parts[1:]:
        if part.startswith("- "):
            for line in part.split("\n"):
                label, _, value = line.removeprefix("- ").partition(": ")
                if label == "Confirmation":
                    out["confirm"] = value
                elif label == "Where" and value == "entry only":
                    out["entry_only"] = True
                elif label == "Operation":
                    out["op"] = code_word(value)
                elif label == "Parameters":
                    found = PARAM.findall(value)
                    if value != "none" and ", ".join(f"`{n}`{r}" for n, r in found) != value:
                        raise unknown(name, line)
                    out["params"] = [{"name": n, "required": bool(r)} for n, r in found]
                else:
                    raise unknown(name, line)
        elif part == TOOL_KINDS:
            continue
        elif part.startswith("| Kind |"):
            out["kinds"] = [{"kind": code_word(k), "fields": f} for k, f in table(part, ["Kind", "Fields"])]
        else:
            raise unknown(name, part)
    if out["confirm"] not in ("none", "propose", "asks"):
        raise ValueError(f"{name}: no confirmation")
    return out


def mcp(text):
    """The groups of tools, each without a text of its own."""
    groups = []
    for name, before, entries in sections(text):
        if before:
            raise unknown(name, before[0])
        groups.append({"name": name, "mcp": [tool(*e) for e in entries]})
    return groups


def example_folders(examples):
    """The extensions in the folder examples, by name; each has a manifest."""
    return sorted(manifest.parent for manifest in examples.glob("*/nestbox-extension.json"))


def example(folder):
    """An example extension's document: what it is, its settings and its commands."""
    text = (folder / "docs" / "commands.md").read_text(encoding="utf-8")
    title, about = blocks(text)[:2]
    if title != f"# {folder.name}" or about.startswith("#"):
        raise ValueError(f"{folder.name}: the document starts with {title[:60]}, not its name and what it is")
    out, parts = {"name": folder.name, "about": plain(about), "settings": []}, sections(text)
    if len({name for name, *_ in parts}) < len(parts):
        raise ValueError(f"{folder.name}: a section is there twice")
    for name, before, entries in parts:
        if name == "Settings" and len(before) == 1 and not entries:
            out["settings"] = [{"key": code_word(key), "takes": takes, "default": default, "doc": doc}
                               for key, takes, default, doc in table(before[0], ["Setting", "Takes", "Default", "Meaning"])]
        elif name == "Commands" and not before and entries:
            out["examples"] = [command(*e) for e in entries]
        else:
            raise ValueError(f"{folder.name}: a section of no known form: {name}")
    if "examples" not in out:
        raise ValueError(f"{folder.name}: no commands")
    return out


def read(docs, examples):
    """What the four documents in the folder docs hold, and those of the extensions in the folder examples."""
    text = {name: (docs / f"{name}.md").read_text(encoding="utf-8") for name in ("commands", "events", "settings", "mcp")}
    out = {name: [{"name": group, "about": plain(before[0]), name: [read_entry(*e) for e in entries]}
                  for group, before, entries in sections(text[name])]
           for name, read_entry in (("commands", command), ("events", event))}
    out["settings"], out["claude"] = settings(text["settings"])
    out["mcp"] = mcp(text["mcp"])
    out["examples"] = [example(folder) for folder in example_folders(examples)]
    return out
