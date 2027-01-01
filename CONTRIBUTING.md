# Contributing to Nestbox

English | [繁體中文](CONTRIBUTING.zh-TW.md)

How to propose a change to Nestbox and what a pull request must hold before it is merged. How the repository is laid
out, built and released is in [docs/development.md](docs/development.md); this file refers to it rather than
repeating it.

## Before you start

- **One change per pull request**, on a branch of its own, into the next version's branch `feat/<version>` (for
  example `feat/0.2.1`), which goes into `main` by one pull request when the version is complete. The owner reviews
  and merges; a merge releases nothing.
- **Open an issue first** for a new command, option, setting or change of behaviour, so the form can be agreed before
  the code.
- **A bug report** names `nestbox version`, the operating system, the Claude Code version, the command run, what it
  printed and what was expected. Paste `nestbox status -v` or `nestbox events` where they help, with host names,
  folder names and paths replaced by made-up ones.
- A security problem is not reported in an issue: see [SECURITY.md](SECURITY.md).

## Building and testing

Requirements: Go, the version `go/go.mod` names; Docker for the Linux run.

    cd go && go build -o ../build/nestbox .     # the program
    cd tools/gate && go run . auto              # every check, with only the tests the change selects
    cd tools/gate && go run . all               # every check and every test, the integration layer included
    cd tools/gate && go run . all --no-race     # the same without the tests with race, which GitHub Actions runs
    cd tools/gate && go run . all --linux       # the same again in a Linux container

The gate is the judge of a change: it exits 0 only when every step passed. Its steps (build and vet for macOS and
Linux, import layers, no real-time calls outside the clock package, the declarations, the log calls, the public-text
rules, the tests and their time budgets) are described in [tools/gate/README.md](tools/gate/README.md). Run
`gate auto` while working and `gate all` once before the pull request; run `gate all --linux` too when the change
reaches Linux-only code, the system services or the build.

Other checks, when their part changes:

