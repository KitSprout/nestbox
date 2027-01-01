#!/bin/sh
# Script test of the release tooling: scripts/release.sh (starts the release
# workflow), scripts/release-floor.sh (the version floor),
# scripts/release-notes.sh (the check of the release's text),
# scripts/release-build.sh with scripts/check-release.sh (the build and its
# checks), and scripts/release-publish.sh (the
# draft, the upload, the publish and the tag check). It cross-builds the four
# executables once, so it is kept out of the gate: CI runs it, and it is run
# by hand (tests/release/test-release.sh) when scripts/ changes.
#
# Everything happens in a scratch repository under a temporary folder (a bare
# "origin" and a working clone); this worktree is only the source that is
# copied. HOME and git's configuration are replaced so that the user's git
# configuration never runs; gh is a stub that keeps releases in a folder.
# Nothing reaches a network.
set -eu
case $0 in */*) me=${0%/*} ;; *) me=. ;; esac
src=$(cd "$me/../.." && pwd)

# Keep the real Go caches before HOME is replaced.
GOCACHE=$(go env GOCACHE)
GOMODCACHE=$(go env GOMODCACHE)
GOENV=$(go env GOENV)
GOPATH=$(go env GOPATH)
export GOCACHE GOMODCACHE GOENV GOPATH
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
export HOME="$tmp/home" GIT_CONFIG_GLOBAL="$tmp/gitconfig" GIT_CONFIG_NOSYSTEM=1 GIT_TERMINAL_PROMPT=0
mkdir -p "$HOME" "$tmp/bin"
: >"$GIT_CONFIG_GLOBAL"
export GIT_AUTHOR_NAME=t GIT_AUTHOR_EMAIL=t@example.invalid GIT_COMMITTER_NAME=t GIT_COMMITTER_EMAIL=t@example.invalid

# The gh stub. Releases live in $GH_STUB/rel/<tag>/ (draft, target, assets/);
# a published release's tag is $GH_STUB/tags/<tag> (its commit, or
# $GH_STUB_TAG_SHA when set, to fake a mismatch). Every call is logged.
export GH_STUB="$tmp/gh"
mkdir -p "$GH_STUB/rel" "$GH_STUB/tags"
cat >"$tmp/bin/gh" <<'EOF'
#!/bin/sh
st=$GH_STUB
printf '%s\n' "$*" >>"$st/log"
jsonf=
case "$1 $2" in
"workflow run")
	shift 2
	for a in "$@"; do printf '%s\n' "$a"; done >"$st/workflow.args"
	exit 0 ;;
"release view")
	tag=$3; d=$st/rel/$tag
	[ -d "$d" ] || { echo "release not found" >&2; exit 1; }
	shift 3
	while [ $# -gt 0 ]; do case $1 in --json) jsonf=$2; shift ;; esac; shift; done
	case $jsonf in
	isDraft) cat "$d/draft" ;;
	assets) ls "$d/assets" ;;
	*) echo "stub: --json $jsonf" >&2; exit 2 ;;
	esac
	exit 0 ;;
"release create")
	tag=$3; d=$st/rel/$tag; shift 3
	[ -d "$d" ] && { echo "release exists" >&2; exit 1; }
	mkdir -p "$d/assets"; echo false >"$d/draft"
	while [ $# -gt 0 ]; do
		case $1 in
		--draft) echo true >"$d/draft" ;;
		--target) echo "$2" >"$d/target"; shift ;;
		--title) echo "$2" >"$d/title"; shift ;;
		--notes) echo "$2" >"$d/notes"; shift ;;
		--notes-file) cat "$2" >"$d/notes"; shift ;;
		esac
		shift
	done
	exit 0 ;;
"release edit")
	tag=$3; d=$st/rel/$tag; shift 3
	[ -d "$d" ] || { echo "release not found" >&2; exit 1; }
	while [ $# -gt 0 ]; do
		case $1 in
		--target) echo "$2" >"$d/target"; shift ;;
		--title) echo "$2" >"$d/title"; shift ;;
		--notes) echo "$2" >"$d/notes"; shift ;;
		--notes-file) cat "$2" >"$d/notes"; shift ;;
		--draft=false)
			echo false >"$d/draft"; echo "${GH_STUB_TAG_SHA:-$(cat "$d/target")}" >"$st/tags/$tag" ;;
		--latest) echo "$tag" >"$st/latest" ;;
		esac
		shift
	done
	exit 0 ;;
"release upload")
	tag=$3; d=$st/rel/$tag; shift 3
	[ -d "$d" ] || { echo "release not found" >&2; exit 1; }
	[ "$(cat "$d/draft")" = true ] || { echo "stub: upload to a published release" >&2; exit 1; }
	for f in "$@"; do case $f in --clobber) ;; *) cp "$f" "$d/assets/" ;; esac; done
	exit 0 ;;
"release delete-asset")
	rm -f "$st/rel/$3/assets/$4"; exit 0 ;;
"api repos/"*)
	case $2 in
	*/git/ref/tags/*)
		t=${2##*/}
		# The first $st/tag-fails reads fail, as while GitHub is slow.
		n=$(cat "$st/tag-fails" 2>/dev/null || echo 0)
		[ "$n" = 0 ] || { echo $((n - 1)) >"$st/tag-fails"; echo "HTTP 502" >&2; exit 1; }
		[ -f "$st/tags/$t" ] || exit 1; cat "$st/tags/$t"; exit 0 ;;
	esac ;;
