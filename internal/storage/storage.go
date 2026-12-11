// Package storage holds byonasd's storage actions. Every name an action gets
// is checked twice: against ZFS's naming rules, and against what exists, so
// an action can only ever touch a pool or dataset that is really there.
package storage

import (
	"context"
	"encoding/json"
	"log/slog"
	"regexp"
	"slices"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// poolName is what zpool create accepts, without the reserved prefixes.
var poolName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.:-]{0,254}$`)

// Actions are the storage actions, for rpc.Server.Handle.
type Actions struct {
	Log *slog.Logger
	// Pools lists the pools; replaceable for tests.
	Pools func(context.Context) ([]zfs.Pool, error)
	// Scrub starts or stops a scrub; replaceable for tests.
	Scrub func(ctx context.Context, pool string, stop bool) error
}

// New returns Actions backed by the zpool command.
func New(log *slog.Logger) *Actions {
	return &Actions{Log: log, Pools: zfs.ListPools, Scrub: zfs.Scrub}
}

// pool checks that name is an existing pool.
func (a *Actions) pool(ctx context.Context, name string) error {
	if !poolName.MatchString(name) {
		return rpc.BadRequest("invalid pool name")
	}
	pools, err := a.Pools(ctx)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(pools, func(p zfs.Pool) bool { return p.Name == name }) {
		return rpc.BadRequest("no pool named %s", name)
	}
	return nil
}

// ScrubArgs are the arguments of pools.scrub.
type ScrubArgs struct {
	Pool string `json:"pool"`
	Stop bool   `json:"stop"`
}

// HandleScrub starts a scrub of a pool, or stops the running one.
func (a *Actions) HandleScrub(ctx context.Context, raw json.RawMessage) (any, error) {
	var args ScrubArgs
	if err := rpc.DecodeArgs(raw, &args); err != nil {
		return nil, err
	}
	if err := a.pool(ctx, args.Pool); err != nil {
		return nil, err
	}
	if err := a.Scrub(ctx, args.Pool, args.Stop); err != nil {
		return nil, err
	}
	a.Log.Info("scrub", "pool", args.Pool, "stop", args.Stop)
	return struct{}{}, nil
}
