#!/bin/sh
# Builds a release's files in the release workflow:
#
#   release-build.sh X.Y.Z <folder>
#
# Run at a checkout of the release commit. It builds the four executables
# into <folder> from go/ (one build variant: the version set at link time,
# the tests' own switch never set), writes <folder>/release.json (what the
# program declares of this release), checks them (scripts/check-release.sh)
# and writes <folder>/SHA256SUMS in the `shasum -a 256` format, names without
# a path: the executables' lines, then release.json's. Signing and publishing
# are the workflow's next steps.
set -eu
case $0 in */*) here=${0%/*} ;; *) here=. ;; esac
root=$(cd "$here/.." && pwd)
cd "$root"

targets="darwin/amd64 darwin/arm64 linux/amd64 linux/arm64"

fail() {
	echo "release-build.sh: $*" >&2
	exit 1
}

[ $# = 2 ] || fail "usage: release-build.sh X.Y.Z <folder>"
ver=$1
out=$2
printf '%s\n' "$ver" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$' || fail "the version must be a bare X.Y.Z, got \"$ver\""
[ ! -e "$out" ] || [ -z "$(ls -A "$out")" ] || fail "$out is not empty"
[ -z "$(git status --porcelain -- go)" ] || fail "go/ has changes that are not committed"
commit=$(git rev-parse HEAD)
mkdir -p "$out"
out=$(cd "$out" && pwd)

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum | cut -d' ' -f1
	else
		shasum -a 256 | cut -d' ' -f1
	fi
}

for t in $targets; do
	os=${t%/*}
	arch=${t#*/}
	(cd go && CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=true \
		-ldflags "-s -w -X nestbox/internal/app.version=$ver" -o "$out/nestbox-$os-$arch" .) ||
		fail "building $os/$arch failed"
	chmod 755 "$out/nestbox-$os-$arch"
done
(cd go && go run ./cmd/nestbox-release info --version "$ver" --out "$out/release.json") || fail "writing release.json failed"
sh scripts/check-release.sh "$out" "$ver" "$commit"
: >"$out/SHA256SUMS"
for t in $targets; do
	n=nestbox-${t%/*}-${t#*/}
	printf '%s  %s\n' "$(sha256 <"$out/$n")" "$n" >>"$out/SHA256SUMS"
done
printf '%s  release.json\n' "$(sha256 <"$out/release.json")" >>"$out/SHA256SUMS"
echo "release-build.sh: built $ver from $commit into $out" >&2
