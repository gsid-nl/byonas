// Package hardware reads what the processor and the graphics chips are, how
// busy and warm they are, and how busy the disks are, from /proc and /sys, and from nvidia-smi when
// NVIDIA's driver brought it along. Nothing here needs extra packages; a
// value the machine does not expose is left out.
package hardware

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CPU is the processor.
type CPU struct {
	Model   string `json:"model"`
	Cores   int    `json:"cores"`
	Threads int    `json:"threads"`
	// Usage is the share of time busy over the last few seconds, in
	// percent; nil until two samples are in.
	Usage *float64   `json:"usage,omitempty"`
	Load  [3]float64 `json:"load"` // 1, 5 and 15 minutes
	MHz   int        `json:"mhz,omitempty"`
	// MaxMHz is the highest clock it runs at.
	MaxMHz int `json:"max_mhz,omitempty"`
	// Temp in °C, from Sensor; High is where it gets too hot.
	Temp   *float64 `json:"temp,omitempty"`
	High   float64  `json:"high,omitempty"`
	Sensor string   `json:"sensor,omitempty"`
}

// GPU is one graphics chip.
type GPU struct {
	Name   string `json:"name"`
	Vendor string `json:"vendor"`
	Driver string `json:"driver"`
	Slot   string `json:"slot"`
	// Render is the device apps use it through, such as for video
	// transcoding: /dev/dri/renderD128.
	Render string `json:"render,omitempty"`
	// Virtual: the emulated card of a virtual machine.
	Virtual  bool     `json:"virtual,omitempty"`
	Usage    *float64 `json:"usage,omitempty"`
	MemUsed  uint64   `json:"mem_used,omitempty"`  // bytes
	MemTotal uint64   `json:"mem_total,omitempty"` // bytes
	Temp     *float64 `json:"temp,omitempty"`
	Power    *float64 `json:"power,omitempty"` // watts
	MHz      int      `json:"mhz,omitempty"`
	MaxMHz   int      `json:"max_mhz,omitempty"`
}

// Info is what hardware.info returns.
type Info struct {
	CPU    CPU    `json:"cpu"`
	Memory Memory `json:"memory"`
	GPUs   []GPU  `json:"gpus"`
	// Disks is what the disks did over the last few seconds; nil until two
	// samples are in.
	Disks *Activity `json:"disks,omitempty"`
	Board *Board    `json:"board,omitempty"`
}

// Reader reads Info, and samples it every few seconds for the processor's
// use and the history.
type Reader struct {
	Root string // "/"; a test tree in tests
	run  func(ctx context.Context, name string, args ...string) ([]byte, error)
	now  func() time.Time

	mu       sync.Mutex
	prev     *cpuTimes
	usage    *float64
	hist     *history
	gpuNames []gpuName
	prevIO   *diskCounters
	disks    *diskUse
	total    uint64

	pciOnce sync.Once
	pci     pciNames

	boardOnce sync.Once
	boardInfo *Board

	// nvidia-smi starts a process: its answer serves for a while.
	nvMu    sync.Mutex
	nvAt    time.Time
	nvCards map[string]GPU
}

// NewReader returns the Reader of this machine.
func NewReader() *Reader { return &Reader{Root: "/", run: run, now: time.Now, hist: newHistory()} }

func (r *Reader) clock() time.Time {
	if r.now == nil {
		return time.Now()
	}
	return r.now()
}

func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	return cmd.Output()
}

func (r *Reader) path(p string) string { return filepath.Join(r.Root, p) }

