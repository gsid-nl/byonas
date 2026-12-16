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

// TestNvidiaRepo: the toolkit brings NVIDIA's source with the key in it and
// a pin, then restarts Docker; a source somebody else added is left to do.
func TestNvidiaRepo(t *testing.T) {
	m, f, dir := setup(t)
	m.AptDir = filepath.Join(dir, "apt")
	source := filepath.Join(m.AptDir, "sources.list.d", "byonas-nvidia-container-toolkit.sources")
	pin := filepath.Join(m.AptDir, "preferences.d", "byonas-nvidia-container-toolkit.pref")
	for range 2 { // its own source does not count as somebody else's
		os.Remove(pin)
		if err := m.InstallPackage(context.Background(), "nvidia-container-toolkit"); err != nil {
			t.Fatal(err)
		}
		b, _ := os.ReadFile(source)
		if s := string(b); !strings.Contains(s, "\nSuites: /\nSigned-By:\n -----BEGIN PGP PUBLIC KEY BLOCK-----\n .\n ") ||
			!strings.HasSuffix(s, "\n -----END PGP PUBLIC KEY BLOCK-----\n") || strings.Contains(s, "\n\n") {
			t.Errorf("source:\n%s", s)
		}
		if b, _ := os.ReadFile(pin); !strings.Contains(string(b), "Package: *\nPin: origin nvidia.github.io\nPin-Priority: -1\n") {
			t.Errorf("pin:\n%s", b)
		}
	}
	if run := f.calls[len(f.calls)-1]; !strings.Contains(run, "--no-remove install nvidia-container-toolkit && if systemctl is-active -q docker;") {
		t.Errorf("ran %s", run)
	}

	os.Remove(source)
	os.Remove(pin)
	os.WriteFile(filepath.Join(m.AptDir, "sources.list.d", "nvidia.list"),
		[]byte("deb [signed-by=/k.gpg] https://nvidia.github.io/libnvidia-container/stable/deb/$(ARCH) /\n"), 0o644)
	if err := m.addNvidiaRepo(); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{source, pin} {
		if _, err := os.Stat(p); err == nil {
			t.Errorf("wrote %s next to the one that was there", p)
		}
	}
}
