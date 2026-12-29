#!/bin/sh
# Publishes a release's files in the release workflow:
#
#   release-publish.sh X.Y.Z <commit> <folder> [<notes file>]
#
# GH_REPO names the repository (owner/name); gh's token must be able to
# write releases. A draft of the tag vX.Y.Z left by a failed run is reused
# (its target set to <commit>, its title set, every asset replaced and any
# other removed); otherwise a draft is created with the target <commit>. The
# title is "Nestbox vX.Y.Z". The text is the notes file, which
# release-notes.sh checks, or a one-line note without one. The seven files of
# <folder> (the four binaries, release.json, SHA256SUMS, SHA256SUMS.sig) are
# uploaded, the release is published and marked latest, and the published tag
# is checked to point at <commit>. A published release of that tag is never
# touched.
set -eu

fail() {
	echo "release-publish.sh: $*" >&2
	exit 1
}

[ $# = 3 ] || [ $# = 4 ] || fail "usage: release-publish.sh X.Y.Z <commit> <folder> [<notes file>]"
ver=$1
commit=$2
dir=$3
notes=${4:-}
tag=v$ver
title="Nestbox $tag"
printf '%s\n' "$ver" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version must be a bare X.Y.Z, got \"$ver\""
printf '%s\n' "$commit" | grep -Eq '^[0-9a-f]{40}$' || fail "the commit must be a full 40-character hash, got \"$commit\""
[ -n "${GH_REPO:-}" ] || fail "GH_REPO is not set"
files="nestbox_${ver}_darwin_amd64 nestbox_${ver}_darwin_arm64 nestbox_${ver}_linux_amd64 nestbox_${ver}_linux_arm64 release.json SHA256SUMS SHA256SUMS.sig"
paths=
for f in $files; do
	[ -f "$dir/$f" ] || fail "$dir/$f is missing"
	paths="$paths $dir/$f"
done
if [ -n "$notes" ]; then
	case $0 in */*) here=${0%/*} ;; *) here=. ;; esac
	sh "$here/release-notes.sh" "$notes"
	set -- --notes-file "$notes"
else
	set -- --notes "$title, built by the release workflow from $commit."
fi

if draft=$(gh release view "$tag" --json isDraft --jq .isDraft 2>/dev/null); then
	[ "$draft" = true ] || fail "$tag is already published; publish the next version instead"
	echo "release-publish.sh: reusing the draft of $tag left by an earlier run" >&2
	gh release edit "$tag" --target "$commit" --title "$title" "$@"
	for a in $(gh release view "$tag" --json assets --jq '.assets[].name'); do
		case " $files " in *" $a "*) ;; *) gh release delete-asset "$tag" "$a" --yes ;; esac
	done
else
	gh release create "$tag" --draft --target "$commit" --title "$title" "$@"
fi
# shellcheck disable=SC2086 # the paths hold no spaces (a temporary folder and fixed names)
gh release upload "$tag" $paths --clobber
gh release edit "$tag" --draft=false --latest

# Read again when a read fails: the release is out, and a rerun is refused as
# published already, so one failed read would leave the page and install.sh
# on the version before. RELEASE_TAG_WAIT is the seconds between two reads.
tries=6
until got=$(gh api "repos/$GH_REPO/git/ref/tags/$tag" --jq .object.sha); do
	tries=$((tries - 1))
	[ "$tries" -gt 0 ] || fail "$tag is published, but its tag cannot be read to check it"
	sleep "${RELEASE_TAG_WAIT:-10}"
done
if [ "$got" != "$commit" ]; then
	echo "release-publish.sh: ERROR: the published tag $tag points at $got, which does not point at the built commit $commit." >&2
	echo "release-publish.sh: delete this release on GitHub and publish the next version." >&2
	exit 1
fi
echo "release-publish.sh: published $tag at $commit" >&2