func (r *Reader) read(p string) string {
	b, err := os.ReadFile(r.path(p))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (r *Reader) readInt(p string) (int64, bool) {
	n, err := strconv.ParseInt(r.read(p), 10, 64)
	return n, err == nil
}

// Run samples every interval until ctx ends.
func (r *Reader) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		r.Sample()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type cpuTimes struct{ busy, total uint64 }

// Sample reads /proc/stat and works out the use since the last sample, and
// adds the moment to the history.
func (r *Reader) Sample() {
	line, _, _ := strings.Cut(r.read("proc/stat"), "\n")
	f := strings.Fields(line)
	if len(f) < 5 || f[0] != "cpu" {
		return
	}
	var t cpuTimes
	for i, v := range f[1:] {
		n, _ := strconv.ParseUint(v, 10, 64)
		// guest and guest_nice are in user and nice already.
		if i >= 8 {
			break
		}
		t.total += n
		if i != 3 && i != 4 { // idle, iowait
			t.busy += n
		}
	}
	info := Info{Memory: r.memory(), GPUs: r.gpus(context.Background())}
	info.CPU.Temp, _, _ = r.cpuTemp()
	io := r.diskCounters()
	r.mu.Lock()
	defer r.mu.Unlock()
	cpu := math.NaN()
	if r.prev != nil && t.total > r.prev.total {
		u := float64(t.busy-r.prev.busy) / float64(t.total-r.prev.total) * 100
		u = float64(int(u*10+0.5)) / 10
		r.usage, cpu = &u, u
	}
	r.prev = &t
	if r.hist == nil {
		r.hist = newHistory()
	}
	use := io.since(r.prevIO)
	if r.prevIO != nil {
		r.disks = &use
	}
	r.prevIO = &io
	r.record(r.clock(), cpu, info, use)
}

// Read returns what the processor and graphics chips are, and how they do.
func (r *Reader) Read(ctx context.Context) Info {
	info := Info{CPU: r.cpu(), Memory: r.memory(), GPUs: r.gpus(ctx), Board: r.board()}
	r.mu.Lock()
	info.CPU.Usage = r.usage
	r.mu.Unlock()
	if a := r.Activity(); len(a.Disks) > 0 {
		info.Disks = &a
	}
	return info
}

func (r *Reader) cpu() CPU {
	var c CPU
	cores := map[string]bool{}
	var mhz []float64
	phys, implementer, board := "", "", ""
	var arm []string // the Arm cores, in the order cpuinfo lists them
	sc := bufio.NewScanner(strings.NewReader(r.read("proc/cpuinfo")))
	for sc.Scan() {
		k, v, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		switch k {
		case "processor":
			c.Threads++
		case "model name":
			if c.Model == "" {
				c.Model = v
			}
		case "Model", "Hardware":
			// ARM boards name the board instead.
			if board == "" {
				board = v
			}
		case "CPU implementer":
			implementer = v
		case "CPU part":
			if name := armCores[implementer+"/"+v]; name != "" && !slices.Contains(arm, name) {
				arm = append(arm, name)
			}
		case "physical id":
			phys = v
		case "core id":
			cores[phys+"/"+v] = true
		case "cpu MHz":
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				mhz = append(mhz, f)
			}
		}
	}
	if c.Model == "" && len(arm) > 0 {
		c.Model = "Arm " + strings.Join(arm, " + ")
	}
	if c.Model == "" {
		c.Model = board
	}
	if c.Model == "" && implementer != "" {
		// A core the table does not know, or an emulated one.
		c.Model = cmp.Or(armMakers[implementer], "ARM") + " processor"
	}
	c.Cores = len(cores)
	if c.Cores == 0 {
		c.Cores = c.Threads
	}
	if f := strings.Fields(r.read("proc/loadavg")); len(f) >= 3 {
		for i := range 3 {
			c.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}

	// The clock: cpufreq where there is one, else what cpuinfo says.
	freqs, _ := filepath.Glob(r.path("sys/devices/system/cpu/cpu[0-9]*/cpufreq"))
	var cur []float64
	for _, d := range freqs {
		rel, _ := filepath.Rel(r.Root, d)
		if k, ok := r.readInt(filepath.Join(rel, "scaling_cur_freq")); ok {
			cur = append(cur, float64(k)/1000)
		}
		if k, ok := r.readInt(filepath.Join(rel, "cpuinfo_max_freq")); ok && int(k/1000) > c.MaxMHz {
			c.MaxMHz = int(k / 1000)
		}
	}
	if len(cur) == 0 {
		cur = mhz
	}
	if len(cur) > 0 {
		sum := 0.0
		for _, f := range cur {
			sum += f
		}
		c.MHz = int(sum/float64(len(cur)) + 0.5)
	}
	c.Temp, c.High, c.Sensor = r.cpuTemp()
	return c
}

// armCores names Arm's own cores by implementer and part, as an arm64
// cpuinfo gives them: it has no model name. A big.LITTLE chip has two.
var armCores = map[string]string{
	"0x41/0xd03": "Cortex-A53", "0x41/0xd04": "Cortex-A35", "0x41/0xd05": "Cortex-A55", "0x41/0xd07": "Cortex-A57",
	"0x41/0xd08": "Cortex-A72", "0x41/0xd09": "Cortex-A73", "0x41/0xd0a": "Cortex-A75", "0x41/0xd0b": "Cortex-A76",
	"0x41/0xd0c": "Neoverse-N1", "0x41/0xd0d": "Cortex-A77", "0x41/0xd40": "Neoverse-V1", "0x41/0xd41": "Cortex-A78",
	"0x41/0xd44": "Cortex-X1", "0x41/0xd46": "Cortex-A510", "0x41/0xd47": "Cortex-A710", "0x41/0xd48": "Cortex-X2",
	"0x41/0xd49": "Neoverse-N2", "0x41/0xd4d": "Cortex-A715", "0x41/0xd4e": "Cortex-X3", "0x41/0xd4f": "Neoverse-V2",
	"0x41/0xd80": "Cortex-A520", "0x41/0xd81": "Cortex-A720", "0x41/0xd82": "Cortex-X4",
}

// armMakers names the makers of arm64 cores by their implementer code.
var armMakers = map[string]string{"0x41": "Arm", "0x42": "Broadcom", "0x43": "Cavium", "0x46": "Fujitsu", "0x48": "HiSilicon",
	"0x4e": "NVIDIA", "0x50": "Applied Micro", "0x51": "Qualcomm", "0x61": "Apple", "0x6d": "Microsoft", "0xc0": "Ampere"}

// hwmonTemps reads the temperatures of one hwmon directory (relative to
// Root): label (or tempN) to °C, and its critical or maximum values.
func (r *Reader) hwmonTemps(dir string) (temps map[string]float64, order []string, high float64) {
	temps = map[string]float64{}
	inputs, _ := filepath.Glob(filepath.Join(r.path(dir), "temp*_input"))
	// temp2 before temp10.
	slices.SortStableFunc(inputs, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	for _, in := range inputs {
		base := strings.TrimSuffix(filepath.Base(in), "_input")
		rel := filepath.Join(dir, base)
		v, ok := r.readInt(rel + "_input")
		if !ok {
			continue
		}
		label := r.read(rel + "_label")
		if label == "" {
			label = base
		}
		temps[label] = float64(v) / 1000
		order = append(order, label)
		for _, lim := range []string{"_crit", "_max"} {
			if h, ok := r.readInt(rel + lim); ok && h > 0 && (high == 0 || float64(h)/1000 < high) {
				high = float64(h) / 1000
			}
		}
	}
	return temps, order, high
}

// cpuTemp finds the processor's temperature among the hwmon sensors.
func (r *Reader) cpuTemp() (*float64, float64, string) {
	dirs, _ := filepath.Glob(r.path("sys/class/hwmon/hwmon*"))
	slices.Sort(dirs)
	for _, want := range []string{"k10temp", "zenpower", "coretemp", "cpu_thermal", "soc_thermal"} {
		for _, d := range dirs {
			rel, _ := filepath.Rel(r.Root, d)
			if r.read(filepath.Join(rel, "name")) != want {
				continue
			}
			temps, order, high := r.hwmonTemps(rel)
			if len(order) == 0 {
				continue
			}
			pick := order[0]
			switch want {
			case "k10temp", "zenpower":
				// Tdie is the die; Tctl is that plus an offset on some
				// models. AMD's limit is 95 °C on most.
				for _, l := range []string{"Tdie", "Tctl"} {
					if _, ok := temps[l]; ok {
						pick = l
						break
					}
				}
				if high == 0 {
					high = 95
				}
			case "coretemp":
				// The package, else the warmest core.
				pick = ""
				for _, l := range order {
					if strings.HasPrefix(l, "Package id") {
						pick = l
						break
					}
					if pick == "" || temps[l] > temps[pick] {
						pick = l
					}
				}
			}
			t := temps[pick]
			if high == 0 {
				high = 90
			}
			return &t, high, want + " " + pick
		}
	}
	return nil, 0, ""
}

var cardName = regexp.MustCompile(`^card[0-9]+$`)

// Vendors byonas names without pci.ids, and the ones of virtual machines.
var vendors = map[string]string{"0x8086": "Intel", "0x1002": "AMD", "0x10de": "NVIDIA"}
var virtualVendors = []string{"0x1af4", "0x1234", "0x1b36", "0x15ad", "0x1013", "0x80ee"}

func (r *Reader) gpus(ctx context.Context) []GPU {
	list := []GPU{}
	cards, _ := filepath.Glob(r.path("sys/class/drm/card*"))
	slices.Sort(cards)
	r.pciOnce.Do(func() { r.pci = r.pciIDs() })
	nv := map[string]GPU{}
	seen := map[string]bool{}
	for _, card := range cards {
		if !cardName.MatchString(filepath.Base(card)) {
			continue
		}
		rel, _ := filepath.Rel(r.Root, card)
		dev := filepath.Join(rel, "device")
		nodes, _ := filepath.Glob(filepath.Join(r.path(dev), "drm", "renderD*"))
		var g GPU
		switch {
		case r.read(filepath.Join(dev, "vendor")) != "":
			g = r.pciGPU(dev)
		case len(nodes) > 0:
			// A chip in the SoC of an ARM board, such as a Raspberry Pi's
			// V3D: no PCI, but a render node apps can use.
			g = r.platformGPU(dev)
		default:
			continue // the firmware's framebuffer, or a display without a GPU
		}
		if seen[g.Slot] {
			continue
		}
		seen[g.Slot] = true
		if len(nodes) > 0 {
			g.Render = "/dev/dri/" + filepath.Base(nodes[0])
		}
		switch g.Driver {
		case "amdgpu":
			r.amdgpu(&g, dev)
		case "i915":
			r.intelFreq(&g, rel, "gt_cur_freq_mhz", "gt_max_freq_mhz")
		case "xe":
			r.intelFreq(&g, dev, "tile0/gt0/freq0/cur_freq", "tile0/gt0/freq0/max_freq")
		case "nvidia":
			if len(nv) == 0 {
				nv = r.nvidiaCached(ctx)
			}
			if n, ok := nv[busID(g.Slot)]; ok {
				n.Vendor, n.Driver, n.Slot, n.Render = g.Vendor, g.Driver, g.Slot, g.Render
				g = n
			}
		}
		if g.Temp == nil && g.Driver != "nvidia" {
			if hw, _ := filepath.Glob(filepath.Join(r.path(dev), "hwmon", "hwmon*")); len(hw) > 0 {
				hrel, _ := filepath.Rel(r.Root, hw[0])
				if temps, order, _ := r.hwmonTemps(hrel); len(order) > 0 {
					t := temps[order[0]]
					g.Temp = &t
				}
			}
		}
		list = append(list, g)
	}
	// A chip without a driver, or with one that makes no drm card, has no
	// card above: the PCI bus still lists it as a display controller.
	devs, _ := filepath.Glob(r.path("sys/bus/pci/devices/*"))
	slices.Sort(devs)
	for _, d := range devs {
		dev := filepath.Join("sys/bus/pci/devices", filepath.Base(d))
		if seen[filepath.Base(d)] || !strings.HasPrefix(r.read(filepath.Join(dev, "class")), "0x03") {
			continue
		}
		list = append(list, r.pciGPU(dev))
	}
	return list
}

// pciGPU names the chip of a PCI device directory (relative to Root), and
// says which driver has it.
func (r *Reader) pciGPU(dev string) GPU {
	vendor := r.read(filepath.Join(dev, "vendor"))
	device := r.read(filepath.Join(dev, "device"))
	g := GPU{Vendor: vendors[vendor], Virtual: slices.Contains(virtualVendors, vendor)}
	if target, err := filepath.EvalSymlinks(r.path(dev)); err == nil {
		g.Slot = filepath.Base(target)
	}
	if target, err := filepath.EvalSymlinks(r.path(filepath.Join(dev, "driver"))); err == nil {
		g.Driver = filepath.Base(target)
	}
	if v, name := r.pci.name(vendor, device); name != "" {
		g.Name = name
		if g.Vendor == "" {
			g.Vendor = v
		}
	} else if g.Vendor == "" && g.Virtual {
		g.Name = "Virtual graphics " + device
	} else {
		g.Name = strings.TrimSpace(g.Vendor + " graphics " + device)
	}
	return g
}

// platformGPU names a graphics chip that is not on PCI from its driver and
// the device tree's compatible string: "brcm,2712-v3d".
func (r *Reader) platformGPU(dev string) GPU {
	var g GPU
	if target, err := filepath.EvalSymlinks(r.path(dev)); err == nil {
		g.Slot = filepath.Base(target)
	}
	if target, err := filepath.EvalSymlinks(r.path(filepath.Join(dev, "driver"))); err == nil {
		g.Driver = filepath.Base(target)
	}
	compatible, _, _ := strings.Cut(r.read(filepath.Join(dev, "of_node", "compatible")), "\x00")
	maker, _, _ := strings.Cut(compatible, ",")
	g.Vendor = socVendors[maker]
	g.Name = socGPUs[g.Driver]
	if g.Name == "" {
		g.Name = strings.TrimSpace(g.Vendor + " graphics (" + cmp.Or(g.Driver, compatible) + ")")
	}
	return g
}

// socVendors and socGPUs name the graphics of ARM boards' chips.
var (
	socVendors = map[string]string{"brcm": "Broadcom", "arm": "Arm", "rockchip": "Rockchip", "amlogic": "Amlogic",
		"allwinner": "Allwinner", "qcom": "Qualcomm", "mediatek": "MediaTek", "nvidia": "NVIDIA", "fsl": "NXP", "nxp": "NXP"}
	socGPUs = map[string]string{"v3d": "VideoCore V3D", "vc4": "VideoCore IV", "panfrost": "Mali (Panfrost)",
		"panthor": "Mali (Panthor)", "lima": "Mali (Lima)", "etnaviv": "Vivante (etnaviv)", "msm": "Adreno"}
)

func (r *Reader) amdgpu(g *GPU, dev string) {
	if v, ok := r.readInt(filepath.Join(dev, "gpu_busy_percent")); ok {
		u := float64(v)
		g.Usage = &u
	}
	if v, ok := r.readInt(filepath.Join(dev, "mem_info_vram_used")); ok {
		g.MemUsed = uint64(v)
	}
	if v, ok := r.readInt(filepath.Join(dev, "mem_info_vram_total")); ok {
		g.MemTotal = uint64(v)
	}
	if hw, _ := filepath.Glob(filepath.Join(r.path(dev), "hwmon", "hwmon*")); len(hw) > 0 {
		hrel, _ := filepath.Rel(r.Root, hw[0])
		for _, f := range []string{"power1_average", "power1_input"} {
			if v, ok := r.readInt(filepath.Join(hrel, f)); ok {
				w := float64(v) / 1e6
				g.Power = &w
				break
			}
		}
	}
}

func (r *Reader) intelFreq(g *GPU, dir, cur, max string) {
	if v, ok := r.readInt(filepath.Join(dir, cur)); ok {
		g.MHz = int(v)
	}
	if v, ok := r.readInt(filepath.Join(dir, max)); ok {
		g.MaxMHz = int(v)
	}
}

// busID is a PCI address without its domain: 01:00.0.
func busID(slot string) string {
	if i := strings.Index(slot, ":"); i >= 0 && strings.Count(slot, ":") == 2 {
		slot = slot[i+1:]
	}
	return strings.ToLower(slot)
}

// nvidiaCached is nvidiaSMI's answer of at most 10 seconds ago.
func (r *Reader) nvidiaCached(ctx context.Context) map[string]GPU {
	r.nvMu.Lock()
	defer r.nvMu.Unlock()
	if r.nvCards == nil || r.clock().Sub(r.nvAt) >= 10*time.Second {
		r.nvCards, r.nvAt = r.nvidiaSMI(ctx), r.clock()
	}
	return r.nvCards
}

// nvidiaSMI asks NVIDIA's tool about its cards, by bus address.
func (r *Reader) nvidiaSMI(ctx context.Context) map[string]GPU {
	out, err := r.run(ctx, "nvidia-smi", "--query-gpu=pci.bus_id,name,utilization.gpu,memory.used,memory.total,temperature.gpu,power.draw,clocks.gr,clocks.max.gr",
		"--format=csv,noheader,nounits")
	cards := map[string]GPU{}
	if err != nil {
		return cards
	}
	for line := range strings.SplitSeq(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(line, ",")
		if len(f) != 9 {
			continue
		}
		for i := range f {
			f[i] = strings.TrimSpace(f[i])
		}
		num := func(s string) *float64 {
			v, err := strconv.ParseFloat(s, 64)
			if err != nil {
				return nil // [N/A]
			}
			return &v
		}
		g := GPU{Name: f[1], Usage: num(f[2]), Temp: num(f[5]), Power: num(f[6])}
		if v := num(f[3]); v != nil {
			g.MemUsed = uint64(*v) << 20
		}
		if v := num(f[4]); v != nil {
			g.MemTotal = uint64(*v) << 20
		}
		if v := num(f[7]); v != nil {
			g.MHz = int(*v)
		}
		if v := num(f[8]); v != nil {
			g.MaxMHz = int(*v)
		}
		cards[busID(f[0])] = g
	}
	return cards
}

// pciNames are the vendor and device names of pci.ids, for the vendors
// of graphics chips that are in the machine.
type pciNames map[string]string

func (r *Reader) pciIDs() pciNames {
	for _, p := range []string{"usr/share/misc/pci.ids", "usr/share/hwdata/pci.ids"} {
		if b, err := os.ReadFile(r.path(p)); err == nil {
			return parsePCIIDs(b)
		}
	}
	return pciNames{}
}

// parsePCIIDs reads pci.ids: "8086  Intel Corporation", then its devices
// as "\t46a6  Alder Lake-P GT2 [Iris Xe Graphics]". Subsystems (two tabs)
// and the classes at the end are skipped.
func parsePCIIDs(b []byte) pciNames {
	names := pciNames{}
	vendor := ""
	for line := range bytes.SplitSeq(b, []byte("\n")) {
		s := string(line)
		switch {
		case s == "" || s[0] == '#':
		case strings.HasPrefix(s, "C "):
			return names
		case strings.HasPrefix(s, "\t\t"):
		case s[0] == '\t':
			if id, name, ok := strings.Cut(s[1:], "  "); ok && vendor != "" {
				names[vendor+":"+id] = name
			}
		default:
			if id, name, ok := strings.Cut(s, "  "); ok {
				vendor = id
				names[id] = name
			}
		}
	}
	return names
}

// name is the vendor's and the device's name of 0x8086, 0x46a6.
func (n pciNames) name(vendor, device string) (string, string) {
	v, d := strings.TrimPrefix(vendor, "0x"), strings.TrimPrefix(device, "0x")
	dn := n[v+":"+d]
	if dn == "" {
		return n[v], ""
	}
	// "Intel Corporation" reads as Intel; "Alder Lake-P GT2 [Iris Xe
	// Graphics]" as Iris Xe Graphics (Alder Lake-P GT2).
	vn := n[v]
	if short, ok := vendors[vendor]; ok {
		vn = short
	}
	if i := strings.LastIndex(dn, "["); i > 0 && strings.HasSuffix(dn, "]") {
		dn = dn[i+1:len(dn)-1] + " (" + strings.TrimSpace(dn[:i]) + ")"
	}
	return vn, strings.TrimSpace(vn + " " + dn)
}

// GPUs are the graphics chips, without reading the rest.
func (r *Reader) GPUs(ctx context.Context) []GPU { return r.gpus(ctx) }
