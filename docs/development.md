# Development

How to build and check Nestbox from source, how the repository is laid out, and how releases are made. For using
Nestbox, see the [README](../README.md).

## Installing by hand

1. From the [latest release](https://github.com/KitSprout/nestbox/releases/latest), download
   `nestbox_<version>_<os>_<arch>` for this host (`darwin_arm64`, `darwin_amd64`, `linux_arm64` or `linux_amd64`) and
   `SHA256SUMS`.
2. Check the binary: `awk '$2 == "nestbox_<version>_<os>_<arch>"' SHA256SUMS` must print the same hash as
   `shasum -a 256 nestbox_<version>_<os>_<arch>` (or `sha256sum`).
3. `chmod +x nestbox_<version>_<os>_<arch>`. On macOS, a file downloaded with a browser carries a quarantine mark that
   Gatekeeper refuses for an unsigned binary: remove it with `xattr -d com.apple.quarantine nestbox_<version>_<os>_<arch>`.
4. Run `./nestbox_<version>_<os>_<arch> install` once, in a real terminal. The downloaded file may be deleted afterwards.

## Building and checking

Requirements: Go (the version `go/go.mod` names); for the Linux run of the checks, Docker.

    cd go && go build -o ../build/nestbox .     # the program
    cd tools/gate && go run . all              # every check on the whole tree
    cd tools/gate && go run . auto             # every check, with only the tests the change selects
    cd tools/gate && go run . all --linux      # the same again in a Linux container

The gate is the judge of a change: it exits 0 only when every step passed (build and vet for both systems, import
layers, no real-time calls outside the clock package, the declarations and the documents generated from them, log
and public-text rules, the tests). Its steps are described in [tools/gate/README.md](../tools/gate/README.md).

The reference documents in `docs/` (commands, settings, events, tools, JSON, operations, limits) are generated from the
program's declarations, and the product page's reference pages are made from them; change the declaration, then
regenerate:

    cd go && NESTBOX_WRITE_DOCS=1 go test -count=1 ./internal/app -run TestTheReferenceDocumentsAreCurrent

`docs/json.md` is what other programs rely on: each query's `JSON` names the type of its answer, whose fields carry a
`doc` tag each. A listed field keeps its name, type and meaning while the answer's `schema` stays the same; a change
that breaks one raises that number (`Schema` in the command's declaration). The integration layer holds every command's
real answer to the document.

A module's reply keeps its members' names, and the warden makes the public answer of it, once for every reader: the command
line prints that answer, and `run/status.json` is one. A field of an answer that is named otherwise than the reply's member has the
tag `as`, a word that differs the tag `words`, and a member only the text uses `doc:"-"`; `Verbose` in the declaration
lists the fields that come only with `--verbose`, and `Answer` makes the value where more differs (`go/internal/decl/form.go`
describes the tags). `Command.Public` lays the answer out: every field of the level asked for, an empty text as null.

A command's declaration holds its one-sentence `Help`, which `--help` prints, and what only the documents and the page
show: a description of each example and, where the sentence is not enough, `Details`. An example whose `Output` names a
file of the everyday commands' expected outputs is shown on the page with that output; the file must begin with the
example's own command line, or the test above fails. A settings key's declaration holds `Doc`, `Details` and `Example`
in the same way; what the key takes is written from its type and its checks.

## Expected outputs

`go/internal/app/testdata/everyday/` holds the expected output of each everyday command, one command line and its
output per file, as a person sees it at a terminal (escape codes left out, a typed answer after its question). Tests
in several packages compare what the program prints with these files byte for byte, after putting back the values a
test cannot fix (a temporary home, a drawn change id). They are written by hand: when a command's output changes on
purpose, change its file in the same commit, and regenerate the documents when `docs/commands.md` shows it.

`go/internal/app/testdata/views/` holds the expected output of the views of one item (`status -v`, `changes show`,
`inbox read`, `blocked read`, `backup`, `login`) and of `help all`, as the integration layer's command capture writes
them: the command line, the output with standard error's lines marked `2>`, and the exit code; temporary paths are
`<home>`, drawn ids `<id>` and times `<time>`. To rewrite them from a run, then review the diff:

    cd go && NESTBOX_INTEGRATION=1 NESTBOX_WRITE_VIEWS=1 go test -count=1 ./internal/app/integration \
      -run TestEveryDeclaredCommandFormIsRunAndItsOutputKeepsTheRulesOfAllOutputs

`go/internal/app/testdata/answers/` holds, for each query whose `--json` answer is laid out, a made-up reply
of its module and the answers made of it, by default and with `--verbose`, and the text. To write the answers after a change, then
review the diff:

    cd go && NESTBOX_WRITE_ANSWERS=1 go test -count=1 ./internal/app -run TestEveryQuerysAnswer

## Stored data

A form of stored data that another version of Nestbox finds is declared once, with its number (`decl.Format`): the database, the
settings files and a few more. What only adds to it leaves the number, and the warden makes it at its start. What changes or
removes something raises the number and comes with a converter (`decl.Converter`), declared by the module that owns it and run
only by a switch of versions: `nestbox switch backup` saves the data first, `nestbox switch convert` converts it.
A settings key that gets another name, or whose values are written in another way, needs no converter of its own: it is a
line of `formerKeys` in `go/internal/settings/former.go`, by which the settings files, their copies and the stored changes
are converted.

`go/internal/app/testdata/releases/` holds what a test of this needs. `keeps.txt` names every table, column and file that a
conversion leaves as it is; the test fails for one that neither it nor a converter names. A folder `<version>/data/` is the whole
data location of a stopped host as that version left it, made with made-up names; the test finds it by itself. `plugin.json` beside
it holds what the plugin of that version sends, as sessions go on doing that were open during an update.

`declared.json` holds what that version declared, written by itself: its settings keys, the forms of its answers with their
numbers, its stored formats, operations, events and tools. The test compares it with what the program declares now and names
what is gone or changed and carried over by nothing: a key without its line in `former.go`, a field that went while the
number of its answer stayed, a format raised without a converter, a code whose events stay in the data, a tool without its
line in `coredecl.FormerTools`, a key whose default changed. What went on purpose is a line of `changed.txt` with the
reason. For a new release both are made in its own source, `changed.txt` without a line:

    cd go && RELEASES_WRITE_DECLARED=<version> go test -count=1 ./internal/app -run TestWriteWhatAReleaseDeclared

## Messages between the keeper and the warden

The keeper is replaced rarely, so a warden meets the keeper of an earlier version: message types and fields are only added, and
a refusal carries a code of `go/internal/ipc/refusals.go`, since nothing may decide by its text. `go/internal/ipc/testdata/messages/`
holds one of each message. After something was added, write them anew and review the diff, which then only adds:

    cd go && NESTBOX_WRITE_SAMPLES=1 go test -count=1 ./internal/ipc -run TestTheMessagesKeepTheirForm

A service whose launch spec has a channel (`"channel": "stdio"`) gets lines of the warden's by `channel_in` on its standard
input, and what it writes on its standard output goes to the warden by `channel_out`, a whole line at a time;
`go/internal/keeper/channel` says in which order, how much is kept while no warden is there, and how a line that could not be
passed on whole is told. The warden says with `channel_taken` how many lines it has dealt with, and of
a run that goes on no more than `ExtChannelWindow` are on their way without that word: a program that writes without pause waits,
and nothing else does. The lines before the word of a run's end go at once, since they are no more than is kept.

What crosses between nestbox and an extension keeps its form in the same way. `go/internal/manifest/testdata/manifests/`
holds manifests of the interface that is served, one for each capability, and in `1/` some of the one before, from which
nestbox still reads what the user agreed to;
`go/internal/manifest/envelope/testdata/envelopes/` a sample of every envelope, and `examples/envelopes/` the same files
for the authors of extensions. They change only by what is added to the contract. The envelopes are written with:

    cd go && NESTBOX_WRITE_SAMPLES=1 go test -count=1 ./internal/manifest/envelope -run TestTheEnvelopesKeepTheirForm

A module does not ask the keeper for the Remote Control server of a folder. It asks `Core.Servers()`
(`go/internal/core/serverholder`): its state and process, its launch spec, start, stop, restart, output, whoever holds it. Today the
keeper holds every one; a stand-in in `go/internal/coretest/holder.go` shows what another holder would be asked. What
belongs to the keeper alone, such as a switch of versions, is sent to it, and the gate has the list of who does
([tools/gate/README.md](../tools/gate/README.md)).

## The product page

`site/` builds the product page and its reference pages (commands, events, settings, MCP tools) and the page of the
listed extensions in English and Traditional Chinese with Python 3's standard library:

- `index.html.tmpl` is the page, and `commands.html.tmpl`, `events.html.tmpl`, `settings.html.tmpl`, `mcp.html.tmpl`
  are the references, each for both languages: `{key}` is a text from the locale file, `{svg:name}` puts `drawings/name.svg`
  inline, `{part:name}` the frame the references share from `parts/name.html`, and the names starting with `_` are
  filled in by the build.
- The reference pages hold what `docs/commands.md`, `docs/events.md`, `docs/settings.md` and `docs/mcp.md` hold: `references.py` reads
  the documents, and stops the build at a part of a form it does not know, so change it together with the generator
  (`go/internal/docgen`). `assets/reference.css` and `assets/reference.js`
  (the filter) belong to these pages alone.
- `extensions.html.tmpl` is the page of the listed extensions, made from `go/internal/extform/available.json`, the
  file the program is built with. Each entry leads to the page the extension provides, its `homepage` or else its
  `repository`; the build makes none for it and fetches nothing. With an empty list there is no such page and no link
  to it. `--list <file>` takes another list, as the site's tests do.
- The build copies the documents beside the pages, joins those of the references in `llms-full.txt` and writes `llms.txt`, which
  lists them for a program that reads the site.
- `commands.zh-TW.json`, `events.zh-TW.json`, `settings.zh-TW.json` and `mcp.zh-TW.json` hold the references' Chinese: for each place
  (`changes.expiry/doc`, `backup run/examples/1`) the English (`en`) and its translation (`to`). When the English of a
  place changed or has no translation, the Chinese page shows that sentence in English and the build names the place;
  put the new English into `en` and translate it in `to`. The build also names a place no page uses any more: delete
  it. What the program prints stays English; an event's message has its translation below it.
- The few settings of Claude Code that the references explain are in `go/internal/docgen/claude.go`. The rest is a link
  to Claude Code's documentation.
- `content.json` and `content.zh-TW.json` hold every other sentence and drawing label under the same keys.
  Change the same key in both; what is not built yet is shown only in a line tagged "Planned".
- `drawings/` holds the drawings as SVG source; they take their colours, dark scheme and font from
  `assets/site.css`, so they work only inside the page. `assets/` holds the style sheet, the copy buttons' script and
  the fonts with their licences. The logo, the square mark and two icons are copied from `brand/` at build time.

The build stops when the two locale files differ in keys, a token has no text, a key is used by no page, or a link
from one page of the site to another has no target. `python3 tests/site/test_site.py` tests the build, also in CI. To build and preview, from the repository's root:

    preview_dir=$(mktemp -d) &&
      python3 site/build.py --output "$preview_dir" &&
      python3 -m http.server -b 127.0.0.1 -d "$preview_dir" 8765

then open `http://127.0.0.1:8765/` and `http://127.0.0.1:8765/zh-TW/`, and `commands/`, `events/`, `settings/`,
`mcp/` and `extensions/` under each.

## Layout

- `go/`: the Go source (module `nestbox`) and its tests; `go/cmd/nestbox-release` makes the release signing key,
  signs and verifies releases and writes and checks their `release.json`; `go/cmd/fakeclaude` is the stand-in Claude
  Code used by the tests.
- `scripts/`: `release.sh` (starts a release), the release workflow's steps (`release-floor.sh`, `release-notes.sh`,
  `release-build.sh`, `check-release.sh`, `release-publish.sh`) and `install.sh` (the first-install script).
- `.github/workflows/release.yml`: builds, signs and publishes a release, then updates the product page and
  `install.sh` on GitHub Pages.
- `docs/`: the generated reference documents, this file, `extensions.md`, the guide for writing an extension, and
  `extension-design.md`, the choices around it.
- `examples/extensions/`: extensions to start from, `notes` (a shell script), `sample` (Python with a package), `post-report` (sends the report of the computer, with a small receiver), `jobs` (runs a script when a session sends it a message, and answers) and `relay` (carries messages to people and back, by a service with a channel and a shared folder).
- `site/`: the product page and its reference pages.
- `brand/`: the logo in its light, dark and scheme-following forms, the square mark and the web icons, used by the
  READMEs and the product page.
- `tools/`: the development gate (`tools/gate/`), the public-text guard (`check-public.sh`) and, run by hand, a live
  check on a Mac (`tools/livecheck/`), a comparison of the program's speed with an earlier version (`tools/perf/`) and
  a page about how Nestbox does on this host (`tools/report/`).
- `tests/release/`: script tests of the release tooling and of `install.sh`.
- `tests/site/`: tests of the site's build.

## Branches

`main` is the reviewed line; it holds no binaries. Each version is gathered on its own branch, `feat/<version>`
(for example `feat/0.2.1`), made from `main`: every change is a pull request into it, and the version goes into
`main` by one pull request once it is complete. Releases are built from commits on `main`. Tags `vX.Y.Z` name the
commit on `main` a release was built from; the release workflow creates them. A pull request's branch in this
repository is deleted automatically when the request is merged; a fork's branch follows the fork's own setting.

## Releases

Before a release, compare its speed with the last one on Linux and on a Mac: `cd tools/perf && go run .`
([tools/perf/README.md](../tools/perf/README.md) says how to read the table).

A release is one act by the repository's owner: `scripts/release.sh X.Y.Z` in a clone checks that the version is a
bare `X.Y.Z`, reads the full hash of `main`'s newest commit on GitHub and starts the release workflow with your `gh`
login (`--dry-run` prints the command instead). `--notes <file>` gives the release's text: a filled-in copy of
`.github/release-notes-template.md`, refused while it holds one of the template's comments or placeholders. Without it
the release has a one-line note. The same can be done on the Actions page by running the release workflow with the
version and the commit; the text is one line there, so a release with notes is started with the script.

The workflow checks that the version is greater than every `v*` tag and every release, drafts included, and that the
commit is on `main`; builds the four binaries with the Go version `go/go.mod` names; writes `release.json`, what the
program declares of the release (the oldest version that updates to it with the services running, the oldest whose
data it converts, the forms of the stored files it reads, the executables' names and the lowest Claude Code it runs),
and checks the build against it. Refused there are executables named `nestbox-<os>-<arch>`, since Nestbox 0.4.0 would
take such a release, which does not convert its data; a stored form that an earlier release cannot read, where
`minimum_compatible` lets a host come from that release with its services running (its tag tells what it reads); and a
release to which the data of an earlier one, from 0.4.1 on, has no way: it does not convert that data, and no release
between them leads to it. The workflow then writes `SHA256SUMS`, with a line for each binary and one for `release.json`; signs it with the release
key kept as a secret of the `release` environment and verifies the signature with the public keys built into that
commit; then creates a draft release titled "Nestbox vX.Y.Z", uploads the binaries, `release.json`, `SHA256SUMS` and
`SHA256SUMS.sig`, publishes it as the latest release and checks that the tag points at the commit. Its last job
publishes the product page and `install.sh`.

If the release job fails before publishing, at most a draft is left, which no host sees: fix the problem on `main`
and run the workflow again (it reuses the draft), or delete the draft. If only the page job fails, the release is out
while the page and `install.sh` still serve the previous version: run that job again. If the published tag does not
point at the built commit, the workflow fails: delete that release and publish the next version. Never create a
release by hand on the Releases page.
