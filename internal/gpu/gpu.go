// Package gpu checks whether the graphics chips can do what apps such as
// Jellyfin, Plex and Immich want of them: the right driver bound, its
// firmware loaded, and video converted in hardware. It names the package
// bundle of updates.Installable a chip still needs; packages.install puts
// it on. Apps in containers bring their own video libraries, so the host
// needs the kernel side above all; vainfo shows what the chip can do.
package gpu

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/gsid-nl/byonas/internal/hardware"
	"github.com/gsid-nl/byonas/internal/rpc"
	"github.com/gsid-nl/byonas/internal/updates"
)

// Chip is one graphics chip and what it still needs.
type Chip struct {
	hardware.GPU
	// Kind is intel, amd or nvidia: the makers byonas has packages for.
	Kind string `json:"kind,omitempty"`
	// State: ok; setup (packages are missing); reboot (they are in, the
	// driver or firmware comes with a restart); virtual; other (a maker
	// byonas has nothing for).
	State string `json:"state"`
	// Bundle is the packages.install name of what it needs: gpu-intel.
	Bundle  string   `json:"bundle,omitempty"`
	Missing []string `json:"missing,omitempty"` // packages of Bundle not installed
	// Drivers are the kernel drivers that suit it, the first the best.
	Drivers []string `json:"drivers,omitempty"`
	// Firmware are the files the kernel could not load for it this boot.
	Firmware []string `json:"firmware,omitempty"`
	// Decode and Encode are the video formats it converts in hardware,
	// from vainfo.
	Decode []string `json:"decode,omitempty"`
	Encode []string `json:"encode,omitempty"`
	// Video is the VA-API driver, or NVIDIA's driver version.
	Video      string `json:"video,omitempty"`
	VideoError string `json:"video_error,omitempty"`
	// Gid is the group that may use Render: render, whose number differs
	// per machine. An app that does not run as root joins it (group_add).
	Gid int `json:"gid,omitempty"`
	// UUID is how Docker tells NVIDIA cards apart.
	UUID string `json:"uuid,omitempty"`
}

// Status is what gpu.status returns.
type Status struct {
	Chips      []Chip `json:"chips"`
	SecureBoot bool   `json:"secure_boot"`
	// KeyEnrolled says whether DKMS's signing key is in the firmware, so
	// that the modules it builds (NVIDIA's, ZFS) load with Secure Boot on.
	// Nil when Secure Boot is off or there is no key yet.
	KeyEnrolled *bool `json:"key_enrolled,omitempty"`
	// Toolkit: NVIDIA's container toolkit is installed, which giving an
	// NVIDIA card to an app needs.
	Toolkit bool `json:"toolkit"`
}

// Checker answers gpu.status.
type Checker struct {
	Root string // "/"; a test tree in tests
	GPUs func(ctx context.Context) []hardware.GPU
	run  func(ctx context.Context, name string, args ...string) ([]byte, error)
}

// NewChecker returns the Checker of this machine.
func NewChecker(hw *hardware.Reader) *Checker {
	return &Checker{Root: "/", GPUs: hw.GPUs, run: run}
}

