package system

import "testing"

func TestFQDN(t *testing.T) {
	hosts := "127.0.0.1 localhost\n# 127.0.1.1 old.example nas\n127.0.1.1 nas.home.example nas\n"
	for _, c := range []struct{ host, hosts, want string }{
		{"nas", hosts, "nas.home.example"},
		{"NAS", hosts, "nas.home.example"},
		{"nas", "127.0.1.1 nas\n", ""},
		{"nas", "10.0.0.1 other.example nas\n", ""},
		{"nas.home.example", "", "nas.home.example"},
	} {
		if got := FQDN(c.host, c.hosts); got != c.want {
			t.Errorf("FQDN(%q, %q) = %q, want %q", c.host, c.hosts, got, c.want)
		}
	}
}
