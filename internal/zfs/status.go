package zfs

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
)

// Scan is the last or running scrub or resilver of a pool.
type Scan struct {
	Function  string `json:"function"` // SCRUB or RESILVER
	State     string `json:"state"`    // SCANNING, FINISHED or CANCELED
	Start     int64  `json:"start"`    // unix seconds
	End       int64  `json:"end"`      // unix seconds, 0 while running
	Examined  uint64 `json:"examined"`
	ToExamine uint64 `json:"to_examine"`
	Errors    uint64 `json:"errors"`
	Paused    bool   `json:"paused"`
	// Issued is how much of ToExamine has been read and checked or
	// written: what zpool's "% done" counts, since PassStart.
	Issued    uint64 `json:"issued"`
	PassStart int64  `json:"pass_start"` // unix seconds
}

// Vdev is one node of a pool's layout: a mirror or raidz group, or a disk.
type Vdev struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // disk, file, mirror, raidz, ..., or a group: logs, cache, spares
	State    string `json:"state"`
	Read     uint64 `json:"read_errors"`
	Write    uint64 `json:"write_errors"`
	Checksum uint64 `json:"checksum_errors"`
	// Path is a disk's or file's device path, e.g. /dev/disk/by-id/...-part1.
	// A disk that is gone keeps the path it had, and is named by its guid.
	Path string `json:"path,omitempty"`
	// GUID names a vdev for zpool also when its disk is gone. A string,
	// because it does not fit in a JavaScript number.
	GUID string `json:"guid,omitempty"`
	// ReplaceSize is how large a disk that replaces this one must be at
	// least, in bytes.
	ReplaceSize uint64 `json:"replace_size,omitempty"`
	// Alloc is what a top-level group or disk holds, in bytes: what ZFS
	// copies elsewhere when it is removed.
	Alloc uint64 `json:"alloc,omitempty"`
	// Removing: ZFS is copying its data to the rest of the pool, after
	// which it leaves the pool (zpool remove).
	Removing bool   `json:"removing,omitempty"`
	Children []Vdev `json:"children,omitempty"`
}

// Removal is the last removal of a group or disk from a pool, as zpool
// remove does it: copying its data to the rest of the pool first.
type Removal struct {
	State  string `json:"state"` // SCANNING, FINISHED or CANCELED
	Start  int64  `json:"start"` // unix seconds
	End    int64  `json:"end"`   // unix seconds, 0 while running
	ToCopy uint64 `json:"to_copy"`
	Copied uint64 `json:"copied"`
}

// Status is the part of `zpool status` byonas uses.
type Status struct {
	Errors uint64 `json:"errors"` // permanent data errors
	Scan   *Scan  `json:"scan,omitempty"`
	// Removal is the last zpool remove that copied data, nil when none did.
	Removal *Removal `json:"removal,omitempty"`
	Vdevs   []Vdev   `json:"vdevs"`
	// Layout is what the pool is made of and how many disks may fail, in
	// words; see Layout.
	Layout string `json:"layout"`
	// Message and Action are zpool's own explanation of a problem.
	Message string `json:"message,omitempty"`
	Action  string `json:"action,omitempty"`
}

// statuses runs `zpool status -j` (OpenZFS 2.3 and later) for every pool.
func statuses(ctx context.Context) (map[string]Status, error) {
	out, err := run(ctx, "zpool", "status", "-j", "--json-int")
	if err != nil {
		return nil, err
	}
	return parseStatus(out)
}

type rawVdev struct {
	Name     string          `json:"name"`
	Type     string          `json:"vdev_type"`
	State    string          `json:"state"`
	Read     uint64          `json:"read_errors"`
	Write    uint64          `json:"write_errors"`
	Checksum uint64          `json:"checksum_errors"`
	Path     string          `json:"path"`
	GUID     uint64          `json:"guid"`
	RepSize  uint64          `json:"rep_dev_size"`
	Alloc    uint64          `json:"alloc_space"`
	Removing int             `json:"removing"`
	Vdevs    json.RawMessage `json:"vdevs"`
}

