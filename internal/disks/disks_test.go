package disks

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/zfs"
)

func uses(d Disk) string {
	var s []string
	for _, u := range d.UsedBy {
		s = append(s, fmt.Sprintf("%s:%s:%s:%s:%v", u.Kind, u.Name, u.Role, u.Device, u.Imported))
	}
	return strings.Join(s, " ")
}

// The dev VM: tank is a mirror of sda and sdb with nvme0n1 as cache;
// nvme1n1 is unused; vda is the system disk; vdb (the read-only cloud-init
// seed) is no disk to show.
func TestParseLsblk(t *testing.T) {
	b, err := os.ReadFile("testdata/lsblk-vm.json")
	if err != nil {
		t.Fatal(err)
	}
	disks, err := parseLsblk(b)
	if err != nil {
		t.Fatal(err)
	}
	pools := []zfs.Pool{{Name: "tank", Status: zfs.Status{Vdevs: []zfs.Vdev{
		{Name: "mirror-0", Type: "mirror", Children: []zfs.Vdev{
			{Name: "a", Type: "disk", Path: "/dev/disk/by-id/ata-QEMU_HARDDISK_BYOSATA1-part1", GUID: "11"},
			// As TrueNAS makes pools: by partuuid, which names no disk.
			{Name: "b", Type: "disk", Path: "/dev/disk/by-partuuid/5b1e0c7a-93d4-4b8e-a0f1-2c6d8e9f0a1b", GUID: "22"},
		}},
		{Name: "cache", Type: "cache", Children: []zfs.Vdev{
			{Name: "c", Type: "disk", Path: "/dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME1-part1", GUID: "33"},
		}},
	}}}}
	links := map[string]string{
		"/dev/disk/by-id/ata-QEMU_HARDDISK_BYOSATA1-part1":           "/dev/sda1",
		"/dev/disk/by-partuuid/5b1e0c7a-93d4-4b8e-a0f1-2c6d8e9f0a1b": "/dev/sdb1",
		"/dev/disk/by-id/nvme-QEMU_NVMe_Ctrl_BYONVME1-part1":         "/dev/nvme0n1p1",
	}
	addPoolRoles(disks, pools, func(p string) string { return links[p] })

	want := map[string]string{
		"nvme0n1": "pool:tank:cache:nvme0n1p1:true",
		"nvme1n1": "",
		"sda":     "pool:tank:mirror-0:sda1:true",
		"sdb":     "pool:tank:mirror-0:sdb1:true",
		"vda":     "mount:/::vda1:false mount:/boot/efi::vda15:false",
	}
	if len(disks) != len(want) {
		t.Fatalf("got %d disks, want %d: %+v", len(disks), len(want), disks)
	}
	for _, d := range disks {
		if got := uses(d); got != want[d.Name] {
			t.Errorf("%s: used by %q, want %q", d.Name, got, want[d.Name])
		}
	}
	guids := map[string]string{}
	for _, d := range disks {
		guids[d.Name] = ""
		for _, u := range d.UsedBy {
			guids[d.Name] += u.GUID
		}
	}
	if want := map[string]string{"sda": "11", "sdb": "22", "nvme0n1": "33", "nvme1n1": "", "vda": ""}; fmt.Sprint(guids) != fmt.Sprint(want) {
		t.Errorf("guids %v, want %v", guids, want)
	}
	if d := disks[2]; d.Name != "sda" || d.ID != "ata-QEMU_HARDDISK_BYOSATA1" || d.Transport != "sata" || !d.Rotational || d.Size != 2<<30 || d.Serial != "BYOSATA1" {
		t.Errorf("sda: %+v", d)
	}
	for _, d := range disks {
		parts := map[string]int{"sda": 2, "sdb": 2, "vda": 3, "nvme0n1": 2}[d.Name]
		if d.Partitions != parts || d.Free() != (d.Name == "nvme1n1") {
			t.Errorf("%s: %d partitions, free %v", d.Name, d.Partitions, d.Free())
		}
	}
}

