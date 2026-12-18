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

// Replace puts device in the place of old, a disk of the pool named by its
// guid, which zpool takes also when that disk is gone. ZFS copies onto
// device what belongs there (a resilver) and drops old when that is done;
// the pool stays in use meanwhile. -f as in CreatePool.
func Replace(ctx context.Context, pool, old, device string) error {
	_, err := run(ctx, "zpool", "replace", "-f", "--", pool, old, device)
	return err
}

// Offline takes a disk of a pool, named by its guid, out of use: the first
// step of replacing it when it is to come out before the new one goes in.
// It stays offline over a restart. zpool refuses when the pool keeps no
// other copy of what is on it ("no valid replicas").
func Offline(ctx context.Context, pool, device string) error {
	_, err := run(ctx, "zpool", "offline", "--", pool, device)
	return err
}

// Online puts a disk that was taken offline back in use; ZFS brings it up
// to date with what was written meanwhile.
func Online(ctx context.Context, pool, device string) error {
	_, err := run(ctx, "zpool", "online", "--", pool, device)
	return err
}

// Remove takes device out of a pool: here a cache or spare disk, named by
// its guid, which zpool takes also when that disk is gone. A spare that
// stands in for a failed disk cannot be removed.
func Remove(ctx context.Context, pool, device string) error {
	_, err := run(ctx, "zpool", "remove", "--", pool, device)
	return err
}

// Clear forgets a pool's error counts and lets a SUSPENDED pool go on once
// its disks are back. When they are not, it can wait in the kernel without
// end, where not even SIGKILL reaches it: give it a ctx that is never done,
// and stop waiting for it instead.
func Clear(ctx context.Context, pool string) error {
	_, err := run(ctx, "zpool", "clear", "--", pool)
	return err
}