// run is a command's output; with an error too, as dpkg-query prints what
// it knows and fails on the rest.
func run(ctx context.Context, name string, args ...string) ([]byte, error) {
	if _, err := exec.LookPath(name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = []string{"LC_ALL=C", "PATH=/usr/sbin:/usr/bin:/sbin:/bin"}
	return cmd.CombinedOutput()
}

func (c *Checker) path(p string) string { return filepath.Join(c.Root, p) }

var kinds = map[string]struct {
	kind    string
	drivers []string
}{
	"Intel":  {"intel", []string{"i915", "xe"}},
	"AMD":    {"amd", []string{"amdgpu", "radeon"}},
	"NVIDIA": {"nvidia", []string{"nvidia"}},
}

// alternatives are packages that stand in for one of a bundle: the free
// Intel driver, which the non-free one could only replace by removing it.
var alternatives = map[string]string{"intel-media-va-driver-non-free": "intel-media-va-driver"}

// Status checks every chip.
func (c *Checker) Status(ctx context.Context) Status {
	st := Status{Chips: []Chip{}, SecureBoot: c.secureBoot()}
	gpus := c.GPUs(ctx)
	var want []string
	for _, g := range gpus {
		if k, ok := kinds[g.Vendor]; ok && !g.Virtual {
			want = append(want, updates.Installable["gpu-"+k.kind]...)
			for _, p := range want {
				if alt, ok := alternatives[p]; ok {
					want = append(want, alt)
				}
			}
		}
	}
	installed := c.installed(ctx, want)
	klog := ""
	if len(want) > 0 {
		out, _ := c.run(ctx, "journalctl", "-k", "-b", "-o", "cat", "--no-pager")
		klog = string(out)
	}
	for _, g := range gpus {
		ch := Chip{GPU: g, State: "other", Gid: c.gid(g.Render)}
		k, ok := kinds[g.Vendor]
		switch {
		case g.Virtual:
			ch.State = "virtual"
		case ok:
			ch.Kind, ch.Drivers, ch.Bundle = k.kind, k.drivers, "gpu-"+k.kind
			for _, p := range updates.Installable[ch.Bundle] {
				if !installed[p] && !installed[alternatives[p]] {
					ch.Missing = append(ch.Missing, p)
				}
			}
			ch.Firmware = firmwareErrors(klog, g.Slot)
			c.video(ctx, &ch)
			switch {
			case len(ch.Missing) > 0:
				ch.State = "setup"
			case !slices.Contains(k.drivers, g.Driver) || len(ch.Firmware) > 0:
				ch.State = "reboot"
			default:
				ch.State = "ok"
			}
		}
		st.Chips = append(st.Chips, ch)
	}
	if st.SecureBoot {
		st.KeyEnrolled = c.keyEnrolled(ctx)
	}
	_, err := os.Stat(c.path("usr/bin/nvidia-ctk"))
	st.Toolkit = err == nil
	return st
}

// gid is the group of a render node, 0 when there is none.
func (c *Checker) gid(node string) int {
	if node == "" {
		return 0
	}
	fi, err := os.Stat(c.path(node))
	if err != nil {
		return 0
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Gid)
	}
	return 0
}

// installed are the packages of names dpkg has installed.
func (c *Checker) installed(ctx context.Context, names []string) map[string]bool {
	have := map[string]bool{}
	if len(names) == 0 {
		return have
	}
	slices.Sort(names)
	args := append([]string{"-W", "-f=${Package} ${db:Status-Abbrev}\n"}, slices.Compact(names)...)
	out, _ := c.run(ctx, "dpkg-query", args...)
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && strings.HasPrefix(f[1], "ii") {
			have[strings.TrimSuffix(f[0], ":amd64")] = true
		}
	}
	return have
}

// firmwareFailed are the kernel's words for a firmware file it did not
// find: the generic loader, Debian's own message, and i915's for GuC and
// HuC.
var firmwareFailed = regexp.MustCompile(`(?:Direct firmware load for (\S+) failed|firmware: failed to load (\S+)|firmware (\S+?):? fetch failed)`)

