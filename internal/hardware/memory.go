package hardware

import (
	"strconv"
	"strings"
)

// Memory is how the RAM is used, split into parts that add up to Total:
// Apps (programs and the kernel), ZFS (its cache, the ARC), Cache (the
// files cache the kernel drops when memory is needed) and Free. The ZFS
// cache shrinks too when programs need memory, but the kernel counts it as
// used: without this split a ZFS NAS always looks full.
type Memory struct {
	Total     uint64 `json:"total"`
	Available uint64 `json:"available"` // what programs can still get, says the kernel
	Apps      uint64 `json:"apps"`
	ZFS       uint64 `json:"zfs"`
	Cache     uint64 `json:"cache"`
	Free      uint64 `json:"free"`
	// ZFSMax is how large the ZFS cache may grow; ZFSHits the share of
	// reads it answered since boot, in percent.
	ZFSMax    uint64   `json:"zfs_max,omitempty"`
	ZFSHits   *float64 `json:"zfs_hits,omitempty"`
	SwapTotal uint64   `json:"swap_total"`
	SwapUsed  uint64   `json:"swap_used"`
}

// memory reads /proc/meminfo, and the ZFS cache's figures when ZFS is
// loaded.
func (r *Reader) memory() Memory {
	kb := map[string]uint64{}
	for line := range strings.SplitSeq(r.read("proc/meminfo"), "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		f := strings.Fields(v)
		if len(f) == 0 {
			continue
		}
		n, err := strconv.ParseUint(f[0], 10, 64)
		if err != nil {
			continue
		}
		if len(f) > 1 && f[1] == "kB" {
			n *= 1024
		}
		kb[k] = n
	}
	m := Memory{Total: kb["MemTotal"], Available: kb["MemAvailable"], Free: kb["MemFree"], SwapTotal: kb["SwapTotal"]}
	if kb["SwapFree"] <= m.SwapTotal {
		m.SwapUsed = m.SwapTotal - kb["SwapFree"]
	}
	arc := map[string]uint64{}
	for line := range strings.SplitSeq(r.read("proc/spl/kstat/zfs/arcstats"), "\n") {
		f := strings.Fields(line)
		if len(f) == 3 {
			if n, err := strconv.ParseUint(f[2], 10, 64); err == nil {
				arc[f[0]] = n
			}
		}
	}
	m.ZFS, m.ZFSMax = arc["size"], arc["c_max"]
	if total := arc["hits"] + arc["misses"]; total > 0 {
		h := float64(int(float64(arc["hits"])/float64(total)*1000+0.5)) / 10
		m.ZFSHits = &h
	}
	// Shared memory (tmpfs, programs sharing pages) is in Cached, but
	// cannot be dropped: it counts with the programs.
	cache := kb["Buffers"] + kb["Cached"] + kb["SReclaimable"]
	cache = max(cache, kb["Shmem"]) - kb["Shmem"]
	m.Cache = min(cache, m.Total-min(m.Total, m.Free))
	m.ZFS = min(m.ZFS, m.Total-m.Free-m.Cache)
	m.Apps = m.Total - m.Free - m.Cache - m.ZFS
	return m
}
