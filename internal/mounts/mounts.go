// Package mounts lists the filesystems that hold data: ext4, xfs, btrfs and
// f2fs, with their size and use. ZFS datasets are left out (zpool reports their
// space per pool), and so are pseudo filesystems such as tmpfs and overlay.
package mounts

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"
)

// dataTypes are the filesystem types that hold data on a NAS.
var dataTypes = map[string]bool{"ext2": true, "ext3": true, "ext4": true, "xfs": true, "btrfs": true, "f2fs": true}

// Filesystem is one mounted data filesystem.
type Filesystem struct {
	Mount  string `json:"mount"`
	Device string `json:"device"`
	Type   string `json:"type"`
	Size   uint64 `json:"size"`
	Used   uint64 `json:"used"`
	Free   uint64 `json:"free"`
}

// List returns the data filesystems, sorted by mount point, with their space
// filled in. A filesystem that statfs cannot read (a stale network mount
// underneath, a disk going away) is left out rather than failing the list.
func List() ([]Filesystem, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	fss, err := parseMountinfo(string(b))
	if err != nil {
		return nil, err
	}
	out := fss[:0]
	for _, fs := range fss {
		var st syscall.Statfs_t
		if err := syscall.Statfs(fs.Mount, &st); err != nil {
			continue
		}
		bs := uint64(st.Bsize)
		fs.Size = st.Blocks * bs
		fs.Free = st.Bavail * bs
		fs.Used = (st.Blocks - st.Bfree) * bs
		out = append(out, fs)
	}
	return out, nil
}

// parseMountinfo reads /proc/self/mountinfo (see proc(5)) and keeps one entry
// per data filesystem: a device mounted more than once, by bind mounts or
// btrfs subvolumes, appears under its shortest mount point.
func parseMountinfo(s string) ([]Filesystem, error) {
	byDev := map[string]Filesystem{}
	for _, line := range strings.Split(s, "\n") {
		if line == "" {
			continue
		}
		// Fields before " - " are per mount, after it per filesystem.
		pre, post, ok := strings.Cut(line, " - ")
		if !ok {
			return nil, fmt.Errorf("mountinfo line without separator: %q", line)
		}
		pf, sf := strings.Fields(pre), strings.Fields(post)
		if len(pf) < 5 || len(sf) < 2 {
			return nil, fmt.Errorf("short mountinfo line: %q", line)
		}
		if !dataTypes[sf[0]] {
			continue
		}
		fs := Filesystem{Mount: unescape(pf[4]), Device: unescape(sf[1]), Type: sf[0]}
		dev := pf[2]
		if prev, seen := byDev[dev]; !seen || len(fs.Mount) < len(prev.Mount) {
			byDev[dev] = fs
		}
	}
	out := make([]Filesystem, 0, len(byDev))
	for _, fs := range byDev {
		out = append(out, fs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Mount < out[j].Mount })
	return out, nil
}

// unescape undoes the octal escapes the kernel uses for space, tab, newline
// and backslash in mountinfo (\040, \011, \012, \134).
func unescape(s string) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+3 < len(s) {
			if n, err := strconv.ParseUint(s[i+1:i+4], 8, 8); err == nil {
				b.WriteByte(byte(n))
				i += 3
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}
