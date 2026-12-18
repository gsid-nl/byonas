package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Repairing pools: a new disk in the place of a failed one (or of a healthy
// one that is to go), also for a cache or spare disk, and a SUSPENDED pool
// that goes on once its disks are back.

// ReplaceArgs are the arguments of pools.replace.
type ReplaceArgs struct {
	Pool    string `json:"pool"`
	Old     string `json:"old"`     // the guid of the disk to replace, as pools.list gives it
	Disk    string `json:"disk"`    // the new disk: sdc, nvme1n1
	Confirm string `json:"confirm"` // the new disk's name again, typed by hand
}

// DiskArgs are the arguments of pools.offline and pools.online: a disk of
// a pool, by the guid pools.list gives it.
type DiskArgs struct {
	Pool string `json:"pool"`
	Disk string `json:"disk"`
}

// ClearArgs are the arguments of pools.clear.
type ClearArgs struct {
	Pool string `json:"pool"`
}

// clearLimit is how long pools.clear waits for zpool clear. It answers in
// a second when the disks are back.
const clearLimit = 20 * time.Second

// findDisk returns the disk with guid in a pool, and the type of the group
// it is in: "" at the top, mirror, raidz, spare (a hot spare standing in),
// logs, cache or spares.
func findDisk(vdevs []zfs.Vdev, guid, parent string) (zfs.Vdev, string, bool) {
	for _, v := range vdevs {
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

// spareNeeds is the size a hot spare must have to stand in for every data
// and log disk of a pool.
func spareNeeds(vdevs []zfs.Vdev) uint64 {
	var n uint64
	var walk func([]zfs.Vdev, bool)
	walk = func(vs []zfs.Vdev, top bool) {
		for _, v := range vs {
			if top && (v.Type == "cache" || v.Type == "spares") {
				continue
			}
			if len(v.Children) > 0 {
				walk(v.Children, false)
			} else {
				n = max(n, v.ReplaceSize)
			}
		}
	}
	walk(vdevs, true)
	return n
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
	if k, out := a.takenOut(args.Pool, args.Old); !ok && out {
		return a.addInPlace(ctx, pools[i], args, k)
	}
	if args.Old == "" || !ok {
		return nil, rpc.BadRequest("%s has no disk %q that can be replaced", args.Pool, args.Old)
	}
	if parent == "replacing" {
		return nil, rpc.BadRequest("that disk is being replaced already: wait until the resilver is done")
	}
	if parent == "spare" && spareInUse(pools[i].Vdevs, args.Old) {
		return nil, rpc.BadRequest("that is the spare standing in for a failed disk: replace the failed disk next to it, and the spare waits again")
	}
	if parent == "spares" && old.State == "INUSE" {
		return nil, rpc.BadRequest("that spare stands in for a failed disk now: replace the failed disk, and the spare waits again")
	}
	found, err := a.findFree(ctx, []string{args.Disk})
	if err != nil {
		return nil, err
	}
	need := old.ReplaceSize
	switch parent {
	case "cache":
		need = 0 // a read cache of any size will do
	case "spares":
		need = spareNeeds(pools[i].Vdevs)
	}
	if d := found[0]; d.Size < need {
		return nil, rpc.BadRequest("%s holds %s, and the disk it replaces needs at least %s", d.Name, size(d.Size), size(need))
	}
	path := devicePath(found[0])

	if parent == "cache" || parent == "spares" {
		// zpool replace does not take these: the new one is added, then the
		// old one removed. In that order, so that a failure leaves the pool
		// with one too many rather than none.
		kind := map[string]string{"cache": "cache", "spares": "spare"}[parent]
		if err := a.ZFS.AddVdevs(ctx, args.Pool, []string{kind, path}); err != nil {
			return nil, err
		}
		if err := a.ZFS.Remove(ctx, args.Pool, args.Old); err != nil {
			var e *rpc.Error
			if errors.As(err, &e) {
				return nil, &rpc.Error{Code: e.Code, Message: fmt.Sprintf(
					"%s is added as %s, but the old one could not be removed (%s). Remove it with: zpool remove %s %s", found[0].Name, kind, e.Message, args.Pool, args.Old)}
			}
			return nil, err
		}
		a.Log.Info("disk replaced", "pool", args.Pool, "as", kind, "old", args.Old, "old_path", old.Path, "new", path)
		return struct{}{}, nil
	}

	if err := a.ZFS.Replace(ctx, args.Pool, args.Old, path); err != nil {
		return nil, err
	}
	a.Log.Info("disk replaced", "pool", args.Pool, "old", args.Old, "old_path", old.Path, "new", path)
	return struct{}{}, nil
}

// takenOut returns what is known of guid when it is a cache or spare disk
// that pools.offline took out of pool, for a new one to take its place.
func (a *Actions) takenOut(pool, guid string) (disks.Known, bool) {
	if a.Seen == nil || guid == "" {
		return disks.Known{}, false
	}
	k, ok := a.Seen.Get(guid)
	return k, ok && k.Out && k.Pool == pool && (k.Role == "cache" || k.Role == "spares")
}

// addInPlace adds the new disk of args as cache or spare to p, in the
// place of k, the one that was taken out.
func (a *Actions) addInPlace(ctx context.Context, p zfs.Pool, args ReplaceArgs, k disks.Known) (any, error) {
	if err := working(p); err != nil {
		return nil, err
	}
	found, err := a.findFree(ctx, []string{args.Disk})
	if err != nil {
		return nil, err
	}
	kind := map[string]string{"cache": "cache", "spares": "spare"}[k.Role]
	if need := spareNeeds(p.Vdevs); kind == "spare" && found[0].Size < need {
		return nil, rpc.BadRequest("%s holds %s, and a spare of %s needs at least %s", found[0].Name, size(found[0].Size), p.Name, size(need))
	}
	path := devicePath(found[0])
	if err := a.ZFS.AddVdevs(ctx, p.Name, []string{kind, path}); err != nil {
		return nil, err
	}
	a.Seen.Forget(args.Old)
	a.Log.Info("disk replaced", "pool", p.Name, "as", kind, "old", args.Old, "old_name", k.Name, "new", path)
	return struct{}{}, nil
}

// note has Seen take in the disks as they are now, so that it knows a disk
// before it is taken out.
func (a *Actions) note(ctx context.Context) {
	if a.Seen == nil {
		return
	}
	if list, err := a.Disks(ctx); err == nil {
		a.Seen.Note(list)
	}
}

// findPool returns the pool named name.
func (a *Actions) findPool(ctx context.Context, name string) (zfs.Pool, error) {
	if !poolName.MatchString(name) {
		return zfs.Pool{}, rpc.BadRequest("invalid pool name")
	}
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return zfs.Pool{}, err
	}
	i := slices.IndexFunc(pools, func(p zfs.Pool) bool { return p.Name == name })
	if i < 0 {
		return zfs.Pool{}, rpc.BadRequest("no pool named %s", name)
	}
	return pools[i], nil
}

// HandleOffline is pools.offline: the first step of replacing a disk that
// is to come out before the new one goes in. A disk that holds data goes
// offline (zpool offline), and the pool goes on without it; a cache or
// spare disk is taken out of the pool (zpool remove), and Seen remembers
// that a new one is to take its place.
func (a *Actions) HandleOffline(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[DiskArgs](raw)
	if err != nil {
		return nil, err
	}
	p, err := a.findPool(ctx, args.Pool)
	if err != nil {
		return nil, err
	}
	if err := working(p); err != nil {
		return nil, err
	}
	old, parent, ok := findDisk(p.Vdevs, args.Disk, "")
	if args.Disk == "" || !ok {
		return nil, rpc.BadRequest("%s has no disk %q", p.Name, args.Disk)
	}
	switch {
	case parent == "replacing":
		return nil, rpc.BadRequest("that disk is being replaced already: wait until the resilver is done")
	case parent == "spare" && spareInUse(p.Vdevs, args.Disk), parent == "spares" && old.State == "INUSE":
		return nil, rpc.BadRequest("that spare stands in for a failed disk: replace the failed disk, and the spare waits again")
	case old.State == "OFFLINE":
		return struct{}{}, nil
	}
	a.note(ctx)

	if parent == "cache" || parent == "spares" {
		if err := a.ZFS.Remove(ctx, p.Name, args.Disk); err != nil {
			return nil, err
		}
		if a.Seen != nil {
			k, _ := a.Seen.Get(args.Disk)
			k.Pool, k.Role, k.Out = p.Name, parent, true
			a.Seen.Set(args.Disk, k)
		}
		a.Log.Info("disk taken out", "pool", p.Name, "as", parent, "disk", args.Disk, "path", old.Path)
		return struct{}{}, nil
	}
	if err := a.ZFS.Offline(ctx, p.Name, args.Disk); err != nil {
		var e *rpc.Error
		if errors.As(err, &e) && strings.Contains(e.Message, "no valid replicas") {
			return nil, rpc.BadRequest("%s keeps no other copy of what is on this disk, so it cannot come out first: put the new disk in next to it and add that one; this one comes out when the copying is done", p.Name)
		}
		return nil, err
	}
	a.Log.Info("disk taken out", "pool", p.Name, "disk", args.Disk, "path", old.Path)
	return struct{}{}, nil
}

// HandleOnline is pools.online: undoes pools.offline. A disk that went
// offline goes back in use, and ZFS brings it up to date; for a cache or
// spare disk that was taken out, byonas stops waiting for a new one (the
// pool goes on without it).
func (a *Actions) HandleOnline(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[DiskArgs](raw)
	if err != nil {
		return nil, err
	}
	p, err := a.findPool(ctx, args.Pool)
	if err != nil {
		return nil, err
	}
	if old, _, ok := findDisk(p.Vdevs, args.Disk, ""); ok && args.Disk != "" {
		if old.State != "OFFLINE" {
			return nil, rpc.BadRequest("that disk is not taken out of %s", p.Name)
		}
		if err := a.ZFS.Online(ctx, p.Name, args.Disk); err != nil {
			return nil, err
		}
		a.Log.Info("disk back in use", "pool", p.Name, "disk", args.Disk)
		return struct{}{}, nil
	}
	if _, out := a.takenOut(p.Name, args.Disk); out {
		a.Seen.Forget(args.Disk)
		return struct{}{}, nil
	}
	return nil, rpc.BadRequest("%s has no disk %q", p.Name, args.Disk)
}

// spareInUse says whether guid is one of the pool's hot spares: inside a
// spare group, the disk that stands in has the guid of a spare.
func spareInUse(vdevs []zfs.Vdev, guid string) bool {
	for _, v := range vdevs {
		if v.Type == "spares" {
			for _, c := range v.Children {
				if c.GUID == guid {
					return true
				}
			}
		}
	}
	return false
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
