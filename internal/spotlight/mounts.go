package spotlight

import (
	"os"
	"slices"
	"strconv"
	"strings"
)

// mount is a mounted file system, from /proc/self/mountinfo.
type mount struct {
	point, kind string
}

// elsewhere are file systems on another machine: the index stays out of them,
// as every file would go over the network.
var elsewhere = []string{"nfs", "nfs4", "cifs", "smb3", "fuse.sshfs", "fuse.rclone", "fuse.s3fs", "autofs"}

func (m mount) elsewhere() bool { return slices.Contains(elsewhere, m.kind) }

// mountsOf returns the mounts that hold the folders in tops: those inside
// them and those they are on.
func mountsOf(tops []string) ([]mount, error) {
	b, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	return holding(parseMounts(string(b)), tops), nil
}

func holding(all []mount, tops []string) []mount {
	var list []mount
	for _, m := range all {
		on := func(top string) bool {
			// The last of the deepest mounts above top holds it.
			best := mount{}
			for _, o := range all {
				if (o.point == "/" || inside(top, o.point)) && len(o.point) >= len(best.point) {
					best = o
				}
			}
			return best == m
		}
		if (insideAny(m.point, tops) || slices.ContainsFunc(tops, on)) && !slices.Contains(list, m) {
			list = append(list, m)
		}
	}
	return list
}

func parseMounts(s string) []mount {
	var list []mount
	for l := range strings.SplitSeq(s, "\n") {
		// The mount point is the fifth field, the type the first after " - ".
		pre, post, ok := strings.Cut(l, " - ")
		f, g := strings.Fields(pre), strings.Fields(post)
		if !ok || len(f) < 5 || len(g) < 1 {
			continue
		}
		list = append(list, mount{point: unescape(f[4]), kind: g[0]})
	}
	return list
}

// unescape undoes the octal escapes of space, tab, line break and backslash.
func unescape(s string) string {
	parts := strings.Split(s, `\`)
	for i, p := range parts[1:] {
		if len(p) >= 3 {
			if n, err := strconv.ParseUint(p[:3], 8, 8); err == nil {
				parts[i+1] = string([]byte{byte(n)}) + p[3:]
				continue
			}
		}
		parts[i+1] = `\` + p
	}
	return strings.Join(parts, "")
}
