#!/bin/sh
# Tests of .github/workflows/rerun-unstarted.yml: its script, taken out of the
# file, runs against a stand-in of gh that gives made answers in the form of
# GitHub's API and notes what it is asked to run again. Needs jq; reaches no
# network.
set -eu
case $0 in */*) me=${0%/*} ;; *) me=. ;; esac
src=$(cd "$me/../.." && pwd)
flow=$src/.github/workflows/rerun-unstarted.yml
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
mkdir "$tmp/bin" "$tmp/answers" "$tmp/runner"

# The script is the last thing of the file, ten columns in.
sed -e '1,/^        run: |$/d' -e 's/^          //' "$flow" >"$tmp/script"
grep -q '^set -eu$' "$tmp/script" || { echo "no script found in $flow" >&2; exit 1; }

cat >"$tmp/bin/gh" <<'EOF'
#!/bin/sh
case "$*" in
"api repos/o/r/actions/runs/70") cat "$ANSWERS/run" ;;
"api repos/o/r/actions/runs/70/attempts/$ATTEMPT/jobs?per_page=100") cat "$ANSWERS/jobs" ;;
"api repos/o/r/actions/workflows/ci.yml/runs?per_page=100") cat "$ANSWERS/runs" ;;
"api --method POST repos/o/r/actions/jobs/"*"/rerun") echo "$4" >>"$ANSWERS/asked" ;;
*) echo "gh stand-in: unexpected: $*" >&2; exit 1 ;;
esac
EOF
chmod +x "$tmp/bin/gh"

# job <id> <conclusion> <system> <runner> <steps> <seconds>: one job, begun at
# a fixed time.
job() {
  jq -nc --argjson id "$1" --arg conclusion "$2" --arg os "$3" --argjson runner "$4" --argjson steps "$5" --argjson s "$6" '
    1800000000 as $t | {id: $id, name: "$(touch pwned)", status: "completed", conclusion: $conclusion, labels: [$os],
      runner_id: $runner, steps: [range($steps) | {number: .}], started_at: ($t | todate), completed_at: ($t + $s | todate)}'
}

# run <number> <attempt> <conclusion> <event> <branch> <repository>
run() {
  jq -nc --argjson n "$1" --argjson a "$2" --arg c "$3" --arg e "$4" --arg b "$5" --argjson r "$6" '
    {id: ($n * 10), run_number: $n, run_attempt: $a, conclusion: (if $c == "" then null else $c end), event: $e,
      head_branch: $b, head_repository: (if $r == 0 then null else {id: $r} end)}'
}

failed=0
# check <what> <attempt> <the job asked for, "" for none> <what it says>: the
# run is in $run, the jobs in $jobs, the workflow's other runs in $others.
check() {
  rm -f "$tmp/answers/asked"
  printf '%s\n' "$run" >"$tmp/answers/run"
  printf '%s\n' "$jobs" | jq -sc '{total_count: length, jobs: .}' >"$tmp/answers/jobs"
  printf '%s\n' "$run" "$others" | jq -sc '{workflow_runs: .}' >"$tmp/answers/runs"
  code=0
  out=$(PATH="$tmp/bin:$PATH" ANSWERS="$tmp/answers" RUNNER_TEMP="$tmp/runner" GH_TOKEN=none REPO=o/r RUN_ID=70 ATTEMPT=$2 \
    bash -e "$tmp/script" 2>&1) || code=$?
  asked=$(cat "$tmp/answers/asked" 2>/dev/null || true)
  want=${3:+repos/o/r/actions/jobs/$3/rerun}
  if [ "$code" = 0 ] && [ "$asked" = "$want" ] && [ "$out" = "To run again: $4" ] && [ ! -e "$tmp/runner/pwned" ]; then
    echo "ok: $1"
  else
    failed=1
    echo "FAILED: $1: exit $code, asked for '$asked', want '$want'; it says: $out"
  fi
}

none='nothing: no macOS job was left without a machine'
passed=$(job 1 success ubuntu-latest 5 10 200)
lost=$(job 2 cancelled macos-latest 0 0 901)
main='7 1 failure push main 3'

# shellcheck disable=SC2086 # the words are the arguments
{
others=''
run=$(run $main) jobs="$passed
$lost"
check "a macOS job that got no machine" 1 2 2
run=$(run 7 2 failure push main 3)
check "the same in the second attempt" 2 2 2
run=$(run 7 3 failure push main 3)
check "the third attempt is the last" 3 "" "nothing: this was the third attempt"
run=$(run 7 2 "" push main 3)
check "a person has run it again meanwhile" 1 "" "nothing: the run has a later attempt"

run=$(run 7 1 success push main 3) jobs=$passed
check "a run that succeeded" 1 "" "nothing: the run succeeded or was cancelled"
run=$(run 7 1 cancelled pull_request topic 3) jobs="$passed
$(job 2 cancelled macos-latest 0 0 120)"
check "a run cancelled while the job waited" 1 "" "nothing: the run succeeded or was cancelled"
jobs="$passed
$lost"
check "a run cancelled after the job was given up" 1 "" "nothing: the run succeeded or was cancelled"

run=$(run $main) jobs="$passed
$(job 2 failure macos-latest 6 10 300)"
check "a macOS job that failed" 1 "" "$none"
jobs="$passed
$(job 2 cancelled macos-latest 6 10 3000)"
check "a macOS job cancelled at its time limit" 1 "" "$none"
jobs="$passed
$(job 2 cancelled macos-latest 0 0 120)"
check "a job cancelled while it waited, in a run that failed" 1 "" "$none"
jobs="$passed
$(job 2 cancelled ubuntu-latest 0 0 901)"
check "a Linux job that got no machine" 1 "" "$none"
jobs="$(job 1 failure ubuntu-latest 5 10 200)
$lost"
check "a Linux job failed beside it: that one stays" 1 2 2
jobs="$lost
$(job 4 cancelled macos-latest 0 0 901)"
check "two without a machine: one at a time" 1 2 2

jobs="$passed
$lost"
run=$(run 7 1 failure pull_request topic 3)
others=$(run 8 1 "" pull_request topic 3)
check "a newer push of the branch runs" 1 "" "nothing: the branch has a newer run"
others="$(run 6 1 success pull_request topic 3)
$(run 8 1 success pull_request other 3)
$(run 9 1 success pull_request topic 4)
$(run 10 1 success push topic 3)
$(run 11 1 success pull_request topic 0)"
check "older runs, and those of another branch, fork or event" 1 2 2
others=''
run=$(run 7 1 failure pull_request '$(touch pwned)' 0)
check "a branch named as a command, of a fork that is gone" 1 2 2
}
[ "$failed" = 0 ] && echo "all passed"
exit "$failed"
