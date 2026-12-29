<!-- Title: Nestbox vX.Y.Z. The release workflow sets it. Fill in a copy of this text and give it to scripts/release.sh with --notes. Delete every comment, and every change section left empty; the script refuses a file that still holds a comment or a placeholder. -->

Released YYYY-MM-DD.

Nestbox keeps Claude Code Remote Control running for your folders on macOS and on Linux with systemd.

<!-- One or two sentences: what this release brings, and whether a user must do anything (then "Read Upgrading first"). -->

## Added
<!-- New commands, options, settings keys, events and tools. -->

## Changed
<!-- Changes to existing behaviour or output that need no action. -->

## Fixed
<!-- What went wrong before, in the user's terms. -->

## Removed
<!-- What no longer exists, and what to use instead. -->

## Security
<!-- Changes to what is protected, in either direction: who is affected and whether an action is needed. -->

## Upgrading
<!-- Always. "Nothing to do beyond the update." is valid. -->

A host in the default update mode takes this release at its next daily check. To take it now, run `nestbox update run`.

## Known limits
<!-- What this release does not do or guarantee, said plainly; carried forward while still true; no plans. -->

## Install

    curl -fsSL https://kitsprout.github.io/nestbox/install.sh | sh

Run it in a terminal. To install by hand, see [Installing by hand](https://github.com/KitSprout/nestbox/blob/vX.Y.Z/docs/development.md#installing-by-hand).

## Checksums and signature

`SHA256SUMS` holds the SHA-256 of each `nestbox_X.Y.Z_<os>_<arch>` file of this release and of `release.json`, which says
from which versions a host can update to it; `SHA256SUMS.sig` is its signature with the release key. The installer checks the file it
downloads against `SHA256SUMS`, and Nestbox checks the signature and the hash itself before every update.

To check a downloaded file by hand:

    awk '$2 == "nestbox_X.Y.Z_<os>_<arch>"' SHA256SUMS     # must print the same hash as the next line
    shasum -a 256 nestbox_X.Y.Z_<os>_<arch>                # or sha256sum

To check the signature by hand, with Go installed, against the public keys built into the release's own commit:

    git clone --branch vX.Y.Z https://github.com/KitSprout/nestbox.git
    cd nestbox/go
    go run ./cmd/nestbox-release verify --version X.Y.Z --sums /path/to/SHA256SUMS --sig /path/to/SHA256SUMS.sig

**Full diff**: https://github.com/KitSprout/nestbox/compare/vPREVIOUS...vX.Y.Z