esac
echo "stub: unhandled gh $*" >&2
exit 2
EOF
chmod 755 "$tmp/bin/gh"
PATH="$tmp/bin:$PATH"

pass=0
failn=0
ok() { pass=$((pass + 1)); echo "ok   $1"; }
bad() { failn=$((failn + 1)); echo "FAIL $1" >&2; }
# expect_ok <name> <cmd...>
expect_ok() {
	n=$1
	shift
	if "$@" >"$tmp/out" 2>&1; then ok "$n"; else bad "$n (exit $?): $(tail -3 "$tmp/out" | tr '\n' ' ')"; fi
}
# expect_fail <name> <message substring> <cmd...>
expect_fail() {
	n=$1
	want=$2
	shift 2
	if "$@" >"$tmp/out" 2>&1; then
		bad "$n (succeeded, wanted a refusal)"
	elif grep -qF -- "$want" "$tmp/out"; then
		ok "$n"
	else
		bad "$n (refused for another reason: $(tail -2 "$tmp/out" | tr '\n' ' '))"
	fi
}

origin="$tmp/origin.git"
w="$tmp/work"
git init -q --bare "$origin"
git init -q -b main "$w"
# origin as written is a github.com URL (release.sh reads it for gh's
# --repo); git reaches the scratch repository through insteadOf.
git config --global url."file://$origin".insteadOf https://github.com/test/nestbox.git
git -C "$w" remote add origin https://github.com/test/nestbox.git
mkdir -p "$w/go"
(cd "$src/go" && tar -cf - --exclude='*.test' .) | (cd "$w/go" && tar -xf -)
mkdir -p "$w/scripts"
cp "$src"/scripts/*.sh "$w/scripts/"
cd "$w"
git add -A
git commit -q -m base
git push -q origin main
main0=$(git rev-parse HEAD)

rs="sh scripts/release.sh"
fl="sh scripts/release-floor.sh"
rb="sh scripts/release-build.sh"
rp="sh scripts/release-publish.sh"

echo "== release.sh (starts the workflow; gh stubbed)"
expect_fail "release.sh: a missing version" "usage" $rs
expect_fail "release.sh: v1.2.3" "X.Y.Z" $rs v1.2.3
expect_fail "release.sh: 1.2" "X.Y.Z" $rs 1.2
expect_fail "release.sh: 1.2.3-rc1" "X.Y.Z" $rs 1.2.3-rc1
expect_ok "release.sh --dry-run 1.2.3" $rs --dry-run 1.2.3
grep -qxF "gh workflow run release.yml --repo test/nestbox -f version=1.2.3 -f commit=$main0" "$tmp/out" &&
	ok "--dry-run prints the gh workflow run line with main's full hash" || bad "--dry-run output: $(tail -2 "$tmp/out" | tr '\n' ' ')"
[ ! -e "$GH_STUB/workflow.args" ] && ok "--dry-run ran no gh" || bad "--dry-run ran gh"
# A local commit not pushed: the hash is origin's main as it is now.
git commit -q --allow-empty -m local-only
expect_ok "release.sh 1.2.3" $rs 1.2.3
[ "$(tr '\n' ' ' <"$GH_STUB/workflow.args")" = "release.yml --repo test/nestbox -f version=1.2.3 -f commit=$main0 " ] &&
	ok "gh workflow run with origin's main, not a local commit" || bad "gh args: $(tr '\n' ' ' <"$GH_STUB/workflow.args")"
git reset -q --hard "$main0"
# The release notes go to the workflow as a file; a template not filled in is
# refused before anything starts.
notes="$tmp/the notes.md"
printf 'Released 2026-01-02.\n\n## Added\n\n- A "quoted" $thing with `code` and 100%%.\n' >"$notes"
expect_ok "release.sh --dry-run --notes" $rs --dry-run --notes "$notes" 1.2.3
grep -qxF "gh workflow run release.yml --repo test/nestbox -f version=1.2.3 -f commit=$main0 -F 'notes=@$notes'" "$tmp/out" &&
	ok "--dry-run names the notes file" || bad "--dry-run output: $(tail -2 "$tmp/out" | tr '\n' ' ')"
expect_ok "release.sh --notes" $rs --notes "$notes" 1.2.3
[ "$(tr '\n' ' ' <"$GH_STUB/workflow.args")" = "release.yml --repo test/nestbox -f version=1.2.3 -f commit=$main0 -F notes=@$notes " ] &&
	ok "gh workflow run with the notes file" || bad "gh args: $(tr '\n' ' ' <"$GH_STUB/workflow.args")"
rm "$GH_STUB/workflow.args"
expect_fail "release.sh: --notes without a file" "usage" $rs --notes
expect_fail "release.sh: a notes file that does not exist" "cannot read" $rs --notes "$tmp/none.md" 1.2.3
: >"$tmp/empty.md"
expect_fail "release.sh: empty notes" "empty" $rs --notes "$tmp/empty.md" 1.2.3
expect_fail "release.sh: the template as it is" "not filled in" $rs --notes "$src/.github/release-notes-template.md" 1.2.3
printf 'Nestbox vX.Y.Z\n' >"$tmp/half.md"
expect_fail "release.sh: a placeholder left in the notes" "not filled in" $rs --notes "$tmp/half.md" 1.2.3
head -c 60001 /dev/zero | tr '\0' a >"$tmp/long.md"
expect_fail "release.sh: notes too long for the workflow" "60000" $rs --notes "$tmp/long.md" 1.2.3
[ ! -e "$GH_STUB/workflow.args" ] && ok "refused notes started nothing" || bad "a refused release started the workflow"
git remote set-url origin "$origin"
expect_fail "release.sh: origin not on github.com" "not a github.com repository" $rs 1.2.3
git remote set-url origin https://github.com/test/nestbox.git

echo "== release-floor.sh"
printf 'v1.0.0\nv1.1.0\nrelease/v9.9.9\nsomething\n' >"$tmp/tags"
printf 'v1.0.0 false\nv1.1.0 false\n' >"$tmp/rels"
expect_ok "floor: 1.2.0 above every tag and release" $fl 1.2.0 "$tmp/tags" "$tmp/rels"
expect_fail "floor: equal to a tag" "not greater" $fl 1.1.0 "$tmp/tags" "$tmp/rels"
expect_fail "floor: lower" "not greater" $fl 1.0.5 "$tmp/tags" "$tmp/rels"
printf 'v1.0.0 false\nv1.1.0 false\nv1.2.0 true\n' >"$tmp/rels"
expect_ok "floor: a draft of the same tag (a failed run) is allowed" $fl 1.2.0 "$tmp/tags" "$tmp/rels"
printf 'v1.0.0 false\nv1.1.0 false\nv1.3.0 true\n' >"$tmp/rels"
expect_fail "floor: another draft counts" "not greater" $fl 1.2.0 "$tmp/tags" "$tmp/rels"
printf 'v1.0.0 false\n' >"$tmp/rels"
expect_fail "floor: a deleted release's tag still counts" "not greater" $fl 1.1.0 "$tmp/tags" "$tmp/rels"
expect_fail "floor: a bad version" "X.Y.Z" $fl v1.2.0 "$tmp/tags" "$tmp/rels"

echo "== release-build.sh and check-release.sh (one cross-build)"
out="$tmp/out-1.2.3"
expect_fail "release-build.sh: no argument" "usage" $rb
expect_fail "release-build.sh: v1.2.3" "X.Y.Z" $rb v1.2.3 "$out"
# A release from before 0.4.1, whose source is not looked at: this one has none.
git tag v0.4.0 "$(git commit-tree -m "no source" "$(git mktree </dev/null)")"
expect_ok "release-build.sh 1.2.3" $rb 1.2.3 "$out"
[ "$(wc -l <"$out/SHA256SUMS" | tr -d ' ')" = 5 ] && ok "SHA256SUMS has five lines" || bad "SHA256SUMS: $(cat "$out/SHA256SUMS")"
[ "$(awk 'END { print $2 }' "$out/SHA256SUMS")" = release.json ] && ok "release.json's line follows the executables'" || bad "SHA256SUMS: $(cat "$out/SHA256SUMS")"
awk 'NF != 2 || $2 ~ /\// { exit 1 }' "$out/SHA256SUMS" && ok "SHA256SUMS names carry no path" || bad "SHA256SUMS: $(cat "$out/SHA256SUMS")"
(cd "$out" && shasum -a 256 -c SHA256SUMS >/dev/null 2>&1) && ok "SHA256SUMS matches the binaries" || bad "SHA256SUMS does not match"
[ "$(ls "$out" | wc -l | tr -d ' ')" = 6 ] && ok "out holds the four binaries, release.json and SHA256SUMS" || bad "out holds $(ls "$out" | tr '\n' ' ')"
grep -qF '"version": "1.2.3"' "$out/release.json" 2>/dev/null && ok "release.json is of 1.2.3" || bad "release.json: $(cat "$out/release.json" 2>&1)"
[ -z "$(git status --porcelain)" ] && ok "the build changed nothing in the tree" || bad "tree changed: $(git status --porcelain | head -3)"
mkdir "$tmp/nohash"
printf '#!/bin/sh\nexit 1\n' >"$tmp/nohash/sha256sum"
cp "$tmp/nohash/sha256sum" "$tmp/nohash/shasum"
chmod 755 "$tmp/nohash/sha256sum" "$tmp/nohash/shasum"
expect_fail "release-build.sh: a hash command that fails" "SHA-256 of nestbox_1.2.3_darwin_amd64 could not be computed" \
	env PATH="$tmp/nohash:$PATH" $rb 1.2.3 "$tmp/out-nohash"
rm -rf "$tmp/out-nohash"

# What the releases before make of these files: 0.4.1 takes the executable's name
# from release.json; 0.4.0 looks for the former name alone and takes none.
was() { # <version> <the body of a test, with site, src and ctx>
	mkdir "$tmp/was-$1"
	git -C "$src" archive "v$1" go 2>"$tmp/err" | tar -xf - -C "$tmp/was-$1"
	[ ! -s "$tmp/err" ] || { echo "no tag v$1 in $src; get it with 'git fetch --tags'"; return 1; }
	cat >"$tmp/was-$1/go/internal/releases/this_test.go" <<EOF
package releases_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"nestbox/internal/fakerelease"
	"nestbox/internal/releases"
)

var _ = errors.As

func TestThisRelease(t *testing.T) {
	assets := map[string][]byte{}
	files, _ := filepath.Glob(filepath.Join("$out", "*"))
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		assets[filepath.Base(f)] = b
	}
	site := fakerelease.NewNestbox(t)
	assets["SHA256SUMS.sig"] = []byte(releases.SigLine(site.Priv, "1.2.3", assets["SHA256SUMS"]) + "\n")
	site.PublishAssets("1.2.3", assets)
	src, ctx := source(t, site), context.Background()
$2
}
EOF
	(cd "$tmp/was-$1/go" && go test -count=1 -run '^TestThisRelease$' ./internal/releases)
}
expect_ok "0.4.1 finds, verifies and fetches the executable by release.json" was 0.4.1 '
	list, err := src.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c, err := src.Read(ctx, list[0])
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "nestbox")
	if _, err := src.Fetch(ctx, c, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(dest); err != nil || string(b) != string(assets[c.File]) || c.File == fakerelease.Asset() {
		t.Error(c.File, err)
	}'
expect_ok "0.4.0 does not take the release" was 0.4.0 '
	var refused *releases.RefusedError
	if r, err := src.Latest(ctx); !errors.As(err, &refused) || refused.Reason != releases.RefusedMissingAssets {
		t.Error(r, err)
	}
	if site.Hits("1.2.3", fakerelease.Asset()) != 0 {
		t.Error("an executable was asked for")
	}'

chk="sh scripts/check-release.sh"
head=$(git rev-parse HEAD)
expect_ok "check-release.sh accepts the build" $chk "$out" 1.2.3 "$head"
# Beside an installed nestbox, version tells of its switch too: one that goes on,
# one that nothing drives, one that returned, and in a line of its own what one to
# this version could not keep.
switches="$tmp/switches"
switch() { # <name> <the journal's last members>
	mkdir -p "$switches/$1/nestbox/state"
	printf '{"schema":1,"id":"sw-1","caller":"update","kind":"conversion","from":"1.2.3","to":"1.3.0","stage":"convert"%s}\n' "$2" \
		>"$switches/$1/nestbox/state/switch.json"
}
switch driven ',"driver":{"pid":1}'
switch undriven ''
switch returned ',"result":{"outcome":"returned","stage":"convert","code":"no_space","at":"2027-03-02T14:11:00Z"}'
mkdir -p "$switches/done/nestbox/state" "$switches/done/nestbox/logs"
printf '{"schema":1,"id":"sw-1","caller":"update","kind":"conversion","from":"1.2.2","to":"1.2.3","stage":"done","result":{"outcome":"done","stage":"done","at":"2027-03-02T14:11:00Z"}}\n' \
	>"$switches/done/nestbox/state/switch.json"
printf '{"v":1,"t":"2027-03-02T14:10:30.000Z","lvl":"info","comp":"switch","op":"switch.convert","msg":"not kept as it was","cid":"sw-1","what":"config/rules.toml","text":"config/rules.toml could not be read and stays as it is.","tell":true}\n' \
	>"$switches/done/nestbox/logs/switch.jsonl"
expect_ok "nestbox version prints more than a line on that host" sh -c \
	"test \"\$(NESTBOX_DATA_HOME='$switches/done' '$out'/nestbox_1.2.3_$(uname -s | tr 'A-Z' 'a-z')_$(uname -m | sed 's/x86_64/amd64/;s/aarch64/arm64/') version | wc -l)\" -gt 1"
for h in driven undriven returned done; do
	expect_ok "check-release.sh accepts the build beside a switch that is $h" env NESTBOX_DATA_HOME="$switches/$h" $chk "$out" 1.2.3 "$head"
done
expect_fail "check-release.sh: another version" "nestbox_1.2.4_linux_amd64 is missing" $chk "$out" 1.2.4 "$head"
mkdir "$tmp/o2"
for f in "$out"/nestbox_*; do cp -p "$f" "$tmp/o2/nestbox_1.2.4_${f##*/nestbox_1.2.3_}"; done
expect_fail "check-release.sh: an executable of another version" "prints" $chk "$tmp/o2" 1.2.4 "$head"
rm -rf "$tmp/o2"
expect_fail "check-release.sh: another commit" "commit" $chk "$out" 1.2.3 0000000000000000000000000000000000000000
cp -R "$out" "$tmp/o2"
rm "$tmp/o2/nestbox_1.2.3_darwin_amd64"
expect_fail "check-release.sh: a missing binary" "missing" $chk "$tmp/o2" 1.2.3 "$head"
rm -rf "$tmp/o2"
cp -R "$out" "$tmp/o2"
chmod 644 "$tmp/o2/nestbox_1.2.3_linux_arm64"
expect_fail "check-release.sh: a wrong mode" "0755" $chk "$tmp/o2" 1.2.3 "$head"
chmod 755 "$tmp/o2/nestbox_1.2.3_linux_arm64"
# The tests' own build in place of this host's executable.
case $(uname -m) in x86_64 | amd64) harch=amd64 ;; *) harch=arm64 ;; esac
hbin="$tmp/o2/nestbox_1.2.3_$(uname -s | tr 'A-Z' 'a-z')_$harch"
(cd go && go build -buildvcs=true -ldflags "-X nestbox/internal/app.version=1.2.3 -X nestbox/internal/app.testBuild=1" -o "$hbin" .)
chmod 755 "$hbin" # whatever the umask
expect_fail "check-release.sh: the tests' own build" "test switch" $chk "$tmp/o2" 1.2.3 "$head"
rm -rf "$tmp/o2"
cp -R "$out" "$tmp/o2"
rm -f "$tmp/o2/release.json"
expect_fail "check-release.sh: no release.json" "release.json" $chk "$tmp/o2" 1.2.3 "$head"
sed 's/"version": "1.2.3"/"version": "1.2.4"/' "$out/release.json" >"$tmp/o2/release.json"
expect_fail "check-release.sh: release.json of another version" "is of version" $chk "$tmp/o2" 1.2.3 "$head"
sed 's/"database": 2/"database": 1/' "$out/release.json" >"$tmp/o2/release.json"
expect_fail "check-release.sh: release.json the program does not declare" "not what the program at this commit declares" $chk "$tmp/o2" 1.2.3 "$head"
sed 's/nestbox_1\.2\.3_\([a-z]*\)_/nestbox-\1-/' "$out/release.json" >"$tmp/o2/release.json"
expect_fail "check-release.sh: the executables' former names" "a name of the releases before 0.5.0" $chk "$tmp/o2" 1.2.3 "$head"
cp "$out/release.json" "$tmp/o2/release.json"
cp "$tmp/o2/nestbox_1.2.3_linux_amd64" "$tmp/o2/nestbox_1.2.3_linux_riscv64"
expect_fail "check-release.sh: an executable release.json does not name" "does not name" $chk "$tmp/o2" 1.2.3 "$head"
rm -rf "$tmp/o2" && cp -Rp "$out" "$tmp/o2"
mv "$tmp/o2/nestbox_1.2.3_darwin_arm64" "$tmp/o2/swap" && mv "$tmp/o2/nestbox_1.2.3_darwin_amd64" "$tmp/o2/nestbox_1.2.3_darwin_arm64" &&
	mv "$tmp/o2/swap" "$tmp/o2/nestbox_1.2.3_darwin_amd64"