| Part | Check |
| --- | --- |
| `scripts/` (release and install scripts) | `sh tests/release/test-release.sh` and `sh tests/release/test-install.sh` |
| `site/`, or the form of `docs/commands.md`, `events.md`, `settings.md` or `mcp.md` | `python3 tests/site/test_site.py`; build the site and open both languages, as [docs/development.md](docs/development.md#the-product-page) says |
| how it is found out what a Claude Code version can do (`go/internal/claudecheck`), where a folder's trust is recorded (`go/internal/claudecli/trust.go`, `go/internal/claudetext/trust.go`, `go/internal/fsx/trustkey.go`), or a new Claude Code version | `cd go && NESTBOX_REAL_CLAUDE=<full path of claude> go test -count=1 ./internal/claudecli ./internal/claudecheck -run RealClaude`; several paths are divided by colons; it uses a home of its own and needs no login |
| `tools/livecheck/` | `cd tools/livecheck && go test ./...` |
| `tools/perf/` | `cd tools/perf && go test ./...` |
| `tools/report/` | `cd tools/report && go test ./...` |
| `.github/workflows/rerun-unstarted.yml` | `sh tests/ci/test-rerun.sh` |
| `examples/extensions/` | `sh tests/test.sh` in `notes/` and in `jobs/`; `python3 tests/test_post_report.py` in `post-report/`; `python3 tests/test_relay.py` in `relay/`; `uv run python -m unittest discover tests` in `sample/`, or without uv `python3 -m venv .venv && .venv/bin/python -m pip install -r requirements.txt && .venv/bin/python -m unittest discover tests` |

`tools/livecheck/` is also a live check on a Mac against the real Claude Code and launchd, run by hand; it is not
needed for a pull request. `cd tools/perf && go run .` compares the program's speed with the last release in about a
minute: run it when a change may make a hook or a command slower. `cd tools/report && go run .` writes a page about how
Nestbox does on your host.

### What GitHub Actions runs

On every pull request into `main` or a `feat/<version>` branch and every push to `main`: the gate's `build`, `imports`, `time`, `definitions`,
`logging` and `text` steps, the own tests of the gate, `tools/perf/` and `tools/report/`, and the site build's tests on Linux; the unit tests with race, the integration layer, the
live check's own tests and the example extensions' tests on Linux, and on macOS too for a pull request into `main` and a push to `main`, unless every changed file is a root document (README, CONTRIBUTING,
SECURITY, LICENSE), under `brand/` or `site/`, or the pull request template; and, on Linux under the same condition, the release and install
scripts' tests. The time budgets of the gate's `tests` step are not judged there, since
they are set for a development machine, and the Linux container run is left to the gate. The arguments of the race run
and of the integration layer come from the gate (in `tools/gate`: `go run . goargs race`, `go run . goargs integration`). A macOS job for which GitHub
had no machine is run again by itself, up to three attempts in all. `govulncheck` checks the
program's module every week.

## What a change updates

Update everything the change reaches in the same pull request:

- **Tests.** A change of behaviour comes with the test that shows it. Tests take a clock instead of the real time
  (the gate's `time` step), and a test that starts processes uses the stand-in Claude Code (`go/internal/fakeclaude`,
  `go/cmd/fakeclaude`), never a real one. One test does ask a real one, and is skipped unless you name it: where Claude
  Code records a folder's trust (the table above).
- **The help**, when a command is added, renamed, removed or takes another option. `nestbox help all` and a command's
  own help follow its declaration; written by hand in `go/internal/cli/help.go` are the everyday list, the order of
  `help all` (`allOrder`) and the meanings of the arguments (`argDocs`). `TestTheHelpFollowsEveryDeclaredCommand`, which
  the gate and GitHub Actions run, fails when a command is missing there, has no example, or its form and its options differ.
- **The reference documents** in `docs/` (`commands.md`, `settings.md`, `events.md`, `mcp.md`, `json.md`,
  `operations.md`, `limits.md`) are generated from the program's declarations and are not edited by hand. The product page's reference
  pages are made from the first four. Change the declaration in `go/`, then regenerate them and review the diff:

      cd go && NESTBOX_WRITE_DOCS=1 go test -count=1 ./internal/app -run TestTheReferenceDocumentsAreCurrent

  Without `NESTBOX_WRITE_DOCS=1` the same test fails when the documents and the declarations differ.
- **The expected outputs** in `go/internal/app/testdata/`: `everyday/` is written by hand and changes with the
  command's output; `views/` is rewritten from a run with `NESTBOX_WRITE_VIEWS=1`, and `answers/`, the queries' JSON, with
  `NESTBOX_WRITE_ANSWERS=1`. All are described in
  [docs/development.md](docs/development.md#expected-outputs).
- **The READMEs and the product page.** `README.md` and `README.zh-TW.md` change together, at the same place, with the
  same commands, options and paths; so do the page's `site/content.json` and `site/content.zh-TW.json`. The
  Chinese of the reference pages is in `site/commands.zh-TW.json`, `events.zh-TW.json`, `settings.zh-TW.json` and
  `mcp.zh-TW.json`; the page build names each sentence whose English changed. If you cannot write Chinese, change the
  English and say so in the pull request.
- **`docs/development.md`**, written by hand, when the layout, the build or the release changes.
- **`docs/extensions.md`** and **`docs/extension-design.md`**, written by hand, when what an extension's manifest holds,
  how it runs or how it is published changes.
- **`docs/commands.md` of an example extension**, written by hand, when its commands or settings change.

## Public text

Everything in this repository is public, the commit messages included.

- **English**, but for the Chinese README, this file's Chinese version and the page's Chinese text. What Nestbox prints
  is English on every machine.
- **The current state only.** No roadmap or history; the READMEs name no version. What the page shows before it is
  built is tagged "Planned".
- **Names.** "Nestbox" is the product, `nestbox` the command; commands, options, keys and paths stay in code format,
  untranslated.
- **No internal references, no personal data.** No references to private notes, discussions or reviews; no
  people's names, e-mail addresses, host or machine names, home-folder paths or keys, not even in examples or test
  data (use made-up names and `/Users/you`).

`tools/check-public.sh` guards these rules: it scans every file that would be committed, and with
`--commits origin/main..HEAD` the messages of your commits (the gate's `text` step runs both). An expected hit, such
as the Chinese text of the Chinese files, is listed with its reason in `tools/check-public.allow`. To also catch your
own name or account, put one Perl regular expression per line in `.git/info/check-public-personal`, which is never
committed.

## Commits and pull requests

- A commit's subject is one plain English sentence saying what changes, in the terms of what the program does (for
  example "A failed first probe at start is tried again soon"), without a type prefix or a closing full stop. The
  body, wrapped at about 72 columns, says why when the subject does not. Each commit builds.
- The pull request says what changes and why, which checks ran, which documents were updated, and what the release
  notes should say, as its template asks.
- When an AI assistant wrote or shaped the change, the commits say so with a `Co-Authored-By:` trailer naming it. The
  person who opens the pull request has read and run what it contains, and answers for it.
- Do not set a version anywhere: the release workflow sets it at build time (see
  [Releases](docs/development.md#releases)).
