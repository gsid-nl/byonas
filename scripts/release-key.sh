#!/bin/sh
# Makes the key that signs the byonas releases: once, on the machine of the
# person who releases. gpg asks for a passphrase, and keeps the private key on
# this machine. The public key goes in packaging/release-key.asc and in
# scripts/install.sh; commit both. scripts/sign-release.sh signs with it.
set -eu
cd "$(dirname "$0")/.."
GPG_TTY=$(tty) || GPG_TTY=
export GPG_TTY # for a passphrase prompt in the terminal

pub=packaging/release-key.asc
install=scripts/install.sh
uid="byonas releases (https://github.com/gsid-nl/byonas)"

if [ -e "$pub" ]; then
	echo "$pub is there already: byonas trusts that key, so a new one needs a plan" >&2
	exit 1
fi

fingerprint() {
	gpg --with-colons --list-secret-keys "=$uid" 2>/dev/null | awk -F: '$1 == "fpr" { print $10; exit }'
}
fpr=$(fingerprint)
if [ -z "$fpr" ]; then
	gpg --quick-generate-key "$uid" ed25519 sign never
	fpr=$(fingerprint)
fi
[ -n "$fpr" ] || { echo "gpg made no key" >&2; exit 1; }

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
gpg --armor --export-options export-minimal --export "$fpr" >"$tmp/key"
awk -v key="$tmp/key" '
	/^KEY$/ { skip = 0 }
	!skip { print }
	/<<.KEY.$/ { while ((getline line <key) > 0) print line; skip = 1; n++ }
	END { exit n != 1 }
' "$install" >"$tmp/install.sh" || { echo "$install has no place for the key" >&2; exit 1; }
cat "$tmp/install.sh" >"$install"
install -m 0644 "$tmp/key" "$pub"

echo "The release key is $fpr"
echo "Its public half is in $pub and $install: commit both."
echo "Without the private key no byonas can be updated from its own pages, so keep a copy"
echo "of it off this machine, with the passphrase: gpg --armor --export-secret-keys $fpr"