expect_fail "check-release.sh: two executables under each other's names" "it was built for" $chk "$tmp/o2" 1.2.3 "$head"
rm -rf "$tmp/o2"
# Earlier releases, by their tags: one that reads the same forms, and one that
# reads a lower form, before and after the version from which services run on.
lower=$(sed 's/"database": *[0-9]*/"database": 1/' go/internal/releases/info.go)
printf '%s\n' "$lower" >go/internal/releases/info.go
git commit -q -am "a release that reads less"
git tag v1.3.0
git tag v1.2.1-rc.1
git tag less
git reset -q --hard "$head"
git tag v1.2.2
expect_ok "check-release.sh: earlier releases that read what this one does" $chk "$out" 1.2.3 "$head"
for v in 1.2.1 0.5.0; do
	git tag "v$v" less
	expect_fail "check-release.sh: $v, which reads a lower form" "has to be above $v" $chk "$out" 1.2.3 "$head"
	git tag -d "v$v" >/dev/null
done
# From 0.4.1 on each is looked at, for the way of its data, and the real one has one.
git tag v0.4.2 "$(git commit-tree -m "no source" "$(git mktree </dev/null)")"
expect_fail "check-release.sh: 0.4.2, whose source is not there" "the source of 0.4.2 cannot be read" $chk "$out" 1.2.3 "$head"
git tag -d v0.4.2 >/dev/null
if git fetch -q --no-tags "$src" refs/tags/v0.4.1:refs/tags/v0.4.1 2>"$tmp/err"; then
	expect_ok "check-release.sh: the real 0.4.1, whose data this release converts" $chk "$out" 1.2.3 "$head"
	git tag -d v0.4.1 >/dev/null
