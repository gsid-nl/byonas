package overview

import (
	"context"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/storage"
)

// Caller runs a byonasd action: rpc.Client.Call over the socket in
// byonas-web, rpc.Server.Call inside byonasd.
type Caller func(ctx context.Context, action string, args, result any) error

// PartTimeout is how long the overview waits for one part.
var PartTimeout = 10 * time.Second

// Gather reads everything the overview is built from, all parts at once:
// the overview waits for the slowest part, not for all of them in a row.
// Only system.info failing is an error: without it byonasd is not there at
// all. Every other part that fails is kept as that part's error.
func Gather(ctx context.Context, call Caller) (Input, error) {
	in := Input{Now: time.Now()}
	var wg sync.WaitGroup
	// Each part writes only its own fields of in, and has PartTimeout:
	// a part that takes longer counts as unknown, and the rest shows.
	part := func(f func(call Caller)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pctx, cancel := context.WithTimeout(ctx, PartTimeout)
			defer cancel()
			f(func(_ context.Context, action string, args, result any) error {
				return call(pctx, action, args, result)
			})
		}()
	}
	var sysErr error
	part(func(call Caller) { sysErr = call(ctx, "system.info", nil, &in.System) })
	part(func(call Caller) { in.ArraysErr = call(ctx, "arrays.list", nil, &in.Arrays) })
	part(func(call Caller) { in.FilesystemsErr = call(ctx, "filesystems.list", nil, &in.Filesystems) })
	part(func(call Caller) { in.DisksErr = call(ctx, "disks.list", nil, &in.Disks) })
	part(func(call Caller) { in.StacksErr = call(ctx, "stacks.list", nil, &in.Stacks) })
	part(func(call Caller) {
		in.PoolsErr = call(ctx, "pools.list", nil, &in.Pools)
		if in.PoolsErr != nil || len(in.Pools) == 0 {
			return
		}
		var st schedule.Status
		var stErr error
		var inner sync.WaitGroup
		inner.Add(1)
		go func() {
			defer inner.Done()
			stErr = call(ctx, "snapshots.status", nil, &st)
		}()
		in.SnapshotsErr = call(ctx, "datasets.list", nil, &in.Datasets)
		// Only the snapshots of datasets with a schedule matter here; all
		// of them can be thousands, and take most of a minute to list.
		if names := schedule.Scheduled(in.Datasets); in.SnapshotsErr == nil && len(names) > 0 {
			in.SnapshotsErr = call(ctx, "snapshots.list", storage.SnapshotsArgs{Datasets: names}, &in.Snapshots)
		}
		inner.Wait()
		if stErr == nil {
			in.SnapshotStatus = &st
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "alerts.status", nil, &in.Alerts); err != nil {
			in.Alerts = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "hardware.info", nil, &in.Hardware); err != nil {
			in.Hardware = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "certs.status", nil, &in.Cert); err != nil {
			in.Cert = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "dyndns.status", nil, &in.Name); err != nil {
			in.Name = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "backup.status", nil, &in.Backups); err != nil {
			in.Backups = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "cloudsync.status", nil, &in.CloudSync); err != nil {
			in.CloudSync = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "offsite.status", nil, &in.Offsite); err != nil {
			in.Offsite = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "nextcloud.status", nil, &in.Nextcloud); err != nil || in.Nextcloud == nil || !in.Nextcloud.Set {
			in.Nextcloud = nil
		}
	})
	part(func(call Caller) {
		if err := call(ctx, "byonas.status", nil, &in.Byonas); err != nil {
			in.Byonas = nil
		}
	})
	wg.Wait()
	return in, sysErr
}
