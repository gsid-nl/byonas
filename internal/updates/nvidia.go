package updates

import (
	_ "embed"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// NVIDIA's container toolkit, which gives an NVIDIA card to a container, is
// the one thing byonas installs that Debian does not have. It comes from
// NVIDIA's own repository, with the key in the source itself, so it signs
// nothing but that source; and pinned, so that apt takes the toolkit's
// packages from there and nothing else.

const toolkit = "nvidia-container-toolkit"

// nvidiaKey is https://nvidia.github.io/libnvidia-container/gpgkey,
// fingerprint C95B 321B 61E8 8C18 09C4 F759 DDCA E044 F796 ECB0.
//
//go:embed nvidia-container-toolkit.asc
var nvidiaKey string

const nvidiaRepo = "nvidia.github.io/libnvidia-container"

const nvidiaPin = `# Added by byonas: from NVIDIA's repository only its container toolkit.
Package: *
Pin: origin nvidia.github.io
Pin-Priority: -1

Package: nvidia-container-toolkit nvidia-container-toolkit-base libnvidia-container-tools libnvidia-container1
Pin: origin nvidia.github.io
Pin-Priority: 500
`

// restartDocker has Docker see the toolkit, which it looks for when it
// starts. What ran before runs again, also containers without a restart
// policy. systemd-run would fill in ${run} itself: $run it leaves alone.
const restartDocker = `if systemctl is-active -q docker; then echo "Restarting Docker"; run=$(docker ps -q); ` +
	`systemctl restart docker && { [ -z "$run" ] || docker start $run; }; fi`

// addNvidiaRepo adds the repository and its pin to AptDir, unless the
// machine already has the repository from somebody else.
func (m *Manager) addNvidiaRepo() error {
	source := filepath.Join(m.AptDir, "sources.list.d", "byonas-"+toolkit+".sources")
	files := []string{filepath.Join(m.AptDir, "sources.list")}
	for _, pat := range []string{"*.list", "*.sources"} {
		more, _ := filepath.Glob(filepath.Join(m.AptDir, "sources.list.d", pat))
		files = append(files, more...)
	}
	for _, f := range files {
		b, _ := os.ReadFile(f)
		for line := range strings.SplitSeq(string(b), "\n") {
			if f != source && strings.Contains(line, nvidiaRepo) && !strings.HasPrefix(strings.TrimSpace(line), "#") {
				return nil
			}
		}
	}
	var s strings.Builder
	s.WriteString("# Added by byonas: NVIDIA's container toolkit, to give an NVIDIA card to an app.\n" +
		"Types: deb\nURIs: https://" + nvidiaRepo + "/stable/deb/" + runtime.GOARCH + "\nSuites: /\nSigned-By:\n")
	for line := range strings.SplitSeq(strings.TrimSpace(nvidiaKey), "\n") {
		if line = strings.TrimSpace(line); line == "" {
			line = "." // an empty line ends the source
		}
		s.WriteString(" " + line + "\n")
	}
	pin := filepath.Join(m.AptDir, "preferences.d", "byonas-"+toolkit+".pref")
	// The pin first: the source never counts without it.
	for _, f := range []struct{ path, content string }{{pin, nvidiaPin}, {source, s.String()}} {
		if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
			return err
		}
		tmp := f.path + ".byonas-new"
		if err := os.WriteFile(tmp, []byte(f.content), 0o644); err != nil {
			return err
		}
		if err := os.Rename(tmp, f.path); err != nil {
			return err
		}
	}
	m.Log.Info("apt source added", "file", source)
	return nil
}
