package hardware

import (
	"math"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DiskActivity is what one disk did over the last few seconds.
type DiskActivity struct {
	Name string `json:"name"` // sda, nvme0n1
	// Busy is the share of the time it had work to do, in percent.
	Busy  float64 `json:"busy"`
	Read  uint64  `json:"read"`  // bytes a second
	Write uint64  `json:"write"` // bytes a second
	// Wait is how long a request took on average, its time in the queue
	// included, in milliseconds; nil when there were none.
	Wait *float64 `json:"wait,omitempty"`
}

// diskTimes are the counters of one disk in /proc/diskstats.
type diskTimes struct {
	requests, waited uint64 // reads and writes done, and the ms they took
	read, written    uint64 // sectors of 512 bytes, whatever the disk has
	busy             uint64 // ms with at least one request under way
}

// diskCounters is one look at the counters of all disks.
type diskCounters struct {
	at    time.Time
	disks map[string]diskTimes
	// stalled is the time, in µs, that programs waited for a disk (or
	// another block device); nil when the kernel does not keep it.
	stalled *uint64
}

// notDisks have a device behind them, but hold no data of the NAS: optical
// drives and floppies.
var notDisks = regexp.MustCompile(`^(sr|fd)[0-9]`)

// diskCounters reads the kernel's counters. It asks the disks nothing, so
// one that is asleep stays asleep.
func (r *Reader) diskCounters() diskCounters {
	c := diskCounters{at: r.clock(), disks: map[string]diskTimes{}}
	for line := range strings.Lines(r.read("proc/diskstats")) {
		f := strings.Fields(line)
		if len(f) < 13 || notDisks.MatchString(f[2]) {
			continue
		}
		// Only whole disks have a device: no partitions, and none of the
		// layers above them (md, dm, loop, zd), which would count twice.
		if _, err := os.Stat(r.path("sys/block/" + f[2] + "/device")); err != nil {
			continue
		}
		n := func(i int) uint64 {
			v, _ := strconv.ParseUint(f[i], 10, 64)
			return v
		}
		c.disks[f[2]] = diskTimes{requests: n(3) + n(7), waited: n(6) + n(10), read: n(5), written: n(9), busy: n(12)}
	}
	// some avg10=62.11 avg60=62.49 avg300=61.78 total=294256914331
	line, _, _ := strings.Cut(r.read("proc/pressure/io"), "\n")
	if _, total, ok := strings.Cut(line, "total="); ok && strings.HasPrefix(line, "some ") {
		if v, err := strconv.ParseUint(total, 10, 64); err == nil {
			c.stalled = &v
		}
	}
	return c
}

// diskUse is what the disks did between two looks; NaN where unknown.
type diskUse struct {
	disks       []DiskActivity
	busiest     float64 // percent, of the disk with the most work
	read, write float64 // bytes a second, all disks
	waiting     float64 // percent of the time that programs waited
}

// since works out what happened between prev and c.
func (c diskCounters) since(prev *diskCounters) diskUse {
	u := diskUse{disks: []DiskActivity{}, busiest: math.NaN(), read: math.NaN(), write: math.NaN(), waiting: math.NaN()}
	if prev == nil {
		return u
	}
	sec := c.at.Sub(prev.at).Seconds()
	if sec <= 0 {
		return u
	}
	tenth := func(v float64) float64 { return math.Round(v*10) / 10 }
	for name, now := range c.disks {
		was, ok := prev.disks[name]
		// A disk that was plugged in again starts counting from zero.
		if !ok || now.requests < was.requests || now.waited < was.waited || now.read < was.read || now.written < was.written || now.busy < was.busy {
			continue
		}
		d := DiskActivity{
			Name:  name,
			Busy:  tenth(min(100, float64(now.busy-was.busy)/(sec*1000)*100)),
			Read:  uint64(float64(now.read-was.read) * 512 / sec),
			Write: uint64(float64(now.written-was.written) * 512 / sec),
		}
		if n := now.requests - was.requests; n > 0 {
			w := tenth(float64(now.waited-was.waited) / float64(n))
			d.Wait = &w
		}
		u.disks = append(u.disks, d)
	}
	sort.Slice(u.disks, func(i, j int) bool { return u.disks[i].Name < u.disks[j].Name })
	if len(u.disks) > 0 {
		u.busiest, u.read, u.write = 0, 0, 0
		for _, d := range u.disks {
			u.busiest = max(u.busiest, d.Busy)
			u.read += float64(d.Read)
			u.write += float64(d.Write)
		}
	}
	if c.stalled != nil && prev.stalled != nil && *c.stalled >= *prev.stalled {
		u.waiting = tenth(min(100, float64(*c.stalled-*prev.stalled)/(sec*1e6)*100))
	}
	return u
}

// Activity is what hardware.disks returns: what the disks did over the last
// few seconds. Disks is empty until two samples are in.
type Activity struct {
	Disks []DiskActivity `json:"disks"`
	// Waiting is the share of the time that programs waited for a disk, in
	// percent; nil when the kernel does not keep it.
	Waiting *float64 `json:"waiting,omitempty"`
}

// Activity returns what the disks did between the last two samples.
func (r *Reader) Activity() Activity {
	r.mu.Lock()
	defer r.mu.Unlock()
	a := Activity{Disks: []DiskActivity{}}
	if r.disks != nil {
		a.Disks = r.disks.disks
		a.Waiting = num(r.disks.waiting)
	}
	return a
}
