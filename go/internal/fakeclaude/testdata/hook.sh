#!/bin/sh
# The hook of every session of lines. LINES_OF_TEST names the folder of its session, where
# it logs its event and input; the files of the folder answers say what else it does:
# <Event>.hold makes it wait for <Event>.go, <Event> is what it prints, only for an input
# that holds the text of <Event>.when where that is there, and <Event>.exit is its exit code.
# Run with the word Wait it is a hook that waits to wake its session: it logs nothing, makes
# the file waits.<its process id>, and once it can take the file wake it writes that to
# standard error and ends with 2.
in=$(cat)
if [ "$2" = Wait ]; then
  : > "$LINES_OF_TEST/waits.$$"
  while ! mv "$LINES_OF_TEST/wake" "$LINES_OF_TEST/woke.$$" 2>/dev/null; do
    [ -d "$LINES_OF_TEST" ] || exit 0
    sleep 0.02
  done
  cat "$LINES_OF_TEST/woke.$$" >&2
  exit 2
fi
a="$LINES_OF_TEST/answers/$2"
printf '%s %s\n' "$2" "$in" >> "$LINES_OF_TEST/hooks.log"
: > "$LINES_OF_TEST/calls/$(($(wc -l < "$LINES_OF_TEST/hooks.log")))"
if [ -f "$a.hold" ]; then
  while [ -f "$a.hold" ] && [ ! -f "$a.go" ]; do sleep 0.02; done
fi
if [ -f "$a" ]; then
  if [ ! -f "$a.when" ] || printf '%s' "$in" | grep -qF "$(cat "$a.when")"; then cat "$a"; fi
fi
[ -f "$a.exit" ] && exit "$(cat "$a.exit")"
exit 0
