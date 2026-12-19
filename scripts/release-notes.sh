#!/bin/sh
# Checks the text of a release before it is used:
#
#   release-notes.sh <file>
#
# The file is .github/release-notes-template.md filled in. It is refused when
# it cannot be read, is empty, still holds one of the template's comments or
# placeholders, or is longer than a workflow's input may be.
set -eu

fail() {
	echo "release-notes.sh: $*" >&2
	exit 1
}

[ $# = 1 ] || fail "usage: release-notes.sh <file>"
[ -f "$1" ] && [ -r "$1" ] || fail "cannot read the notes file $1"
grep -q '[^[:space:]]' "$1" || fail "the notes file $1 is empty"
if left=$(grep -nE '<!--|X\.Y\.Z|vPREVIOUS|YYYY-MM-DD' "$1"); then
	fail "the notes are not filled in; left of the template: $(printf '%s\n' "$left" | head -3 | tr '\n' ' ')"
fi
# GitHub takes at most 65535 characters for a workflow's inputs.
[ "$(wc -c <"$1")" -le 60000 ] || fail "the notes file is longer than 60000 bytes"
