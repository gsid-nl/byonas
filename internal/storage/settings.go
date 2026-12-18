package storage

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// SettingsArgs are the arguments of pools.settings: the pool properties to
// change, each on or off; one left out stays as it is.
type SettingsArgs struct {
	Pool        string `json:"pool"`
	Autotrim    *bool  `json:"autotrim"`
	Autoexpand  *bool  `json:"autoexpand"`
	Autoreplace *bool  `json:"autoreplace"`
}

// HandleSettings is pools.settings: autotrim, autoexpand and autoreplace
// on or off.
func (a *Actions) HandleSettings(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[SettingsArgs](raw)
	if err != nil {
		return nil, err
	}
	p, err := a.findPool(ctx, args.Pool)
	if err != nil {
		return nil, err
	}
	if err := working(p); err != nil {
		return nil, err
	}
	set := 0
	for _, s := range []struct {
		prop string
		to   *bool
	}{{"autotrim", args.Autotrim}, {"autoexpand", args.Autoexpand}, {"autoreplace", args.Autoreplace}} {
		if s.to == nil {
			continue
		}
		value := "off"
		if *s.to {
			value = "on"
		}
		if err := a.ZFS.SetPoolProp(ctx, p.Name, s.prop, value); err != nil {
			return nil, err
		}
		a.Log.Info("pool setting changed", "pool", p.Name, s.prop, value)
		set++
	}
	if set == 0 {
		return nil, rpc.BadRequest("no setting to change")
	}
	return struct{}{}, nil
}

// ExpandArgs are the arguments of pools.expand.
type ExpandArgs struct {
	Pool string `json:"pool"`
}

// HandleExpand is pools.expand: the pool takes the space its disks have
// over what it uses, after bigger disks replaced smaller ones while
// autoexpand was off (zpool online -e on every disk that holds data).
func (a *Actions) HandleExpand(ctx context.Context, raw json.RawMessage) (any, error) {
	args, err := decode[ExpandArgs](raw)
	if err != nil {
		return nil, err
	}
	p, err := a.findPool(ctx, args.Pool)
	if err != nil {
		return nil, err
	}
	if err := working(p); err != nil {
		return nil, err
	}
	if p.ExpandSize == 0 {
		return nil, rpc.BadRequest("%s already uses all the space of its disks", p.Name)
	}
	var guids []string
	for _, v := range p.Vdevs {
		if v.Type == "cache" || v.Type == "spares" {
			continue
		}
		for _, d := range leaves(v) {
			if d.State == "ONLINE" && d.GUID != "" && !slices.Contains(guids, d.GUID) {
				guids = append(guids, d.GUID)
			}
		}
	}
	if len(guids) == 0 {
		return nil, rpc.BadRequest("no disk of %s is ONLINE", p.Name)
	}
	if err := a.ZFS.Expand(ctx, p.Name, guids); err != nil {
		return nil, err
	}
	a.Log.Info("pool expanded", "pool", p.Name, "by", p.ExpandSize)
	return struct{}{}, nil
}
