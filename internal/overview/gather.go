package overview

import (
	"context"
	"time"

	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/storage"
)

// Caller runs a byonasd action: rpc.Client.Call over the socket in
// byonas-web, rpc.Server.Call inside byonasd.
type Caller func(ctx context.Context, action string, args, result any) error

// Gather reads everything the overview is built from. Only system.info
// failing is an error: without it byonasd is not there at all. Every other
// part that fails is kept as that part's error.
func Gather(ctx context.Context, call Caller) (Input, error) {
	in := Input{Now: time.Now()}
	if err := call(ctx, "system.info", nil, &in.System); err != nil {
		return in, err
	}
	in.PoolsErr = call(ctx, "pools.list", nil, &in.Pools)
	in.ArraysErr = call(ctx, "arrays.list", nil, &in.Arrays)
	in.FilesystemsErr = call(ctx, "filesystems.list", nil, &in.Filesystems)
	in.DisksErr = call(ctx, "disks.list", nil, &in.Disks)
	in.StacksErr = call(ctx, "stacks.list", nil, &in.Stacks)
	if in.PoolsErr == nil && len(in.Pools) > 0 {
		in.SnapshotsErr = call(ctx, "datasets.list", nil, &in.Datasets)
		// Only the snapshots of datasets with a schedule matter here; all
		// of them can be thousands, and take most of a minute to list.
		if names := schedule.Scheduled(in.Datasets); in.SnapshotsErr == nil && len(names) > 0 {
			in.SnapshotsErr = call(ctx, "snapshots.list", storage.SnapshotsArgs{Datasets: names}, &in.Snapshots)
		}
		var st schedule.Status
		if call(ctx, "snapshots.status", nil, &st) == nil {
			in.SnapshotStatus = &st
		}
	}
	if err := call(ctx, "alerts.status", nil, &in.Alerts); err != nil {
		in.Alerts = nil
	}
	if err := call(ctx, "hardware.info", nil, &in.Hardware); err != nil {
		in.Hardware = nil
	}
	if err := call(ctx, "certs.status", nil, &in.Cert); err != nil {
		in.Cert = nil
	}
	if err := call(ctx, "backup.status", nil, &in.Backups); err != nil {
		in.Backups = nil
	}
	if err := call(ctx, "cloudsync.status", nil, &in.CloudSync); err != nil {
		in.CloudSync = nil
	}
	if err := call(ctx, "offsite.status", nil, &in.Offsite); err != nil {
		in.Offsite = nil
	}
	if err := call(ctx, "nextcloud.status", nil, &in.Nextcloud); err != nil || !in.Nextcloud.Set {
		in.Nextcloud = nil
	}
	return in, nil
}
