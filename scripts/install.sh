#!/bin/sh
# Installs byonas: checks that it can run on this machine, then downloads
# the newest release from GitHub, checks it against the release's SHA256SUMS
# and installs it with apt.
#
#   curl -fsSL https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh
#   wget -qO- https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh
#
# Without sudo, become root with "su -" first and end the line in "| sh".
# BYONAS_VERSION=0.1.0 installs that release instead of the newest.
#
# Nothing changes before every check has passed. The only change besides the
# package is the contrib section in Debian's apt sources, where ZFS lives; the
# file it was in is kept next to it as <file>.byonas-bak.
set -eu

REPO=gsid-nl/byonas
NEED_MB=500
PORT=8443

failed=0
ok() { printf '  ok      %s\n' "$*"; }
note() { printf '  note    %s\n' "$*"; }
fail() {
	printf '  FAILED  %s\n' "$*"
	failed=1
}
die() {
	printf '\nbyonas was not installed: %s\n' "$*" >&2
	exit 1
}

fetch() { # url file
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --retry 2 -o "$2" "$1"
	else
		wget -q -O "$2" "$1"
	fi
}

echo "Checking this machine"

if [ "$(id -u)" = 0 ]; then
	ok "running as root"
else
	fail "this needs root: put sudo before sh, or become root with su - first"
fi

ID= VERSION_CODENAME= PRETTY_NAME=
[ -r /etc/os-release ] && . /etc/os-release
if [ "$ID" = debian ] && [ "$VERSION_CODENAME" = trixie ]; then
	ok "$PRETTY_NAME"
else
	fail "byonas needs Debian 13 (trixie); this is ${PRETTY_NAME:-not Debian}"
fi

arch=$(dpkg --print-architecture 2>/dev/null || echo unknown)
if [ "$arch" = amd64 ]; then
	ok "amd64"
else
	fail "byonas is built for amd64 only; this is $arch"
fi

if [ -d /run/systemd/system ]; then
	ok "systemd runs"
else
	fail "systemd does not run here (a container or a chroot?): byonas runs as systemd services"
fi

free=$(df -Pm / /var 2>/dev/null | awk 'NR > 1 && (min == "" || $4 < min) { min = $4 } END { print min + 0 }')
if [ "$free" -ge "$NEED_MB" ]; then
	ok "$free MB free for the system"
else
	fail "only $free MB free on / or /var; byonas and what it pulls in need about $NEED_MB MB"
fi

if command -v curl >/dev/null 2>&1 || command -v wget >/dev/null 2>&1; then
	ok "curl or wget to download with"
else
	fail "neither curl nor wget is installed: apt install curl"
fi

if dpkg-query -W -f '${Status}' openmediavault 2>/dev/null | grep -q installed; then
	note "openmediavault is installed: it writes the same files (smb.conf, exports); use one panel, not both"
fi

current=
if dpkg-query -W -f '${Status}' byonas 2>/dev/null | grep -q 'ok installed'; then
	current=$(dpkg-query -W -f '${Version}' byonas)
	note "byonas $current is installed already"
elif command -v ss >/dev/null 2>&1 && [ -n "$(ss -Hltn "sport = :$PORT" 2>/dev/null)" ]; then
	note "port $PORT is in use: set another for byonas in /etc/default/byonas-web after the install"
fi

admins=$(getent group sudo | cut -d: -f4)
if [ -n "$admins" ]; then
	ok "who can log in: $(echo "$admins" | sed 's/,/, /g') (the sudo group)"
else
	note "nobody is in the sudo group yet, and only its members can log in to byonas"
fi

if command -v zpool >/dev/null 2>&1; then
	ok "ZFS $(cat /sys/module/zfs/version 2>/dev/null || echo 'is installed')"
else
	note "ZFS is not installed; byonas works without it, but recommends it"
fi
sb=/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c
if [ -r "$sb" ] && [ "$(od -An -tu1 -j4 -N1 "$sb" | tr -d ' ')" = 1 ]; then
	note "Secure Boot is on: a ZFS module built here must be signed, and its key enrolled at the console"
fi

[ "$failed" = 0 ] || die "fix what FAILED above and run this again."

echo
echo "Finding the release"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# apt reads the package as its _apt user.
chmod 755 "$tmp"
if [ -n "${BYONAS_VERSION:-}" ]; then
	base=https://github.com/$REPO/releases/download/$BYONAS_VERSION
