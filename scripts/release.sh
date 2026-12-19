#!/bin/sh
# Starts a release:
#
#   release.sh [--dry-run] [--notes <file>] <X.Y.Z>
#
# It checks that the version is a bare X.Y.Z, reads the full hash of main's
# newest commit on origin (git ls-remote, so a stale local copy does not
# matter), and starts the release workflow with gh:
#
#   gh workflow run release.yml --repo <origin's owner/name> -f version=X.Y.Z -f commit=<hash> [-F 'notes=@<file>']
#
# --notes gives the release's text, .github/release-notes-template.md filled
# in, which release-notes.sh checks first. Without it the release has a one-line note.
#
# The workflow checks the version floor and the commit, builds, signs,
# drafts, uploads, publishes and updates the page; this script builds and
# publishes nothing itself. The same can be done on the Actions page by
# running the release workflow with the version and the commit. gh must be
# logged in with the right to run workflows. --dry-run prints the gh command
# instead of running it.
set -eu
start=$(pwd)
case $0 in */*) here=${0%/*} ;; *) here=. ;; esac
root=$(cd "$here/.." && pwd)
cd "$root"

fail() {
	echo "release.sh: $*" >&2
	exit 1
}

usage="usage: release.sh [--dry-run] [--notes <file>] <X.Y.Z>"
dry=
notes=
while [ $# -gt 0 ]; do
	case $1 in
	--dry-run) dry=1 ;;
	--notes)
		[ $# -ge 2 ] || fail "$usage"
		case $2 in /*) notes=$2 ;; *) notes=$start/$2 ;; esac
		shift ;;
	*) break ;;
	esac
	shift
done
[ $# = 1 ] || fail "$usage"
ver=$1
printf '%s\n' "$ver" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version must be a bare X.Y.Z, got \"$ver\""

[ -z "$notes" ] || sh scripts/release-notes.sh "$notes"

# The repository is origin's, read from the configuration as written (not
# rewritten by url.<base>.insteadOf).
url=$(git config --get remote.origin.url) || fail "no remote origin"
repo=$(printf '%s\n' "$url" | sed -n -e 's|^https://github\.com/\([^/]*/[^/]*\)$|\1|p' -e 's|^git@github\.com:\([^/]*/[^/]*\)$|\1|p' -e 's|^ssh://git@github\.com/\([^/]*/[^/]*\)$|\1|p')
repo=${repo%.git}
[ -n "$repo" ] || fail "origin ($url) is not a github.com repository"

commit=$(git ls-remote origin refs/heads/main | awk '$2 == "refs/heads/main" { print $1 }')
printf '%s\n' "$commit" | grep -Eq '^[0-9a-f]{40}$' || fail "cannot read origin's main"

if [ -n "$dry" ]; then
	echo "gh workflow run release.yml --repo $repo -f version=$ver -f commit=$commit${notes:+ -F 'notes=@$notes'}"
	exit 0
fi
gh workflow run release.yml --repo "$repo" -f "version=$ver" -f "commit=$commit" ${notes:+-F "notes=@$notes"}
echo "release.sh: started the release workflow for $ver at $commit in $repo (see the Actions page)" >&2
