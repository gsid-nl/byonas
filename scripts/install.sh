#!/bin/sh
# Installs byonas: checks that it can run on this machine (Debian 13, or
# Raspberry Pi OS based on it, on amd64 or arm64), then downloads the newest
# release from GitHub, checks the release's signature and checksums and
# installs it with apt.
#
#   curl -fsSL https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh
#   wget -qO- https://github.com/gsid-nl/byonas/releases/latest/download/install.sh | sudo sh
#
# Without sudo, become root with "su -" first and end the line in "| sh".
#
# It asks two things on the terminal, before it changes anything: whether to
# install ZFS (when it is not there), and which account may log in (when
# nobody is in the sudo group). Without a terminal the answers come from
# these, else they are no:
#
#   BYONAS_ZFS=yes      install ZFS
#   BYONAS_ADMIN=name   put this account in the sudo group
#   BYONAS_VERSION=0.1.0  that release instead of the newest
#
# Nothing changes before every check has passed. Installing ZFS turns on the
# contrib section in Debian's apt sources, where ZFS lives; the file it was in
# is kept next to it as <file>.byonas-bak. With Secure Boot on, DKMS signs the
# module with its own key, and mokutil puts that key forward to be confirmed
# at the next boot. Whoever misses that screen runs this again.
set -eu

REPO=gsid-nl/byonas
NEED_MB=500
PORT=8443

# The key the releases are signed with, the same as packaging/release-key.asc
# (scripts/release-key.sh writes both).
release_key() {
	cat <<'KEY'
-----BEGIN PGP PUBLIC KEY BLOCK-----

mDMEayJhhBYJKwYBBAHaRw8BAQdA6UUjhcEF/RUCoZCrjOyUgGVOrrBNLjlWP+bg
lEK6xOi0M2J5b25hcyByZWxlYXNlcyAoaHR0cHM6Ly9naXRodWIuY29tL2dzaWQt
bmwvYnlvbmFzKYiTBBMWCgA7FiEEP00OPWO+JPVE1Zf1bErYjkdupqAFAmsiYYQC
GwMFCwkIBwICIgIGFQoJCAsCBBYCAwECHgcCF4AACgkQbErYjkdupqBIaAEA+dPx
muW2oImPW5QgozFcbTqLkrT60gfbH+JUae9uyC0A/RVH0Ed36ljUKJCLT6CmulHB
rlhrjVdTbkTA3QXv3FoC
=qpW7
-----END PGP PUBLIC KEY BLOCK-----
KEY
}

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
case $arch in
amd64 | arm64) ok "$arch" ;;
*) fail "byonas is built for amd64 and arm64; this is $arch" ;;
esac
model=
if [ -r /proc/device-tree/model ]; then model=$(tr -d '\000' </proc/device-tree/model); fi
case $model in
"Raspberry Pi"*)
	if grep -rqs archive.raspberrypi.com /etc/apt/sources.list /etc/apt/sources.list.d/; then
		ok "$model, Raspberry Pi OS"
	else
		ok "$model"
	fi
	;;
esac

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

# apt checks Debian's own signatures with sqv, so every Debian 13 has it.
if command -v sqv >/dev/null 2>&1; then
	ok "sqv to check the release's signature with"
else
	fail "sqv is not installed: apt install sqv"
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

secureboot=
sb=/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c
if [ -r "$sb" ] && [ "$(od -An -tu1 -j4 -N1 "$sb" | tr -d ' ')" = 1 ]; then
	secureboot=1
fi
# The key DKMS signs the modules it builds with.
key=/var/lib/dkms/mok.pub
key_confirmed() { mokutil --test-key "$key" 2>/dev/null | grep -q 'already enrolled'; }
have_zfs= need_key=
if command -v zpool >/dev/null 2>&1; then
	have_zfs=1
	if [ -r /sys/module/zfs/version ]; then
		ok "ZFS $(cat /sys/module/zfs/version)"
	elif [ -n "$secureboot" ] && [ -r "$key" ] && ! key_confirmed; then
		# The blue screen at the boot was missed, or never asked for.
		need_key=1
		note "ZFS is installed, but Secure Boot does not load it: its key is not confirmed yet"
	else
		note "ZFS is installed, but its module is not loaded: modprobe zfs says why"
	fi
