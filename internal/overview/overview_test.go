package overview

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/certs"
	"github.com/gsid-nl/byonas/internal/dyndns"
	"github.com/gsid-nl/byonas/internal/hardware"
	"github.com/gsid-nl/byonas/internal/mdraid"
	"github.com/gsid-nl/byonas/internal/mounts"
	"github.com/gsid-nl/byonas/internal/nextcloud"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/stacks"
	"github.com/gsid-nl/byonas/internal/zfs"
)

var noZFS = rpc.Unavailable("zpool is not installed")

const noZFSNote = "ZFS is not installed. Nothing checks your files for silent corruption, and there are no snapshots to go back to."

// now is when the tests' overviews are built; scrubbed finished a day before.
var (
	now      = time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	scrubbed = zfs.Status{Scan: &zfs.Scan{Function: "SCRUB", State: "FINISHED", End: now.Add(-24 * time.Hour).Unix()}}
)

func TestBuild(t *testing.T) {
	healthy := zfs.Pool{Name: "storage", Size: 1000, Alloc: 500, Free: 500, Health: "ONLINE", Status: scrubbed}
	root := mounts.Filesystem{Mount: "/", Used: 20, Free: 80}
	cases := []struct {
		name      string
		in        Input
		safe      bool
		attention []string
		notes     []string
	}{
		{"healthy pool", Input{Pools: []zfs.Pool{healthy}, Filesystems: []mounts.Filesystem{root}}, true, []string{}, []string{}},
		{"degraded pool", Input{Pools: []zfs.Pool{{Name: "apps", Size: 100, Alloc: 10, Health: "DEGRADED", Status: scrubbed}}}, false,
			[]string{"Pool apps is DEGRADED."}, []string{}},
		{"pool with no room left", Input{Pools: []zfs.Pool{{Name: "apps", Size: 100, Alloc: 93, Health: "ONLINE", Status: scrubbed}}, Datasets: []zfs.Dataset{{Name: "apps"}}}, false,
			[]string{"Pool apps is full: nothing can be written to it, and no snapshot made. Remove snapshots you can miss first: what is in one stays on the disks, also after you delete the file."},
			[]string{"No dataset has automatic snapshots. A schedule on a pool covers every dataset in it."}},
		{"suspended pool", Input{Pools: []zfs.Pool{{Name: "apps", Size: 100, Alloc: 10, Health: "SUSPENDED", Status: scrubbed}}}, false,
			[]string{"Pool apps is SUSPENDED. ZFS stopped writing to it, and apps that use it hang. Connect its disks again, then run: zpool clear apps."}, []string{}},
		{"degraded with zpool's message", Input{Pools: []zfs.Pool{{Name: "apps", Health: "DEGRADED", Status: zfs.Status{Scan: scrubbed.Scan, Message: "One or more devices has been taken offline."}}}}, false,
			[]string{"Pool apps is DEGRADED. One or more devices has been taken offline."}, []string{}},
		{"nearly full pool", Input{Pools: []zfs.Pool{healthy, {Name: "apps", Size: 100, Alloc: 85, Health: "ONLINE", Status: scrubbed}}}, false,
			[]string{"Pool apps is 85% full."}, []string{}},
		{"never scrubbed", Input{Pools: []zfs.Pool{{Name: "new", Health: "ONLINE"}}}, true,
			[]string{}, []string{"Pool new has never been scrubbed."}},
		{"scrub overdue", Input{Pools: []zfs.Pool{{Name: "old", Health: "ONLINE", Status: zfs.Status{Scan: &zfs.Scan{Function: "SCRUB", State: "FINISHED", End: now.Add(-50 * 24 * time.Hour).Unix()}}}}}, false,
			[]string{"Pool old was last scrubbed 50 days ago. A monthly scrub finds damage while the other copies are still good."}, []string{}},
		{"scrub found errors", Input{Pools: []zfs.Pool{{Name: "s", Health: "ONLINE", Status: zfs.Status{Scan: &zfs.Scan{Function: "SCRUB", State: "FINISHED", End: now.Unix(), Errors: 3}}}}}, false,
			[]string{"The last scrub of pool s found 3 errors."}, []string{}},
		{"scrub running", Input{Pools: []zfs.Pool{{Name: "s", Health: "ONLINE", Status: zfs.Status{Scan: &zfs.Scan{Function: "SCRUB", State: "SCANNING", Examined: 25, ToExamine: 100}}}}}, true,
			[]string{}, []string{"Pool s is being scrubbed: 25% done."}},
		{"disk errors", Input{Pools: []zfs.Pool{{Name: "s", Health: "ONLINE", Status: zfs.Status{Scan: scrubbed.Scan, Vdevs: []zfs.Vdev{{Name: "mirror-0", Children: []zfs.Vdev{{Name: "sda"}, {Name: "sdb", Checksum: 4}}}}}}}}, false,
			[]string{"Pool s: sdb has 0 read, 0 write and 4 checksum errors."}, []string{}},
		{"data errors", Input{Pools: []zfs.Pool{{Name: "s", Health: "ONLINE", Status: zfs.Status{Scan: scrubbed.Scan, Errors: 2}}}}, false,
			[]string{"Pool s has permanent data errors: zpool status -v s lists the damaged files."}, []string{}},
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
			c.in.Now = now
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

func TestBuildApps(t *testing.T) {
	o := Build(Input{Stacks: []stacks.Stack{
		{Name: "hello", State: "running"},
		{Name: "broken", State: "running", Problems: []string{"broken-crash-1 keeps restarting"}},
		{Name: "old", State: "down"},
	}})
	if o.Apps == nil || o.Apps.Total != 3 || o.Apps.Running != 2 || len(o.Attention) != 1 || o.Attention[0] != "App broken: broken-crash-1 keeps restarting." {
		t.Fatalf("apps %+v, attention %q", o.Apps, o.Attention)
	}
	o = Build(Input{StacksErr: rpc.Unavailable("Docker is not installed or not running")})
	if o.Apps != nil || len(o.Attention) != 0 {
		t.Fatalf("without Docker: apps %+v, attention %q", o.Apps, o.Attention)
	}
}

func TestBuildNextcloud(t *testing.T) {
	note := func(h *nextcloud.Health) string {
		o := Build(Input{Now: now, Nextcloud: &nextcloud.Status{Set: true, Installed: true, Health: h}})
		var notes []string
		for _, n := range o.Notes {
			if strings.Contains(n, "Nextcloud") {
				notes = append(notes, n)
			}
		}
		if len(o.Attention) != 0 || len(notes) > 1 {
			t.Fatalf("attention %q, notes %q", o.Attention, notes)
		}
		return strings.Join(notes, "")
	}
	recent := now.Add(-4 * time.Minute).Unix()
	for _, c := range []struct {
		h    *nextcloud.Health
		want string
	}{
		{nil, ""},
		{&nextcloud.Health{Running: false}, ""},
		{&nextcloud.Health{Running: true, LastCron: recent}, ""},
		{&nextcloud.Health{Running: true, Error: "exit status 1"}, "does not answer: exit status 1"},
		{&nextcloud.Health{Running: true, Maintenance: true, LastCron: recent}, "maintenance mode"},
		{&nextcloud.Health{Running: true, NeedsUpgrade: true, LastCron: recent}, "database upgrade"},
		{&nextcloud.Health{Running: true}, "never run"},
		{&nextcloud.Health{Running: true, LastCron: now.Add(-90 * time.Minute).Unix()}, "last ran 1 hour ago"},
	} {
		if got := note(c.h); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q", c.h, got)
		}
	}
}

func TestHotProcessor(t *testing.T) {
	temp := func(c float64) *hardware.Info { return &hardware.Info{CPU: hardware.CPU{Temp: &c, High: 95}} }
	hot := func(o Overview) bool { return strings.Contains(strings.Join(o.Notes, "\n"), "The processor runs at") }
	if o := Build(Input{Hardware: temp(92)}); !hot(o) || !strings.Contains(strings.Join(o.Notes, "\n"), "92 °C") || o.Hardware == nil {
		t.Errorf("hot: %q", o.Notes)
	}
	if o := Build(Input{Hardware: temp(70)}); hot(o) {
		t.Errorf("fine: %q", o.Notes)
	}
}

// TestCertNotes: a certificate is only worth a line when byonasd has failed
// to renew it for over a week, and needs attention in its last week.
func TestCertNotes(t *testing.T) {
	now := time.Unix(1797400000, 0)
	failed := &certs.Attempt{Message: "no zone"}
	for _, tc := range []struct {
		days      int
		last      *certs.Attempt
		att, note string
	}{
		{85, &certs.Attempt{OK: true}, "", ""},
		{25, failed, "", ""},
		{20, nil, "", ""},
		{20, failed, "", "valid for 20 more days. Renewing failed: no zone"},
		{5, nil, "ends in 5 days.", ""},
		{-2, failed, "has expired", ""},
	} {
		c := &certs.Status{Last: tc.last, Cert: &certs.CertInfo{Names: []string{"nas.example.org"},
			NotAfter: now.Add(time.Duration(tc.days)*24*time.Hour + time.Hour).Unix()}}
		c.Host = "nas.example.org"
		att, notes := certNotes(now, c)
		a, n := strings.Join(att, "|"), strings.Join(notes, "|")
		if !strings.Contains(a, tc.att) || (tc.att == "") != (a == "") || !strings.Contains(n, tc.note) || (tc.note == "") != (n == "") {
			t.Errorf("%d days, last %+v: attention %q, notes %q", tc.days, tc.last, a, n)
		}
	}
}

func TestNameStuck(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	for _, tc := range []struct {
		n    *dyndns.Status
		want string
	}{
		{nil, ""},
		{&dyndns.Status{Host: "home.example.com"}, ""},
		{&dyndns.Status{Host: "home.example.com", Error: "no answer", Since: now.Add(-time.Hour).Unix()}, ""},
		{&dyndns.Status{Host: "home.example.com", Error: "no answer", Since: now.Add(-25 * time.Hour).Unix()}, "home.example.com no longer follows your address on the internet: no answer."},
	} {
		if got := nameStuck(now, tc.n); !strings.HasPrefix(got, tc.want) || (tc.want == "") != (got == "") {
			t.Errorf("%+v: %q", tc.n, got)
		}
	}
}
