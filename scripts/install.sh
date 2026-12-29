#!/bin/sh
# Installs nestbox @VERSION@ on this machine:
#
#   curl -fsSL https://kitsprout.github.io/nestbox/install.sh | sh
#   curl -fsSL https://kitsprout.github.io/nestbox/install.sh | sh -s -- --entry <path>
#
# It downloads this machine's binary and SHA256SUMS from the release over
# HTTPS, checks the binary's SHA-256 against its line, and runs
# `nestbox install` on this terminal with the arguments the script was given.
# Without a terminal (run from another script) it keeps the binary and prints
# the command to run in a terminal, those arguments included.
# The release workflow writes the version into this file when it publishes
# the page. Every later version is verified by nestbox itself, signature
# included; this first download is checked by hash only.
set -eu

version=@VERSION@
base=https://github.com/KitSprout/nestbox/releases/download/v$version

fail() {
	echo "nestbox install.sh: $*" >&2
	exit 1
}

# quote writes a word so that a shell reads it back unchanged: as it is when
# it holds only safe characters, else in single quotes.
quote() {
	case $1 in
	'' | *[!A-Za-z0-9_./=:,@%+-]*) printf "'%s'" "$(printf '%s' "$1" | sed "s/'/'\\\\''/g")" ;;
	*) printf '%s' "$1" ;;
	esac
}

case $(uname -s) in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "$(uname -s) is not supported (macOS and Linux only)" ;;
esac
m=$(uname -m)
case $m in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "the $m architecture is not supported (arm64 and amd64 only)" ;;
esac
name=nestbox_${version}_${os}_$arch

if command -v curl >/dev/null 2>&1; then
	fetch() { curl --proto '=https' --tlsv1.2 -fsSL -o "$2" "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -q -O "$2" "$1"; }
else
	fail "neither curl nor wget is installed"
fi

if command -v sha256sum >/dev/null 2>&1; then
	sha256() { sha256sum "$1" | cut -d' ' -f1; }
elif command -v shasum >/dev/null 2>&1; then
	sha256() { shasum -a 256 "$1" | cut -d' ' -f1; }
else
	fail "neither sha256sum nor shasum is installed"
fi

# Staged under HOME: some systems mount /tmp without execute rights.
stage=$(mktemp -d "$HOME/.nestbox-install.XXXXXX") || fail "cannot make a folder under $HOME"
trap 'rm -rf "$stage"' EXIT

echo "Downloading nestbox $version for $os/$arch..." >&2
fetch "$base/$name" "$stage/nestbox" || fail "could not download $base/$name"
fetch "$base/SHA256SUMS" "$stage/SHA256SUMS" || fail "could not download $base/SHA256SUMS"

want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1; exit }' "$stage/SHA256SUMS")
[ -n "$want" ] || fail "SHA256SUMS has no line for $name"
got=$(sha256 "$stage/nestbox")
[ "$got" = "$want" ] || fail "the downloaded $name has SHA-256 $got, but SHA256SUMS says $want; nothing was run"
chmod 755 "$stage/nestbox"

if (exec </dev/tty) 2>/dev/null; then
	"$stage/nestbox" install "$@" </dev/tty
	exit $?
fi

# No terminal: keep the binary and say what to run.
keep=$HOME/.local/share/nestbox-install
mkdir -p "$keep"
mv "$stage/nestbox" "$keep/nestbox"
cmd="$(quote "$keep/nestbox") install"
for a in "$@"; do
	cmd="$cmd $(quote "$a")"
done
echo "nestbox $version is downloaded and checked. Run this in a terminal to install it:" >&2
echo "  $cmd"
