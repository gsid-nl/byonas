// Package storage holds byonasd's storage actions. Every name an action gets
// is checked twice: against ZFS's naming rules, and against what exists, so
// an action can only ever touch a pool, dataset or snapshot that is really
// there. Property values come from short fixed lists.
package storage

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/gsid-nl/byonas/internal/disks"
	"github.com/gsid-nl/byonas/internal/periodic"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/schedule"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// poolName is what zpool create accepts, without the reserved prefixes.
var poolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,254}$`)

// ZFS is what the actions need from the system; replaceable for tests.
type ZFS interface {
	ListPools(ctx context.Context) ([]zfs.Pool, error)
	ListDatasets(ctx context.Context) ([]zfs.Dataset, error)
	ListSnapshots(ctx context.Context, datasets ...string) ([]zfs.Snapshot, error)
	Scrub(ctx context.Context, pool string, stop bool) error
	CreateDataset(ctx context.Context, name string, props map[string]string) error
	SetProps(ctx context.Context, name string, props map[string]string) error
	Destroy(ctx context.Context, name string, recursive bool) error
	TakeSnapshot(ctx context.Context, dataset, name string, recursive bool) error
	CreatePool(ctx context.Context, name string, props, fsProps map[string]string, vdevs []string) error
	AddVdevs(ctx context.Context, pool string, vdevs []string) error
	Attach(ctx context.Context, pool, target, device string) error
	Replace(ctx context.Context, pool, old, device string) error
	Remove(ctx context.Context, pool, device string) error
	StopRemove(ctx context.Context, pool string) error
	Detach(ctx context.Context, pool, device string) error
	LabelClear(ctx context.Context, device string) error
	WaitRemove(ctx context.Context, pool string) error
	Offline(ctx context.Context, pool, device string) error
	Online(ctx context.Context, pool, device string) error
	Clear(ctx context.Context, pool string) error
	Expand(ctx context.Context, pool string, devices []string) error
	SetPoolProp(ctx context.Context, pool, prop, value string) error
}

type system struct{}

func (system) ListPools(ctx context.Context) ([]zfs.Pool, error)       { return zfs.ListPools(ctx) }
func (system) ListDatasets(ctx context.Context) ([]zfs.Dataset, error) { return zfs.ListDatasets(ctx) }
func (system) ListSnapshots(ctx context.Context, datasets ...string) ([]zfs.Snapshot, error) {
	return zfs.ListSnapshots(ctx, datasets...)
}
func (system) Scrub(ctx context.Context, pool string, stop bool) error {
	return zfs.Scrub(ctx, pool, stop)
}
func (system) CreateDataset(ctx context.Context, name string, props map[string]string) error {
	return zfs.CreateDataset(ctx, name, props)
}
func (system) SetProps(ctx context.Context, name string, props map[string]string) error {
	return zfs.SetProps(ctx, name, props)
}
func (system) Destroy(ctx context.Context, name string, recursive bool) error {
	return zfs.Destroy(ctx, name, recursive)
}
func (system) TakeSnapshot(ctx context.Context, dataset, name string, recursive bool) error {
	return zfs.TakeSnapshot(ctx, dataset, name, recursive)
}

func (system) CreatePool(ctx context.Context, name string, props, fsProps map[string]string, vdevs []string) error {
	return zfs.CreatePool(ctx, name, props, fsProps, vdevs)
}
func (system) AddVdevs(ctx context.Context, pool string, vdevs []string) error {
	return zfs.AddVdevs(ctx, pool, vdevs)
}
func (system) Attach(ctx context.Context, pool, target, device string) error {
	return zfs.Attach(ctx, pool, target, device)
}
func (system) Replace(ctx context.Context, pool, old, device string) error {
	return zfs.Replace(ctx, pool, old, device)
}
func (system) Remove(ctx context.Context, pool, device string) error {
	return zfs.Remove(ctx, pool, device)
}
func (system) StopRemove(ctx context.Context, pool string) error { return zfs.StopRemove(ctx, pool) }
func (system) Detach(ctx context.Context, pool, device string) error {
	return zfs.Detach(ctx, pool, device)
}
func (system) Clear(ctx context.Context, pool string) error { return zfs.Clear(ctx, pool) }
func (system) LabelClear(ctx context.Context, device string) error {
	return zfs.LabelClear(ctx, device)
}
func (system) WaitRemove(ctx context.Context, pool string) error { return zfs.WaitRemove(ctx, pool) }
func (system) Expand(ctx context.Context, pool string, devices []string) error {
	return zfs.Expand(ctx, pool, devices)
}
func (system) SetPoolProp(ctx context.Context, pool, prop, value string) error {
	return zfs.SetPoolProp(ctx, pool, prop, value)
}
func (system) Offline(ctx context.Context, pool, device string) error {
	return zfs.Offline(ctx, pool, device)
}
func (system) Online(ctx context.Context, pool, device string) error {
	return zfs.Online(ctx, pool, device)
}

// Actions are the storage actions, for rpc.Server.Handle.
type Actions struct {
	Log *slog.Logger
	ZFS ZFS
	// Disks lists the disks with their uses, read at the moment of asking.
	Disks func(ctx context.Context) ([]disks.Disk, error)
	// Seen remembers the disks of pools, also once they are taken out;
	// nil remembers nothing.
	Seen *disks.Seen
	// Periodic: how often pools are scrubbed and trimmed.
	Periodic Periodic

	// clearing holds the pools a zpool clear still runs for; clearWait is
	// how long pools.clear waits for one, clearLimit when 0.
	mu        sync.Mutex
	clearing  map[string]bool
	clearWait time.Duration
	// labels runs the label clearing that waits for a removal to finish.
	labels sync.WaitGroup
}

// New returns Actions backed by the zpool and zfs commands.
func New(log *slog.Logger) *Actions {
	return &Actions{Log: log, ZFS: system{}, Disks: disks.Uses, Periodic: periodic.New()}
}

func decode[T any](raw json.RawMessage) (T, error) {
	var v T
	err := rpc.DecodeArgs(raw, &v)
	return v, err
}

// pool checks that name is an existing pool.
func (a *Actions) pool(ctx context.Context, name string) error {
	if !poolName.MatchString(name) {
		return rpc.BadRequest("invalid pool name")
	}
	pools, err := a.ZFS.ListPools(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(pools, func(p zfs.Pool) bool { return p.Name == name })
	if i < 0 {
		return rpc.BadRequest("no pool named %s", name)
	}
	return working(pools[i])
}

// working refuses a pool that lost its disks: zpool would wait for them
// without end, and nothing can stop it.
func working(p zfs.Pool) error {
	if p.Health == zfs.Suspended {
		return rpc.BadRequest("pool %s is suspended, because it lost its disks: connect them again, then resume the pool", p.Name)
	}
	return nil
}

// dataset returns the existing dataset name.
func (a *Actions) dataset(ctx context.Context, name string) (zfs.Dataset, error) {
	if !zfs.ValidDatasetName(name) {
		return zfs.Dataset{}, rpc.BadRequest("invalid dataset name")
	}
	list, err := a.ZFS.ListDatasets(ctx)
	if err != nil {
		return zfs.Dataset{}, err
	}
	i := slices.IndexFunc(list, func(d zfs.Dataset) bool { return d.Name == name })
	if i < 0 {
		return zfs.Dataset{}, rpc.BadRequest("no dataset named %s", name)
	}
	return list[i], nil
}

// HandleListDatasets is datasets.list.
func (a *Actions) HandleListDatasets(ctx context.Context, raw json.RawMessage) (any, error) {
	if _, err := decode[struct{}](raw); err != nil {
		return nil, err
	}
	return a.ZFS.ListDatasets(ctx)
}

// SnapshotsArgs are the arguments of snapshots.list: no datasets for all
// snapshots, else those of the datasets named.
type SnapshotsArgs struct {
	Datasets []string `json:"datasets,omitempty"`
}

// HandleListSnapshots is snapshots.list.
func (a *Actions) HandleListSnapshots(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[SnapshotsArgs](raw)
	if err != nil {
		return nil, err
	}
	for _, d := range args.Datasets {
		if d == "" || strings.HasPrefix(d, "-") || strings.ContainsAny(d, "@#\n") {
			return nil, rpc.BadRequest("%q is not a dataset", d)
		}
	}
	return a.ZFS.ListSnapshots(ctx, args.Datasets...)
}

// ScrubArgs are the arguments of pools.scrub.
type ScrubArgs struct {
	Pool string `json:"pool"`
	Stop bool   `json:"stop"`
}

// HandleScrub starts a scrub of a pool, or stops the running one.
func (a *Actions) HandleScrub(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[ScrubArgs](raw)
	if err != nil {
		return nil, err
	}
	if err := a.pool(ctx, args.Pool); err != nil {
		return nil, err
	}
	if err := a.ZFS.Scrub(ctx, args.Pool, args.Stop); err != nil {
		return nil, err
	}
	a.Log.Info("scrub", "pool", args.Pool, "stop", args.Stop)
	return struct{}{}, nil
}

// Props are the dataset properties byonas sets. nil leaves a property alone;
// "" inherits it from the parent again (quota cannot be inherited: "none").
type Props struct {
	Quota       *string `json:"quota,omitempty"` // bytes, or "none"
	Compression *string `json:"compression,omitempty"`
	Atime       *string `json:"atime,omitempty"`
	// Snapshots is the automatic snapshot schedule, as package schedule
	// reads it: "hourly=24,daily=14", or "off".
	Snapshots *string `json:"snapshots,omitempty"`
}

var (
	quotaValue  = regexp.MustCompile(`^(none|[1-9][0-9]{0,18})$`)
	compression = []string{"", "on", "off", "lz4", "zstd", "gzip", "zle"}
	onOff       = []string{"", "on", "off"}
)

// values checks p and returns it as zfs properties.
func (p Props) values() (map[string]string, error) {
	out := map[string]string{}
	if p.Quota != nil {
		if !quotaValue.MatchString(*p.Quota) {
			return nil, rpc.BadRequest("quota must be a number of bytes, or none")
		}
		out["quota"] = *p.Quota
	}
	if p.Compression != nil {
		if !slices.Contains(compression, *p.Compression) {
			return nil, rpc.BadRequest("compression must be one of %s, or empty to inherit", strings.Join(compression[1:], ", "))
		}
		out["compression"] = *p.Compression
	}
	if p.Atime != nil {
		if !slices.Contains(onOff, *p.Atime) {
			return nil, rpc.BadRequest("atime must be on or off, or empty to inherit")
		}
		out["atime"] = *p.Atime
	}
	if p.Snapshots != nil {
		out[schedule.Property] = ""
		if *p.Snapshots != "" {
			s, err := schedule.Parse(*p.Snapshots)
			if err != nil {
				return nil, rpc.BadRequest("snapshot schedule: %v", err)
			}
			out[schedule.Property] = s.String()
		}
	}
	return out, nil
}

// CreateArgs are the arguments of datasets.create.
type CreateArgs struct {
	Name string `json:"name"`
	Props
}

// HandleCreate creates a filesystem under an existing filesystem.
func (a *Actions) HandleCreate(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[CreateArgs](raw)
	if err != nil {
		return nil, err
	}
	if !zfs.ValidDatasetName(args.Name) || !strings.Contains(args.Name, "/") {
		return nil, rpc.BadRequest("invalid dataset name: use pool/name, with letters, digits and _ . : -")
	}
	props, err := args.Props.values()
	if err != nil {
		return nil, err
	}
	for k, v := range props {
		if v == "" || v == "none" {
			delete(props, k) // inherited or no quota is what a new dataset has anyway
		}
	}
	list, err := a.ZFS.ListDatasets(ctx)
	if err != nil {
		return nil, err
	}
	parent := args.Name[:strings.LastIndex(args.Name, "/")]
	switch {
	case slices.ContainsFunc(list, func(d zfs.Dataset) bool { return d.Name == args.Name }):
		return nil, rpc.BadRequest("%s already exists", args.Name)
	case !slices.ContainsFunc(list, func(d zfs.Dataset) bool { return d.Name == parent && d.Type == "filesystem" }):
		return nil, rpc.BadRequest("no filesystem named %s to create it in", parent)
	}
	if err := a.ZFS.CreateDataset(ctx, args.Name, props); err != nil {
		return nil, err
	}
	a.Log.Info("dataset created", "name", args.Name, "props", props)
	return struct{}{}, nil
}

// SetArgs are the arguments of datasets.set.
type SetArgs struct {
	Name string `json:"name"`
	Props
}

// HandleSet changes properties of an existing dataset.
func (a *Actions) HandleSet(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[SetArgs](raw)
	if err != nil {
		return nil, err
	}
	if _, err := a.dataset(ctx, args.Name); err != nil {
		return nil, err
	}
	props, err := args.Props.values()
	if err != nil {
		return nil, err
	}
	if err := a.ZFS.SetProps(ctx, args.Name, props); err != nil {
		return nil, err
	}
	a.Log.Info("dataset changed", "name", args.Name, "props", props)
	return struct{}{}, nil
}

// DestroyArgs are the arguments of datasets.destroy.
type DestroyArgs struct {
	Name string `json:"name"`
	// Recursive also destroys children and snapshots; without it zfs
	// refuses a dataset that has any.
	Recursive bool `json:"recursive"`
}

// HandleDestroy destroys a dataset, never a pool's root.
func (a *Actions) HandleDestroy(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[DestroyArgs](raw)
	if err != nil {
		return nil, err
	}
	if !strings.Contains(args.Name, "/") {
		return nil, rpc.BadRequest("%s is a pool's root dataset; byonas does not destroy pools", args.Name)
	}
	if _, err := a.dataset(ctx, args.Name); err != nil {
		return nil, err
	}
	if err := a.ZFS.Destroy(ctx, args.Name, args.Recursive); err != nil {
		return nil, err
	}
	a.Log.Warn("dataset destroyed", "name", args.Name, "recursive", args.Recursive)
	return struct{}{}, nil
}

// SnapshotArgs are the arguments of snapshots.create.
type SnapshotArgs struct {
	Dataset   string `json:"dataset"`
	Name      string `json:"name"`
	Recursive bool   `json:"recursive"`
}

// HandleSnapshot takes a snapshot of an existing dataset.
func (a *Actions) HandleSnapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[SnapshotArgs](raw)
	if err != nil {
		return nil, err
	}
	if !zfs.ValidSnapshotName(args.Name) {
		return nil, rpc.BadRequest("invalid snapshot name: use letters, digits and _ . : -")
	}
	if _, err := a.dataset(ctx, args.Dataset); err != nil {
		return nil, err
	}
	if err := a.ZFS.TakeSnapshot(ctx, args.Dataset, args.Name, args.Recursive); err != nil {
		return nil, err
	}
	a.Log.Info("snapshot taken", "dataset", args.Dataset, "name", args.Name, "recursive", args.Recursive)
	return struct{}{}, nil
}

// DestroySnapshotArgs are the arguments of snapshots.destroy.
type DestroySnapshotArgs struct {
	Name string `json:"name"` // pool/data@snapshot
}

// HandleDestroySnapshot destroys one existing snapshot.
func (a *Actions) HandleDestroySnapshot(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[DestroySnapshotArgs](raw)
	if err != nil {
		return nil, err
	}
	dataset, snap, ok := strings.Cut(args.Name, "@")
	if !ok || !zfs.ValidDatasetName(dataset) || !zfs.ValidSnapshotName(snap) {
		return nil, rpc.BadRequest("invalid snapshot name")
	}
	list, err := a.ZFS.ListSnapshots(ctx)
	if err != nil {
		return nil, err
	}
	if !slices.ContainsFunc(list, func(s zfs.Snapshot) bool { return s.Name == args.Name }) {
		return nil, rpc.BadRequest("no snapshot named %s", args.Name)
	}
	if err := a.ZFS.Destroy(ctx, args.Name, false); err != nil {
		return nil, err
	}
	a.Log.Info("snapshot destroyed", "name", args.Name)
	return struct{}{}, nil
}
