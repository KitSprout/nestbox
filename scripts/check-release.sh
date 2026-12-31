#!/bin/sh
# Checks a release build before it is signed:
#
#   check-release.sh <folder> X.Y.Z <commit>
#
# scripts/release-build.sh runs it in the release workflow, at a checkout of
# <commit>. It checks that HEAD is <commit> (the full hash), the four
# executables are in <folder> with mode 0755, each was built from <commit>
# with no change (the build information Go records in it), this host's
# executable prints version X.Y.Z and says it is not the tests' own build, and
# <folder>/release.json is of X.Y.Z, names exactly these executables, each for
# the platform it was built for, and is what the program at <commit> declares.
# The names nestbox-<os>-<arch> are refused, since nestbox 0.4.0 would take
# such a release, which does not convert its data (nestbox-release check-info).
# The earlier releases, by their tags: those from minimum_compatible on must read
# every stored format in the form that X.Y.Z does, and from each one from 0.4.1
# on the data must have a way to X.Y.Z.
# Exit 0 accepts; anything else refuses with a message on stderr.
set -eu
case $0 in */*) here=${0%/*} ;; *) here=. ;; esac
root=$(cd "$here/.." && pwd)

fail() {
	echo "check-release.sh: $*" >&2
	exit 1
}

[ $# = 3 ] || fail "usage: check-release.sh <folder> X.Y.Z <commit>"
dir=$1
version=$2
commit=$3
printf '%s\n' "$version" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version \"$version\" is not a bare X.Y.Z"
names="nestbox_${version}_linux_amd64 nestbox_${version}_linux_arm64 nestbox_${version}_darwin_arm64 nestbox_${version}_darwin_amd64"
[ "$(git -C "$root" rev-parse HEAD)" = "$commit" ] || fail "HEAD is not the commit $commit"

for n in $names; do
	[ -f "$dir/$n" ] || fail "executable $n is missing"
	perm=$(stat -c %a "$dir/$n" 2>/dev/null || stat -f %Lp "$dir/$n")
	[ "$perm" = 755 ] || fail "executable $n has mode 0$perm, not 0755"
	info=$(cd "$root/go" && go version -m "$dir/$n") || fail "$n carries no Go build information"
	rev=$(printf '%s\n' "$info" | awk '$1 == "build" && $2 ~ /^vcs\.revision=/ { sub(/^vcs\.revision=/, "", $2); print $2 }')
	[ "$rev" = "$commit" ] || fail "$n was built from commit \"$rev\", not $commit (the executable is not from this source)"
	printf '%s\n' "$info" | grep -q 'vcs.modified=false' || fail "$n was built from a tree with changes"
done

# This host's executable: its version and that it is not the tests' build.
os=$(uname -s | tr 'A-Z' 'a-z')
case $(uname -m) in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "no release executable for this host's architecture" ;;
esac
hostbin=$dir/nestbox_${version}_${os}_$arch
[ -x "$hostbin" ] || fail "no release executable for $os/$arch"
printed=$("$hostbin" version) || fail "$hostbin version failed"
# After the version it may say how a switch of an installed nestbox stands, and
# in further lines what that could not keep.
case $(printf '%s\n' "$printed" | sed -n 1p) in
"nestbox $version" | "nestbox $version "*) ;;
*) fail "the host executable prints \"$printed\", not nestbox $version" ;;
esac
# These two fields by their names, wherever they stand.
js=$("$hostbin" version --json --fields version,test) || fail "$hostbin version --json failed"
case $js in *"\"version\":\"$version\""*) ;; *) fail "the host executable reports $js: the version differs" ;; esac
case $js in *"\"test\":false"*) ;; *) fail "the host executable reports $js: the test switch is on" ;; esac

folder=$(cd "$dir" && pwd)
earlier=$(mktemp -d)
trap 'rm -rf "$earlier"' EXIT
[ -f "$folder/release.json" ] || fail "release.json is not there"
# What the program of each earlier release declares, from 0.4.1 on, the first from
# which every later release is reached by updates alone (firstWithAWay in
# cmd/nestbox-release).
git -C "$root" tag --list 'v*' >"$earlier/tags" || fail "the tags cannot be read"
[ -s "$earlier/tags" ] || fail "this clone has no release tags, so the earlier releases cannot be looked at (git fetch --tags)"
sed -n 's/^v\([0-9]*\.[0-9]*\.[0-9]*\)$/\1/p' "$earlier/tags" >"$earlier/versions" || fail "the tags cannot be read"
awk -F. -v min=0.4.1 -v max="$version" '
	function number(v, p) { split(v, p, "."); return (p[1] * 1000000 + p[2]) * 1000000 + p[3] }
	number($0) >= number(min) && number($0) < number(max)' "$earlier/versions" >"$earlier/those" || fail "the earlier releases cannot be told"
for v in $(cat "$earlier/those"); do
	mkdir "$earlier/src"
	git -C "$root" archive -o "$earlier/src.tar" "v$v" go || fail "the source of $v cannot be read"
	tar -xf "$earlier/src.tar" -C "$earlier/src" || fail "the source of $v cannot be read"
	(cd "$earlier/src/go" && go run ./cmd/nestbox-release info --version "$v" --out "$earlier/$v.json") || fail "what $v declares cannot be read"
	rm -rf "$earlier/src"
done
(cd "$root/go" && go run ./cmd/nestbox-release check-info --version "$version" --dir "$folder" --earlier "$earlier") || fail "release.json is refused"

echo "check-release.sh: $dir is a good build of $version from $commit" >&2
