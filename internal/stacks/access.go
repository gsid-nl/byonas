package stacks

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Access is something a service may do on the NAS beyond its own
// container. Full: with it the app can take over the whole NAS, as root
// can. web/src/compose.ts has the same rules, for the editor.
type Access struct {
	Service string `json:"service"`
	What    string `json:"what"`
	Full    bool   `json:"full"`
}

// systemDirs are host folders whose files are the NAS itself.
var systemDirs = []string{"/etc", "/root", "/boot", "/usr", "/bin", "/sbin", "/lib", "/lib64", "/var/lib/docker", "/proc", "/sys", "/dev", "/run", "/var/run"}

// fullCaps are capabilities that are as good as root on the host.
var fullCaps = []string{"ALL", "SYS_ADMIN", "SYS_MODULE", "SYS_PTRACE", "SYS_RAWIO", "DAC_READ_SEARCH", "BPF"}

// composeAccess reads a compose file and says what each service may do on
// the NAS. A file it cannot read gives nothing: docker compose says what is
// wrong with it.
func composeAccess(data []byte) []Access {
	var f struct {
		Services map[string]struct {
			Privileged  bool     `yaml:"privileged"`
			NetworkMode string   `yaml:"network_mode"`
			Pid         string   `yaml:"pid"`
			CapAdd      []string `yaml:"cap_add"`
			Devices     []any    `yaml:"devices"`
			SecurityOpt []string `yaml:"security_opt"`
			Volumes     []any    `yaml:"volumes"`
		} `yaml:"services"`
	}
	if yaml.Unmarshal(data, &f) != nil {
		return nil
	}
	names := make([]string, 0, len(f.Services))
	for n := range f.Services {
		names = append(names, n)
	}
	slices.Sort(names)
	var out []Access
	for _, n := range names {
		s := f.Services[n]
		add := func(full bool, format string, args ...any) {
			out = append(out, Access{Service: n, What: fmt.Sprintf(format, args...), Full: full})
		}
		if s.Privileged {
			add(true, "runs privileged: it can do anything root can on the NAS")
		}
		for _, v := range s.Volumes {
			src := hostPath(v)
			switch {
			case src == "":
			case src == "/var/run/docker.sock" || src == "/run/docker.sock":
				add(true, "controls Docker (%s), and with it the whole NAS", src)
			case src == "/":
				add(true, "sees every file of the NAS (/)")
			case slices.ContainsFunc(systemDirs, func(d string) bool { return src == d || strings.HasPrefix(src, d+"/") }):
				add(true, "sees the system folder %s", src)
			}
		}
		if s.Pid == "host" {
			add(true, "sees and can signal every process on the NAS (pid: host)")
		}
		var caps []string
		full := false
		for _, c := range s.CapAdd {
			c = strings.TrimPrefix(strings.ToUpper(c), "CAP_")
			caps = append(caps, c)
			full = full || slices.Contains(fullCaps, c)
		}
		if len(caps) > 0 {
			add(full, "has extra powers: %s", strings.Join(caps, ", "))
		}
		for _, o := range s.SecurityOpt {
			if o == "seccomp:unconfined" || o == "seccomp=unconfined" || o == "apparmor:unconfined" || o == "apparmor=unconfined" ||
				o == "label:disable" || o == "label=disable" {
				add(true, "runs without the kernel's limits on containers (%s)", o)
			}
		}
		if s.NetworkMode == "host" {
			add(false, "uses the NAS's network directly, not just the ports it publishes")
		}
		if len(s.Devices) > 0 {
			var devs []string
			for _, d := range s.Devices {
				if str, ok := d.(string); ok {
					devs = append(devs, strings.SplitN(str, ":", 2)[0])
				} else if m, ok := d.(map[string]any); ok {
					if src, ok := m["source"].(string); ok {
						devs = append(devs, src)
					}
				}
			}
			add(false, "uses the devices %s", strings.Join(devs, ", "))
		}
	}
	return out
}

// hostPath is the folder or file on the NAS a volume of a service binds,
// "" for a named volume or one it cannot tell.
func hostPath(v any) string {
	var src string
	switch v := v.(type) {
	case string:
		src = strings.SplitN(v, ":", 2)[0]
		if !strings.Contains(v, ":") {
			return ""
		}
	case map[string]any:
		if t, _ := v["type"].(string); t != "bind" {
			return ""
		}
		src, _ = v["source"].(string)
	}
	if !strings.HasPrefix(src, "/") {
		return ""
	}
	return path.Clean(src)
}