else
	base=https://github.com/$REPO/releases/latest/download
fi
fetch "$base/SHA256SUMS" "$tmp/SHA256SUMS" || die "could not download $base/SHA256SUMS; is the internet reachable?"
deb=$(awk '$2 ~ /^byonas_.*_amd64\.deb$/ { print $2; exit }' "$tmp/SHA256SUMS")
[ -n "$deb" ] || die "the release lists no byonas package in SHA256SUMS"
version=${deb#byonas_}
version=${version%_amd64.deb}
ok "byonas $version"

if [ -n "$current" ] && dpkg --compare-versions "$current" ge "$version"; then
	echo
	echo "byonas $current is installed, and that is not older than $version: nothing to do."
	exit 0
fi

fetch "$base/$deb" "$tmp/$deb" || die "could not download $base/$deb"
(cd "$tmp" && grep " $deb\$" SHA256SUMS | sha256sum -c --quiet -) || die "$deb does not match its checksum in SHA256SUMS"
chmod 644 "$tmp/$deb"
ok "$deb matches SHA256SUMS"

echo
echo "Enabling contrib in Debian's apt sources (ZFS is there)"
contrib=
f=/etc/apt/sources.list.d/debian.sources
if [ -f "$f" ] && grep '^Components:' "$f" | grep -qv contrib; then
	cp -p "$f" "$f.byonas-bak"
	sed -i '/^Components:/{/contrib/!s/$/ contrib/}' "$f"
	contrib=" $f"
fi
# One-line sources of trixie with Debian's main, except a CD or DVD.
f=/etc/apt/sources.list
line='^[[:space:]]*deb(-src)?[[:space:]]+(\[[^]]*\][[:space:]]+)?[^[:space:]c][^[:space:]]*[[:space:]]+trixie(-[a-z]+)?[[:space:]](.*[[:space:]])?main([[:space:]]|$)'
if [ -f "$f" ] && grep -E "$line" "$f" | grep -Evq '[[:space:]]contrib([[:space:]]|$)'; then
	cp -p "$f" "$f.byonas-bak"
	sed -i -E "/$line/{/[[:space:]]contrib([[:space:]]|\$)/!s/\$/ contrib/}" "$f"
	contrib="$contrib $f"
fi
if [ -n "$contrib" ]; then
	ok "added to$contrib"
else
	ok "it was on already"
fi

echo
echo "Installing (apt, a minute or two)"
# apt's own output goes to a log, shown when it fails. needrestart has
# nothing to restart for a new package.
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
log=$tmp/apt.log
if ! { apt-get -q update && apt-get -q -y install "$tmp/$deb"; } >"$log" 2>&1; then
	tail -n 20 "$log"
	die "apt could not install $deb (its last lines are above)"
fi
ok "byonas $version is installed"

if [ -z "$admins" ]; then
	users=$(getent passwd | awk -F: '$3 >= 1000 && $3 < 60000 { printf "%s ", $1 }')
	who=
	if [ -n "$users" ] && (exec </dev/tty) 2>/dev/null; then
		echo
		printf 'Which account may log in to byonas? It joins the sudo group. (%s; empty: none) ' "${users% }"
		read -r who </dev/tty || who=
	fi
	if [ -n "$who" ] && echo " $users" | grep -q " $who "; then
		usermod -a -G sudo "$who"
		admins=$who
		ok "$who is in the sudo group"
	else
		[ -z "$who" ] || note "$who is not an account here"
		note "to log in, put your account in the sudo group: usermod -a -G sudo <name>"
	fi
fi

listen=$(sed -n 's/^BYONAS_WEB_ARGS=.*-listen[= ]\([^ "]*\).*/\1/p' /etc/default/byonas-web 2>/dev/null)
port=${listen##*:}
port=:${port:-$PORT}
[ "$port" != :443 ] || port=
ip=$(hostname -I 2>/dev/null | awk '{ print $1 }')
echo
echo "Open https://$(hostname)$port/ or https://${ip:-<this machine>}$port/"
[ -z "$admins" ] || echo "and log in as $(echo "$admins" | sed 's/,/ or /g'), with that account's password."
echo "The browser warns about the certificate the first time: byonas made it itself."
