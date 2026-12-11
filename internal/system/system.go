// Package system reads basic facts about the machine from /proc and /etc.
package system

import (
	"os"
	"strconv"
	"strings"
)

// Info is what the overview shows about the machine itself.
type Info struct {
	Hostname      string `json:"hostname"`
	Kernel        string `json:"kernel"`
	Debian        string `json:"debian"`
	UptimeSeconds uint64 `json:"uptime_seconds"`
}

// Read collects Info. A file that cannot be read leaves its field empty: the
// overview is still useful without a kernel version.
func Read() Info {
	var info Info
	info.Hostname, _ = os.Hostname()
	info.Kernel = firstLine("/proc/sys/kernel/osrelease")
	info.Debian = firstLine("/etc/debian_version")
	info.UptimeSeconds = parseUptime(firstLine("/proc/uptime"))
	return info
}

func firstLine(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	line, _, _ := strings.Cut(string(b), "\n")
	return strings.TrimSpace(line)
}

// parseUptime takes the first field of /proc/uptime ("12345.67 98765.43").
func parseUptime(s string) uint64 {
	field, _, _ := strings.Cut(s, " ")
	secs, err := strconv.ParseFloat(field, 64)
	if err != nil || secs < 0 {
		return 0
	}
	return uint64(secs)
}
