package updates

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const debianSources = `Types: deb deb-src
URIs: http://deb.debian.org/debian/
Suites: trixie trixie-updates
Components: main non-free-firmware
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg

# security
Types: deb
URIs: http://security.debian.org/debian-security/
Suites: trixie-security
Components: main non-free-firmware non-free
Signed-By: /usr/share/keyrings/debian-archive-keyring.gpg

Types: deb
URIs: http://deb.debian.org/debian/
Suites: trixie-backports
Components: main
Enabled: no

Types: deb deb-src
URIs: mirror+file:///etc/apt/mirrors/debian.list
Suites: trixie trixie-updates trixie-backports
Components: main contrib
`

const oneLine = `# deb cdrom:[Debian GNU/Linux 13.0.0 _Trixie_]/ trixie main non-free-firmware
deb cdrom:[Debian GNU/Linux 13.0.0 _Trixie_]/ trixie main non-free-firmware
deb http://ftp.nl.debian.org/debian/ trixie main contrib
deb [arch=amd64 signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/debian trixie stable
deb https://repo.example.org/apt trixie main
deb http://deb.debian.org/debian bookworm main
`

func TestEnableComponents(t *testing.T) {
	m, f, dir := setup(t)
	m.AptDir, m.Distro = filepath.Join(dir, "apt"), filepath.Join(dir, "os-release")
	os.MkdirAll(filepath.Join(m.AptDir, "sources.list.d"), 0o755)
	os.WriteFile(m.Distro, []byte("PRETTY_NAME=\"Debian GNU/Linux 13 (trixie)\"\nVERSION_CODENAME=trixie\n"), 0o644)
	deb822 := filepath.Join(m.AptDir, "sources.list.d", "debian.sources")
	list := filepath.Join(m.AptDir, "sources.list")
	os.WriteFile(deb822, []byte(debianSources), 0o644)
	os.WriteFile(list, []byte(oneLine), 0o644)

	if err := m.InstallPackage(context.Background(), "gpu-intel"); err != nil {
		t.Fatal(err)
	}
	if run := f.calls[len(f.calls)-1]; !strings.Contains(run, "install firmware-intel-graphics intel-media-va-driver-non-free vainfo;") {
		t.Errorf("ran %s", run)
	}
	b, _ := os.ReadFile(deb822)
	want := strings.Replace(debianSources, "Components: main non-free-firmware\n", "Components: main non-free-firmware non-free\n", 1)
	want = strings.Replace(want, "Components: main contrib\n", "Components: main contrib non-free non-free-firmware\n", 1)
	if string(b) != want {
		t.Errorf("deb822:\n%s", b)
	}
	b, _ = os.ReadFile(list)
	want = strings.Replace(oneLine, "trixie main contrib\n", "trixie main contrib non-free non-free-firmware\n", 1)
	if string(b) != want {
		t.Errorf("sources.list:\n%s", b)
	}
	if b, _ := os.ReadFile(list + ".byonas-bak"); string(b) != oneLine {
		t.Error("no backup of sources.list")
	}

	// Done once, a second run changes nothing and keeps the first backup.
	if changed, err := m.enableComponents([]string{"non-free", "non-free-firmware"}); err != nil || len(changed) != 0 {
		t.Errorf("again: %v %v", changed, err)
	}

	// Without a Debian source of this release byonas says so.
	os.WriteFile(deb822, []byte("Types: deb\nURIs: http://deb.debian.org/debian/\nSuites: bookworm\nComponents: main\n"), 0o644)
	os.WriteFile(list, []byte("deb https://repo.example.org/apt trixie main\n"), 0o644)
	if _, err := m.enableComponents([]string{"non-free"}); err == nil || !strings.Contains(err.Error(), "no Debian source for trixie") {
		t.Errorf("err %v", err)
	}
}