else
	bad "no tag v0.4.1 in $src; get it with 'git fetch --tags'"
fi
mkdir "$tmp/noawk"
printf '#!/bin/sh\ncase "$*" in *number*) exit 2 ;; esac\nexec %s "$@"\n' "$(command -v awk)" >"$tmp/noawk/awk"
chmod 755 "$tmp/noawk/awk"
expect_fail "check-release.sh: earlier releases that cannot be told" "cannot be told" env PATH="$tmp/noawk:$PATH" $chk "$out" 1.2.3 "$head"
git tag -d v0.4.0 v1.2.1-rc.1 v1.2.2 v1.3.0 less >/dev/null
expect_fail "check-release.sh: a clone without tags" "no release tags" $chk "$out" 1.2.3 "$head"
git tag v0.4.0 "$head"
echo '// changed after the build' >>go/main.go
git commit -q -am "a later commit"
expect_fail "check-release.sh: executables of an earlier commit" "not from this source" $chk "$out" 1.2.3 "$(git rev-parse HEAD)"
git reset -q --hard "$head"
expect_fail "release-build.sh: changes not committed" "not committed" sh -c "echo '// x' >>go/main.go && $rb 1.2.4 $tmp/out-x"
git checkout -q -- go/main.go

echo "== release-publish.sh (gh stubbed)"
printf 'ed25519 0123456789abcdef AAAA\n' >"$out/SHA256SUMS.sig"
# as <version> is a folder with these files under the names of that version.
as() {
	mkdir -p "$tmp/as-$1"
	for f in "$out"/*; do cp -p "$f" "$tmp/as-$1/$(echo "${f##*/}" | sed "s/^nestbox_1\.2\.3_/nestbox_$1_/")"; done
	echo "$tmp/as-$1"
}
export GH_REPO=test/nestbox
c1=1111111111111111111111111111111111111111
c2=2222222222222222222222222222222222222222
expect_ok "publish 1.2.3: a fresh draft" $rp 1.2.3 "$c1" "$out"
d=$GH_STUB/rel/v1.2.3
grep -q 'release create v1.2.3 .*--draft' "$GH_STUB/log" && ok "created as a draft" || bad "log: $(tail -5 "$GH_STUB/log" | tr '\n' ' ')"
[ "$(cat "$d/title")" = "Nestbox v1.2.3" ] && ok "titled Nestbox v1.2.3" || bad "title $(cat "$d/title")"
[ "$(cat "$d/notes")" = "Nestbox v1.2.3, built by the release workflow from $c1." ] && ok "a one-line note without a notes file" || bad "notes $(cat "$d/notes")"
[ "$(cat "$d/draft")" = false ] && ok "published" || bad "still a draft"
[ "$(cat "$GH_STUB/latest" 2>/dev/null)" = v1.2.3 ] && ok "marked latest" || bad "not latest"
[ "$(ls "$d/assets" | wc -l | tr -d ' ')" = 7 ] && ok "seven assets" || bad "assets: $(ls "$d/assets" | tr '\n' ' ')"
cmp -s "$d/assets/release.json" "$out/release.json" && ok "release.json is uploaded" || bad "release.json not uploaded"
[ "$(cat "$GH_STUB/tags/v1.2.3")" = "$c1" ] && ok "the tag names the commit" || bad "tag $(cat "$GH_STUB/tags/v1.2.3")"
expect_fail "publish 1.2.3 again: already published" "published" $rp 1.2.3 "$c1" "$out"

