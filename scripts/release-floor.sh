#!/bin/sh
# The release workflow's version floor:
#
#   release-floor.sh X.Y.Z <tags-file> <releases-file>
#
# <tags-file> lists the repository's tag names, one per line; <releases-file>
# lists its releases, drafts included, one "<tag> <draft: true|false>" per
# line (the workflow reads both with gh api, whose token sees drafts). It
# exits 0 only when X.Y.Z is greater than the version of every vX.Y.Z tag and
# every release, so deleting a release does not lower the floor. A draft
# whose tag is vX.Y.Z itself (left by a failed run) does not count, so a
# re-run goes through.
set -eu

fail() {
	echo "release-floor.sh: $*" >&2
	exit 1
}

[ $# = 3 ] || fail "usage: release-floor.sh X.Y.Z <tags-file> <releases-file>"
ver=$1
bare='^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$'
printf '%s\n' "$ver" | grep -Eq "$bare" || fail "the version must be a bare X.Y.Z, got \"$ver\""
[ -r "$2" ] || fail "cannot read $2"
[ -r "$3" ] || fail "cannot read $3"

floor=$({
	awk '{ print $1 }' "$2"
	awk -v self="v$ver" '!($1 == self && $2 == "true") { print $1 }' "$3"
} | sed -n 's/^v\([0-9][0-9.]*\)$/\1/p' | grep -E "$bare" | sort -t. -k1,1n -k2,2n -k3,3n | tail -n 1)

if [ -n "$floor" ]; then
	awk -v a="$ver" -v b="$floor" 'BEGIN {
		split(a, x, "."); split(b, y, ".")
		for (i = 1; i <= 3; i++) { if (x[i] + 0 > y[i] + 0) exit 0; if (x[i] + 0 < y[i] + 0) exit 1 }
		exit 1 }' || fail "version $ver is not greater than the newest released version $floor"
fi
echo "release-floor.sh: $ver is above every released version${floor:+ (newest $floor)}" >&2
