package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/periodic"
	"github.com/gsid-nl/byonas/internal/zfs"
)

type fakePeriodic struct{ did []string }

func (f *fakePeriodic) Read(_ context.Context, pool string, nvmeOnly bool) (periodic.Pool, error) {
	f.did = append(f.did, fmt.Sprintf("read %s nvme=%v", pool, nvmeOnly))
	return periodic.Pool{Pool: pool}, nil
}

func (f *fakePeriodic) Set(_ context.Context, pool, kind, every string, nvmeOnly bool) error {
	f.did = append(f.did, fmt.Sprintf("set %s %s %s nvme=%v", pool, kind, every, nvmeOnly))
	return nil
}

func scheduleActions() (*Actions, *fakePeriodic) {
	a, f := actions()
	f.pools = []zfs.Pool{{Name: "tank", Health: "ONLINE"}, {Name: "fast", Health: "ONLINE"}, {Name: "gone", Health: zfs.Suspended}}
	p := &fakePeriodic{}
	a.Periodic = p
	in := func(pool string) disks.Use { return disks.Use{Kind: "pool", Name: pool, Imported: true} }
	a.Disks = func(context.Context) ([]disks.Disk, error) {
		return []disks.Disk{
			{Name: "sda", Transport: "sata", Rotational: true, UsedBy: []disks.Use{in("tank")}},
			{Name: "nvme0n1", Transport: "nvme", UsedBy: []disks.Use{in("tank")}},
			{Name: "nvme1n1", Transport: "nvme", UsedBy: []disks.Use{in("fast")}},
			{Name: "nvme2n1", Transport: "nvme", UsedBy: []disks.Use{{Kind: "pool", Name: "old"}}},
		}, nil
	}
	return a, p
}

func TestSchedules(t *testing.T) {
	a, p := scheduleActions()
	got, err := a.HandleSchedules(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []periodic.Pool{{Pool: "tank", SSD: true}, {Pool: "fast", SSD: true}}
	if !slices.Equal(got.([]periodic.Pool), want) {
		t.Errorf("got %+v", got)
	}
	// The suspended pool is not asked about: zfs would hang on it.
	if !slices.Equal(p.did, []string{"read tank nvme=false", "read fast nvme=true"}) {
		t.Errorf("did %q", p.did)
	}
}

func TestSchedule(t *testing.T) {
	a, p := scheduleActions()
	for _, c := range []struct {
		args ScheduleArgs
		ok   bool
	}{
		{ScheduleArgs{Pool: "fast", Kind: "trim", Every: "weekly"}, true},
		{ScheduleArgs{Pool: "tank", Kind: "scrub", Every: "off"}, true},
		{ScheduleArgs{Pool: "tank", Kind: "resilver", Every: "off"}, false},
		{ScheduleArgs{Pool: "tank", Kind: "scrub", Every: "daily"}, false},
		{ScheduleArgs{Pool: "nope", Kind: "scrub", Every: "weekly"}, false},
		{ScheduleArgs{Pool: "gone", Kind: "scrub", Every: "weekly"}, false},
	} {
		raw, _ := json.Marshal(c.args)
		_, err := a.HandleSchedule(context.Background(), raw)
		if (err == nil) != c.ok {
			t.Errorf("%+v: %v", c.args, err)
		}
	}
	want := []string{"set fast trim weekly nvme=true", "read fast nvme=true", "set tank scrub off nvme=false", "read tank nvme=false"}
	if !slices.Equal(p.did, want) {
		t.Errorf("did %q", p.did)
	}
}
