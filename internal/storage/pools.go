package storage

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// Creating and growing pools. Every disk named is checked against a fresh
// look at the machine just before zpool runs: it must exist and nothing may
// use it, not even an exported pool. Disks are passed to zpool by their
// stable /dev/disk/by-id name, so the pool finds them again when the kernel
// names change.

// Layouts a new pool can have, with the fewest disks each needs.
var minDisks = map[string]int{"stripe": 1, "mirror": 2, "raidz1": 3, "raidz2": 4, "raidz3": 5}

// reservedPool are names zpool create refuses: they mean something in a
// vdev list, or look like Solaris device names.
var reservedPool = regexp.MustCompile(`^(mirror|raidz|draid|spare|log|cache|special|dedup|c[0-9])`)

// CreatePoolArgs are the arguments of pools.create.
type CreatePoolArgs struct {
	Name        string   `json:"name"`
	Layout      string   `json:"layout"` // stripe, mirror, raidz1, raidz2, raidz3
	Disks       []string `json:"disks"`  // kernel names: sdb, nvme1n1
	Compression string   `json:"compression"`
	Atime       string   `json:"atime"`
	Snapshots   string   `json:"snapshots"` // a schedule, "off" or ""
}

// GrowArgs are the arguments of pools.grow. How says what to do:
//
//	disk    add disks without redundancy (a pool of single disks)
//	pair    add a mirror group as wide as the pool's mirrors
//	group   add a raidz group as wide and with as much parity as the pool's
//	attach  attach one disk to Target, a single disk or a mirror: a mirror
//	        (or a wider one)
//	expand  attach one disk to Target, a raidz group: RAID-Z expansion
//	cache   add read cache devices (L2ARC)
//	log     add a log device (SLOG); two make a mirrored log
//	spare   add hot spares
type GrowArgs struct {
	Pool   string   `json:"pool"`
	How    string   `json:"how"`
	Target string   `json:"target,omitempty"`
	Disks  []string `json:"disks"`
}

// devicePath is how zpool should name a disk: its by-id link when it has
// one.
func devicePath(d disks.Disk) string {
	if d.ID != "" {
		return "/dev/disk/by-id/" + d.ID
	}
	return d.Path
}

// freeDisks returns the named disks as zpool should see them, after
// checking that each exists, is named once and is not in use.
func (a *Actions) freeDisks(ctx context.Context, names []string) ([]string, error) {
	found, err := a.findFree(ctx, names)
	if err != nil {
		return nil, err
	}
	paths := make([]string, len(found))
	for i, d := range found {
		paths[i] = devicePath(d)
	}
	return paths, nil
}

// findFree is freeDisks, returning the disks themselves.
func (a *Actions) findFree(ctx context.Context, names []string) ([]disks.Disk, error) {
	if len(names) == 0 {
		return nil, rpc.BadRequest("choose at least one disk")
	}
	all, err := a.Disks(ctx)
	if err != nil {
		return nil, err
	}
	var found []disks.Disk
	for i, n := range names {
		if slices.Contains(names[:i], n) {
			return nil, rpc.BadRequest("%s is named twice", n)
		}
		j := slices.IndexFunc(all, func(d disks.Disk) bool { return d.Name == n })
		if j < 0 {
			return nil, rpc.BadRequest("no disk named %s", n)
		}
		if !all[j].Free() {
			u := all[j].UsedBy[0]
			return nil, rpc.BadRequest("%s is in use (%s %s on %s): byonas only uses disks nothing else uses", n, u.Kind, u.Name, u.Device)
		}
		found = append(found, all[j])
	}
	return found, nil
}

// HandleCreatePool is pools.create.
func (a *Actions) HandleCreatePool(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[CreatePoolArgs](raw)
	if err != nil {
		return nil, err
	}
	if !poolName.MatchString(args.Name) || reservedPool.MatchString(args.Name) {
		return nil, rpc.BadRequest("invalid pool name: start with a letter, then letters, digits and _ . : -; not mirror, raidz, spare, log or cache")
	}
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return nil, err
	}
	if slices.ContainsFunc(pools, func(p zfs.Pool) bool { return p.Name == args.Name }) {
		return nil, rpc.BadRequest("a pool named %s exists already", args.Name)
	}
	min, ok := minDisks[args.Layout]
	if !ok {
		return nil, rpc.BadRequest("the layout is stripe, mirror, raidz1, raidz2 or raidz3")
	}
	n := len(args.Disks)
	switch {
	case n < min:
		return nil, rpc.BadRequest("%s needs at least %d disks", args.Layout, min)
	case args.Layout == "mirror" && n%2 != 0:
		return nil, rpc.BadRequest("mirrors come in pairs: choose an even number of disks")
	}
	fsProps, err := Props{Compression: &args.Compression, Atime: &args.Atime, Snapshots: &args.Snapshots}.values()
	if err != nil {
		return nil, err
	}
	for k, v := range fsProps {
		if v == "" {
			delete(fsProps, k) // the default
		}
	}
	paths, err := a.freeDisks(ctx, args.Disks)
	if err != nil {
		return nil, err
	}
	var vdevs []string
	switch args.Layout {
	case "stripe":
		vdevs = paths
	case "mirror":
		for i := 0; i < n; i += 2 {
			vdevs = append(vdevs, "mirror", paths[i], paths[i+1])
		}
	default:
		vdevs = append([]string{args.Layout}, paths...)
	}
	// ashift 12: 4 KiB sectors, right for every disk sold in years, also
	// for those that claim 512 bytes.
	if err := a.ZFS.CreatePool(ctx, args.Name, map[string]string{"ashift": "12"}, fsProps, vdevs); err != nil {
		return nil, err
	}
	a.Log.Info("pool created", "pool", args.Name, "layout", args.Layout, "disks", paths, "props", fsProps)
	return struct{}{}, nil
}

