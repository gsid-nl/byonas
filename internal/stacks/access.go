package stacks

import (
	"fmt"
	"maps"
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

// dockerCaps are the capabilities Docker gives every container: adding one,
// as a file that drops ALL first does, is nothing beyond a normal container.
var dockerCaps = []string{"AUDIT_WRITE", "CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD", "NET_BIND_SERVICE", "NET_RAW",
	"SETFCAP", "SETGID", "SETPCAP", "SETUID", "SYS_CHROOT"}

// composeService is what byonas reads of a service to say what it may do.
type composeService struct {
	Privileged  bool     `yaml:"privileged"`
	NetworkMode string   `yaml:"network_mode"`
	Pid         string   `yaml:"pid"`
	CapAdd      []string `yaml:"cap_add"`
	Devices     []any    `yaml:"devices"`
	SecurityOpt []string `yaml:"security_opt"`
	Volumes     []any    `yaml:"volumes"`
	Runtime     string   `yaml:"runtime"`
	GPUs        any      `yaml:"gpus"`
	Deploy      struct {
		Resources struct {
			Reservations struct {
				Devices []struct {
					Driver       string   `yaml:"driver"`
					Capabilities []string `yaml:"capabilities"`
					DeviceIDs    []string `yaml:"device_ids"`
				} `yaml:"devices"`
			} `yaml:"reservations"`
		} `yaml:"resources"`
	} `yaml:"deploy"`
}

// composeServices reads the services of a compose file, with their names in
// order. A file it cannot read gives nothing: docker compose says what is
// wrong with it.
func composeServices(data []byte) ([]string, map[string]composeService) {
	var f struct {
		Services map[string]composeService `yaml:"services"`
	}
	if yaml.Unmarshal(data, &f) != nil {
		return nil, nil
	}
	return slices.Sorted(maps.Keys(f.Services)), f.Services
}

// composeAccess says what each service of a compose file may do on the NAS.
func composeAccess(data []byte) []Access {
	names, services := composeServices(data)
	var out []Access
	for _, n := range names {
		s := services[n]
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
			if slices.Contains(dockerCaps, c) {
				continue
			}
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
		// A graphics chip is not among them: it converts video and opens
		// nothing else of the NAS. Stack.Graphics names it.
		var devs []string
		for _, d := range s.Devices {
			if src := deviceSource(d); src != "" && !isGraphics(src) {
				devs = append(devs, src)
			}
		}
		if len(devs) > 0 {
			add(false, "uses the devices %s", strings.Join(devs, ", "))
		}
	}
	return out
}

// deviceSource is the device on the NAS of an entry of devices.
func deviceSource(d any) string {
	switch d := d.(type) {
	case string:
		return strings.SplitN(d, ":", 2)[0]
	case map[string]any:
		src, _ := d["source"].(string)
		return src
	}
	return ""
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