# A failed run left a draft with an old target and an extra asset: reused.
mkdir -p "$GH_STUB/rel/v1.3.0/assets"
echo true >"$GH_STUB/rel/v1.3.0/draft"
echo "$c1" >"$GH_STUB/rel/v1.3.0/target"
echo "an old title" >"$GH_STUB/rel/v1.3.0/title"
echo "old notes" >"$GH_STUB/rel/v1.3.0/notes"
echo old >"$GH_STUB/rel/v1.3.0/assets/SHA256SUMS"
echo stray >"$GH_STUB/rel/v1.3.0/assets/stray.txt"
: >"$GH_STUB/log"
expect_ok "publish 1.3.0: reuses the draft" $rp 1.3.0 "$c2" "$(as 1.3.0)" "$notes"
grep -q 'release create' "$GH_STUB/log" && bad "a second release was created" || ok "no new release created"
[ "$(cat "$GH_STUB/rel/v1.3.0/target")" = "$c2" ] && ok "the draft's target changed" || bad "target $(cat "$GH_STUB/rel/v1.3.0/target")"
[ "$(cat "$GH_STUB/rel/v1.3.0/title")" = "Nestbox v1.3.0" ] && ok "the draft's title set" || bad "title $(cat "$GH_STUB/rel/v1.3.0/title")"
cmp -s "$GH_STUB/rel/v1.3.0/notes" "$notes" && ok "the draft's notes replaced by the file" || bad "notes $(cat "$GH_STUB/rel/v1.3.0/notes")"
[ ! -e "$GH_STUB/rel/v1.3.0/assets/stray.txt" ] && ok "a stray asset removed" || bad "stray asset kept"
cmp -s "$GH_STUB/rel/v1.3.0/assets/SHA256SUMS" "$out/SHA256SUMS" && ok "assets replaced" || bad "SHA256SUMS not replaced"
[ "$(cat "$GH_STUB/tags/v1.3.0")" = "$c2" ] && ok "the reused draft's tag names the new commit" || bad "tag $(cat "$GH_STUB/tags/v1.3.0")"

