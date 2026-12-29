#!/bin/sh
# Script test of scripts/install.sh, the first-install script Pages serves.
# curl, wget and uname are stubs: curl and wget serve files from a fixture
# folder by the URL's last part, so nothing reaches a network. Cases: ok (the
# hash matches and install runs on a pseudo-terminal), args (the script's own
# arguments passed on to install), bad-hash (refused, nothing run), no-tty
# (the binary kept and the command printed, without waiting), no-tty-args
# (read from a pipe as `sh -s -- <args>`; the printed command carries the
# arguments quoted), wget-only, unsupported-arch.
set -eu
case $0 in */*) me=${0%/*} ;; *) me=. ;; esac
src=$(cd "$me/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

pass=0
failn=0
ok() { pass=$((pass + 1)); echo "ok   $1"; }
bad() { failn=$((failn + 1)); echo "FAIL $1" >&2; }

host_os=$(uname -s | tr 'A-Z' 'a-z')
case $(uname -m) in
x86_64 | amd64) host_arch=amd64 ;;
arm64 | aarch64) host_arch=arm64 ;;
*) echo "test-install.sh: unsupported host" >&2; exit 1 ;;
esac
name=nestbox_9.8.7_${host_os}_$host_arch

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum | cut -d' ' -f1; else shasum -a 256 | cut -d' ' -f1; fi
}

# The install script with its version written in, as the workflow does.
sed 's/@VERSION@/9.8.7/g' "$src/scripts/install.sh" >"$tmp/install.sh"

# fixture <dir> <binary text>: a release folder for the host.
fixture() {
	mkdir -p "$1"
	printf '%s\n' "$2" >"$1/$name"
	{
		printf '%s  %s\n' "$(sha256 <"$1/$name")" "$name"
		printf '%s  %s\n' "0000000000000000000000000000000000000000000000000000000000000000" "nestbox_9.8.7_other_arch"
	} >"$1/SHA256SUMS"
}

# The binary records how it was run, and install's arguments one per line.
bin='#!/bin/sh
if [ "$1" = install ]; then
	if [ -t 0 ]; then echo "install on a terminal" >"$MARK"; else echo "install without a terminal" >"$MARK"; fi
	shift
	printf "%s\n" "$@" >"$MARK.args"
	exit 0
fi
exit 1'

# A toolbox of the commands install.sh may use, without curl and wget.
tools="$tmp/tools"
mkdir -p "$tools"
for c in sh awk sed mktemp chmod cp mv mkdir rm cat cut tr head shasum sha256sum dirname basename env grep perl script; do
	p=$(command -v "$c" 2>/dev/null) || continue
	ln -s "$p" "$tools/$c"
done
# uname: the real one unless STUB_ARCH is set.
real_uname=$(command -v uname)
cat >"$tools/uname" <<EOF
#!/bin/sh
if [ "\$1" = -m ] && [ -n "\${STUB_ARCH:-}" ]; then echo "\$STUB_ARCH"; exit 0; fi
exec $real_uname "\$@"
EOF
chmod 755 "$tools/uname"

stubs="$tmp/stubs"
mkdir -p "$stubs"
# curl -o FILE ... URL; refuses without --proto =https and -f.
cat >"$stubs/curl" <<'EOF'
#!/bin/sh
out= url= proto= fail=
while [ $# -gt 0 ]; do
	case $1 in
	-o) out=$2; shift ;;
	--proto) proto=$2; shift ;;
	-*f*) fail=1 ;;
	-*) ;;
	*) url=$1 ;;
	esac
	shift
done
echo "curl $url" >>"$FIXLOG"
[ "$proto" = "=https" ] || { echo "curl stub: no --proto =https" >&2; exit 2; }
[ -n "$fail" ] || { echo "curl stub: no -f" >&2; exit 2; }
case $url in https://github.com/KitSprout/nestbox/releases/download/v9.8.7/*) ;; *) echo "curl stub: unexpected URL $url" >&2; exit 22 ;; esac
f=$FIXDIR/${url##*/}
[ -f "$f" ] || exit 22
cp "$f" "$out"
EOF
cat >"$stubs/wget" <<'EOF'
#!/bin/sh
out= url=
while [ $# -gt 0 ]; do
	case $1 in
	-O) out=$2; shift ;;
	-*) ;;
	*) url=$1 ;;
	esac
	shift
