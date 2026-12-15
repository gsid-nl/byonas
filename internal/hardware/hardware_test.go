package hardware

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func write(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for p, v := range files {
		full := filepath.Join(root, p)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

const cpuinfo = `processor	: 0
model name	: Intel(R) Core(TM) i3-N305
physical id	: 0
core id		: 0
cpu MHz		: 1000.000

processor	: 1
model name	: Intel(R) Core(TM) i3-N305
physical id	: 0
core id		: 0
cpu MHz		: 3000.000

processor	: 2
model name	: Intel(R) Core(TM) i3-N305
physical id	: 0
core id		: 1
cpu MHz		: 2000.000
`

func TestCPU(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{
		"proc/cpuinfo": cpuinfo,
		"proc/loadavg": "0.52 0.61 0.70 2/345 6789\n",
		"proc/stat":    "cpu  100 0 100 700 100 0 0 0 0 0\ncpu0 1 2 3\n",
		"sys/devices/system/cpu/cpu0/cpufreq/scaling_cur_freq": "800000\n",
		"sys/devices/system/cpu/cpu0/cpufreq/cpuinfo_max_freq": "3800000\n",
		"sys/devices/system/cpu/cpu1/cpufreq/scaling_cur_freq": "1200000\n",
		"sys/devices/system/cpu/cpu1/cpufreq/cpuinfo_max_freq": "3800000\n",
		"sys/class/hwmon/hwmon0/name":                          "acpitz\n",
		"sys/class/hwmon/hwmon0/temp1_input":                   "27800\n",
		"sys/class/hwmon/hwmon1/name":                          "coretemp\n",
		"sys/class/hwmon/hwmon1/temp1_label":                   "Package id 0\n",
		"sys/class/hwmon/hwmon1/temp1_input":                   "55000\n",
		"sys/class/hwmon/hwmon1/temp1_crit":                    "105000\n",
		"sys/class/hwmon/hwmon1/temp1_max":                     "100000\n",
		"sys/class/hwmon/hwmon1/temp2_label":                   "Core 0\n",
		"sys/class/hwmon/hwmon1/temp2_input":                   "61000\n",
	})
	r := &Reader{Root: root, run: noRun}
	r.Sample()
	write(t, root, map[string]string{"proc/stat": "cpu  130 0 130 740 100 0 0 0 0 0\n"})
	r.Sample()
	c := r.Read(context.Background()).CPU
	if c.Model != "Intel(R) Core(TM) i3-N305" || c.Cores != 2 || c.Threads != 3 || c.Load != [3]float64{0.52, 0.61, 0.70} {
		t.Errorf("cpu %+v", c)
	}
	if c.Usage == nil || *c.Usage != 60 {
		t.Errorf("usage %v", c.Usage)
	}
	if c.MHz != 1000 || c.MaxMHz != 3800 {
		t.Errorf("clock %d of %d", c.MHz, c.MaxMHz)
	}
	if c.Temp == nil || *c.Temp != 55 || c.High != 100 || c.Sensor != "coretemp Package id 0" {
		t.Errorf("temp %v, high %v, sensor %q", c.Temp, c.High, c.Sensor)
	}

	// An AMD processor: Tctl, and AMD's limit; no cpufreq, so cpuinfo's
	// clock.
	root = t.TempDir()
	write(t, root, map[string]string{
		"proc/cpuinfo":                       cpuinfo,
		"sys/class/hwmon/hwmon3/name":        "k10temp\n",
		"sys/class/hwmon/hwmon3/temp1_label": "Tctl\n",
		"sys/class/hwmon/hwmon3/temp1_input": "61500\n",
		"sys/class/hwmon/hwmon3/temp3_label": "Tccd1\n",
		"sys/class/hwmon/hwmon3/temp3_input": "50000\n",
	})
	c = (&Reader{Root: root, run: noRun}).Read(context.Background()).CPU
	if c.Temp == nil || *c.Temp != 61.5 || c.High != 95 || c.Sensor != "k10temp Tctl" || c.MHz != 2000 || c.Usage != nil {
		t.Errorf("amd %+v", c)
	}

	// A Raspberry Pi 5: no model name, the core from implementer and
	// part, and the board's name only when the core is unknown.
	core := func(part string) string {
		return "processor\t: 0\nCPU implementer\t: 0x41\nCPU architecture: 8\nCPU part\t: " + part + "\n\n"
	}
	pi := "\nRevision\t: d04170\nModel\t\t: Raspberry Pi 5 Model B Rev 1.0\n"
	for cpuinfo, want := range map[string]string{
		core("0xd0b") + core("0xd0b") + pi:                "Arm Cortex-A76",
		core("0xd0b") + core("0xd05") + pi:                "Arm Cortex-A76 + Cortex-A55",
		core("0xfff") + pi:                                "Raspberry Pi 5 Model B Rev 1.0",
		core("0xfff"):                                     "Arm processor",
		strings.ReplaceAll(core("0x051"), "0x41", "0x00"): "ARM processor", // QEMU's max
	} {
		root = t.TempDir()
		write(t, root, map[string]string{"proc/cpuinfo": cpuinfo})
		if c := (&Reader{Root: root, run: noRun}).Read(context.Background()).CPU; c.Model != want {
			t.Errorf("arm model %q, want %q", c.Model, want)
		}
	}
}

func noRun(context.Context, string, ...string) ([]byte, error) { return nil, os.ErrNotExist }

const pciIDs = `# pci.ids
1002  Advanced Micro Devices, Inc. [AMD/ATI]
	164e  Raphael
10de  NVIDIA Corporation
	2d04  GB206 [GeForce RTX 5060 Ti]
8086  Intel Corporation
	46a6  Alder Lake-P GT2 [Iris Xe Graphics]
		1028 0b19  Latitude
C 00  Unclassified device
	00  Non-VGA unclassified device
`

func TestGPUs(t *testing.T) {
	root := t.TempDir()
	amd := "sys/devices/pci0000:00/0000:03:00.0"
	nv := "sys/devices/pci0000:00/0000:01:00.0"
	write(t, root, map[string]string{
		"usr/share/misc/pci.ids":                pciIDs,
		amd + "/vendor":                         "0x1002\n",
		amd + "/device":                         "0x164e\n",
		amd + "/gpu_busy_percent":               "12\n",
		amd + "/mem_info_vram_used":             "536870912\n",
		amd + "/mem_info_vram_total":            "2147483648\n",
		amd + "/hwmon/hwmon5/temp1_label":       "edge\n",
		amd + "/hwmon/hwmon5/temp1_input":       "45000\n",
		amd + "/hwmon/hwmon5/power1_average":    "12500000\n",
		amd + "/drm/renderD128/dev":             "226:128\n",
		nv + "/vendor":                          "0x10de\n",
		nv + "/device":                          "0x2d04\n",
		nv + "/drm/renderD129/dev":              "226:129\n",
		"sys/bus/pci/drivers/amdgpu/bind":       "",
		"sys/bus/pci/drivers/nvidia/bind":       "",
		"sys/class/drm/card9/device/uevent":     "", // the firmware framebuffer: no vendor
		"sys/class/drm/card0-HDMI-A-1/status":   "connected\n",
		"sys/class/drm/renderD128/dev":          "226:128\n",
		"sys/class/drm/version":                 "drm 1.1.0\n",
		"sys/class/drm/card1/dev":               "226:1\n",
		"sys/class/drm/card0/dev":               "226:0\n",
		"sys/class/drm/card0/gt_cur_freq_mhz":   "300\n",
		"sys/class/drm/card1/gt_cur_freq_mhz":   "300\n",
		"sys/class/drm/card0/uevent":            "",
		"sys/class/drm/card1/uevent":            "",
		"sys/class/drm/card9/uevent":            "",
		"sys/class/drm/card0-HDMI-A-1/uevent":   "",
		"sys/class/drm/card1/power/runtime_use": "",
		amd + "/class":                          "0x030000\n",
		// An Intel chip without a driver, and a bridge that is no chip.
		"sys/bus/pci/devices/0000:00:02.0/class":  "0x030000\n",
		"sys/bus/pci/devices/0000:00:02.0/vendor": "0x8086\n",
		"sys/bus/pci/devices/0000:00:02.0/device": "0x46a6\n",
		"sys/bus/pci/devices/0000:00:1f.0/class":  "0x060100\n",
		"sys/bus/pci/devices/0000:00:1f.0/vendor": "0x8086\n",
	})
	link := func(target, name string) {
		if err := os.Symlink(filepath.Join(root, target), filepath.Join(root, name)); err != nil {
			t.Fatal(err)
		}
	}
	link(amd, "sys/class/drm/card0/device")
	link(nv, "sys/class/drm/card1/device")
	link("sys/bus/pci/drivers/amdgpu", amd+"/driver")
	link("sys/bus/pci/drivers/nvidia", nv+"/driver")
	link(amd, "sys/bus/pci/devices/0000:03:00.0")
	smi := func(_ context.Context, name string, args ...string) ([]byte, error) {
		return []byte("00000000:01:00.0, NVIDIA GeForce RTX 5060 Ti, 3, 512, 16311, 41, [N/A], 210, 3090\n"), nil
	}
	gpus := (&Reader{Root: root, run: smi}).Read(context.Background()).GPUs
	if len(gpus) != 3 {
		t.Fatalf("gpus %+v", gpus)
	}
	a, n, i := gpus[0], gpus[1], gpus[2]
	if i.Name != "Intel Iris Xe Graphics (Alder Lake-P GT2)" || i.Driver != "" || i.Slot != "0000:00:02.0" || i.Render != "" {
		t.Errorf("intel without a driver %+v", i)
	}
	if a.Name != "AMD Raphael" || a.Vendor != "AMD" || a.Driver != "amdgpu" || a.Slot != "0000:03:00.0" || a.Render != "/dev/dri/renderD128" {
		t.Errorf("amd %+v", a)
	}
	if a.Usage == nil || *a.Usage != 12 || a.MemUsed != 512<<20 || a.MemTotal != 2<<30 || a.Temp == nil || *a.Temp != 45 || a.Power == nil || *a.Power != 12.5 {
		t.Errorf("amd numbers %+v", a)
	}
	if n.Name != "NVIDIA GeForce RTX 5060 Ti" || n.Driver != "nvidia" || n.Render != "/dev/dri/renderD129" || n.Usage == nil || *n.Usage != 3 ||
		n.MemTotal != 16311<<20 || n.Power != nil || n.MHz != 210 || n.MaxMHz != 3090 {
		t.Errorf("nvidia %+v", n)
	}

	// A Raspberry Pi 5: V3D in the SoC renders, vc4 only drives the display.
	root = t.TempDir()
	v3d, vc4 := "sys/devices/platform/axi/1002000000.v3d", "sys/devices/platform/axi/107c500000.display"
	write(t, root, map[string]string{
		v3d + "/of_node/compatible":         "brcm,2712-v3d\x00brcm,2711-v3d\x00",
		v3d + "/drm/renderD128/dev":         "226:128\n",
		vc4 + "/of_node/compatible":         "brcm,bcm2712d0-vc6\x00",
		"sys/bus/platform/drivers/v3d/bind": "",
		"sys/class/drm/card0/dev":           "226:0\n",
		"sys/class/drm/card1/dev":           "226:1\n",
	})
	link(v3d, "sys/class/drm/card0/device")
	link(vc4, "sys/class/drm/card1/device")
	link("sys/bus/platform/drivers/v3d", v3d+"/driver")
	gpus = (&Reader{Root: root, run: noRun}).Read(context.Background()).GPUs
	if len(gpus) != 1 || gpus[0] != (GPU{Name: "VideoCore V3D", Vendor: "Broadcom", Driver: "v3d", Slot: "1002000000.v3d", Render: "/dev/dri/renderD128"}) {
		t.Errorf("pi gpus %+v", gpus)
	}

	names := parsePCIIDs([]byte(pciIDs))
	if v, d := names.name("0x8086", "0x46a6"); v != "Intel" || d != "Intel Iris Xe Graphics (Alder Lake-P GT2)" {
		t.Errorf("intel %q %q", v, d)
	}
	if _, ok := names["00:00"]; ok {
		t.Error("read the classes as devices")
	}
}

const meminfo = `MemTotal:       16000000 kB
MemFree:         2000000 kB
MemAvailable:    7000000 kB
Buffers:          100000 kB
Cached:          3000000 kB
SwapCached:            0 kB
Shmem:            200000 kB
SReclaimable:     400000 kB
SwapTotal:       1000000 kB
SwapFree:         750000 kB
`

const arcstats = `13 1 0x01 123 33456 12345 67890
name                            type data
hits                            4    900
misses                          4    100
c_max                           4    8192000000
size                            4    6144000000
`

func TestMemory(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"proc/meminfo": meminfo, "proc/spl/kstat/zfs/arcstats": arcstats})
	m := (&Reader{Root: root}).memory()
	const k = 1024
	if m.Total != 16000000*k || m.Free != 2000000*k || m.Cache != 3300000*k || m.ZFS != 6144000000 || m.ZFSMax != 8192000000 {
		t.Errorf("memory %+v", m)
	}
	if m.Apps+m.ZFS+m.Cache+m.Free != m.Total || m.SwapUsed != 250000*k || m.ZFSHits == nil || *m.ZFSHits != 90 {
		t.Errorf("parts %+v", m)
	}
	// Without ZFS everything that is not cache or free is the programs'.
	os.Remove(filepath.Join(root, "proc/spl/kstat/zfs/arcstats"))
	if m := (&Reader{Root: root}).memory(); m.ZFS != 0 || m.Apps != (16000000-2000000-3300000)*k || m.ZFSHits != nil {
		t.Errorf("no zfs %+v", m)
	}
}

