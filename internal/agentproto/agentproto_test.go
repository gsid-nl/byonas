package agentproto

import "testing"

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.1.0+git20261215090000.abc1234", "0.1.0+git20261214174415.9396437", true},
		{"0.1.0+git20261214174415.9396437", "0.1.0+git20261215090000.abc1234", false},
		{"0.1.0+git20261214174415.9396437", "0.1.0", true},
		{"0.1.0", "0.1.0+git20261214174415.9396437", false},
		{"0.1.1", "0.1.0+git20261214174415.9396437", true},
		{"0.1.0", "0.0.0~git20261214174415.9396437", true},
		{"0.2.0", "0.10.0", false},
		{"0.1.0", "0.1.0", false},
		{"0.1.0", "dev", false},
		{"dev", "0.1.0", false},
		{"0.1.0+local", "0.1.0", false},
	} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v", c.a, c.b, got)
		}
	}
}
