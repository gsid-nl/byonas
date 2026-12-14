package overview

import (
	"errors"
	"testing"
	"time"

	"github.com/gsid-nl/byonas/internal/backup"
	"github.com/gsid-nl/byonas/internal/cloudsync"
	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/offsite"
	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// TestCritical: only the serious checks mail, a pool between 85 and 90%
// holds, a disk warning waits for days, and parts that failed to read
// are unknown.
func TestCritical(t *testing.T) {
	in := Input{
		Now:            time.Unix(1_800_000_000, 0),
		Pools:          []zfs.Pool{{Name: "full", Size: 100, Alloc: 91}, {Name: "near", Size: 100, Alloc: 87}, {Name: "ok", Size: 100, Alloc: 80}},
		Datasets:       []zfs.Dataset{{Name: "full", Schedule: zfs.Prop{Value: "hourly=24", Source: "local"}}},
		SnapshotStatus: &schedule.Status{TimerActive: false},
		Disks: []disks.Disk{
			{Name: "sda", Serial: "A1", SMART: &disks.SMART{Available: true, Passed: true, Problems: []string{"12 reallocated sectors"}}},
			{Name: "sdb", Serial: "B1", SMART: &disks.SMART{Available: true, Passed: false, Problems: []string{}}},
			{Name: "sdc", Serial: "C1", SMART: &disks.SMART{Available: true, Passed: true, Problems: []string{}}},
			{Name: "sdd", Serial: "D1", SMART: &disks.SMART{Standby: true}},
		},
		Backups: &backup.Status{Machines: []backup.Machine{
			{Name: "old", State: backup.StateOverdue, Last: &backup.Snapshot{Time: time.Unix(1_800_000_000-4*86400, 0)}},
			{Name: "late", State: backup.StateLate},
			{Name: "broken", State: backup.StateError},
		}},
		CloudSync: &cloudsync.Status{Tasks: []cloudsync.TaskStatus{
			{Task: cloudsync.Task{Name: "photos"}, Unit: "byonas-sync-photos.service", Result: "failed", Error: "token expired"},
			{Unit: "nas-gdrive-sync.service", Manual: true, Result: "failed"},
			{Task: cloudsync.Task{Name: "docs"}, Unit: "byonas-sync-docs.service", Result: "success"},
			{Task: cloudsync.Task{Name: "music"}, Unit: "byonas-sync-music.service", Running: true},
		}},
		Offsite: &offsite.Status{Config: &offsite.Config{}, State: offsite.StateOverdue, LastOK: &offsite.Run{End: time.Unix(1_800_000_000-5*86400, 0)}},
	}
	c := Critical(in)
	got := map[string]string{}
	for _, f := range c.Findings {
		got[f.Key] = f.After.String()
		if f.Hold {
			got[f.Key] = "hold"
		}
	}
	want := map[string]string{"pool-full:full": "0s", "pool-full:near": "hold", "snapshots": "3h0m0s", "disk:A1": "72h0m0s", "disk:B1": "0s",
		"backup:old": "0s", "sync:photos": "0s", "sync:nas-gdrive-sync": "0s", "offsite": "0s"}
	if len(got) != len(want) || len(c.Unknown) != 2 || c.Unknown[0] != "disk:D1" || c.Unknown[1] != "backup:broken" {
		t.Fatalf("findings %v, unknown %v", got, c.Unknown)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: %q, want %q", k, got[k], v)
		}
	}

	c = Critical(Input{PoolsErr: errors.New("zpool hangs"), DisksErr: errors.New("lsblk")})
	if len(c.Findings) != 0 || len(c.Unknown) != 6 {
		t.Errorf("unreadable: %+v", c)
	}
}

// TestOffsiteNotes: no copy is a note, an old one needs attention, and the
// first copy, which can take days, is only a note while it runs.
func TestOffsiteNotes(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	created := now.Add(-5 * 24 * time.Hour)
	ds := []offsite.Dataset{{Name: "tank"}}
	for name, c := range map[string]struct {
		st              *offsite.Status
		attention, note bool
		mail            bool
	}{
		"none":         {&offsite.Status{Datasets: ds}, false, true, false},
		"none, no zfs": {&offsite.Status{}, false, false, false},
		"overdue":      {&offsite.Status{Config: &offsite.Config{Created: created}, State: offsite.StateOverdue}, true, false, true},
		"first":        {&offsite.Status{Config: &offsite.Config{Created: created}, State: offsite.StateOverdue, Running: true}, false, true, false},
		"late":         {&offsite.Status{Config: &offsite.Config{Created: created}, State: offsite.StateLate}, false, true, false},
		"failed":       {&offsite.Status{Config: &offsite.Config{Created: created}, State: offsite.StateOK, Last: &offsite.Run{Error: "no route"}}, false, true, false},
		"ok":           {&offsite.Status{Config: &offsite.Config{Created: created}, State: offsite.StateOK, Last: &offsite.Run{OK: true}}, false, false, false},
	} {
		o := Overview{Attention: []string{}, Notes: []string{}}
		o.addOffsite(c.st, now)
		mail := len(Critical(Input{Now: now, Offsite: c.st}).Findings) > 0
		if (len(o.Attention) > 0) != c.attention || (len(o.Notes) > 0) != c.note || mail != c.mail {
			t.Errorf("%s: attention %v, notes %v, mail %v", name, o.Attention, o.Notes, mail)
		}
	}
}