func TestHistory(t *testing.T) {
	root := t.TempDir()
	write(t, root, map[string]string{"proc/meminfo": meminfo, "proc/stat": "cpu  0 0 0 100 0 0 0 0\n"})
	at := int64(1_000_000_020) // 20 s into a minute
	r := &Reader{Root: root, run: noRun, now: func() time.Time { return time.Unix(at, 0) }}
	busy := uint64(0)
	for i := range 30 {
		// Every 5 s, half of the time busy.
		busy += 5
		write(t, root, map[string]string{"proc/stat": fmt.Sprintf("cpu  %d 0 0 %d 0 0 0 0\n", busy, 100+busy)})
		r.Sample()
		at += 5
		_ = i
	}
	h := r.History("hour")
	if h.Step != 5 || len(h.Times) != 30 || h.CPU[0] != nil || *h.CPU[1] != 50 || h.Temp != nil || h.Total != 16000000*1024 || len(h.GPUs) != 0 {
		t.Errorf("hour: step %d, %d points, cpu %v %v, temp %v", h.Step, len(h.Times), h.CPU[0], h.CPU[1], h.Temp)
	}
	// 150 s from 20 s into a minute: two whole minutes are done.
	d := r.History("day")
	if d.Step != 60 || len(d.Times) != 2 || d.Times[0]%60 != 0 || *d.CPU[1] != 50 || d.Apps[0] != h.Apps[0] {
		t.Errorf("day: %+v", d)
	}
}

