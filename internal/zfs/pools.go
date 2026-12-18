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

// Expand lets the pool use all of the given disks, named by their guids:
// the space a bigger disk has over the one it replaced, with autoexpand
// off. A disk with no more space to give is left as it is.
func Expand(ctx context.Context, pool string, devices []string) error {
	_, err := run(ctx, "zpool", append([]string{"online", "-e", "--", pool}, devices...)...)
	return err
}

// SetPoolProp sets one pool property; zpool set takes one at a time, and
// no "--": pool names, which cannot start with "-", are checked first.
func SetPoolProp(ctx context.Context, pool, prop, value string) error {
	_, err := run(ctx, "zpool", "set", prop+"="+value, pool)
	return err
}

// Remove takes device out of a pool: a cache, log or spare disk, a log
// mirror, or a top-level data group or disk, named by its guid, which
// zpool takes also when that disk is gone. A data group's data is copied
// to the rest of the pool first, which zpool status shows as removal_stats.
// A spare that stands in for a failed disk cannot be removed.
func Remove(ctx context.Context, pool, device string) error {
	_, err := run(ctx, "zpool", "remove", "--", pool, device)
	return err
}

// StopRemove stops the copying of a running Remove; the group stays in the
// pool, and what was copied stays where it went.
func StopRemove(ctx context.Context, pool string) error {
	_, err := run(ctx, "zpool", "remove", "-s", "--", pool)
	return err
}

// LabelClear takes the ZFS label off a disk that left its pool: a detach
// and the end of a removal leave one behind (txg 0) that still names the
// pool. Without -f, zpool refuses a disk that a pool still uses. udev, and
// so lsblk, learns of it later by itself: a change event first makes the
// next list of disks see the disk free.
func LabelClear(ctx context.Context, device string) error {
	if _, err := run(ctx, "zpool", "labelclear", "--", device); err != nil {
		return err
	}
	_, err := run(ctx, "udevadm", "trigger", "--action=change", "--settle", device)
	return err
}

// WaitRemove waits until the removal that runs in pool has finished or
// was stopped.
func WaitRemove(ctx context.Context, pool string) error {
	_, err := run(ctx, "zpool", "wait", "-t", "remove", "--", pool)
	return err
}

// Detach takes a disk, named by its guid, out of a mirror; the mirror goes
// on with the other disks. zpool refuses the last disk with data.
func Detach(ctx context.Context, pool, device string) error {
	_, err := run(ctx, "zpool", "detach", "--", pool, device)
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
