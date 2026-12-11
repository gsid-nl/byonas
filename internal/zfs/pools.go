package zfs

import (
	"context"
)

// CreatePool creates a pool. props are pool properties (-o), fsProps those
// of its root dataset (-O); vdevs is the layout as zpool create takes it:
// "mirror", "/dev/disk/by-id/...", .... -f because the caller has checked
// that the disks are not in use: without it zpool refuses a disk that still
// carries an old partition table.
func CreatePool(ctx context.Context, name string, props, fsProps map[string]string, vdevs []string) error {
	args := []string{"create", "-f"}
	for _, k := range sortedKeys(props) {
		args = append(args, "-o", k+"="+props[k])
	}
	for _, k := range sortedKeys(fsProps) {
		args = append(args, "-O", k+"="+fsProps[k])
	}
	_, err := run(ctx, "zpool", append(append(args, name), vdevs...)...)
	return err
}

// AddVdevs adds groups or disks to a pool: "mirror", a, b, or "cache", c.
// -f as in CreatePool; the caller has also checked that the new group
// matches the pool's layout.
func AddVdevs(ctx context.Context, pool string, vdevs []string) error {
	_, err := run(ctx, "zpool", append([]string{"add", "-f", pool}, vdevs...)...)
	return err
}

// Attach attaches device to target: to a disk, it makes a mirror (or a
// wider one); to a raidz group (raidz1-0), it expands the group by one disk.
func Attach(ctx context.Context, pool, target, device string) error {
	_, err := run(ctx, "zpool", "attach", "-f", pool, target, device)
	return err
}
