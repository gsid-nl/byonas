package zfs

import (
	"os"
	"strings"
	"testing"
)

// testdata/status-*.json are real `zpool status -j --json-int` output from
// the development VM (OpenZFS 2.3.9): a healthy raidz1 pool after a scrub,
// and the same pool with one disk taken offline.

func readStatus(t *testing.T, file string) Status {
	t.Helper()
	b, err := os.ReadFile("testdata/" + file)
	if err != nil {
		t.Fatal(err)
	}
	st, err := parseStatus(b)
	if err != nil {
		t.Fatal(err)
	}
	s, ok := st["devpool"]
	if !ok {
		t.Fatalf("no devpool in %v", st)
	}
	return s
}

func TestParseStatusHealthy(t *testing.T) {
	s := readStatus(t, "status-devpool.json")
	if len(s.Vdevs) != 1 || s.Vdevs[0].Type != "raidz" || len(s.Vdevs[0].Children) != 4 {
		t.Fatalf("layout: %+v", s.Vdevs)
	}
	for i, d := range s.Vdevs[0].Children {
		if want := "/var/lib/devpool/disk" + string(rune('1'+i)); d.Name != want || d.State != "ONLINE" {
			t.Fatalf("disk %d: %+v, want %s ONLINE (in zpool's order)", i, d, want)
		}
	}
	if s.Scan == nil || s.Scan.Function != "SCRUB" || s.Scan.State != "FINISHED" || s.Scan.End == 0 {
		t.Fatalf("scan: %+v", s.Scan)
	}
	if s.Errors != 0 || s.Message != "" {
		t.Fatalf("errors %d, message %q", s.Errors, s.Message)
	}
}

func TestParseStatusDegraded(t *testing.T) {
	s := readStatus(t, "status-degraded.json")
	if s.Vdevs[0].State != "DEGRADED" || s.Vdevs[0].Children[1].State != "OFFLINE" {
		t.Fatalf("states: %+v", s.Vdevs[0])
	}
	if !strings.HasPrefix(s.Message, "One or more devices has been taken offline") || strings.ContainsAny(s.Message, "\n\t") {
		t.Fatalf("message: %q", s.Message)
	}
	if !strings.HasPrefix(s.Action, "Online the device") {
		t.Fatalf("action: %q", s.Action)
	}
}

func TestParseStatusGarbage(t *testing.T) {
	if _, err := parseStatus([]byte("pool: devpool\n state: ONLINE\n")); err == nil {
		t.Fatal("text output accepted")
	}
}

// tank in the dev VM: a mirror of two SATA disks with an NVMe cache.
func TestStatusTank(t *testing.T) {
	b, err := os.ReadFile("testdata/status-tank.json")
	if err != nil {
		t.Fatal(err)
	}
	st, err := parseStatus(b)
	if err != nil {
		t.Fatal(err)
	}
	s := st["tank"]
	if s.Layout != "A mirror of 2 disks: 1 may fail. Plus 1 cache device." {
		t.Errorf("layout %q", s.Layout)
	}
	if len(s.Vdevs) != 2 || s.Vdevs[0].Children[0].Path != "/dev/disk/by-id/ata-QEMU_HARDDISK_BYOSATA1-part1" || s.Vdevs[1].Type != "cache" {
		t.Errorf("vdevs %+v", s.Vdevs)
	}
}

// status-removed.json: tank with its second SATA disk pulled out (deleted
// from the kernel); status-suspended.json: solo, a pool of one disk, after
// that disk was pulled out during a write. The disks keep their guid and
// the size a replacement needs. The JSON names states by their kernel name:
// CANT_OPEN is what zpool status shows as UNAVAIL. (A minute later the same
// pool called its missing disk ONLINE again.)
func TestStatusDiskGone(t *testing.T) {
	read := func(file, pool string) Status {
		b, err := os.ReadFile("testdata/" + file)
		if err != nil {
			t.Fatal(err)
		}
		st, err := parseStatus(b)
		if err != nil {
			t.Fatal(err)
		}
		return st[pool]
	}
	gone := read("status-removed.json", "tank").Vdevs[0].Children[1]
	if gone.State != "REMOVED" || gone.GUID != "9387467440965560729" || gone.ReplaceSize != 2017984512 ||
		gone.Path != "/dev/disk/by-id/ata-QEMU_HARDDISK_BYOSATA2-part1" {
		t.Errorf("removed disk %+v", gone)
	}
	solo := read("status-suspended.json", "solo")
	if len(solo.Vdevs) != 1 || solo.Vdevs[0].GUID != "12006687503720969561" || solo.Vdevs[0].State != "CANT_OPEN" {
		t.Errorf("suspended pool %+v", solo.Vdevs)
	}
}

// rmtest in the dev VM: two mirrors of files, ZFS copying the second one's
// data to the first before it leaves the pool (zpool remove).
func TestStatusRemoving(t *testing.T) {
	b, err := os.ReadFile("testdata/status-removing.json")
	if err != nil {
		t.Fatal(err)
	}
	st, err := parseStatus(b)
	if err != nil {
		t.Fatal(err)
	}
	s := st["rmtest"]
	want := Removal{State: "SCANNING", Start: 1797597229, ToCopy: 26448896, Copied: 39936}
	if s.Removal == nil || *s.Removal != want {
		t.Errorf("removal %+v", s.Removal)
	}
	if len(s.Vdevs) != 2 || s.Vdevs[0].Removing || !s.Vdevs[1].Removing || s.Vdevs[1].Name != "mirror-2" {
		t.Fatalf("vdevs %+v", s.Vdevs)
	}
	if s.Vdevs[1].Alloc == 0 || s.Vdevs[1].Children[0].Alloc != 0 {
		t.Errorf("alloc %d, of a disk %d", s.Vdevs[1].Alloc, s.Vdevs[1].Children[0].Alloc)
	}
}
