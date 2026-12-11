package storage

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// poolActions has three pools: tank (a mirror of sda and sdb, nvme0n1 as
// cache), solo (one disk, sdd) and wide (raidz1 of sde, sdf, sdg). Free are
// nvme1n1, sdc (no by-id link) and sdh; vda holds the system.
func poolActions() (*Actions, *fakeZFS) {
	a, f := actions()
	leaf := func(name string) zfs.Vdev { return zfs.Vdev{Name: name, Type: "disk"} }
	f.pools = []zfs.Pool{
		{Name: "tank", Status: zfs.Status{Vdevs: []zfs.Vdev{
			{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{leaf("ata-A"), leaf("ata-B")}},
			{Name: "cache", Type: "cache", Children: []zfs.Vdev{leaf("nvme-C")}},
		}}},
		{Name: "solo", Status: zfs.Status{Vdevs: []zfs.Vdev{leaf("ata-D")}}},
		{Name: "wide", Status: zfs.Status{Vdevs: []zfs.Vdev{
			{Name: "raidz1-0", Type: "raidz", Children: []zfs.Vdev{leaf("ata-E"), leaf("ata-F"), leaf("ata-G")}},
		}}},
	}
	free := func(name, id string) disks.Disk {
		return disks.Disk{Name: name, Path: "/dev/" + name, ID: id, UsedBy: []disks.Use{}}
	}
	used := func(name, kind, what string) disks.Disk {
		d := free(name, "id-"+name)
		d.UsedBy = []disks.Use{{Kind: kind, Name: what, Device: name}}
		return d
	}
	a.Disks = func(context.Context) ([]disks.Disk, error) {
		return []disks.Disk{
			used("sda", "pool", "tank"), used("sdb", "pool", "tank"), used("nvme0n1", "pool", "tank"),
			free("nvme1n1", "nvme-QEMU_NVMe_Ctrl_BYONVME2"), free("sdc", ""), free("sdh", "ata-H"),
			used("sdx", "pool", "old"), used("vda", "mount", "/"),
		}, nil
	}
	return a, f
}