else
	note "ZFS is not installed; byonas works without it, but recommends it"
	[ -z "$secureboot" ] || note "Secure Boot is on: a ZFS module built here has to be signed"
fi

[ "$failed" = 0 ] || die "fix what FAILED above and run this again."

# The questions come first, so that the rest runs by itself. Without a
# terminal (a script, cloud-init) the answers come from BYONAS_ZFS and
# BYONAS_ADMIN, or are no.
tty=
(exec </dev/tty) 2>/dev/null && tty=1

zfs=${BYONAS_ZFS:-}
if [ -z "$have_zfs" ] && [ -z "$zfs" ] && [ -n "$tty" ]; then
	echo
	echo "ZFS checks every file for silent corruption and makes snapshots; byonas is built"
	echo "around it. Installing it builds a kernel module on this machine (5 to 10 minutes)."
	if [ -n "$secureboot" ]; then
		echo "With Secure Boot on, the module is signed with a key made here, and you confirm"
		echo "that key once, at the next boot, with a screen and keyboard on this machine."
	fi
	printf 'Install ZFS? [Y/n] '
	read -r a </dev/tty || a=n
	case $a in [nN]*) zfs=no ;; *) zfs=yes ;; esac
fi
[ -z "$have_zfs" ] && [ "$zfs" = yes ] || zfs=no

users=$(getent passwd | awk -F: '$3 >= 1000 && $3 < 60000 { printf "%s ", $1 }')
who=${BYONAS_ADMIN:-}
if [ -z "$admins" ] && [ -z "$who" ] && [ -n "$users" ] && [ -n "$tty" ]; then
	echo
	printf 'Which account may log in to byonas? It joins the sudo group. (%s; empty: none) ' "${users% }"
	read -r who </dev/tty || who=
fi
if [ -n "$who" ] && ! echo " $users" | grep -q " $who "; then
	note "$who is not an account here, so nobody joins the sudo group"
	who=
fi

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
fetch "$base/SHA256SUMS.asc" "$tmp/SHA256SUMS.asc" || die "could not download $base/SHA256SUMS.asc. Releases before 0.3.4 are not signed: those install with their own install.sh"
release_key >"$tmp/release-key.asc"
sqv --keyring "$tmp/release-key.asc" "$tmp/SHA256SUMS.asc" "$tmp/SHA256SUMS" >/dev/null 2>&1 ||
	die "the signature of this release is not from the byonas release key, so nothing was changed"