// group is a top-level data vdev's kind: disk (a single disk or file),
// mirror, raidz1-3 or draid.
func group(v zfs.Vdev) string {
	switch {
	case len(v.Children) == 0:
		return "disk"
	case v.Type == "mirror":
		return "mirror"
	case strings.HasPrefix(v.Name, "raidz"):
		if p := strings.TrimPrefix(strings.SplitN(v.Name, "-", 2)[0], "raidz"); p != "" {
			return "raidz" + p
		}
		return "raidz1"
	}
	return v.Type
}

// HandleGrowPool is pools.grow.
func (a *Actions) HandleGrowPool(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[GrowArgs](raw)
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
	if err := working(pools[i]); err != nil {
		return nil, err
	}
	var data []zfs.Vdev
	for _, v := range pools[i].Vdevs {
		if !slices.Contains([]string{"logs", "cache", "spares", "special", "dedup"}, v.Type) {
			data = append(data, v)
		}
	}
	kinds := map[string]bool{}
	for _, v := range data {
		kinds[group(v)] = true
	}
	only := func(k string) bool { return len(kinds) == 1 && kinds[k] }
	n := len(args.Disks)

	var vdevs []string
	var target string
	switch args.How {
	case "disk":
		if !only("disk") {
			return nil, rpc.BadRequest("single disks only go into a pool of single disks: it would be the weakest part of this one")
		}
	case "pair":
		if !only("mirror") {
			return nil, rpc.BadRequest("%s is not a pool of mirrors", args.Pool)
		}
		if w := len(data[0].Children); n != w {
			return nil, rpc.BadRequest("the mirrors in %s have %d disks each: choose %d", args.Pool, w, w)
		}
		vdevs = []string{"mirror"}
	case "group":
		k := group(data[0])
		if !strings.HasPrefix(k, "raidz") || !only(k) {
			return nil, rpc.BadRequest("%s is not a pool of RAID-Z groups", args.Pool)
		}
		if w := len(data[0].Children); n != w {
			return nil, rpc.BadRequest("the %s groups in %s have %d disks each: choose %d", k, args.Pool, w, w)
		}
		vdevs = []string{k}
	case "attach", "expand":
		if n != 1 {
			return nil, rpc.BadRequest("choose one disk to attach")
		}
		j := slices.IndexFunc(data, func(v zfs.Vdev) bool { return v.Name == args.Target })
		if j < 0 {
			return nil, rpc.BadRequest("%s has no group or disk named %s", args.Pool, args.Target)
		}
		switch k := group(data[j]); {
		case args.How == "attach" && k == "disk":
			target = data[j].Name
		case args.How == "attach" && k == "mirror":
			target = data[j].Children[0].Name // attach goes next to a member
		case args.How == "expand" && strings.HasPrefix(k, "raidz"):
			target = data[j].Name
		default:
			return nil, rpc.BadRequest("%s is a %s: it cannot be grown that way", args.Target, k)
		}
	case "cache", "spare":
		vdevs = []string{args.How}
	case "log":
		switch n {
		case 1:
			vdevs = []string{"log"}
		case 2:
			vdevs = []string{"log", "mirror"}
		default:
			return nil, rpc.BadRequest("a log is one disk, or two as a mirror")
		}
	default:
		return nil, rpc.BadRequest("unknown way to grow a pool: %q", args.How)
	}

	paths, err := a.freeDisks(ctx, args.Disks)
	if err != nil {
		return nil, err
	}
	if target != "" {
		err = a.ZFS.Attach(ctx, args.Pool, target, paths[0])
	} else {
		err = a.ZFS.AddVdevs(ctx, args.Pool, append(vdevs, paths...))
	}
	if err != nil {
		return nil, err
	}
	a.Log.Info("pool grown", "pool", args.Pool, "how", args.How, "target", target, "disks", paths)
	return struct{}{}, nil
}