// lsblk of a few hand-made cases: an mdadm mirror, LUKS with LVM inside,
// swap, an unmounted filesystem, a pool that is not imported, and devices
// that are not disks.
func TestParseLsblkLayers(t *testing.T) {
	out := `{"blockdevices":[
	 {"name":"sdc","path":"/dev/sdc","type":"disk","size":1,"rota":true,"ro":false,"children":[
	  {"name":"sdc1","path":"/dev/sdc1","type":"part","fstype":"linux_raid_member","children":[
	   {"name":"md0","path":"/dev/md0","type":"raid1","fstype":"ext4","mountpoints":["/srv"]}]},
	  {"name":"sdc2","path":"/dev/sdc2","type":"part","fstype":"swap","mountpoints":["[SWAP]"]}]},
	 {"name":"sdd","path":"/dev/sdd","type":"disk","size":1,"rota":false,"ro":false,"children":[
	  {"name":"sdd1","path":"/dev/sdd1","type":"part","fstype":"crypto_LUKS","children":[
	   {"name":"luks","path":"/dev/mapper/luks","type":"crypt","fstype":"LVM2_member","children":[
	    {"name":"vg-root","path":"/dev/mapper/vg-root","type":"lvm","fstype":"ext4","mountpoints":["/var/tmp","/","/tmp"]}]}]},
	  {"name":"sdd2","path":"/dev/sdd2","type":"part","fstype":"xfs","mountpoints":[null]}]},
	 {"name":"sde","path":"/dev/sde","type":"disk","size":1,"ro":false,"children":[
	  {"name":"sde1","path":"/dev/sde1","type":"part","fstype":"zfs_member","label":"oldpool"}]},
	 {"name":"zd0","path":"/dev/zd0","type":"disk","size":1,"ro":false},
	 {"name":"zram0","path":"/dev/zram0","type":"disk","size":1,"ro":false,"mountpoints":["[SWAP]"]},
	 {"name":"loop0","path":"/dev/loop0","type":"loop","size":1,"ro":false},
	 {"name":"sr0","path":"/dev/sr0","type":"rom","size":1,"ro":false}
	]}`
	disks, err := parseLsblk([]byte(out))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"sdc": "array:md0::sdc1:false swap:swap::sdc2:false",
		"sdd": "mount:/::sdd1:false filesystem:xfs::sdd2:false",
		"sde": "pool:oldpool::sde1:false",
	}
	if len(disks) != len(want) {
		t.Fatalf("got %d disks, want %d: %+v", len(disks), len(want), disks)
	}
	for _, d := range disks {
		if got := uses(d); got != want[d.Name] {
			t.Errorf("%s: used by %q, want %q", d.Name, got, want[d.Name])
		}
	}
}

func TestReaderKeepsReadings(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	reads := 0
	asleep := false
	r := NewReader()
	r.now = func() time.Time { return now }
	r.smart = func(context.Context, string) (*SMART, error) {
		reads++
		if asleep {
			return &SMART{Standby: true}, nil
		}
		return &SMART{Available: true, Passed: true, Temperature: 30 + reads}, nil
	}
	list := func() *SMART {
		d := []Disk{{Path: "/dev/sda"}}
		r.addSMART(context.Background(), d)
		return d[0].SMART
	}

	if s := list(); reads != 1 || s.Temperature != 31 {
		t.Fatalf("first: reads %d, %+v", reads, s)
	}
	now = now.Add(time.Minute)
	if s := list(); reads != 1 || s.Temperature != 31 {
		t.Fatalf("within MaxAge: reads %d, %+v", reads, s)
	}
	now = now.Add(r.MaxAge)
	asleep = true
	if s := list(); reads != 2 || !s.Standby || s.Temperature != 31 || !s.Available {
		t.Fatalf("asleep: reads %d, %+v; want the old reading marked standby", reads, s)
	}
	asleep = false
	r.Forget("/dev/sda")
	if s := list(); reads != 3 || s.Standby || s.Temperature != 33 {
		t.Fatalf("after Forget: reads %d, %+v", reads, s)
	}
}

// Seen keeps the disks of imported pools by guid, in a file that a new
// Seen reads back.
func TestSeen(t *testing.T) {
	file := t.TempDir() + "/seen.json"
	s := NewSeen(file)
	s.Note([]Disk{
		{Name: "sda", Model: "WDC", Serial: "W1", Size: 4, UsedBy: []Use{{Kind: "pool", Name: "tank", Role: "raidz1-0", Imported: true, GUID: "11", Device: "sda2"}}},
		{Name: "sdb", UsedBy: []Use{{Kind: "pool", Name: "old", Device: "sdb1"}}}, // not imported: no guid
	})
	got := NewSeen(file).All()
	if len(got) != 1 || got["11"] != (Known{Name: "sda", Model: "WDC", Serial: "W1", Size: 4, Pool: "tank", Role: "raidz1-0"}) {
		t.Fatalf("read back %+v", got)
	}
	s.Forget("11")
	if len(NewSeen(file).All()) != 0 {
		t.Fatal("forgotten guid still in the file")
	}
}
