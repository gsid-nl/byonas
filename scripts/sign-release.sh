#!/bin/sh
# Signs a release and publishes it:
#
#   scripts/sign-release.sh 0.3.4
#
# The release workflow on GitHub leaves a release as a draft. This downloads
# it, checks that it is complete and belongs to the tag in this clone, signs
# SHA256SUMS with the release key (scripts/release-key.sh; gpg asks for the
# passphrase), uploads SHA256SUMS.asc and publishes the release. The files
# themselves come from GitHub's build: the signature says who released them,
# not that they were built here. Run it again when it stopped halfway; a
# release that is public already only gets its signature.
set -eu
cd "$(dirname "$0")/.."
GPG_TTY=$(tty) || GPG_TTY=
export GPG_TTY # for a passphrase prompt in the terminal

REPO=gsid-nl/byonas
key=packaging/release-key.asc

die() {
	echo "not signed: $*" >&2
	exit 1
}

[ $# = 1 ] || { echo "usage: scripts/sign-release.sh <version>" >&2; exit 2; }
v=$1
[ -f "$key" ] || die "there is no $key: make the key first, with scripts/release-key.sh"
fpr=$(gpg --show-keys --with-colons "$key" | awk -F: '$1 == "fpr" { print $10; exit }')
gpg --list-secret-keys "$fpr" >/dev/null 2>&1 || die "the private key $fpr is not on this machine"

here=$(git rev-parse -q --verify "refs/tags/$v") || die "there is no tag $v in this clone"
there=$(git ls-remote "https://github.com/$REPO.git" "refs/tags/$v" | cut -f1)
[ "$here" = "$there" ] || die "tag $v is $here here and ${there:-not there} on GitHub"

draft=$(gh release view "$v" -R "$REPO" --json isDraft -q .isDraft) ||
	die "GitHub has no release $v yet: see https://github.com/$REPO/actions"

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
files=$tmp/files
gh release download "$v" -R "$REPO" -D "$files"
rm -f "$files/SHA256SUMS.asc"

(cd "$files" && sha256sum -c --quiet --strict SHA256SUMS) || die "the files do not match SHA256SUMS"
for f in "$files"/*; do
	f=${f##*/}
	[ "$f" = SHA256SUMS ] || awk -v f="$f" '$2 == f { ok = 1 } END { exit !ok }' "$files/SHA256SUMS" ||
		die "$f is not in SHA256SUMS"
done
for arch in amd64 arm64; do
	deb=$files/byonas_${v}_$arch.deb
	[ -f "$deb" ] || die "the release has no ${deb##*/}"
	[ "$(dpkg-deb -f "$deb" Version) $(dpkg-deb -f "$deb" Architecture)" = "$v $arch" ] ||
		die "${deb##*/} says it is another version or architecture"
done
git show "$v:scripts/install.sh" | cmp -s - "$files/install.sh" || die "install.sh is not the one in tag $v"

echo "byonas $v, commit $(git rev-parse --short "$v^{commit}"):"
sed 's/^/  /' "$files/SHA256SUMS"
gpg --armor --local-user "$fpr!" --output "$files/SHA256SUMS.asc" --detach-sign "$files/SHA256SUMS"
gpg --dearmor <"$key" >"$tmp/key.gpg"
gpgv --quiet --keyring "$tmp/key.gpg" "$files/SHA256SUMS.asc" "$files/SHA256SUMS" 2>/dev/null ||
	die "the signature does not check out against $key"

gh release upload "$v" -R "$REPO" --clobber "$files/SHA256SUMS.asc"
if [ "$draft" = true ]; then
	gh release edit "$v" -R "$REPO" --draft=false --latest >/dev/null
fi
echo "signed and published: https://github.com/$REPO/releases/tag/$v"