done
echo "wget $url" >>"$FIXLOG"
case $url in https://github.com/KitSprout/nestbox/releases/download/v9.8.7/*) ;; *) echo "wget stub: unexpected URL $url" >&2; exit 1 ;; esac
f=$FIXDIR/${url##*/}
[ -f "$f" ] || exit 1
cp "$f" "$out"
EOF
chmod 755 "$stubs/curl" "$stubs/wget"
wgetonly="$tmp/wgetonly"
mkdir -p "$wgetonly"
ln -s "$stubs/wget" "$wgetonly/wget"

# run <case> <path> <how> [<args>...]: runs install.sh in its own session
# (no controlling terminal) with the arguments given, on a pseudo-terminal
# when how is tty, read from a pipe as `sh -s -- <args>` when how is pipe;
# at most 30 s. On Linux's script the tty arguments must need no quoting.
run() {
	c=$1 p=$2 how=$3
	shift 3
	export HOME="$tmp/$c/home" MARK="$tmp/$c/mark" FIXDIR="$tmp/$c/fix" FIXLOG="$tmp/$c/log"
	mkdir -p "$HOME"
	: >"$FIXLOG"
	case $how in
	tty)
		if [ "$host_os" = darwin ]; then
			PATH=$p perl -MPOSIX -e 'POSIX::setsid(); alarm 30; exec @ARGV' script -q /dev/null sh "$tmp/install.sh" "$@" </dev/null >"$tmp/$c/out" 2>&1
		else
			PATH=$p perl -MPOSIX -e 'POSIX::setsid(); alarm 30; exec @ARGV' script -qec "sh $tmp/install.sh $*" /dev/null </dev/null >"$tmp/$c/out" 2>&1
		fi
		;;
	pipe)
		PATH=$p perl -MPOSIX -e 'POSIX::setsid(); alarm 30; exec @ARGV' sh -s -- "$@" <"$tmp/install.sh" >"$tmp/$c/out" 2>&1
		;;
	*)
		PATH=$p perl -MPOSIX -e 'POSIX::setsid(); alarm 30; exec @ARGV' sh "$tmp/install.sh" "$@" </dev/null >"$tmp/$c/out" 2>&1
		;;
	esac
}

echo "== ok"
fixture "$tmp/ok/fix" "$bin"
if run ok "$stubs:$tools" tty; then ok "ok: exit 0"; else bad "ok: exit $? ($(tr '\n' ' ' <"$tmp/ok/out"))"; fi
[ "$(cat "$tmp/ok/mark" 2>/dev/null)" = "install on a terminal" ] && ok "ok: install ran on the terminal" || bad "ok: install mark $(cat "$tmp/ok/mark" 2>/dev/null)"
grep -q "curl https://github.com/KitSprout/nestbox/releases/download/v9.8.7/SHA256SUMS" "$tmp/ok/log" && ok "ok: SHA256SUMS from the release" || bad "ok: downloads $(cat "$tmp/ok/log")"
grep -q 'SHA256SUMS.sig' "$tmp/ok/log" && bad "ok: the signature was downloaded" || ok "ok: no signature download"
[ -z "$(ls -A "$tmp/ok/home" 2>/dev/null)" ] && ok "ok: nothing left under HOME" || bad "ok: HOME keeps $(ls -A "$tmp/ok/home")"

