#!/bin/sh
# Publishes a release's files in the release workflow:
#
#   release-publish.sh X.Y.Z <commit> <folder>
#
# GH_REPO names the repository (owner/name); gh's token must be able to
# write releases. A draft of the tag vX.Y.Z left by a failed run is reused
# (its target set to <commit>, every asset replaced and any other removed);
# otherwise a draft is created with the target <commit>. The six files of
# <folder> (the four binaries, SHA256SUMS, SHA256SUMS.sig) are uploaded, the
# release is published and marked latest, and the published tag is checked
# to point at <commit>. A published release of that tag is never touched.
set -eu

files="nestbox-darwin-amd64 nestbox-darwin-arm64 nestbox-linux-amd64 nestbox-linux-arm64 SHA256SUMS SHA256SUMS.sig"

fail() {
	echo "release-publish.sh: $*" >&2
	exit 1
}

[ $# = 3 ] || fail "usage: release-publish.sh X.Y.Z <commit> <folder>"
ver=$1
commit=$2
dir=$3
tag=v$ver
printf '%s\n' "$ver" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version must be a bare X.Y.Z, got \"$ver\""
printf '%s\n' "$commit" | grep -Eq '^[0-9a-f]{40}$' || fail "the commit must be a full 40-character hash, got \"$commit\""
[ -n "${GH_REPO:-}" ] || fail "GH_REPO is not set"
paths=
for f in $files; do
	[ -f "$dir/$f" ] || fail "$dir/$f is missing"
	paths="$paths $dir/$f"
done

if draft=$(gh release view "$tag" --json isDraft --jq .isDraft 2>/dev/null); then
	[ "$draft" = true ] || fail "$tag is already published; publish the next version instead"
	echo "release-publish.sh: reusing the draft of $tag left by an earlier run" >&2
	gh release edit "$tag" --target "$commit"
	for a in $(gh release view "$tag" --json assets --jq '.assets[].name'); do
		case " $files " in *" $a "*) ;; *) gh release delete-asset "$tag" "$a" --yes ;; esac
	done
else
	gh release create "$tag" --draft --target "$commit" --title "nestbox $tag" --notes "nestbox $tag, built by the release workflow from $commit."
fi
# shellcheck disable=SC2086 # the paths hold no spaces (a temporary folder and fixed names)
gh release upload "$tag" $paths --clobber
gh release edit "$tag" --draft=false --latest

got=$(gh api "repos/$GH_REPO/git/ref/tags/$tag" --jq .object.sha) || fail "cannot read the published tag $tag"
if [ "$got" != "$commit" ]; then
	echo "release-publish.sh: ERROR: the published tag $tag points at $got, which does not point at the built commit $commit." >&2
	echo "release-publish.sh: delete this release on GitHub and publish the next version." >&2
	exit 1
fi
echo "release-publish.sh: published $tag at $commit" >&2