// TestBoard: the NAS's Gigabyte board, its firmware and two of its two
// slots filled; placeholders left out.
func TestBoard(t *testing.T) {
	root := t.TempDir()
	write := func(p, s string) {
		os.MkdirAll(filepath.Join(root, filepath.Dir(p)), 0o755)
		os.WriteFile(filepath.Join(root, p), []byte(s+"\n"), 0o644)
	}
	for k, v := range map[string]string{"board_vendor": "Gigabyte Technology Co., Ltd.", "board_name": "B760M GAMING DDR4", "product_name": "B760M GAMING DDR4",
		"sys_vendor": "Gigabyte Technology Co., Ltd.", "bios_version": "F1", "bios_date": "10/25/2022", "chassis_asset_tag": "Default string"} {
		write("sys/class/dmi/id/"+k, v)
	}
	mod := func(i, slot string) string {
		p := "E:MEMORY_DEVICE_" + i + "_"
		return p + "SIZE=17179869184\n" + p + "FORM_FACTOR=DIMM\n" + p + "LOCATOR=" + slot + "\n" + p + "TYPE=DDR4\n" + p + "SPEED_MTS=2133\n" +
			p + "MANUFACTURER=Corsair\n" + p + "SERIAL_NUMBER=00000000\n" + p + "PART_NUMBER=CMK32GX4M2E3200C16\n" + p + "RANK=1\n" + p + "CONFIGURED_SPEED_MTS=2133\n"
	}
	write("run/udev/data/+dmi:id", "I:6126393\nE:MEMORY_ARRAY_MAX_CAPACITY=68719476736\nE:MEMORY_ARRAY_NUM_DEVICES=2\n"+
		mod("0", "Controller0-ChannelA-DIMM0")+mod("1", "Controller1-ChannelA-DIMM0"))
	b := (&Reader{Root: root}).board()
	want := Module{Slot: "Controller1-ChannelA-DIMM0", Size: 16 << 30, Type: "DDR4", Form: "DIMM", Speed: 2133, MaxSpeed: 2133, Manufacturer: "Corsair", Part: "CMK32GX4M2E3200C16", Rank: 1}
	if b.Vendor != "Gigabyte Technology Co., Ltd." || b.Name != "B760M GAMING DDR4" || b.Product != "" || b.BIOS != "F1 (2022-10-25)" || b.AssetTag != "" ||
		b.Slots != 2 || b.MaxMemory != 64<<30 || len(b.Modules) != 2 || b.Modules[1] != want {
		t.Errorf("board %+v", b)
	}
	// An ARM board: its name from the device tree, nothing else.
	root = t.TempDir()
	write("sys/firmware/devicetree/base/model", "Raspberry Pi 5 Model B Rev 1.0\x00")
	if b := (&Reader{Root: root}).board(); b.Name != "Raspberry Pi 5 Model B Rev 1.0" || b.Vendor != "" || len(b.Modules) != 0 {
		t.Errorf("device tree board %+v", b)
	}
	// No DMI at all (a VM without it): nothing, no error.
	if b := (&Reader{Root: t.TempDir()}).board(); b.Name != "" || len(b.Modules) != 0 || b.Slots != 0 {
		t.Errorf("empty board %+v", b)
	}
}
