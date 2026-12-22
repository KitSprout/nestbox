#!/bin/sh
# Keeps each note as a text file in one folder. nestbox starts this script
# with the command as its first word and gives the settings, arguments and
# options in variables that start with NESTBOX_EXT_, so it reads no options
# itself. It exits with 0 when done, 2 for a name or title it cannot take
# and 1 on another error, whose reason goes to standard error.
set -eu

dir=$NESTBOX_EXT_SET_DIR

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

case $1 in
list)
  # One line for each note, its values apart by a tab, in the order of the
  # columns in the manifest.
  for f in "$dir"/*.txt; do
    [ -f "$f" ] || continue
    size=$(wc -c <"$f") || fail "the note \"$(basename "$f" .txt)\" cannot be read"
    printf '%s\t%s\t%s\n' "$(basename "$f" .txt)" "$((size))" "$(modified "$f")"
  done
  ;;
show)
  f=$(file "$NESTBOX_EXT_ARG_NAME")
  [ -f "$f" ] || fail "no note named \"$NESTBOX_EXT_ARG_NAME\"; run 'nestbox $NESTBOX_EXT_NAME list' to list them"
  cat "$f"
  ;;
add)
  # Without --title the note is named by the time; --title '' is no name.
  title=${NESTBOX_EXT_ARG_TITLE-$(date +%Y%m%d-%H%M%S)}
  case $title in
  *[[:cntrl:]]*) fail "a note's name is one line without tabs" 2 ;;
  esac
  f=$(file "$title")
  [ ! -e "$f" ] && [ ! -L "$f" ] || fail "there is already a note named \"$title\""
  mkdir -p "$dir"
  printf '%s\n' "$NESTBOX_EXT_ARG_TEXT" >"$f"
  printf 'Added %s.\n' "$title"
  ;;
*) fail "unknown command \"$1\"" ;;
esac
