package storage

import (
	"context"
	"encoding/json"

	"github.com/gsid-nl/byonas/internal/periodic"
	"github.com/gsid-nl/byonas/internal/rpc"
)

// Periodic reads and sets how often pools are scrubbed and trimmed.
type Periodic interface {
	Read(ctx context.Context, pool string, nvmeOnly bool) (periodic.Pool, error)
	Set(ctx context.Context, pool, kind, every string, nvmeOnly bool) error
}

// kindOfDisks says whether every disk of pool is an NVMe one, and whether
// one is not a spinning disk. Without the disks it says no to both.
func (a *Actions) kindOfDisks(ctx context.Context, pool string) (nvmeOnly, ssd bool) {
	if a.Disks == nil {
		return false, false
	}
	list, err := a.Disks(ctx)
	if err != nil {
		return false, false
	}
	n := 0
	nvmeOnly = true
	for _, d := range list {
		for _, u := range d.UsedBy {
			if u.Kind == "pool" && u.Name == pool && u.Imported {
				n++
				nvmeOnly = nvmeOnly && d.Transport == "nvme"
				ssd = ssd || !d.Rotational
				break
			}
		}
	}
	return n > 0 && nvmeOnly, ssd
}

// HandleSchedules is pools.schedules: Schedules.
func (a *Actions) HandleSchedules(ctx context.Context, _ json.RawMessage) (any, error) {
	return a.Schedules(ctx)
}

// Schedules says for every pool how often it is scrubbed and trimmed. A
// suspended pool is left out: zfs would wait for its disks.
func (a *Actions) Schedules(ctx context.Context) ([]periodic.Pool, error) {
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return nil, err
	}
	out := []periodic.Pool{}
	for _, p := range pools {
		if working(p) != nil {
			continue
		}
		nvmeOnly, ssd := a.kindOfDisks(ctx, p.Name)
		s, err := a.Periodic.Read(ctx, p.Name, nvmeOnly)
		if err != nil {
			return nil, err
		}
		s.SSD = ssd
		out = append(out, s)
	}
	return out, nil
}

// ScheduleArgs are the arguments of pools.schedule.
type ScheduleArgs struct {
	Pool  string `json:"pool"`
	Kind  string `json:"kind"`  // scrub, trim
	Every string `json:"every"` // off, weekly, monthly
}

// HandleSchedule sets how often a pool is scrubbed or trimmed, and returns
// the pool's schedule as it is now.
func (a *Actions) HandleSchedule(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[ScheduleArgs](raw)
	if err != nil {
		return nil, err
	}
	if args.Kind != periodic.Scrub && args.Kind != periodic.Trim {
		return nil, rpc.BadRequest("kind is scrub or trim")
	}
	if args.Every != periodic.Off && args.Every != periodic.Weekly && args.Every != periodic.Monthly {
		return nil, rpc.BadRequest("every is off, weekly or monthly")
	}
	if err := a.pool(ctx, args.Pool); err != nil {
		return nil, err
	}
	nvmeOnly, ssd := a.kindOfDisks(ctx, args.Pool)
	if err := a.Periodic.Set(ctx, args.Pool, args.Kind, args.Every, nvmeOnly); err != nil {
		return nil, err
	}
	a.Log.Info("schedule", "pool", args.Pool, "kind", args.Kind, "every", args.Every)
	s, err := a.Periodic.Read(ctx, args.Pool, nvmeOnly)
	if err != nil {
		return nil, err
	}
	s.SSD = ssd
	return s, nil
}