echo "== args"
fixture "$tmp/args/fix" "$bin"
if run args "$stubs:$tools" tty --entry /srv/nestbox-entry; then ok "args: exit 0"; else bad "args: exit $? ($(tr '\n' ' ' <"$tmp/args/out"))"; fi
[ "$(cat "$tmp/args/mark" 2>/dev/null)" = "install on a terminal" ] && ok "args: install ran on the terminal" || bad "args: install mark $(cat "$tmp/args/mark" 2>/dev/null)"
[ "$(cat "$tmp/args/mark.args" 2>/dev/null)" = "--entry
/srv/nestbox-entry" ] && ok "args: install got the arguments" || bad "args: install got $(cat "$tmp/args/mark.args" 2>/dev/null)"

echo "== bad-hash"
fixture "$tmp/bad/fix" "$bin"
echo tampered >>"$tmp/bad/fix/$name"
if run bad "$stubs:$tools" tty; then bad "bad-hash: exit 0"; else ok "bad-hash: refused"; fi
[ ! -e "$tmp/bad/mark" ] && ok "bad-hash: nothing ran" || bad "bad-hash: the binary ran"
grep -qi 'sha-256\|checksum\|hash' "$tmp/bad/out" && ok "bad-hash: says why" || bad "bad-hash: output $(tr '\n' ' ' <"$tmp/bad/out")"

echo "== no-tty"
fixture "$tmp/notty/fix" "$bin"
if run notty "$stubs:$tools" plain; then ok "no-tty: exit 0 without waiting"; else bad "no-tty: exit $? ($(tr '\n' ' ' <"$tmp/notty/out"))"; fi
[ ! -e "$tmp/notty/mark" ] && ok "no-tty: install not run" || bad "no-tty: install ran: $(cat "$tmp/notty/mark")"
kept="$tmp/notty/home/.local/share/nestbox-install/nestbox"
[ -x "$kept" ] && ok "no-tty: the binary kept" || bad "no-tty: no binary at $kept"
grep -qF "$kept install" "$tmp/notty/out" && ok "no-tty: the command printed" || bad "no-tty: output $(tr '\n' ' ' <"$tmp/notty/out")"

echo "== no-tty-args"
fixture "$tmp/ntargs/fix" "$bin"
entry="/srv/it's my entry"
if run ntargs "$stubs:$tools" pipe --entry "$entry"; then ok "no-tty-args: exit 0"; else bad "no-tty-args: exit $? ($(tr '\n' ' ' <"$tmp/ntargs/out"))"; fi
[ ! -e "$tmp/ntargs/mark" ] && ok "no-tty-args: install not run" || bad "no-tty-args: install ran: $(cat "$tmp/ntargs/mark")"
kept="$tmp/ntargs/home/.local/share/nestbox-install/nestbox"
grep -qF "$kept install --entry '/srv/it'\''s my entry'" "$tmp/ntargs/out" && ok "no-tty-args: the arguments printed quoted" || bad "no-tty-args: output $(tr '\n' ' ' <"$tmp/ntargs/out")"
# The printed command, run as a person pastes it, gives install the same
# arguments.
line=$(grep -F "$kept install" "$tmp/ntargs/out")
(MARK="$tmp/ntargs/mark" sh -c "$line" </dev/null) && [ "$(cat "$tmp/ntargs/mark.args" 2>/dev/null)" = "--entry
$entry" ] && ok "no-tty-args: the printed command gives install the arguments" || bad "no-tty-args: the printed command gave $(cat "$tmp/ntargs/mark.args" 2>/dev/null)"

echo "== wget-only"
fixture "$tmp/wget/fix" "$bin"
if run wget "$wgetonly:$tools" tty; then ok "wget-only: exit 0"; else bad "wget-only: exit $? ($(tr '\n' ' ' <"$tmp/wget/out"))"; fi
grep -q '^wget ' "$tmp/wget/log" && ok "wget-only: wget used" || bad "wget-only: log $(cat "$tmp/wget/log")"
[ "$(cat "$tmp/wget/mark" 2>/dev/null)" = "install on a terminal" ] && ok "wget-only: install ran" || bad "wget-only: no install"

echo "== unsupported-arch"
fixture "$tmp/arch/fix" "$bin"
if STUB_ARCH=mips run arch "$stubs:$tools" plain; then bad "unsupported-arch: exit 0"; else ok "unsupported-arch: refused"; fi
grep -q 'mips' "$tmp/arch/out" && ok "unsupported-arch: names the architecture" || bad "unsupported-arch: output $(tr '\n' ' ' <"$tmp/arch/out")"
[ ! -s "$tmp/arch/log" ] && ok "unsupported-arch: nothing downloaded" || bad "unsupported-arch: downloaded $(cat "$tmp/arch/log")"

echo "$pass passed, $failn failed"
[ "$failn" = 0 ]
