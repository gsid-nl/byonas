// Package zfs reads ZFS state through the zpool and zfs commands, in their
// scripting mode (-H: no headers, tab-separated; -p: exact numbers). Commands
// are run with fixed arguments, never through a shell.
package zfs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"

	"github.com/gsid-nl/byonas/internal/rpc"
)

// Suspended is the Health of a pool that lost more disks than it can miss:
// what writes to it waits until they are back.
const Suspended = "SUSPENDED"

// Pool is one line of `zpool list`, with its `zpool status`.
type Pool struct {
	Name   string `json:"name"`
	Size   uint64 `json:"size"`
	Alloc  uint64 `json:"alloc"`
	Free   uint64 `json:"free"`
	Health string `json:"health"`
	// Autotrim, Autoexpand and Autoreplace are the pool properties of
	// those names.
	Autotrim    bool `json:"autotrim"`
	Autoexpand  bool `json:"autoexpand"`
	Autoreplace bool `json:"autoreplace"`
	// ExpandSize is space on the pool's disks the pool does not use: bigger
	// disks took the place of smaller ones while Autoexpand was off.
	ExpandSize uint64 `json:"expandsize"`
	Status
}

// poolColumns is the -o list for ListPools, in the order parsePoolList reads.
var poolColumns = []string{"name", "size", "alloc", "free", "health", "autotrim", "autoexpand", "autoreplace", "expandsize"}

// ListPools returns every imported pool with its layout, errors and last
// scrub.
func ListPools(ctx context.Context) ([]Pool, error) {
	out, err := run(ctx, "zpool", "list", "-Hp", "-o", strings.Join(poolColumns, ","))
	if err != nil {
		return nil, err
	}
	pools, err := parsePoolList(out)
	if err != nil || len(pools) == 0 {
		return pools, err
	}
	st, err := statuses(ctx)
	if err != nil {
		return nil, err
	}
	for i := range pools {
		if s, ok := st[pools[i].Name]; ok {
			pools[i].Status = s
		}
	}
	return pools, nil
}

func parsePoolList(out []byte) ([]Pool, error) {
	pools := []Pool{}
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if line == "" || line == "no pools available" {
			continue
		}
		f := strings.Split(line, "\t")
		if len(f) != len(poolColumns) {
			return nil, fmt.Errorf("zpool list: %d columns in %q, want %d", len(f), line, len(poolColumns))
		}
		p := Pool{Name: f[0], Health: f[4]}
		for i, dst := range []*uint64{&p.Size, &p.Alloc, &p.Free} {
			n, err := strconv.ParseUint(f[i+1], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("zpool list: %s of %s is %q, not a number", poolColumns[i+1], p.Name, f[i+1])
			}
			*dst = n
		}
		for i, dst := range []*bool{&p.Autotrim, &p.Autoexpand, &p.Autoreplace} {
			switch f[i+5] {
			case "on":
				*dst = true
			case "off":
			default:
				return nil, fmt.Errorf("zpool list: %s of %s is %q, not on or off", poolColumns[i+5], p.Name, f[i+5])
			}
		}
		if f[8] != "-" {
			n, err := strconv.ParseUint(f[8], 10, 64)
			if err != nil {
				return nil, fmt.Errorf("zpool list: expandsize of %s is %q, not a number", p.Name, f[8])
			}
			p.ExpandSize = n
		}
		pools = append(pools, p)
	}
	return pools, nil
}

// run executes a ZFS command in the C locale and returns its stdout. A missing
// command is rpc.Unavailable, so the panel can say "ZFS is not installed".
func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, rpc.Unavailable("%s is not installed", name)
		}
		if !moduleLoaded() {
			return nil, &rpc.Error{Code: rpc.CodeFailed, Message: whyNotLoaded(ctx)}
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) && stderr.Len() > 0 {
			// zpool and zfs explain a refusal well ("no active scrub",
			// "dataset is busy"): pass that on as it is.
			return nil, &rpc.Error{Code: rpc.CodeFailed, Message: strings.TrimSpace(stderr.String())}
		}
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
