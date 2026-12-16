package zfs

import (
	"strings"
	"testing"
)

func TestNotLoaded(t *testing.T) {
	const kernel = "6.12.121+deb13-amd64"
	for _, c := range []struct {
		name           string
		built, refused bool
		want, not      string
	}{
		{"no module for this kernel", false, false, "linux-headers-" + kernel, "Secure Boot"},
		{"no module, with Secure Boot", false, true, "linux-headers-" + kernel, "mokutil"},
		{"key not confirmed", true, true, "mokutil --import /var/lib/dkms/mok.pub", "linux-headers"},
		{"anything else", true, false, "modprobe zfs", "Secure Boot"},
	} {
		got := notLoaded(kernel, c.built, c.refused)
		if !strings.Contains(got, c.want) || strings.Contains(got, c.not) {
			t.Errorf("%s: %q, want %q and not %q", c.name, got, c.want, c.not)
		}
	}
}
