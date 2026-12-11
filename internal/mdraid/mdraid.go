// Package mdraid reads the state of Linux software RAID (mdadm) arrays from
// /proc/mdstat.
package mdraid

import (
	"errors"
	"io/fs"
	"os"
	"regexp"
	"strconv"
	"strings"
)

// Array is one md array.
type Array struct {
	Name  string `json:"name"`
	Level string `json:"level"`
	// Active is false for an array the kernel knows but does not run, such
	// as one assembled with too few disks.
	Active bool `json:"active"`
	// Disks is how many member disks the array should have, Working how many
	// are in use. Both are 0 for levels without that status (raid0, linear).
	Disks   int `json:"disks"`
	Working int `json:"working"`
	// Failed counts members marked (F).
	Failed int `json:"failed"`
	// Sync is a running resync, recovery, reshape or check, with its progress.
	Sync     string  `json:"sync,omitempty"`
	Progress float64 `json:"progress,omitempty"`
}

// Degraded reports whether the array runs with fewer disks than it should.
func (a Array) Degraded() bool { return a.Working < a.Disks }

// List returns the arrays. No /proc/mdstat (the md module is not loaded) means
// no arrays, not an error.
func List() ([]Array, error) {
	b, err := os.ReadFile("/proc/mdstat")
	if errors.Is(err, fs.ErrNotExist) {
		return []Array{}, nil
	}
	if err != nil {
		return nil, err
	}
	return parseMdstat(string(b)), nil
}

var (
	headRe   = regexp.MustCompile(`^(md\S+) : (active|inactive)(?: \((?:auto-)?read-only\))?(?: (raid\d+|linear|multipath|faulty))?(.*)$`)
	statusRe = regexp.MustCompile(`\[(\d+)/(\d+)\] \[[U_]+\]`)
	syncRe   = regexp.MustCompile(`\b(resync|recovery|reshape|check|repair)\s*=\s*([\d.]+)%`)
)

func parseMdstat(s string) []Array {
	arrays := []Array{}
	var cur *Array
	for _, line := range strings.Split(s, "\n") {
		if m := headRe.FindStringSubmatch(line); m != nil {
			arrays = append(arrays, Array{Name: m[1], Active: m[2] == "active", Level: m[3]})
			cur = &arrays[len(arrays)-1]
			cur.Failed = strings.Count(m[4], "(F)")
			continue
		}
		if cur == nil {
			continue
		}
		if strings.TrimSpace(line) == "" {
			cur = nil
			continue
		}
		if m := statusRe.FindStringSubmatch(line); m != nil {
			cur.Disks, _ = strconv.Atoi(m[1])
			cur.Working, _ = strconv.Atoi(m[2])
		}
		if m := syncRe.FindStringSubmatch(line); m != nil {
			cur.Sync = m[1]
			cur.Progress, _ = strconv.ParseFloat(m[2], 64)
		}
	}
	return arrays
}
