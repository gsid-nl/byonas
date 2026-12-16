package gpu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/gsid-nl/byonas/internal/hardware"
)

const vainfo = `libva info: VA-API version 1.22.0
vainfo: Driver version: Intel iHD driver for Intel(R) Gen Graphics - 25.2.3 ()
vainfo: Supported profile and entrypoints
      VAProfileNone                   :	VAEntrypointVideoProc
      VAProfileMPEG2Main              :	VAEntrypointVLD
      VAProfileH264Main               :	VAEntrypointVLD
      VAProfileH264Main               :	VAEntrypointEncSliceLP
      VAProfileH264High               :	VAEntrypointVLD
      VAProfileJPEGBaseline           :	VAEntrypointEncPicture
      VAProfileHEVCMain               :	VAEntrypointVLD
      VAProfileHEVCMain10             :	VAEntrypointVLD
      VAProfileHEVCMain10             :	VAEntrypointEncSlice
      VAProfileHEVCMain444            :	VAEntrypointVLD
      VAProfileVP9Profile0            :	VAEntrypointVLD
      VAProfileAV1Profile0            :	VAEntrypointVLD
`

const klog = `i915 0000:00:02.0: [drm] Finished loading DMC firmware i915/adls_dmc_ver2_01.bin (v2.1)
i915 0000:00:02.0: Direct firmware load for i915/tgl_guc_70.bin failed with error -2
i915 0000:00:02.0: [drm] *ERROR* GT0: GuC firmware i915/tgl_guc_70.bin: fetch failed -ENOENT
i915 0000:00:02.0: firmware: failed to load i915/tgl_huc.bin (-2)
amdgpu 0000:03:00.0: Direct firmware load for amdgpu/raphael_dmcub.bin failed with error -2
`

func TestParseVainfo(t *testing.T) {
	driver, dec, enc := parseVainfo(vainfo)
	if driver != "Intel iHD driver for Intel(R) Gen Graphics - 25.2.3" {
		t.Errorf("driver %q", driver)
	}
	if !slices.Equal(dec, []string{"H.264", "HEVC", "HEVC 10-bit", "VP9", "AV1", "MPEG-2"}) || !slices.Equal(enc, []string{"H.264", "HEVC 10-bit", "JPEG"}) {
		t.Errorf("decode %v encode %v", dec, enc)
	}
}

func TestFirmwareErrors(t *testing.T) {
	if got := firmwareErrors(klog, "0000:00:02.0"); !slices.Equal(got, []string{"i915/tgl_guc_70.bin", "i915/tgl_huc.bin"}) {
		t.Errorf("intel %v", got)
	}
	if got := firmwareErrors(klog, "0000:01:00.0"); got != nil {
		t.Errorf("nvidia %v", got)
	}
}

func TestStatus(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"usr/bin/vainfo", "var/lib/dkms/mok.pub", "dev/dri/renderD128"} {
		os.MkdirAll(filepath.Join(root, filepath.Dir(f)), 0o755)
		os.WriteFile(filepath.Join(root, f), nil, 0o644)
	}
	vars := filepath.Join(root, "sys/firmware/efi/efivars")
	os.MkdirAll(vars, 0o755)
	os.WriteFile(filepath.Join(vars, "SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c"), []byte{6, 0, 0, 0, 1}, 0o644)
	gpus := []hardware.GPU{
		{Name: "Intel UHD Graphics 770", Vendor: "Intel", Driver: "i915", Slot: "0000:00:02.0", Render: "/dev/dri/renderD128"},
		{Name: "AMD Raphael", Vendor: "AMD", Slot: "0000:03:00.0"},
		{Name: "NVIDIA GeForce RTX 3060", Vendor: "NVIDIA", Driver: "nvidia", Slot: "0000:01:00.0", Render: "/dev/dri/renderD129"},
		{Name: "Red Hat QXL", Vendor: "Red Hat", Driver: "qxl", Slot: "0000:00:01.0", Virtual: true},
	}
	fi, _ := os.Stat(filepath.Join(root, "dev/dri/renderD128"))
	gid := int(fi.Sys().(*syscall.Stat_t).Gid)
	var ran []string
	run := func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		switch name {
		case "dpkg-query":
			// The free Intel driver stands in for the non-free one.
			return []byte("firmware-intel-graphics ii \nintel-media-va-driver ii \nvainfo ii \nnvidia-kernel-dkms ii \nfirmware-nvidia-gsp ii \n" +
				"nvidia-smi ii \nlibcuda1 ii \nlibnvidia-encode1 ii \nlibnvcuvid1 ii \nlinux-headers-" + runtime.GOARCH + " ii \nfirmware-amd-graphics un \n"), errors.New("exit status 1")
		case "journalctl":
			return []byte(klog), nil
		case "vainfo":
			return []byte(vainfo), nil
		case "nvidia-smi":
			return []byte("00000000:01:00.0, 550.163.01, GPU-5c1a\n"), nil
		case "mokutil":
			return []byte("/var/lib/dkms/mok.pub is not enrolled\n"), nil
		}
		return nil, os.ErrNotExist
	}
	c := &Checker{Root: root, GPUs: func(context.Context) []hardware.GPU { return gpus }, run: run}
	st := c.Status(context.Background())
	if len(st.Chips) != 4 || !st.SecureBoot || st.KeyEnrolled == nil || *st.KeyEnrolled || st.Toolkit {
		t.Fatalf("status %+v", st)
	}
	i, a, n, v := st.Chips[0], st.Chips[1], st.Chips[2], st.Chips[3]
	if i.State != "reboot" || i.Bundle != "gpu-intel" || len(i.Missing) != 0 || len(i.Firmware) != 2 || len(i.Decode) != 6 || !strings.HasPrefix(i.Video, "Intel iHD") || i.Gid != gid {
		t.Errorf("intel %+v", i)
	}
	if a.State != "setup" || !slices.Equal(a.Missing, []string{"firmware-amd-graphics", "mesa-va-drivers"}) || len(a.Firmware) != 1 {
		t.Errorf("amd %+v", a)
	}
	if n.State != "ok" || n.Video != "NVIDIA 550.163.01" || n.UUID != "GPU-5c1a" || n.Decode != nil || n.Gid != 0 {
		t.Errorf("nvidia %+v", n)
	}
	if v.State != "virtual" || v.Bundle != "" {
		t.Errorf("virtual %+v", v)
	}
	if slices.ContainsFunc(ran, func(s string) bool { return strings.HasPrefix(s, "vainfo") && strings.Contains(s, "renderD129") }) {
		t.Error("asked vainfo about the NVIDIA card")
	}
}
