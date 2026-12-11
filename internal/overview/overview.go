// Package overview builds the first screen of byonas, which answers one
// question: is my data safe? It turns raw state into that answer plus the
// list of things that need attention.
package overview

import (
	"errors"
	"fmt"

	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/system"
	"github.com/gsid-nl/byonas/internal/zfs"
)

// FullPercent is where a pool starts to need attention. ZFS slows down and
// fragments as a pool fills up, and a full pool cannot take snapshots.
const FullPercent = 80

// Overview is what /api/overview returns.
type Overview struct {
	Safe      bool        `json:"safe"`
	Attention []string    `json:"attention"`
	System    system.Info `json:"system"`
	Pools     []Pool      `json:"pools"`
}

// Pool is a zfs.Pool with the share in use worked out.
type Pool struct {
	zfs.Pool
	UsedPercent int `json:"used_percent"`
}

// Build makes the overview. poolsErr is the error from reading the pools, if
// any: the overview still renders, with that error as something to look at.
func Build(info system.Info, pools []zfs.Pool, poolsErr error) Overview {
	o := Overview{System: info, Attention: []string{}, Pools: []Pool{}}

	switch {
	case poolsErr != nil:
		var rpcErr *rpc.Error
		if errors.As(poolsErr, &rpcErr) && rpcErr.Code == rpc.CodeUnavailable {
			o.Attention = append(o.Attention, "ZFS is not available on this machine: "+rpcErr.Message+".")
		} else {
			o.Attention = append(o.Attention, "The pools could not be read: "+poolsErr.Error())
		}
	case len(pools) == 0:
		o.Attention = append(o.Attention, "There are no ZFS pools.")
	}

	for _, p := range pools {
		v := Pool{Pool: p}
		if p.Size > 0 {
			v.UsedPercent = int(p.Alloc * 100 / p.Size)
		}
		if p.Health != "ONLINE" {
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s is %s.", p.Name, p.Health))
		}
		if v.UsedPercent >= FullPercent {
			o.Attention = append(o.Attention, fmt.Sprintf("Pool %s is %d%% full.", p.Name, v.UsedPercent))
		}
		o.Pools = append(o.Pools, v)
	}

	o.Safe = len(o.Attention) == 0
	return o
}
