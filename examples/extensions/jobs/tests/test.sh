#!/bin/sh
# Tests of jobs.sh as a program of its own, with a stand-in for nestbox that
# keeps what it is given:
#
#   sh tests/test.sh
set -eu

jobs=$(cd "$(dirname "$0")/.." && pwd)/src/jobs.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
failed=0

mkdir "$tmp/bin" "$tmp/scripts" "$tmp/scripts/sub" "$tmp/data"
cat >"$tmp/bin/nestbox" <<'END'
#!/bin/sh
echo "$*" >"$STANDIN/words"
cat >"$STANDIN/text"
exit "$(cat "$STANDIN/code" 2>/dev/null || echo 0)"
END
printf '#!/bin/sh\necho run >>"$STANDIN/runs"\necho "built in $(pwd)"\n' >"$tmp/scripts/build"
printf '#!/bin/sh\necho "no space" >&2\nexit 4\n' >"$tmp/scripts/backup"
printf '#!/bin/sh\ni=0\nwhile [ $i -lt 3000 ]; do echo "line $i"; i=$((i + 1)); done\n' >"$tmp/scripts/long"
echo "not a script" >"$tmp/scripts/notes.txt"
chmod +x "$tmp/bin/nestbox" "$tmp/scripts/build" "$tmp/scripts/backup" "$tmp/scripts/long"
printf '#!/bin/sh\necho outside >>"$STANDIN/runs"\n' >"$tmp/outside"
cp "$tmp/outside" "$tmp/scripts/.hidden"
cp "$tmp/outside" "$tmp/scripts/sub/deep"
chmod +x "$tmp/outside" "$tmp/scripts/.hidden" "$tmp/scripts/sub/deep"
printf '#!/bin/sh\nhead -c 5000 /dev/zero | tr "\\0" x\n' >"$tmp/scripts/wide"
printf '#!/bin/sh\nif read -r line; then echo "read $line"; else echo "no input"; fi\n' >"$tmp/scripts/reads"
printf '#!/bin/sh\ntrap "echo cleaned up; exit 9" TERM\ntouch "$STANDIN/up"\nwhile :; do sleep 0.1; done\n' >"$tmp/scripts/slow"
chmod +x "$tmp/scripts/wide" "$tmp/scripts/reads" "$tmp/scripts/slow"

export STANDIN="$tmp" PATH="$tmp/bin:$PATH" NESTBOX_EXT_SET_DIR="$tmp/scripts" NESTBOX_EXT_DATA="$tmp/data"

# check <what> <message id> <text> <expected exit code> <the answer, a pattern>
check() {
  rm -f "$tmp/text" "$tmp/words"
  code=0
  NESTBOX_EXT_ITEM_ID=$2 NESTBOX_EXT_ITEM_TEXT=$3 "$jobs" >"$tmp/out" 2>&1 || code=$?
  text=$(cat "$tmp/text" 2>/dev/null || true)
  # shellcheck disable=SC2254 # the pattern is meant as one
  case $code:$text in
  $4:$5) echo "ok   $1" ;;
  *)
    echo "FAIL $1: exit $code, answered \"$text\", printed \"$(cat "$tmp/out")\""
    failed=1
    ;;
  esac
}

# same <what> <expected> <found>
same() {
  if [ "$2" = "$3" ]; then echo "ok   $1"; else
    echo "FAIL $1: \"$3\", want \"$2\""
    failed=1
  fi
}

check "a script runs in its folder" msg-1 build 0 "build ended with exit code 0 after * seconds.*built in */scripts"
same "the answer names the message" "api send --reply-to msg-1 --source-msg-id msg-1 --text -" "$(cat "$tmp/words")"
check "a script that fails is an answer" msg-2 backup 0 "backup ended with exit code 4 *no space"
check "a long output is cut to its end" msg-3 long 0 "long ended *line 2999"
same "the whole output is kept" 3000 "$(($(wc -l <"$tmp/data/msg-3/output")))"
same "20 lines of it are in the answer" 20 "$(($(grep -c '^line' "$tmp/text")))"
check "a long line is cut" msg-3b wide 0 "wide ended *xxx"
[ "$(wc -c <"$tmp/text")" -lt 1500 ] || { echo "FAIL the answer is longer than what comes into a conversation"; failed=1; }
check "a script has no input" msg-3c reads 0 "*no input" <"$tmp/outside"

check "the same message again gets the same answer" msg-1 build 0 "build ended with exit code 0 *"
same "and the script ran once" run "$(cat "$tmp/runs")"

echo 7 >"$tmp/code"
check "nestbox is away: tried again later" msg-4 build 7 "*"
rm "$tmp/code"
check "then the answer is sent" msg-4 build 0 "build ended with exit code 0 *"
same "and the script ran once for it" "run run" "$(echo $(cat "$tmp/runs"))"

mkdir "$tmp/data/msg-5"
check "one that was cut off is not started again" msg-5 build 0 "build was started before *not started again*"
same "its answer leaves room for the result" "api send --reply-to msg-5 --source-msg-id msg-5-again --text -" "$(cat "$tmp/words")"
same "nothing ran" "run run" "$(echo $(cat "$tmp/runs"))"

for text in none ../outside "$tmp/outside" .hidden sub sub/deep notes.txt 'build now' ''; do
  check "not a script's name: \"$text\"" msg-6 "$text" 0 "Nothing was started: *backup
build
long
reads
slow
wide"
done
same "that answer leaves room for the result" "api send --reply-to msg-6 --source-msg-id msg-6-none --text -" "$(cat "$tmp/words")"
same "nothing ran for those" "run run" "$(echo $(cat "$tmp/runs"))"
NESTBOX_EXT_SET_DIR=$tmp/none
check "a folder that is not there" msg-7 build 0 "*in $tmp/none and nothing else.*none; *"
NESTBOX_EXT_SET_DIR=$tmp/scripts

# As nestbox ends a run whose time is over: SIGTERM to the program and all it
# started, SIGKILL once the program has ended.
rm -f "$tmp/text"
NESTBOX_EXT_ITEM_ID=msg-8 NESTBOX_EXT_ITEM_TEXT=slow \
  perl -e 'setpgrp(0, 0); exec @ARGV' "$jobs" >"$tmp/out" 2>&1 &
group=$!
i=0
while [ ! -e "$tmp/up" ] && [ $i -lt 100 ]; do sleep 0.1; i=$((i + 1)); done
kill -TERM "-$group"
wait "$group" || true
kill -KILL "-$group" 2>/dev/null || true
case $(cat "$tmp/text" 2>/dev/null) in
"slow ended with exit code 9 "*"cleaned up") echo "ok   a script whose time is over cleans up, and is answered for" ;;
*) echo "FAIL a script whose time is over: \"$(cat "$tmp/text" 2>/dev/null)\""; failed=1 ;;
esac

# What was kept goes after a month.
mkdir "$tmp/data/msg-old" "$tmp/data/msg-new"
touch -t 202001010000 "$tmp/data/msg-old"
check "a run that cleans up" msg-9 long 0 "long ended *"
if [ -d "$tmp/data/msg-old" ] || [ ! -d "$tmp/data/msg-new" ]; then echo "FAIL the clean-up"; failed=1; fi

echo >"$tmp/file"
NESTBOX_EXT_DATA=$tmp/file
check "no folder to keep answers in" msg-10 build 1 ""

exit $failed
