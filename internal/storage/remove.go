package storage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// RemoveArgs are the arguments of pools.remove: the guid of a disk or group
// to take out of the pool, or Stop to stop a removal that is copying.
type RemoveArgs struct {
	Pool string `json:"pool"`
	GUID string `json:"guid"`
	Stop bool   `json:"stop"`
}

// How a disk or group leaves a pool.
const (
	howDetach   = "detach"   // a disk out of a mirror: zpool detach
	howRemove   = "remove"   // a cache, log or spare disk, or a log mirror: zpool remove, at once
	howEvacuate = "evacuate" // a data group or disk: zpool remove copies its data elsewhere first
)

// findVdev returns the disk or group with guid and the group it is in, nil
// at the top of the pool.
func findVdev(vdevs []zfs.Vdev, guid string, parent *zfs.Vdev) (zfs.Vdev, *zfs.Vdev, bool) {
	for i := range vdevs {
		if vdevs[i].GUID == guid {
			return vdevs[i], parent, true
		}
		if v, p, ok := findVdev(vdevs[i].Children, guid, &vdevs[i]); ok {
			return v, p, true
		}
	}
	return zfs.Vdev{}, nil, false
}

// isData: a top-level group or disk that holds the pool's data, not one of
// the groups of special disks.
func isData(v zfs.Vdev) bool {
	return !slices.Contains([]string{"logs", "cache", "spares", "special", "dedup"}, v.Type)
}

// removal says how v, in parent, leaves pool p, or why it cannot.
func removal(p zfs.Pool, v zfs.Vdev, parent *zfs.Vdev) (string, error) {
	if p.Removal != nil && p.Removal.State == "SCANNING" {
		return "", rpc.BadRequest("ZFS is still moving the data of another part of %s: wait until that is done, or stop it", p.Name)
	}
	ptype := ""
	if parent != nil {
		ptype = parent.Type
	}
	leaf := len(v.Children) == 0
	switch {
	case ptype == "replacing" || ptype == "spare":
		return "", rpc.BadRequest("that disk is being replaced: wait until the resilver is done, or undo it on Disks")
	case ptype == "spares" && v.State == "INUSE":
		return "", rpc.BadRequest("that spare stands in for a failed disk: replace the failed disk, and the spare waits again")
	case ptype == "cache" || ptype == "spares" || ptype == "logs":
		return howRemove, nil
	case leaf && ptype == "mirror":
		for _, c := range parent.Children {
			if c.GUID != v.GUID && c.State == "ONLINE" {
				return howDetach, nil
			}
		}
		return "", rpc.BadRequest("no other disk of %s is ONLINE: this one would be the only one with the data", parent.Name)
	case leaf && ptype != "":
		return "", rpc.BadRequest("a disk cannot leave a RAID-Z group: replace it on Disks instead")
	case !leaf && v.Type != "mirror":
		return "", rpc.BadRequest("ZFS cannot take a RAID-Z group out of a pool")
	}
	// A data group or disk at the top: ZFS copies its data to the others.
	n := 0
	for _, d := range p.Vdevs {
		if !isData(d) {
			continue
		}
		n++
		if k := group(d); k != "disk" && k != "mirror" {
			return "", rpc.BadRequest("ZFS cannot take anything out of a pool with RAID-Z groups")
		}
	}
	if n < 2 {
		return "", rpc.BadRequest("%s is all the data of %s: it cannot leave the pool", v.Name, p.Name)
	}
	return howEvacuate, nil
}

// HandleRemove is pools.remove: a disk leaves a mirror, a cache, log or
// spare disk leaves the pool, or a data group or disk leaves it after ZFS
// copied its data to the rest of the pool. Stop stops that copying.
func (a *Actions) HandleRemove(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[RemoveArgs](raw)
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
	if args.Stop {
		if p.Removal == nil || p.Removal.State != "SCANNING" {
			return nil, rpc.BadRequest("nothing is being removed from %s", p.Name)
		}
		if err := a.ZFS.StopRemove(ctx, p.Name); err != nil {
			return nil, err
		}
		a.Log.Info("removal stopped", "pool", p.Name)
		return struct{}{}, nil
	}
	v, parent, ok := findVdev(p.Vdevs, args.GUID, nil)
	if args.GUID == "" || !ok {
		return nil, rpc.BadRequest("%s has no disk or group %q", p.Name, args.GUID)
	}
	how, err := removal(p, v, parent)
	if err != nil {
		return nil, err
	}
	if how == howDetach {
		err = a.ZFS.Detach(ctx, p.Name, args.GUID)
	} else {
		err = a.ZFS.Remove(ctx, p.Name, args.GUID)
	}
	if err != nil {
		var e *rpc.Error
		if how == howEvacuate && errors.As(err, &e) && strings.Contains(e.Message, "out of space") {
			return nil, rpc.BadRequest("the rest of %s has too little free space for the %s on %s", p.Name, size(v.Alloc), v.Name)
		}
		return nil, err
	}
	// Seen need not know these disks any more: they are free.
	var paths []string
	for _, d := range leaves(v) {
		if a.Seen != nil {
			a.Seen.Forget(d.GUID)
		}
		if d.Path != "" {
			paths = append(paths, d.Path)
		}
	}
	a.Log.Info("taken out of pool", "pool", p.Name, "how", how, "vdev", v.Name, "guid", args.GUID)
	// What is taken out still carries a label that names the pool, so Disks
	// would not offer it: clear it once it has left, at once or when ZFS has
	// moved its data. Stopped, the group stays in the pool, and zpool
	// refuses to clear the label of a disk that is in use.
	if len(paths) > 0 {
		if how == howEvacuate {
			a.labels.Add(1)
			go func() {
				defer a.labels.Done()
				ctx := context.Background()
				if err := a.ZFS.WaitRemove(ctx, p.Name); err != nil {
					a.Log.Warn("waiting for the removal failed; Erase on Disks frees its disks", "pool", p.Name, "err", err)
					return
				}
				a.clearLabels(ctx, paths)
			}()
		} else {
			a.clearLabels(ctx, paths)
		}
	}
	return map[string]string{"how": how}, nil
}

// clearLabels takes the ZFS label off disks that left their pool. A failure
// only leaves the disk for Erase on Disks.
func (a *Actions) clearLabels(ctx context.Context, paths []string) {
	for _, p := range paths {
		if err := a.ZFS.LabelClear(ctx, p); err != nil {
			a.Log.Warn("label not cleared; Erase on Disks frees the disk", "device", p, "err", err)
		}
	}
}

func leaves(v zfs.Vdev) []zfs.Vdev {
	if len(v.Children) == 0 {
		return []zfs.Vdev{v}
	}
	var out []zfs.Vdev
	for _, c := range v.Children {
		out = append(out, leaves(c)...)
	}
	return out
}
