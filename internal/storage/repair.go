package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Repairing pools: a new disk in the place of a failed one (or of a healthy
// one that is to go), and a SUSPENDED pool that goes on once its disks are
// back.

// ReplaceArgs are the arguments of pools.replace.
type ReplaceArgs struct {
	Pool    string `json:"pool"`
	Old     string `json:"old"`     // the guid of the disk to replace, as pools.list gives it
	Disk    string `json:"disk"`    // the new disk: sdc, nvme1n1
	Confirm string `json:"confirm"` // the new disk's name again, typed by hand
}

// ClearArgs are the arguments of pools.clear.
type ClearArgs struct {
	Pool string `json:"pool"`
}

// clearLimit is how long pools.clear waits for zpool clear. It answers in
// a second when the disks are back.
const clearLimit = 20 * time.Second

// findDisk returns the disk with guid among a pool's data and log disks,
// and the type of the group it is in ("" at the top). Cache and spare
// devices are not replaced: they are removed and added.
func findDisk(vdevs []zfs.Vdev, guid, parent string) (zfs.Vdev, string, bool) {
	for _, v := range vdevs {
		if parent == "" && (v.Type == "cache" || v.Type == "spares") {
			continue
		}
		if len(v.Children) == 0 {
			if v.GUID == guid {
				return v, parent, true
			}
			continue
		}
		if d, p, ok := findDisk(v.Children, guid, v.Type); ok {
			return d, p, true
		}
	}
	return zfs.Vdev{}, "", false
}

// HandleReplace is pools.replace.
func (a *Actions) HandleReplace(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[ReplaceArgs](raw)
	if err != nil {
		return nil, err
	}
	if !poolName.MatchString(args.Pool) {
		return nil, rpc.BadRequest("invalid pool name")
	}
	if args.Disk == "" || args.Confirm != args.Disk {
		return nil, rpc.BadRequest("type the name of the new disk to confirm that everything on it may be erased")
	}
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pools, func(p zfs.Pool) bool { return p.Name == args.Pool })
	if i < 0 {
		return nil, rpc.BadRequest("no pool named %s", args.Pool)
	}
	if err := working(pools[i]); err != nil {
		return nil, err
	}
	old, parent, ok := findDisk(pools[i].Vdevs, args.Old, "")
	if args.Old == "" || !ok {
		return nil, rpc.BadRequest("%s has no disk %q that can be replaced", args.Pool, args.Old)
	}
	if parent == "replacing" {
		return nil, rpc.BadRequest("that disk is being replaced already: wait until the resilver is done")
	}
	found, err := a.findFree(ctx, []string{args.Disk})
	if err != nil {
		return nil, err
	}
	if d := found[0]; d.Size < old.ReplaceSize {
		return nil, rpc.BadRequest("%s holds %s, and the disk it replaces needs at least %s", d.Name, size(d.Size), size(old.ReplaceSize))
	}
	path := devicePath(found[0])
	if err := a.ZFS.Replace(ctx, args.Pool, args.Old, path); err != nil {
		return nil, err
	}
	a.Log.Info("disk replaced", "pool", args.Pool, "old", args.Old, "old_path", old.Path, "new", path)
	return struct{}{}, nil
}

// HandleClear is pools.clear: zpool clear, which forgets the error counts
// and lets a SUSPENDED pool go on. When the disks are not really back it
// can hang for good, so it runs on its own and the answer comes after
// clearLimit at most; a second one for the same pool waits for the first.
func (a *Actions) HandleClear(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[ClearArgs](raw)
	if err != nil {
		return nil, err
	}
	if !poolName.MatchString(args.Pool) {
		return nil, rpc.BadRequest("invalid pool name")
	}
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(pools, func(p zfs.Pool) bool { return p.Name == args.Pool })
	if i < 0 {
		return nil, rpc.BadRequest("no pool named %s", args.Pool)
	}
	suspended := pools[i].Health == zfs.Suspended

	a.mu.Lock()
	if a.clearing[args.Pool] {
		a.mu.Unlock()
		return nil, rpc.BadRequest("ZFS is still busy with the last try for %s: connect the missing disks, or restart the NAS with all disks connected", args.Pool)
	}
	if a.clearing == nil {
		a.clearing = map[string]bool{}
	}
	a.clearing[args.Pool] = true
	a.mu.Unlock()

	done := make(chan error, 1)
	go func() {
		// Never cancelled: a zpool clear that waits in the kernel cannot be
		// killed, and one that finishes late still did its work.
		err := a.ZFS.Clear(context.WithoutCancel(ctx), args.Pool)
		a.mu.Lock()
		delete(a.clearing, args.Pool)
		a.mu.Unlock()
		if err != nil {
			a.Log.Warn("pool not cleared", "pool", args.Pool, "err", err)
		} else {
			a.Log.Info("pool cleared", "pool", args.Pool)
		}
		done <- err
	}()

	wait := a.clearWait
	if wait == 0 {
		wait = clearLimit
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case err := <-done:
		var e *rpc.Error
		if suspended && errors.As(err, &e) && e.Code == rpc.CodeFailed {
			// zpool says "cannot clear errors for tank: I/O error".
			return nil, &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf(
				"ZFS cannot reach the disks of %s yet (%s). Connect all of them and try again; if they are connected, restart the NAS.", args.Pool, e.Message)}
		}
		if err != nil {
			return nil, err
		}
		return struct{}{}, nil
	case <-timer.C:
		return nil, &rpc.Error{Code: rpc.CodeFailed, Message: fmt.Sprintf(
			"ZFS has not let %s go on after %d seconds: it is still waiting for disks. Check that all of them are connected; if they are, restart the NAS with the disks connected.",
			args.Pool, int(wait.Seconds()))}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// size is a number of bytes as the panel shows it: 3.6 TiB.
func size(n uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	f, i := float64(n), 0
	for f >= 1024 && i < len(units)-1 {
		f /= 1024
		i++
	}
	if i == 0 || f >= 100 {
		return fmt.Sprintf("%.0f %s", f, units[i])
	}
	return fmt.Sprintf("%.1f %s", f, units[i])
}
