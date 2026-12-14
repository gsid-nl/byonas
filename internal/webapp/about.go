package webapp

import (
	"bufio"
	"net/http"
	"os"
	"strings"
	"syscall"

	"github.com/gsid-nl/byonas/internal/version"
)

// aboutResponse is what the About page shows: this byonas and what it
// runs on. Everything is readable without root.
type aboutResponse struct {
	Version string `json:"version"`
	OS      string `json:"os,omitempty"`
	Kernel  string `json:"kernel,omitempty"`
	ZFS     string `json:"zfs,omitempty"`
}

func (a *app) about(w http.ResponseWriter, r *http.Request) {
	out := aboutResponse{Version: version.Version, OS: osName("/etc/os-release")}
	var u syscall.Utsname
	if syscall.Uname(&u) == nil {
		out.Kernel = utsString(u.Release[:])
	}
	if b, err := os.ReadFile("/sys/module/zfs/version"); err == nil {
		out.ZFS = strings.TrimSpace(string(b))
	}
	writeJSON(w, http.StatusOK, out)
}

// osName is PRETTY_NAME from an os-release file, "" when it has none.
func osName(file string) string {
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "PRETTY_NAME="); ok {
			return strings.Trim(v, `"'`)
		}
	}
	return ""
}

func utsString(b []int8) string {
	s := make([]byte, 0, len(b))
	for _, c := range b {
		if c == 0 {
			break
		}
		s = append(s, byte(c))
	}
	return string(s)
}