func TestPools(t *testing.T) {
	cases := []struct {
		name string
		act  string
		args string
		did  string // "" when the action must be refused
	}{
		{"mirror pool", "create", `{"name":"data","layout":"mirror","disks":["nvme1n1","sdh"],"compression":"lz4","atime":"off","snapshots":"hourly=24,daily=7"}`,
			"create pool data map[ashift:12] map[atime:off byonas:snapshots:hourly=24,daily=7 compression:lz4] [mirror /dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME2 /dev/disk/by-id/ata-H]"},
		{"single disk, defaults, no by-id link", "create", `{"name":"scratch","layout":"stripe","disks":["sdc"]}`,
			"create pool scratch map[ashift:12] map[] [/dev/sdc]"},
		{"raidz1", "create", `{"name":"big","layout":"raidz1","disks":["nvme1n1","sdc","sdh"]}`,
			"create pool big map[ashift:12] map[] [raidz1 /dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME2 /dev/sdc /dev/disk/by-id/ata-H]"},
		{"too few for raidz1", "create", `{"name":"big","layout":"raidz1","disks":["nvme1n1","sdc"]}`, ""},
		{"odd mirror", "create", `{"name":"big","layout":"mirror","disks":["nvme1n1","sdc","sdh"]}`, ""},
		{"disk in a pool", "create", `{"name":"data","layout":"stripe","disks":["sda"]}`, ""},
		{"disk of an exported pool", "create", `{"name":"data","layout":"stripe","disks":["sdx"]}`, ""},
		{"system disk", "create", `{"name":"data","layout":"stripe","disks":["vda"]}`, ""},
		{"unknown disk", "create", `{"name":"data","layout":"stripe","disks":["sdz"]}`, ""},
		{"disk twice", "create", `{"name":"data","layout":"mirror","disks":["sdc","sdc"]}`, ""},
		{"no disks", "create", `{"name":"data","layout":"stripe","disks":[]}`, ""},
		{"existing name", "create", `{"name":"tank","layout":"stripe","disks":["sdc"]}`, ""},
		{"reserved name", "create", `{"name":"mirror2","layout":"stripe","disks":["sdc"]}`, ""},
		{"option smuggled in the name", "create", `{"name":"-f","layout":"stripe","disks":["sdc"]}`, ""},
		{"draid is not offered", "create", `{"name":"data","layout":"draid","disks":["sdc"]}`, ""},
		{"bad compression", "create", `{"name":"data","layout":"stripe","disks":["sdc"],"compression":"lzma"}`, ""},

		{"another pair", "grow", `{"pool":"tank","how":"pair","disks":["nvme1n1","sdh"]}`,
			"add tank [mirror /dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME2 /dev/disk/by-id/ata-H]"},
		{"pair of the wrong width", "grow", `{"pool":"tank","how":"pair","disks":["nvme1n1"]}`, ""},
		{"single disk into a mirror pool", "grow", `{"pool":"tank","how":"disk","disks":["sdc"]}`, ""},
		{"third disk in the mirror", "grow", `{"pool":"tank","how":"attach","target":"mirror-0","disks":["sdc"]}`, "attach tank ata-A /dev/sdc"},
		{"make a mirror", "grow", `{"pool":"solo","how":"attach","target":"ata-D","disks":["sdh"]}`, "attach solo ata-D /dev/disk/by-id/ata-H"},
		{"another single disk", "grow", `{"pool":"solo","how":"disk","disks":["sdc"]}`, "add solo [/dev/sdc]"},
		{"expand raidz", "grow", `{"pool":"wide","how":"expand","target":"raidz1-0","disks":["sdh"]}`, "attach wide raidz1-0 /dev/disk/by-id/ata-H"},
		{"expand a mirror", "grow", `{"pool":"tank","how":"expand","target":"mirror-0","disks":["sdh"]}`, ""},
		{"attach two", "grow", `{"pool":"solo","how":"attach","target":"ata-D","disks":["sdc","sdh"]}`, ""},
		{"attach to the cache", "grow", `{"pool":"tank","how":"attach","target":"cache","disks":["sdc"]}`, ""},
		{"raidz group", "grow", `{"pool":"wide","how":"group","disks":["nvme1n1","sdc","sdh"]}`,
			"add wide [raidz1 /dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME2 /dev/sdc /dev/disk/by-id/ata-H]"},
		{"raidz group too small", "grow", `{"pool":"wide","how":"group","disks":["sdc","sdh"]}`, ""},
		{"cache", "grow", `{"pool":"tank","how":"cache","disks":["sdc"]}`, "add tank [cache /dev/sdc]"},
		{"mirrored log", "grow", `{"pool":"tank","how":"log","disks":["sdc","sdh"]}`, "add tank [log mirror /dev/sdc /dev/disk/by-id/ata-H]"},
		{"spare", "grow", `{"pool":"wide","how":"spare","disks":["sdh"]}`, "add wide [spare /dev/disk/by-id/ata-H]"},
		{"used disk as spare", "grow", `{"pool":"wide","how":"spare","disks":["sda"]}`, ""},
		{"unknown pool", "grow", `{"pool":"other","how":"cache","disks":["sdc"]}`, ""},
		{"unknown way", "grow", `{"pool":"tank","how":"special","disks":["sdc"]}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, f := poolActions()
			h := map[string]handler{"create": a.HandleCreatePool, "grow": a.HandleGrowPool}[c.act]
			_, err := h(context.Background(), json.RawMessage(c.args))
			if c.did == "" {
				if !badRequest(err) || len(f.did) != 0 {
					t.Fatalf("not refused: err %v, did %v", err, f.did)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(f.did, "; "); got != c.did {
				t.Errorf("did\n  %s\nwant\n  %s", got, c.did)
			}
		})
	}
}
