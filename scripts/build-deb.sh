#!/bin/sh
# Builds build/byonas_<version>_<arch>.deb with dpkg-deb: no debhelper, no
# build dependencies beyond Go and dpkg. Run "make web" first (make deb does).
#
# VERSION defaults to the tag on HEAD; between tags it is the last tag with
# +git<date>.<commit> (0.1.0+git...), which dpkg sorts after that release and
# before the next one, or 0.0.0~git... before the first tag. ARCH is a Debian
# architecture that Go knows by the same name (amd64, arm64); byonasd uses cgo
# for PAM, so another ARCH than this machine's needs a C cross compiler for it
# in CC, such as aarch64-linux-gnu-gcc (package gcc-aarch64-linux-gnu).
set -eu
umask 022
cd "$(dirname "$0")/.."

arch=${ARCH:-amd64}
if [ -z "${VERSION:-}" ]; then
	if tag=$(git describe --tags --exact-match 2>/dev/null); then
		VERSION=${tag#v}
	else
		dev="git$(git log -1 --format=%cd --date=format:%Y%m%d%H%M%S).$(git rev-parse --short HEAD)"
		if last=$(git describe --tags --abbrev=0 2>/dev/null); then
			VERSION="${last#v}+$dev"
		else
			VERSION="0.0.0~$dev"
		fi
	fi
fi

if [ ! -f web/dist/index.html ]; then
	echo "web/dist/index.html is missing: run make web first" >&2
	exit 1
fi

root=build/deb
rm -rf "$root"
mkdir -p "$root/DEBIAN" "$root/usr/sbin" "$root/usr/bin" "$root/etc/pam.d" \
	"$root/usr/lib/systemd/system" "$root/usr/share/doc/byonas"

if [ "$arch" != "$(go env GOARCH)" ] && [ -z "${CC:-}" ]; then
	echo "byonasd needs cgo (PAM): build $arch on an $arch machine, or give a C cross compiler for $arch in CC" >&2
	exit 1
fi
# Every program knows the version it was built as.
vpkg=github.com/gsid-nl/byonas/internal/version
# byonasd: cgo, for PAM (libpam is loaded at run time, no headers needed).
# byonas-web: pure Go, static.
GOOS=linux GOARCH="$arch" CGO_ENABLED=1 \
	go build -trimpath -ldflags "-s -w -X $vpkg.Version=$VERSION" -o "$root/usr/sbin/byonasd" ./cmd/byonasd
GOOS=linux GOARCH="$arch" CGO_ENABLED=0 \
	go build -trimpath -ldflags "-s -w -X $vpkg.Version=$VERSION" -o "$root/usr/bin/byonas-web" ./cmd/byonas-web
# byonas-agent, for the machines that back up to the NAS: byonas-web offers
# it on the Backups page. Pure Go, so every architecture builds here.
mkdir -p "$root/usr/share/byonas/agent"
for a in amd64 arm64; do
	GOOS=linux GOARCH="$a" CGO_ENABLED=0 \
		go build -trimpath -ldflags "-s -w -X $vpkg.Version=$VERSION" \
		-o "$root/usr/share/byonas/agent/byonas-agent-linux-$a" ./cmd/byonas-agent
done
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 \
	go build -trimpath -ldflags "-s -w -X $vpkg.Version=$VERSION" \
	-o "$root/usr/share/byonas/agent/byonas-agent-windows-amd64.exe" ./cmd/byonas-agent

install -m 0644 packaging/systemd/byonasd.service packaging/systemd/byonas-web.service \
	packaging/systemd/byonas-snapshots.service packaging/systemd/byonas-snapshots.timer \
	packaging/systemd/byonas-backup.service packaging/systemd/byonas-backup.timer \
	packaging/systemd/byonas-offsite.service packaging/systemd/byonas-offsite.timer \
	"$root/usr/lib/systemd/system/"
install -m 0644 LICENSE "$root/usr/share/doc/byonas/copyright"
mkdir -p "$root/etc/default"
install -m 0644 packaging/pam/byonas "$root/etc/pam.d/byonas"
install -m 0644 packaging/default/byonas-web "$root/etc/default/byonas-web"
install -m 0644 packaging/default/byonasd "$root/etc/default/byonasd"
printf '%s\n' /etc/pam.d/byonas /etc/default/byonas-web /etc/default/byonasd >"$root/DEBIAN/conffiles"
install -m 0755 packaging/debian/postinst packaging/debian/prerm packaging/debian/postrm \
	"$root/DEBIAN/"

size=$(du -sk --exclude=DEBIAN "$root" | cut -f1)
sed -e "s/@VERSION@/$VERSION/" -e "s/@ARCH@/$arch/" -e "s/@SIZE@/$size/" \
	packaging/debian/control >"$root/DEBIAN/control"

out="build/byonas_${VERSION}_${arch}.deb"
dpkg-deb --root-owner-group -Zxz --build "$root" "$out" >/dev/null
echo "$out"