// firmwareErrors are the firmware files the kernel log says it could not
// load for the device in slot.
func firmwareErrors(klog, slot string) []string {
	var files []string
	if slot == "" {
		return nil
	}
	for line := range strings.SplitSeq(klog, "\n") {
		if !strings.Contains(line, slot) {
			continue
		}
		mm := firmwareFailed.FindStringSubmatch(line)
		if mm == nil {
			continue
		}
		f := strings.TrimSuffix(mm[1]+mm[2]+mm[3], ":")
		if !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	return files
}

// formats are the VA-API profiles byonas names, in the order it shows
// them; the other variants (4:2:2, 4:4:4, screen content) are left out.
var formats = []struct{ profile, name string }{
	{"H264High", "H.264"}, {"H264Main", "H.264"}, {"H264ConstrainedBaseline", "H.264"},
	{"HEVCMain", "HEVC"}, {"HEVCMain10", "HEVC 10-bit"}, {"HEVCMain12", "HEVC 12-bit"},
	{"VP9Profile0", "VP9"}, {"VP9Profile2", "VP9 10-bit"},
	{"AV1Profile0", "AV1"},
	{"VP8Version0_3", "VP8"},
	{"MPEG2Main", "MPEG-2"}, {"MPEG2Simple", "MPEG-2"},
	{"VC1Advanced", "VC-1"}, {"VC1Main", "VC-1"},
	{"JPEGBaseline", "JPEG"},
}

var vaLine = regexp.MustCompile(`VAProfile(\w+)\s*:\s*VAEntrypoint(\w+)`)

// parseVainfo reads vainfo's list of profiles and entry points.
func parseVainfo(out string) (driver string, decode, encode []string) {
	dec, enc := map[string]bool{}, map[string]bool{}
	for line := range strings.SplitSeq(out, "\n") {
		if _, v, ok := strings.Cut(line, "Driver version: "); ok {
			driver = strings.TrimSuffix(strings.TrimSpace(v), " ()")
			continue
		}
		mm := vaLine.FindStringSubmatch(line)
		if mm == nil {
			continue
		}
		switch {
		case mm[2] == "VLD":
			dec[mm[1]] = true
		case strings.HasPrefix(mm[2], "Enc"):
			enc[mm[1]] = true
		}
	}
	for _, f := range formats {
		if dec[f.profile] && !slices.Contains(decode, f.name) {
			decode = append(decode, f.name)
		}
		if enc[f.profile] && !slices.Contains(encode, f.name) {
			encode = append(encode, f.name)
		}
	}
	return driver, decode, encode
}

// video asks the chip what it converts: vainfo for Intel and AMD,
// nvidia-smi for NVIDIA's driver, whose NVENC and NVDEC VA-API does not
// show.
func (c *Checker) video(ctx context.Context, ch *Chip) {
	switch {
	case ch.Driver == "nvidia":
		out, err := c.run(ctx, "nvidia-smi", "--query-gpu=pci.bus_id,driver_version,uuid", "--format=csv,noheader")
		if err != nil {
			ch.VideoError = lastLine(string(out), err)
			return
		}
		for line := range strings.SplitSeq(string(out), "\n") {
			f := strings.Split(line, ",")
			if len(f) == 3 && strings.HasSuffix(strings.ToLower(strings.TrimSpace(f[0])), strings.ToLower(busID(ch.Slot))) {
				ch.Video, ch.UUID = "NVIDIA "+strings.TrimSpace(f[1]), strings.TrimSpace(f[2])
			}
		}
	case ch.Render != "":
		if _, err := os.Stat(c.path("usr/bin/vainfo")); err != nil {
			return // the bundle has it: Missing says so
		}
		out, err := c.run(ctx, "vainfo", "--display", "drm", "--device", ch.Render)
		ch.Video, ch.Decode, ch.Encode = parseVainfo(string(out))
		if err != nil && len(ch.Decode) == 0 {
			ch.VideoError = lastLine(string(out), err)
		}
	}
}

// busID is a PCI address without its domain: 01:00.0.
func busID(slot string) string {
	if i := strings.Index(slot, ":"); i >= 0 && strings.Count(slot, ":") == 2 {
		return slot[i+1:]
	}
	return slot
}

func lastLine(out string, err error) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if l := strings.TrimSpace(lines[len(lines)-1]); l != "" {
		return l
	}
	return err.Error()
}

// secureBoot reads the firmware's SecureBoot variable: four bytes of
// attributes, then 1 for on.
func (c *Checker) secureBoot() bool {
	b, err := os.ReadFile(c.path("sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"))
	return err == nil && len(b) >= 5 && b[4] == 1
}

// keyEnrolled asks mokutil whether DKMS's key is in the firmware.
func (c *Checker) keyEnrolled(ctx context.Context) *bool {
	key := "/var/lib/dkms/mok.pub"
	if _, err := os.Stat(c.path(key)); err != nil {
		return nil
	}
	out, _ := c.run(ctx, "mokutil", "--test-key", key)
	s := string(out)
	var v bool
	switch {
	case strings.Contains(s, "is already enrolled"):
		v = true
	case strings.Contains(s, "is not enrolled"):
		v = false
	default:
		return nil
	}
	return &v
}

// HandleStatus is gpu.status.
func (c *Checker) HandleStatus(ctx context.Context, raw json.RawMessage) (any, error) {
	var none struct{}
	if err := rpc.DecodeArgs(raw, &none); err != nil {
		return nil, err
	}
	return c.Status(ctx), nil
}