type rawPool struct {
	Name       string          `json:"name"`
	Status     string          `json:"status"`
	Action     string          `json:"action"`
	ErrorCount uint64          `json:"error_count"`
	Vdevs      json.RawMessage `json:"vdevs"`
	Logs       json.RawMessage `json:"logs"`
	Cache      json.RawMessage `json:"l2cache"`
	Spares     json.RawMessage `json:"spares"`
	Scan       *struct {
		Function  string `json:"function"`
		State     string `json:"state"`
		Start     int64  `json:"start_time"`
		End       int64  `json:"end_time"`
		ToExamine uint64 `json:"to_examine"`
		Examined  uint64 `json:"examined"`
		Errors    uint64 `json:"errors"`
		Pause     int64  `json:"scrub_pause"`
		Issued    uint64 `json:"issued"`
		PassStart int64  `json:"pass_start"`
	} `json:"scan_stats"`
	Removal *struct {
		State  string `json:"state"`
		Start  int64  `json:"start_time"`
		End    int64  `json:"end_time"`
		ToCopy uint64 `json:"to_copy"`
		Copied uint64 `json:"copied"`
	} `json:"removal_stats"`
}

func parseStatus(out []byte) (map[string]Status, error) {
	var doc struct {
		Pools map[string]rawPool `json:"pools"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		return nil, fmt.Errorf("zpool status -j: %w (byonas needs OpenZFS 2.3 or later)", err)
	}
	st := make(map[string]Status, len(doc.Pools))
	for name, p := range doc.Pools {
		s := Status{Errors: p.ErrorCount, Message: oneLine(p.Status), Action: oneLine(p.Action), Vdevs: []Vdev{}}
		if p.Scan != nil {
			s.Scan = &Scan{
				Function: p.Scan.Function, State: p.Scan.State, Start: p.Scan.Start, End: p.Scan.End,
				Examined: p.Scan.Examined, ToExamine: p.Scan.ToExamine, Errors: p.Scan.Errors,
				Paused: p.Scan.Pause != 0, Issued: p.Scan.Issued, PassStart: p.Scan.PassStart,
			}
		}
		if r := p.Removal; r != nil {
			s.Removal = &Removal{State: r.State, Start: r.Start, End: r.End, ToCopy: r.ToCopy, Copied: r.Copied}
		}
		// vdevs holds one root vdev named after the pool; its children are
		// the pool's top-level groups.
		roots, err := vdevList(p.Vdevs)
		if err != nil {
			return nil, err
		}
		for _, r := range roots {
			s.Vdevs = append(s.Vdevs, r.Children...)
		}
		for _, g := range []struct {
			name string
			raw  json.RawMessage
		}{{"logs", p.Logs}, {"cache", p.Cache}, {"spares", p.Spares}} {
			children, err := vdevList(g.raw)
			if err != nil {
				return nil, err
			}
			if len(children) > 0 {
				s.Vdevs = append(s.Vdevs, Vdev{Name: g.name, Type: g.name, Children: children})
			}
		}
		s.Layout = Layout(s.Vdevs)
		st[name] = s
	}
	return st, nil
}

// vdevList decodes a JSON object of vdevs keeping zpool's order: disks show
// in the order they were added, which a Go map would lose.
func vdevList(raw json.RawMessage) ([]Vdev, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	entries, err := objectEntries(raw)
	if err != nil {
		return nil, err
	}
	var out []Vdev
	for _, e := range entries {
		var r rawVdev
		if err := json.Unmarshal(e, &r); err != nil {
			return nil, err
		}
		children, err := vdevList(r.Vdevs)
		if err != nil {
			return nil, err
		}
		v := Vdev{Name: r.Name, Type: r.Type, State: r.State, Read: r.Read, Write: r.Write, Checksum: r.Checksum, Path: r.Path,
			ReplaceSize: r.RepSize, Alloc: r.Alloc, Removing: r.Removing != 0, Children: children}
		if r.GUID != 0 {
			v.GUID = strconv.FormatUint(r.GUID, 10)
		}
		out = append(out, v)
	}
	return out, nil
}

// objectEntries returns the values of a JSON object in document order.
func objectEntries(raw json.RawMessage) ([]json.RawMessage, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil, fmt.Errorf("zpool status -j: expected an object of vdevs")
	}
	var out []json.RawMessage
	for dec.More() {
		if _, err := dec.Token(); err != nil { // the key
			return nil, err
		}
		var v json.RawMessage
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Scrub starts a scrub of pool, or stops the running one.
func Scrub(ctx context.Context, pool string, stop bool) error {
	args := []string{"scrub"}
	if stop {
		args = append(args, "-s")
	}
	_, err := run(ctx, "zpool", append(args, "--", pool)...)
	return err
}

// oneLine undoes zpool's line wrapping ("...\n\tdegraded state.\n").
func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
