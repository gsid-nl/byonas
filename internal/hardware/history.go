package hardware

import (
	"math"
	"time"
)

// History is kept in memory by byonasd, from the samples it takes every
// few seconds: the last hour as it was sampled, the last day per minute.
// It starts empty when byonasd starts.
const (
	hourPoints = 720  // 5 s apart
	dayPoints  = 1440 // 1 min apart
)

// sample is one moment; NaN where a value is unknown.
type sample struct {
	t                int64
	cpu, temp        float64
	apps, zfs, cache uint64
	gpu              map[string]float64 // busy per slot
	// The disks: the busiest one and programs waiting, in percent; what all
	// of them read and wrote, in bytes a second.
	busiest, waiting, read, write float64
}

type ring struct {
	max    int
	points []sample
}

func (g *ring) add(s sample) {
	g.points = append(g.points, s)
	if len(g.points) > g.max {
		g.points = append(g.points[:0:0], g.points[len(g.points)-g.max:]...)
	}
}

// history holds both rings, and the samples of the minute in progress.
type history struct {
	hour, day ring
	minute    []sample
}

func newHistory() *history {
	return &history{hour: ring{max: hourPoints}, day: ring{max: dayPoints}}
}

func (h *history) add(s sample) {
	h.hour.add(s)
	if len(h.minute) > 0 && h.minute[0].t/60 != s.t/60 {
		h.day.add(average(h.minute))
		h.minute = h.minute[:0]
	}
	h.minute = append(h.minute, s)
}

// average folds the samples of a minute into one, at the minute's start.
func average(ss []sample) sample {
	mean := func(get func(sample) float64) float64 {
		sum, n := 0.0, 0
		for _, s := range ss {
			if v := get(s); !math.IsNaN(v) {
				sum += v
				n++
			}
		}
		if n == 0 {
			return math.NaN()
		}
		return sum / float64(n)
	}
	out := sample{t: ss[0].t / 60 * 60, gpu: map[string]float64{}}
	out.cpu = mean(func(s sample) float64 { return s.cpu })
	out.temp = mean(func(s sample) float64 { return s.temp })
	out.apps = uint64(mean(func(s sample) float64 { return float64(s.apps) }))
	out.zfs = uint64(mean(func(s sample) float64 { return float64(s.zfs) }))
	out.cache = uint64(mean(func(s sample) float64 { return float64(s.cache) }))
	out.busiest = mean(func(s sample) float64 { return s.busiest })
	out.waiting = mean(func(s sample) float64 { return s.waiting })
	out.read = mean(func(s sample) float64 { return s.read })
	out.write = mean(func(s sample) float64 { return s.write })
	for slot := range ss[len(ss)-1].gpu {
		out.gpu[slot] = mean(func(s sample) float64 {
			if v, ok := s.gpu[slot]; ok {
				return v
			}
			return math.NaN()
		})
	}
	return out
}

// History is what hardware.history returns: one value per point in each
// list, null where it was not known.
type History struct {
	Step  int64      `json:"step"` // seconds between points
	Times []int64    `json:"times"`
	CPU   []*float64 `json:"cpu"`
	Temp  []*float64 `json:"temp,omitempty"` // nil without a sensor
	Apps  []uint64   `json:"apps"`
	ZFS   []uint64   `json:"zfs"`
	Cache []uint64   `json:"cache"`
	Total uint64     `json:"total"`
	GPUs  []GPUBusy  `json:"gpus"` // the chips with a busy share
	Disks *DiskBusy  `json:"disks,omitempty"`
}

// GPUBusy is how busy one graphics chip was.
type GPUBusy struct {
	Name string     `json:"name"`
	Slot string     `json:"slot"`
	Busy []*float64 `json:"busy"`
}

// DiskBusy is how busy the disks were: the busiest one and the time that
// programs waited for a disk (nil when the kernel does not keep it) in
// percent, and what all of them read and wrote in bytes a second.
type DiskBusy struct {
	Busiest []*float64 `json:"busiest"`
	Waiting []*float64 `json:"waiting,omitempty"`
	Read    []*float64 `json:"read"`
	Write   []*float64 `json:"write"`
}

func num(v float64) *float64 {
	if math.IsNaN(v) {
		return nil
	}
	v = math.Round(v*10) / 10
	return &v
}

// HistoryArgs are the arguments of hardware.history.
type HistoryArgs struct {
	Range string `json:"range"` // hour or day
}

// History returns the last hour ("hour") or day ("day").
func (r *Reader) History(span string) History {
	r.mu.Lock()
	defer r.mu.Unlock()
	g, step := r.hist.hour, int64(5)
	if span == "day" {
		g, step = r.hist.day, 60
	}
	h := History{Step: step, Times: []int64{}, CPU: []*float64{}, Apps: []uint64{}, ZFS: []uint64{}, Cache: []uint64{}, Total: r.total, GPUs: []GPUBusy{}}
	hasTemp := false
	for _, s := range g.points {
		h.Times = append(h.Times, s.t)
		h.CPU = append(h.CPU, num(s.cpu))
		h.Temp = append(h.Temp, num(s.temp))
		hasTemp = hasTemp || !math.IsNaN(s.temp)
		h.Apps = append(h.Apps, s.apps)
		h.ZFS = append(h.ZFS, s.zfs)
		h.Cache = append(h.Cache, s.cache)
	}
	if !hasTemp {
		h.Temp = nil
	}
	h.Disks = diskHistory(g.points)
	for _, gpu := range r.gpuNames {
		b := GPUBusy{Name: gpu.name, Slot: gpu.slot}
		any := false
		for _, s := range g.points {
			v, ok := s.gpu[gpu.slot]
			if !ok {
				v = math.NaN()
			}
			b.Busy = append(b.Busy, num(v))
			any = any || !math.IsNaN(v)
		}
		if any {
			h.GPUs = append(h.GPUs, b)
		}
	}
	return h
}

// diskHistory is nil when no sample knows a disk.
func diskHistory(points []sample) *DiskBusy {
	d := &DiskBusy{}
	disks, waiting := false, false
	for _, s := range points {
		d.Busiest = append(d.Busiest, num(s.busiest))
		d.Waiting = append(d.Waiting, num(s.waiting))
		d.Read = append(d.Read, num(s.read))
		d.Write = append(d.Write, num(s.write))
		disks = disks || !math.IsNaN(s.busiest)
		waiting = waiting || !math.IsNaN(s.waiting)
	}
	if !disks {
		return nil
	}
	if !waiting {
		d.Waiting = nil
	}
	return d
}

// record adds what Sample read to the history.
func (r *Reader) record(now time.Time, cpu float64, info Info, io diskUse) {
	s := sample{t: now.Unix(), cpu: cpu, temp: math.NaN(), apps: info.Memory.Apps, zfs: info.Memory.ZFS, cache: info.Memory.Cache, gpu: map[string]float64{},
		busiest: io.busiest, waiting: io.waiting, read: io.read, write: io.write}
	if info.CPU.Temp != nil {
		s.temp = *info.CPU.Temp
	}
	names := r.gpuNames[:0:0]
	for _, g := range info.GPUs {
		names = append(names, gpuName{name: g.Name, slot: g.Slot})
		if g.Usage != nil {
			s.gpu[g.Slot] = *g.Usage
		}
	}
	r.gpuNames = names
	r.total = info.Memory.Total
	r.hist.add(s)
}

type gpuName struct{ name, slot string }
