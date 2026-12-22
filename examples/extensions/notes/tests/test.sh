#!/bin/sh
# Tests of notes.sh as a program of its own, without nestbox:
#
#   sh tests/test.sh
set -eu

notes=$(cd "$(dirname "$0")/.." && pwd)/src/notes.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failed=0

# check <what> <expected exit code> <expected output, a pattern> <words...>
check() {
  what=$1 want=$2 pattern=$3
  shift 3
  code=0
  out=$("$notes" "$@" 2>&1) || code=$?
  # shellcheck disable=SC2254 # the pattern is meant as one
  case $code:$out in
  $want:$pattern) echo "ok   $what" ;;
  *)
    echo "FAIL $what: exit $code, \"$out\""
    failed=1
    ;;
  esac
}

export NESTBOX_EXT_SET_DIR="$tmp/notes"
check "no notes yet" 0 '' list
check "add, as nestbox starts it" 0 'Added venue.' add --title venue -- 'call Dana'
check "add, as typed by hand" 0 'Added [0-9]*-[0-9]*.' add 'buy paper'
check "show" 0 'call Dana' show venue
check "a note's text may look like an option" 0 'Added dashes.' add --title dashes -- '--title'
check "list: name, size and time apart by tabs" 0 "*venue	10	20[0-9][0-9]-*T*Z*" list
check "a title that is taken" 1 '*already a note named "venue"' add --title venue x
check "a name that is not there" 1 '*no note named "none"*' show none
check "a name outside the folder" 2 '*cannot be a note*' show ../venue
check "a title of two lines" 2 '*one line*' add --title 'a
b' x
check "an option it does not have" 2 '*unknown option*' list --all
check "no command" 2 '*usage:*'

# Without the setting the notes are in ~/notes, the manifest's default.
unset NESTBOX_EXT_SET_DIR
HOME=$tmp/home
export HOME
check "without the setting" 0 'Added one.' add --title one x
[ -f "$tmp/home/notes/one.txt" ] || { echo "FAIL the default folder"; failed=1; }

# The document names every command, option, argument and setting of the
# manifest.
root=$(cd "$(dirname "$0")/.." && pwd)
names=$(sed -n -e 's/.*"name": "\([^"]*\)".*/\1/p' -e 's/.*"key": "\([^"]*\)".*/\1/p' "$root/nestbox-extension.json")
[ -n "$names" ] || { echo "FAIL no name was read from the manifest"; failed=1; }
for name in $names; do
  grep -q -e "^# $name\$" -e "^### \`nestbox notes $name[ \`]" -e "^| \`<$name>\` |" -e "^| \`--$name[ \`]" -e "^| \`$name\` |" \
    "$root/docs/commands.md" || { echo "FAIL docs/commands.md does not name $name"; failed=1; }
done

exit $failed