expect_ok "publish 1.3.1 with a notes file" $rp 1.3.1 "$c2" "$(as 1.3.1)" "$notes"
cmp -s "$GH_STUB/rel/v1.3.1/notes" "$notes" && ok "a new release with the file's notes" || bad "notes $(cat "$GH_STUB/rel/v1.3.1/notes")"
expect_fail "publish: a notes file that does not exist" "cannot read" $rp 1.3.2 "$c2" "$(as 1.3.2)" "$tmp/none.md"
expect_fail "publish: the template as it is" "not filled in" $rp 1.3.2 "$c2" "$(as 1.3.2)" "$src/.github/release-notes-template.md"

# The published tag names another commit: a loud failure.
export GH_STUB_TAG_SHA=3333333333333333333333333333333333333333
expect_fail "publish 1.4.0: the tag names another commit" "does not point at" $rp 1.4.0 "$c2" "$(as 1.4.0)"
unset GH_STUB_TAG_SHA
export RELEASE_TAG_WAIT=0
echo 3 >"$GH_STUB/tag-fails"
expect_ok "publish 1.4.1: the tag is read again when a read fails" $rp 1.4.1 "$c2" "$(as 1.4.1)"
echo 99 >"$GH_STUB/tag-fails"
expect_fail "publish 1.4.2: the tag cannot be read" "is published" $rp 1.4.2 "$c2" "$(as 1.4.2)"
rm "$GH_STUB/tag-fails"
expect_fail "publish: a short commit" "full" $rp 1.5.0 1234567 "$out"
mkdir "$tmp/empty"
expect_fail "publish: missing files" "missing" $rp 1.5.0 "$c2" "$tmp/empty"
[ ! -d "$GH_STUB/rel/v1.5.0" ] && ok "nothing created for a refused publish" || bad "a release was created"

echo "$pass passed, $failn failed"
[ "$failn" = 0 ]
