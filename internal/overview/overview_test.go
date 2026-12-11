package overview

import (
	"errors"
	"reflect"
	"testing"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/zfs"
)

func TestBuild(t *testing.T) {
	healthy := zfs.Pool{Name: "storage", Size: 1000, Alloc: 500, Free: 500, Health: "ONLINE"}
	cases := []struct {
		name      string
		pools     []zfs.Pool
		err       error
		safe      bool
		attention []string
	}{
		{"all healthy", []zfs.Pool{healthy}, nil, true, []string{}},
		{"degraded", []zfs.Pool{{Name: "apps", Size: 100, Alloc: 10, Health: "DEGRADED"}}, nil, false,
			[]string{"Pool apps is DEGRADED."}},
		{"nearly full", []zfs.Pool{healthy, {Name: "apps", Size: 100, Alloc: 85, Health: "ONLINE"}}, nil, false,
			[]string{"Pool apps is 85% full."}},
		{"no pools", nil, nil, false, []string{"There are no ZFS pools."}},
		{"no zfs", nil, rpc.Unavailable("zpool is not installed"), false,
			[]string{"ZFS is not available on this machine: zpool is not installed."}},
		{"read error", nil, errors.New("boom"), false, []string{"The pools could not be read: boom"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			o := Build(system.Info{}, c.pools, c.err)
			if o.Safe != c.safe || !reflect.DeepEqual(o.Attention, c.attention) {
				t.Fatalf("got safe=%v attention=%q, want safe=%v attention=%q", o.Safe, o.Attention, c.safe, c.attention)
			}
		})
	}
}

func TestBuildUsedPercent(t *testing.T) {
	o := Build(system.Info{}, []zfs.Pool{{Name: "a", Size: 3, Alloc: 2, Health: "ONLINE"}, {Name: "b", Health: "ONLINE"}}, nil)
	if o.Pools[0].UsedPercent != 66 || o.Pools[1].UsedPercent != 0 {
		t.Fatalf("got %d and %d, want 66 and 0", o.Pools[0].UsedPercent, o.Pools[1].UsedPercent)
	}
}
