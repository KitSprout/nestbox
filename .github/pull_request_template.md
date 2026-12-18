## What and why

<!-- What changes, and why, in plain words. Link the issue if there is one. -->

## Checks run

- [ ] `cd tools/gate && go run . auto` (or `go run . all`) passed
- [ ] `cd tools/gate && go run . all --linux`, when the change reaches Linux-only code, the system services or the build
- [ ] `cd tools/livecheck && go test ./...`, when `tools/livecheck/` changed
- [ ] `python3 tests/site/test_site.py`, and the site built and opened in both languages, when `site/` changed
- [ ] `sh tests/release/test-release.sh` and `sh tests/release/test-install.sh`, when `scripts/` changed

## Documents

- [ ] A changed declaration (setting, event, operation, tool, command, limit): the reference documents in `docs/` regenerated (see `CONTRIBUTING.md`) and their diff reviewed
- [ ] `README.md` and `README.zh-TW.md`, and the page's two locale files, changed together, or not reached by the change

## For the release notes

- [ ] What a user notices, in one line under Added, Changed, Fixed, Removed or Security, or "none"

## Public text

- [ ] `tools/check-public.sh` and `tools/check-public.sh --commits origin/main..HEAD` pass; no personal data, machine names or private references in the patch or the commit messages