ok "the release is signed with the byonas release key"
deb=$(awk -v want="_$arch.deb" '$2 ~ /^byonas_/ && substr($2, length($2) - length(want) + 1) == want { print $2; exit }' "$tmp/SHA256SUMS")
[ -n "$deb" ] || die "the release has no byonas package for $arch in SHA256SUMS"
version=${deb#byonas_}
version=${version%_"$arch".deb}
if [ -n "$current" ] && dpkg --compare-versions "$current" ge "$version"; then
	ok "byonas $version; $current is installed, and that is not older"
	deb=
else
	ok "byonas $version"
	fetch "$base/$deb" "$tmp/$deb" || die "could not download $base/$deb"
	(cd "$tmp" && grep " $deb\$" SHA256SUMS | sha256sum -c --quiet -) || die "$deb does not match its checksum in SHA256SUMS"
	chmod 644 "$tmp/$deb"
	ok "$deb matches SHA256SUMS"
fi

if [ "$zfs" = yes ]; then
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
fi

# apt's own output goes to a log, shown when it fails. needrestart has
# nothing to restart for new packages.
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
log=$tmp/apt.log
run_apt() { # what to say when it fails, then apt-get's arguments
	what=$1
	shift
	if ! apt-get -q -y "$@" >"$log" 2>&1; then
		tail -n 20 "$log"
		die "$what (apt's last lines are above)"
	fi
}
if [ -n "$deb" ] || [ "$zfs" = yes ]; then
	run_apt "apt-get update failed" update
fi
if [ -n "$deb" ]; then
	echo
	echo "Installing byonas (a minute or two)"
	run_apt "apt could not install $deb" install "$tmp/$deb"
	ok "byonas $version is installed"
fi

mok=
if [ "$zfs" = yes ]; then
	echo
	echo "Installing ZFS (5 to 10 minutes: the module is built for this kernel)"
	kernel=$(uname -r)
	pkgs="linux-headers-$kernel zfs-dkms zfsutils-linux"
	# The headers of the kernels to come, so the module is built for them
	# too: Debian's (6.12.57+deb13-amd64) and the Raspberry Pi's
	# (6.12.47+rpt-rpi-2712).
	case $kernel in
	*+deb13-*) pkgs="$pkgs linux-headers-${kernel#*+deb13-}" ;;
	*+rpt-*) pkgs="$pkgs linux-headers-${kernel#*+rpt-}" ;;
	esac
	[ -z "$secureboot" ] || pkgs="$pkgs mokutil"
	# shellcheck disable=SC2086
	run_apt "apt could not install ZFS" install $pkgs
	ok "zfs-dkms and zfsutils-linux are installed"

	if [ -n "$secureboot" ] && ! key_confirmed; then
		need_key=1
	elif modprobe zfs 2>/dev/null; then
		ok "ZFS $(cat /sys/module/zfs/version) is loaded"
	else
		note "the ZFS module does not load yet: modprobe zfs says why"
	fi
fi

if [ -n "$need_key" ]; then
	if mokutil --list-new 2>/dev/null | grep -q .; then
		mok=1
		note "a key is waiting to be confirmed at the next boot already"
	elif [ -n "$tty" ]; then
		echo
		echo "The ZFS module is signed with DKMS's key ($key). Secure Boot loads it once you"
		echo "confirm that key at the next boot. Choose a password for that, used once. Letters"
		echo "and digits are safest: that screen reads every keyboard as a US one."
		if mokutil --import "$key" </dev/tty; then
			mok=1
			ok "the key waits for you at the next boot"
		else
			note "the key was not put forward; again with: mokutil --import $key"
		fi
	else
		note "to load ZFS under Secure Boot, run mokutil --import $key and confirm it at the next boot"
	fi
fi

if [ -n "$who" ]; then
	usermod -a -G sudo "$who"
	admins=$who
	ok "$who is in the sudo group"
elif [ -z "$admins" ]; then
	note "to log in, put your account in the sudo group: usermod -a -G sudo <name>"
fi

listen=$(sed -n 's/^BYONAS_WEB_ARGS=.*-listen[= ]\([^ "]*\).*/\1/p' /etc/default/byonas-web 2>/dev/null)
port=${listen##*:}
port=:${port:-$PORT}
[ "$port" != :443 ] || port=
ip=$(hostname -I 2>/dev/null | awk '{ print $1 }')
echo
if [ -n "$mok" ]; then
	echo "Reboot with a screen and keyboard on this machine. A blue screen (MokManager)"
	echo "comes up, and boots on after 10 seconds: press a key before that. Then choose"
	echo "Enroll MOK, Continue, Yes, type the password you chose, and Reboot. After that"
	echo "ZFS loads by itself. Missed it? The key no longer waits then: run this again."
	echo
fi
echo "Open https://$(hostname)$port/ or https://${ip:-<this machine>}$port/"
[ -z "$admins" ] || echo "and log in as $(echo "$admins" | sed 's/,/ or /g'), with that account's password."
echo "The browser warns about the certificate the first time: byonas made it itself."
