#!/usr/bin/env bash
# check-public.sh: guards the repository's text before it is published.
#
#   tools/check-public.sh [path...]         scan the files that would be committed: the
#                                           tracked ones and the untracked ones git does
#                                           not ignore (all, or under the paths)
#   tools/check-public.sh --commits <range> scan the messages of the commits in a git
#                                           revision range, such as main..HEAD
#   tools/check-public.sh --self-test       check the rules against built-in samples
#
# Every such text file's contents and every path name are matched against the
# rules below. A hit prints "path:line: rule: text" ("path: rule" for a path
# name). tools/check-public.allow lists the hits that are expected, one
# "path-glob rule reason" per line (rule "*" for every rule); an allow line whose
# glob matches a scanned file but suppresses nothing is reported too, so the list
# cannot rot. Exit 0 when nothing is reported, 1 otherwise, 2 on bad usage.
#
# Exact personal strings (names, accounts, addresses) are not written here, where
# they would be published with the script: put one Perl regex per line in
# $CHECK_PUBLIC_PERSONAL, else .git/info/check-public-personal (never tracked).
# A machine's own name of the common forms (initials followed by -mac, a name followed by
# -MacBook) is caught by a generic rule, so no real name is written here either.
set -euo pipefail

read -r -d '' SCAN <<'PERL' || true
use strict; use warnings; use utf8;
binmode STDOUT, ':encoding(UTF-8)';
my ($allowf, $personalf, $whole) = @ARGV;
my %rules = (
  decision => qr/\b(?:D|PL|RL)[0-9]{1,3}\b/,
  code => qr/\b[A-Z]{3}-[A-Z][0-9]{2}\b|\b(?:Task|task) [0-9]+[a-z]?\b|\bT[0-9]{2}-[a-z]\b|\b[SRMICHP][0-9]{1,2}\b|\bC-[0-9]+\b|\bH\.[0-9]\b|(?i:\bledger [0-9]+\b)|(?i:\bfix (?:round|wave|pass)\b)|\bround[0-9]\b|\b(?:spike|stage) [0-9]\b|(?i:\blayer[- _]?[0-9]\b)|\b(?:follow-up|preparation|prep|19\/17) batch\b|\bbatch (?:review|[0-9]+)\b|\brequirement [0-9]{1,2}\b|(?i:\bcarried (?:item|ruling)\b)|(?i:\breview focus\b)|\bcoordinator\b|\brulings? [0-9]+\b|(?i:\bthe brief's\b)|\br-0000[0-9]+\b|#[0-9]+(?:'s)? defect|\bY[0-9]\b|\bre-review\b|task-[0-9]+[a-z]?-review|\bgap-audit\b|\bfix-[0-9]\b|(?i:\bout-of-scope [0-9])|\bNew Breakage\b|\bruling on\b|\blead's ruling\b|(?i:\bthe review's (?:Critical|Important|Minor)\b)|\b(?:Critical|Important|Minor) [0-9]+\b|\bchoice [0-9]+\b|\b[JUNABEFGKLQVWXZ][0-9]{1,2}\b|\bsticky rollback\b|(?i:\brulings? [0-9])|\bMinors? [0-9]|\(New [0-9]+\)|\(Minor\)|(?i:\bfix rounds?\b)|(?i:\bre-reviews?\b)|(?i:\bwhole-branch revie[w]\b)|(?i:\bledger lin[e]\b)|\bassistant-decide[d]\b|\bthe plan'[s] (?:Global Constraints|Test[A-Z])|\bas the plan list[s]\b|\bthe plan'[s]$|\bthe plan'[s] (?:folder_runtime|config\/)|\(the pla[n]: |\bImportant[s]\b|(?i:\btest-speed revie[w]\b)|\bitem [0-9]+ revie[w]\b|\(poin[t] [0-9]+\)|(?i:\brecommendation [0-9])|\bgap audi[t]\b|(?i:\bthe revie[w]'s (?:example|⚠)|\bthe revie[w] reproduced\b)/,
  section => qr/(?i:\b(?:spec|specification|section)\b) ?[0-9]|\b[0-9]{1,2}\.[0-9]{1,2} \([0-9]\)|[(;,] ?(?!0\.)[0-9]{1,2}\.[0-9]{1,2}(?:\.[0-9]{1,2})?[,;)]|(?<![\w.\$\/-])(?<!License )(?:[1-9]|1[0-3])\.[1-9][0-9]?(?![\d.])(?:'s\b|:(?![\d\/])| (?!(?:s|ms|to|or|and|KB|MB|GB|KiB|MiB|seconds?|minutes?|hours?|days?|times|x|of)\b)[a-z\[]|\))|(?:\(|\bof |\bthe |\/\/ ?)(?:[1-9]|1[0-3])\.[1-9][0-9]?(?![\d.])(?=$|,| \()/,
  cjk => qr/[\x{3000}-\x{303f}\x{3400}-\x{9fff}\x{f900}-\x{faff}\x{ff00}-\x{ffef}]/,
  key => qr/sk-ant-(?:oat|api)0[0-9]-[A-Za-z0-9_-]{20,}|ghp_[A-Za-z0-9]{20,}|github_pat_|AKIA[0-9A-Z]{16}|BEGIN [A-Z ]*PRIVATE KEY|xox[bp]-/,
  host => qr/\b(?:192\.168|10\.[0-9]+\.[0-9]+|100\.[0-9]+\.[0-9]+)\.[0-9]+\b|(?i:tailscale)/,
  machine => qr/(?i:\b(?!my-)[a-z]{2,3}-mac\b)|(?i:\b[a-z][a-z0-9]*-macbook(?:-(?:pro|air))?\b)/,
);
my @personal = (qr{/Users/(?!(?:you|Shared|test|USER)\b)[A-Za-z][\w.-]+}, qr/(?i:[\w.+-]+\@gmail\.com)/);
if ($personalf ne '' && open(my $pf, '<:encoding(UTF-8)', $personalf)) {
  while (my $l = <$pf>) { chomp $l; next if $l =~ /^\s*(#|$)/; push @personal, qr/$l/; }
}
my $p = join '|', @personal; $rules{personal} = qr/$p/;
my @order = qw(decision code section cjk personal key host machine);

sub glob_re { my $g = shift; my $r = '';
  while ($g =~ /\G(\*\*\/?|\*|\?|[^*?]+)/gc) { my $t = $1;
    $r .= $t =~ /^\*\*/ ? '(?:.*/)?' . ($t eq '**' ? '.*' : '') : $t eq '*' ? '[^/]*' : $t eq '?' ? '[^/]' : quotemeta $t; }
  qr/^$r$/ }
my @allow;
if (open(my $af, '<:encoding(UTF-8)', $allowf)) { my $n = 0;
  while (my $l = <$af>) { $n++; chomp $l; next if $l =~ /^\s*(#|$)/;
    my ($g, $r, $why) = split ' ', $l, 3;
    if (!defined $why || $why eq '') { print "$allowf:$n: allow line without a reason\n"; $main::bad = 1; next; }
    push @allow, { g => $g, re => glob_re($g), rule => $r, line => $n, matched => 0, used => 0 }; } }

sub allowed { my ($path, $rule) = @_; my $ok = 0;
  for my $a (@allow) { next unless $path =~ $a->{re}; next unless $a->{rule} eq '*' || $a->{rule} eq $rule;
    $a->{used} = 1; $ok = 1; } $ok }

my $bad = $main::bad // 0;
local $/ = "\0";
while (my $path = <STDIN>) { chomp $path; next if $path eq '';
  utf8::decode($path);
  $_->{matched} ||= ($path =~ $_->{re}) for @allow;
  for my $r (@order) { if ($path =~ $rules{$r} && !allowed($path, $r)) { print "$path: $r\n"; $bad = 1; } }
  next unless -f $path && !-l $path; next if -B $path;
  open(my $fh, '<:encoding(UTF-8)', $path) or next;
  local $/ = "\n"; my $n = 0;
  while (my $line = <$fh>) { $n++; chomp $line;
    for my $r (@order) { next unless $line =~ $rules{$r}; next if allowed($path, $r);
      (my $t = $line) =~ s/^\s+//; $t = substr($t, 0, 160) . '…' if length $t > 160;
      print "$path:$n: $r: $t\n"; $bad = 1; } }
  close $fh; }
for my $a (@allow) {
  next if $a->{used}; next unless $a->{matched} || $whole && $a->{g} !~ /^commit-/;
  print "$allowf:$a->{line}: suppresses nothing: $a->{g} $a->{rule}\n"; $bad = 1; }
exit $bad;
PERL

personal_file() {
  if [ -n "${CHECK_PUBLIC_PERSONAL:-}" ]; then printf '%s' "$CHECK_PUBLIC_PERSONAL"; return; fi
  local f; f=$(git rev-parse --git-path info/check-public-personal 2>/dev/null || true)
  if [ -n "$f" ] && [ -f "$f" ]; then printf '%s' "$f"; fi
}

self_test() {
  local d; d=$(mktemp -d); trap 'rm -rf "$d"' RETURN
  # Samples are assembled at run time so this file itself holds no hit.
  local k1="sk-ant-""oat01-""AAAAAAAAAAAAAAAAAAAAAAAA" k2="gh""p_""BBBBBBBBBBBBBBBBBBBBBBBB"
  mkdir -p "$d/a" "$d/T""ask 3"
  {
    echo "decided in D""12 earlier"
    echo "see Ta""sk 7 and S""39"
    echo "as spec"" 3"".8 says; also (2"".5)"
    printf 'han \xe4\xb8\xad here\n'
    echo "home /Use""rs/someone/x"
    echo "token $k1"
    echo "token $k2"
    echo "lan 192.""168.1.20"
    echo "a version (2.1.328), /Users/you/x, a 1.5 s budget, Go 1.27 or later, 2.0 to 3.5 and (License 1.1) are fine"
    echo "the marks of 3"".7's trial"
    echo "one row (4"".5 changes) and (3"".4: a turn)"
    echo "the keys 3"".14 reads"
    echo "as R""uling 14 and the whole-branch rev""iew's m1 say"
    echo "(Mi""nors 4 and 14) and (New"" 2) and (Mi""nor)"
    echo "fix rou""nds 2 and 3, the re-revi""ews' Import""ants"
    echo "test-speed rev""iew, ledger li""ne 244, assistant-dec""ided, the pl""an's list"
    echo "a number at the end (4"".7"
    echo "the write of 2"".5, the 3"".3 order"
    echo "as SUP-""Y04 and ARC-""T10 say"
    echo "the host ab""-mac answers"
    echo "on Someone-Mac""Book-Pro.local"
    echo "my-mac, a mac, imac-1 and macbook are fine"
  } > "$d/a/sample.txt"
  echo "D""12 is allowed here" > "$d/a/allowed.txt"
  echo "nothing to see" > "$d/T""ask 3/x.txt"
  printf 'secret-name here\n' > "$d/a/personal.txt"
  printf 'secret-name\n' > "$d/personal"
  printf 'a/allowed.txt decision expected sample\na/personal.txt host never hits\nz/* cjk matches no file\n' > "$d/allow"
  local out want rc=0
  out=$(cd "$d" && printf '%s\0' "a/sample.txt" "a/allowed.txt" "T""ask 3/x.txt" "a/personal.txt" |
    perl -e "$SCAN" "$d/allow" "$d/personal" 1) || rc=$?
  want="a/sample.txt:1: decision: decided in D""12 earlier
a/sample.txt:2: code: see Ta""sk 7 and S""39
a/sample.txt:3: section: as spec"" 3"".8 says; also (2"".5)
a/sample.txt:4: cjk: han $(printf '\xe4\xb8\xad') here
a/sample.txt:5: personal: home /Use""rs/someone/x
a/sample.txt:6: key: token $k1
a/sample.txt:7: key: token $k2
a/sample.txt:8: host: lan 192.""168.1.20
a/sample.txt:10: section: the marks of 3"".7's trial
a/sample.txt:11: section: one row (4"".5 changes) and (3"".4: a turn)
a/sample.txt:12: section: the keys 3"".14 reads
a/sample.txt:13: code: as R""uling 14 and the whole-branch rev""iew's m1 say
a/sample.txt:14: code: (Mi""nors 4 and 14) and (New"" 2) and (Mi""nor)
a/sample.txt:15: code: fix rou""nds 2 and 3, the re-revi""ews' Import""ants
a/sample.txt:16: code: test-speed rev""iew, ledger li""ne 244, assistant-dec""ided, the pl""an's list
a/sample.txt:17: section: a number at the end (4"".7
a/sample.txt:18: section: the write of 2"".5, the 3"".3 order
a/sample.txt:19: code: as SUP-""Y04 and ARC-""T10 say
a/sample.txt:20: machine: the host ab""-mac answers
a/sample.txt:21: machine: on Someone-Mac""Book-Pro.local
T""ask 3/x.txt: code
a/personal.txt:1: personal: secret-name here
$d/allow:2: suppresses nothing: a/personal.txt host
$d/allow:3: suppresses nothing: z/* cjk"
  if [ "$out" != "$want" ] || [ "$rc" != 1 ]; then
    echo "check-public self-test FAILED (exit $rc)"; diff <(printf '%s\n' "$want") <(printf '%s\n' "$out") || true
    return 1
  fi
  echo "check-public self-test passed"
}

# commits scans the message of each commit in a revision range; a hit is
# reported as "commit-<hash>:line: rule: text". The allow list applies with
# commit-<hash> (the first 12 digits) as the path, for a message already in the
# history that cannot change.
commits() {
  local range=$1 personal d h rc=0 allowf="${CHECK_PUBLIC_ALLOW:-tools/check-public.allow}"
  case $allowf in /*) ;; *) allowf="$PWD/$allowf" ;; esac
  personal=$(personal_file)
  d=$(mktemp -d); trap 'rm -rf "$d"' RETURN
  git rev-list "$range" > "$d/.list" || return 2
  while read -r h; do git log -1 --format=%B "$h" > "$d/commit-${h:0:12}"; done < "$d/.list"
  (cd "$d" && while read -r h; do printf '%s\0' "commit-${h:0:12}"; done < .list |
    perl -e "$SCAN" "$allowf" "$personal" 0) || rc=$?
  return $rc
}

usage="usage: tools/check-public.sh [--self-test | --commits <range> | path...]"
if [ "${1:-}" = "--self-test" ]; then self_test; exit $?; fi
if [ "${1:-}" = "--commits" ]; then
  if [ $# -ne 2 ]; then echo "$usage" >&2; exit 2; fi
  cd "$(git rev-parse --show-toplevel)"
  commits "$2"; exit $?
fi
case "${1:-}" in -*) echo "$usage" >&2; exit 2 ;; esac

root=$(git rev-parse --show-toplevel)
cd "$root"
whole=0; [ $# -eq 0 ] && whole=1
allow="${CHECK_PUBLIC_ALLOW:-tools/check-public.allow}"
# The files that would be committed: tracked, and untracked but not ignored.
git ls-files -z --cached --others --exclude-standard -- "$@" | perl -e "$SCAN" "$allow" "$(personal_file)" "$whole"
