#!/bin/sh
# Keeps each note as a text file in one folder:
#
#   notes.sh list
#   notes.sh show [--] <name>
#   notes.sh add [--title <title>] [--] <text>
#
# It is a program of its own and runs without nestbox too. nestbox starts it
# with the same words, and gives the setting dir in NESTBOX_EXT_SET_DIR;
# without it the notes are in ~/notes. It exits with 0 when done, 2 for
# words, a name or a title it cannot take and 1 on another error, whose
# reason goes to standard error.
set -eu

dir=${NESTBOX_EXT_SET_DIR:-$HOME/notes}

fail() {
  printf 'error: %s\n' "$1" >&2
  exit "${2:-1}"
}

# modified prints a file's time as RFC 3339 in UTC: GNU date takes a file
# after -r, the older macOS date only a number of seconds.
modified() {
  date -u -r "$1" +%Y-%m-%dT%H:%M:%SZ 2>/dev/null ||
    date -u -r "$(stat -f %m "$1")" +%Y-%m-%dT%H:%M:%SZ
}

# file prints where the note with a name is kept.
file() {
  case $1 in
  '' | .* | */*) fail "\"$1\" cannot be a note's name: it is empty, starts with a dot or holds a slash" 2 ;;
  esac
  printf '%s/%s.txt' "$dir" "$1"
}

command=${1-}
[ $# -eq 0 ] || shift
title=$(date +%Y%m%d-%H%M%S) # a note without --title is named by the time
while [ $# -gt 0 ]; do
  case $command:$1 in
  add:--title)
    [ $# -ge 2 ] || fail "--title needs a value" 2
    title=$2
    shift 2
    ;;
  *:--)
    shift
    break
    ;;
  *:-*) fail "unknown option \"$1\"" 2 ;;
  *) break ;;
  esac
done

case $command:$# in
list:0)
  # One line for each note, its values apart by a tab, in the order of the
  # columns in the manifest.
  for f in "$dir"/*.txt; do
    [ -f "$f" ] || continue
    size=$(wc -c <"$f") || fail "the note \"$(basename "$f" .txt)\" cannot be read"
    printf '%s\t%s\t%s\n' "$(basename "$f" .txt)" "$((size))" "$(modified "$f")"
  done
  ;;
show:1)
  f=$(file "$1")
  [ -f "$f" ] || fail "no note named \"$1\"; \"list\" shows them"
  cat "$f"
  ;;
add:1)
  case $title in
  *[[:cntrl:]]*) fail "a note's name is one line without tabs" 2 ;;
  esac
  f=$(file "$title")
  [ ! -e "$f" ] && [ ! -L "$f" ] || fail "there is already a note named \"$title\""
  mkdir -p "$dir"
  printf '%s\n' "$1" >"$f"
  printf 'Added %s.\n' "$title"
  ;;
*) fail "usage: notes.sh list | show [--] <name> | add [--title <title>] [--] <text>" 2 ;;
esac
