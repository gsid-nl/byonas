#!/bin/sh
# Sets up the VPN to your NAS on this computer, for NetworkManager, which
# runs the network on most Linux desktops. byonas made this file for one
# computer and it holds that computer's key: keep it to yourself.
#
#   sudo sh @NAME@-vpn.sh
#
# After that there is "@TITLE@" in the applications menu, to turn the
# VPN on and off, and the command @NAME@-vpn. This file removes itself when it
# is done. To take everything away again: sudo @NAME@-vpn remove
set -eu

name='@NAME@'
nas='@ADDRESS@'
cmd=/usr/local/bin/$name-vpn
menu=/usr/local/share/applications/$name-vpn.desktop

die() {
	printf '\nThe VPN was not set up: %s\n' "$*" >&2
	exit 1
}

[ "$(id -u)" = 0 ] || die "this needs root. Run: sudo sh $0"
[ "$(nmcli -t -f RUNNING general 2>/dev/null)" = running ] ||
	die "NetworkManager does not run here. In byonas, take the WireGuard file instead (Something else)."

# One that is there already makes place: a new code, or an earlier try.
type=$(nmcli -g connection.type connection show "$name" 2>/dev/null || true)
case $type in
'') ;;
wireguard) nmcli connection delete "$name" >/dev/null ;;
*) die "there is a network connection called $name already. Rename that one first." ;;
esac
if ip link show "$name" >/dev/null 2>&1; then
	die "there is a network interface $name already. From wg-quick? Then first: sudo wg-quick down $name"
fi

umask 077
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
cat >"$tmp/$name.conf" <<'CONF'
@CONF@
CONF
nmcli connection import type wireguard file "$tmp/$name.conf" >/dev/null || die "NetworkManager did not take it (above is why)."
# Not by itself at the start. And a high metric: at home the direct way to
# the home network goes first, so a VPN left on does no harm there.
nmcli connection modify "$name" connection.autoconnect no ipv4.route-metric 5000
nmcli connection down "$name" >/dev/null 2>&1 || true

umask 022
mkdir -p "$(dirname "$cmd")" "$(dirname "$menu")"
cat >"$cmd" <<SWITCH
#!/bin/sh
# Turns the VPN to your NAS on and off. Made by byonas.
name='$name' nas='$nas' menu='$menu'
SWITCH
cat >>"$cmd" <<'SWITCH'
is_on() { nmcli -g GENERAL.STATE connection show "$name" 2>/dev/null | grep -q '^activated'; }
answers() {
	for i in 1 2 3 4 5 6; do ping -c 1 -W 2 "$nas" >/dev/null 2>&1 && return 0; done
	return 1
}
say() {
	echo "$1. $2"
	if [ -n "${DISPLAY:-}${WAYLAND_DISPLAY:-}" ] && command -v notify-send >/dev/null 2>&1; then
		notify-send -i network-vpn "$1" "$2" || true
	fi
}
on() {
	if ! out=$(nmcli connection up "$name" 2>&1); then
		say "The VPN does not turn on" "$out"
		exit 1
	fi
	if answers; then
		say "The VPN is on" "You are home"
	else
		say "The VPN is on, but the NAS does not answer" "At home that can be normal: you do not need it there. Away, check the internet here and the VPN page of byonas"
		return 1
	fi
}
off() { nmcli connection down "$name" >/dev/null && say "The VPN is off" "You use this network directly"; }
case ${1:-toggle} in
on) on ;;
off) off ;;
toggle) if is_on; then off; else on; fi ;;
status) if is_on; then echo on; else echo off; fi ;;
remove)
	[ "$(id -u)" = 0 ] || { echo "this needs root: sudo $0 remove" >&2; exit 1; }
	nmcli connection delete "$name"
	rm -f "$menu" "$0"
	;;
*)
	echo "usage: $(basename "$0") [on|off|status|remove]" >&2
	exit 2
	;;
esac
SWITCH
chmod 755 "$cmd"
cat >"$menu" <<MENU
[Desktop Entry]
Type=Application
Name=@TITLE@
Comment=Turn the VPN to your NAS on or off
Exec=$cmd toggle
Icon=network-vpn
Terminal=false
Categories=Network;
MENU

echo "The VPN is set up. Trying it:"
DISPLAY='' WAYLAND_DISPLAY='' "$cmd" on || "$cmd" off >/dev/null 2>&1 || true
cat <<END

Turn it on and off with "@TITLE@" in the applications menu, or here:

  $name-vpn on
  $name-vpn off

With the VPN on, byonas is at @URL@
END
case $0 in *"$name"-vpn*.sh) rm -f "$0" ;; esac
