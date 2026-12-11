package overview

import (
	"errors"
	"reflect"
	"testing"

	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

var noZFS = rpc.Unavailable("zpool is not installed")

const noZFSNote = "ZFS is not installed. Nothing checks your files for silent corruption, and there are no snapshots to go back to."

func TestBuild(t *testing.T) {
	healthy := zfs.Pool{Name: "storage", Size: 1000, Alloc: 500, Free: 500, Health: "ONLINE"}
	root := mounts.Filesystem{Mount: "/", Used: 20, Free: 80}
	cases := []struct {
		name      string
		in        Input
		safe      bool
		attention []string
		notes     []string
	}{
		{"healthy pool", Input{Pools: []zfs.Pool{healthy}, Filesystems: []mounts.Filesystem{root}}, true, []string{}, []string{}},
		{"degraded pool", Input{Pools: []zfs.Pool{{Name: "apps", Size: 100, Alloc: 10, Health: "DEGRADED"}}}, false,
			[]string{"Pool apps is DEGRADED."}, []string{}},
		{"nearly full pool", Input{Pools: []zfs.Pool{healthy, {Name: "apps", Size: 100, Alloc: 85, Health: "ONLINE"}}}, false,
			[]string{"Pool apps is 85% full."}, []string{}},
		{"zfs without pools", Input{}, true, []string{}, []string{"ZFS is installed, but there are no pools yet."}},
		{"no zfs is a note", Input{PoolsErr: noZFS, Filesystems: []mounts.Filesystem{root}}, true, []string{}, []string{noZFSNote}},
		{"pools read error", Input{PoolsErr: errors.New("boom")}, false, []string{"The ZFS pools could not be read: boom"}, []string{}},
		{"healthy array", Input{PoolsErr: noZFS, Arrays: []mdraid.Array{{Name: "md0", Active: true, Disks: 2, Working: 2}}}, true,
			[]string{}, []string{noZFSNote}},
		{"degraded array rebuilding", Input{PoolsErr: noZFS, Arrays: []mdraid.Array{{Name: "md1", Active: true, Disks: 3, Working: 2, Sync: "recovery", Progress: 12.6}}}, false,
			[]string{"Array md1 is degraded: 2 of 3 disks working, rebuilding (12.6%)."}, []string{noZFSNote}},
		{"inactive array", Input{PoolsErr: noZFS, Arrays: []mdraid.Array{{Name: "md127"}}}, false,
			[]string{"Array md127 is not running."}, []string{noZFSNote}},
		{"failed spare", Input{PoolsErr: noZFS, Arrays: []mdraid.Array{{Name: "md0", Active: true, Disks: 2, Working: 2, Failed: 1}}}, false,
			[]string{"Array md0 has a failed disk."}, []string{noZFSNote}},
		{"array check", Input{PoolsErr: noZFS, Arrays: []mdraid.Array{{Name: "md0", Active: true, Disks: 2, Working: 2, Sync: "check", Progress: 7.5}}}, true,
			[]string{}, []string{noZFSNote, "Array md0: check at 7.5%."}},
		{"full filesystem", Input{PoolsErr: noZFS, Filesystems: []mounts.Filesystem{{Mount: "/srv", Used: 90, Free: 10}}}, false,
			[]string{"Filesystem /srv is 90% full."}, []string{noZFSNote}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := Build(c.in)
			if o.Safe != c.safe || !reflect.DeepEqual(o.Attention, c.attention) || !reflect.DeepEqual(o.Notes, c.notes) {
				t.Fatalf("got safe=%v attention=%q notes=%q\nwant safe=%v attention=%q notes=%q",
					o.Safe, o.Attention, o.Notes, c.safe, c.attention, c.notes)
			}
		})
	}
}

func TestBuildPercentages(t *testing.T) {
	o := Build(Input{
		Pools:       []zfs.Pool{{Name: "a", Size: 3, Alloc: 2, Health: "ONLINE"}, {Name: "b", Health: "ONLINE"}},
		Filesystems: []mounts.Filesystem{{Mount: "/", Size: 100, Used: 50, Free: 45}},
	})
	if o.Pools[0].UsedPercent != 66 || o.Pools[1].UsedPercent != 0 {
		t.Fatalf("pools: got %d and %d, want 66 and 0", o.Pools[0].UsedPercent, o.Pools[1].UsedPercent)
	}
	// df's way: reserved blocks do not count as free, 50/(50+45) = 52.6, rounded up.
	if o.Filesystems[0].UsedPercent != 53 {
		t.Fatalf("filesystem: got %d, want 53", o.Filesystems[0].UsedPercent)
	}
}
