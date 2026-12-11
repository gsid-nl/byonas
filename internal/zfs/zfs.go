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

// Pool is one line of `zpool list`.
type Pool struct {
	Name   string `json:"name"`
	Size   uint64 `json:"size"`
	Alloc  uint64 `json:"alloc"`
	Free   uint64 `json:"free"`
	Health string `json:"health"`
}

// poolColumns is the -o list for ListPools, in the order parsePoolList reads.
var poolColumns = []string{"name", "size", "alloc", "free", "health"}

// ListPools returns every imported pool.
func ListPools(ctx context.Context) ([]Pool, error) {
	out, err := run(ctx, "zpool", "list", "-Hp", "-o", strings.Join(poolColumns, ","))
	if err != nil {
		return nil, err
	}
	return parsePoolList(out)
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
		return nil, fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}
