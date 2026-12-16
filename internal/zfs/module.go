package zfs

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// mokKey is the key DKMS signs the modules it builds with.
const mokKey = "/var/lib/dkms/mok.pub"

// moduleLoaded says whether the kernel has ZFS. Without it every zpool and zfs
// command fails, with "Failed to initialize the libzfs library" at worst.
func moduleLoaded() bool {
	_, err := os.Stat("/sys/module/zfs")
	return err == nil
}

// whyNotLoaded looks up what notLoaded needs to know.
func whyNotLoaded(ctx context.Context) string {
	var kernel string
	if b, err := os.ReadFile("/proc/sys/kernel/osrelease"); err == nil {
		kernel = strings.TrimSpace(string(b))
	}
	built := exec.CommandContext(ctx, "/usr/sbin/modinfo", "-F", "filename", "zfs").Run() == nil
	// Four bytes of attributes, then 1 for on.
	sb, err := os.ReadFile("/sys/firmware/efi/efivars/SecureBoot-8be4df61-93ca-11d2-aa0d-00e098032b8c")
	refused := false
	if err == nil && len(sb) >= 5 && sb[4] == 1 {
		// mokutil's exit code says nothing; its answer does.
		out, _ := exec.CommandContext(ctx, "/usr/bin/mokutil", "--test-key", mokKey).CombinedOutput()
		refused = strings.Contains(string(out), "is not enrolled")
	}
	return notLoaded(kernel, built, refused)
}

// notLoaded explains why ZFS is installed but not there, and what to do: no
// module for the running kernel (a new kernel without its headers), or Secure
// Boot, which refuses a module signed with a key the firmware does not know.
func notLoaded(kernel string, built, refused bool) string {
	switch {
	case !built:
		return "ZFS is installed, but there is no ZFS module for the running kernel (" + kernel + "). " +
			"On the NAS, as root: apt install linux-headers-" + kernel + " builds it, dkms status shows the result, and modprobe zfs loads it."
	case refused:
		return "ZFS is installed, but Secure Boot refuses its module, because the key it is signed with is not confirmed. " +
			"On the NAS, as root: mokutil --import " + mokKey + ", with a password to use once. Then restart with a screen and keyboard on the NAS, " +
			"press a key within 10 seconds when the blue screen comes up, and choose Enroll MOK."
	default:
		return "ZFS is installed, but its module is not loaded. On the NAS, as root: modprobe zfs loads it, or says why it cannot."
	}
}
