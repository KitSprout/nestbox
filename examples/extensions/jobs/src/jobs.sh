#!/bin/sh
# Runs one of your scripts because a conversation asked for it, and answers
# with how it ended. nestbox starts it once for each message sent to the
# extension, with the message in NESTBOX_EXT_ITEM_ variables; the text is the
# name of a script in the folder NESTBOX_EXT_SET_DIR.
#
# nestbox can start it a second time for the same message: after an error, at
# the end of its time, or when nestbox was restarted meanwhile. So it notes
# the message by its id before it starts the script, and keeps the answer: a
# second time sends the answer again and never starts the script again.
set -eu

dir=${NESTBOX_EXT_SET_DIR:?no folder with scripts}
id=${NESTBOX_EXT_ITEM_ID:?no message; nestbox starts this program}
name=${NESTBOX_EXT_ITEM_TEXT-}
kept=${NESTBOX_EXT_DATA:?no folder to keep answers in}/$id

# answer <id of its own> sends standard input as the reply. An answer with the
# same id is taken once, however often it is sent, so each kind of answer has
# an id of its own. The exit code of nestbox is the program's: with 7 nestbox
# starts it again later.
answer() {
  code=0
  nestbox api send --reply-to "$id" --source-msg-id "$1" --text - >/dev/null || code=$?
  exit "$code"
}

if [ -f "$kept/answer" ]; then
  answer "$id" <"$kept/answer"
fi

case $name in
'' | .* | */*) script= ;;
*) script=$dir/$name ;;
esac
if [ ! -f "$script" ] || [ ! -x "$script" ]; then
  {
    echo "Nothing was started: a message is the name of one script in $dir and nothing else. The scripts there:"
    for f in "$dir"/*; do
      if [ -f "$f" ] && [ -x "$f" ]; then basename "$f"; fi
    done | grep . || echo "none; each has to be a file that can be run"
  } | answer "$id-none"
  exit
fi

if ! mkdir "$kept" 2>/dev/null; then
  [ -d "$kept" ] || { echo "error: cannot write to $NESTBOX_EXT_DATA" >&2; exit 1; }
  # Its answer has another id, so that the result still comes if the script
  # is running after all.
  echo "$name was started before and has given no result: it was cut off, or it is still running. It is not started again; what it printed is in $kept/output." |
    answer "$id-again"
  exit
fi

# At the end of its time nestbox asks this program and the script to end. The
# trap keeps this one waiting for the script, which can then clean up, and
# there is still an answer.
trap : TERM
begun=$(date +%s)
code=0
(cd "$dir" && exec "./$name") >"$kept/output" 2>&1 </dev/null || code=$?
{
  echo "$name ended with exit code $code after $(($(date +%s) - begun)) seconds. All it printed is in $kept/output; the end of it:"
  tail -n 20 "$kept/output" | tail -c 1000
} >"$kept/answer.new"
mv "$kept/answer.new" "$kept/answer"

# What was kept for messages of more than a month ago goes.
find "$NESTBOX_EXT_DATA" -name 'msg-*' -prune -mtime +30 -exec rm -rf {} + || :

answer "$id" <"$kept/answer"
